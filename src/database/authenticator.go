package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/opentibiabr/login-server/src/authenticator"
	"github.com/opentibiabr/login-server/src/configs"
	"github.com/opentibiabr/login-server/src/logger"
	"github.com/opentibiabr/login-server/src/serviceerrors"
)

const (
	authenticatorAttemptLimit = uint32(5)
	authenticatorMaxLock      = 5 * time.Minute
	// Player groups from gamemaster upwards (community manager, god) are staff characters.
	playerGroupGameMaster = 4
)

type accountAuthenticator struct {
	secretEnvelope string
	lastUsedStep   sql.NullInt64
	blockedUntil   int64
}

var authenticatorNow = time.Now

func (acc *Account) VerifyAuthenticator(ctx context.Context, db *sql.DB, token, encodedKey string) error {
	_, err := acc.VerifyLoginSecondFactor(ctx, db, token, "", encodedKey)
	return err
}

type SecondFactorVerification struct {
	VerifiedWithAuthenticator bool
	TrustedDeviceToken        string
	TrustedDeviceExpiresAt    uint64
}

func (acc *Account) VerifyLoginSecondFactor(ctx context.Context, db *sql.DB, token, trustedDeviceToken, encodedKey string) (SecondFactorVerification, error) {
	return acc.VerifyLoginSecondFactorRenewing(ctx, db, token, trustedDeviceToken, false, "", encodedKey)
}

// VerifyLoginSecondFactorRenewing is VerifyLoginSecondFactor for a login that may ask to renew its remembered device.
// A renewal is honored only for a valid game device while the policy allows devices; it then needs a fresh code,
// verified like any other, before the device is touched. In every other case it behaves like a plain login.
// Every renewal attempt of a valid device (renewed, wrong or reused code, blocked authenticator, accepted code without a
// renewal) is queued for the owner's security e-mail with clientIP, best effort.
func (acc *Account) VerifyLoginSecondFactorRenewing(ctx context.Context, db *sql.DB, token, trustedDeviceToken string, renew bool, clientIP, encodedKey string) (SecondFactorVerification, error) {
	return acc.VerifyLoginSecondFactorWithPolicy(ctx, db, token, trustedDeviceToken, renew, clientIP, encodedKey, configs.TestGodLoginPolicy{})
}

// VerifyLoginSecondFactorWithPolicy permits a validated test-only exemption for
// the exact Canary GOD account type. It never records a TOTP or trusted device.
func (acc *Account) VerifyLoginSecondFactorWithPolicy(ctx context.Context, db *sql.DB, token, trustedDeviceToken string, renew bool, clientIP, encodedKey string, policy configs.TestGodLoginPolicy) (SecondFactorVerification, error) {
	verification := SecondFactorVerification{}
	if acc == nil || db == nil {
		return verification, serviceerrors.LoginService(
			serviceerrors.CodeAuthenticatorDataUnavailable,
			"AUTHENTICATOR_DATA_UNAVAILABLE",
			errors.New("account or database connection is nil"),
		)
	}
	if policy.Enabled() && acc.Type == accountTypeGod {
		return verification, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	entry, err := loadAccountAuthenticator(ctx, db, acc.ID)
	if errors.Is(err, sql.ErrNoRows) {
		required := acc.IsAdmin()
		if !required {
			if required, err = acc.hasStaffCharacter(ctx, db); err != nil {
				return verification, serviceerrors.LoginService(
					serviceerrors.CodeAuthenticatorDataUnavailable,
					"AUTHENTICATOR_DATA_UNAVAILABLE",
					fmt.Errorf("failed to check the account for staff characters: %w", err),
				)
			}
		}
		if required {
			return verification, serviceerrors.StaffAuthenticatorRequired()
		}
		return verification, nil
	}
	if err != nil {
		return verification, classifyAuthenticatorDataError(err)
	}

	now := authenticatorNow().Unix()
	renewing := false
	var renewDevice trustedDeviceRef
	if trustedDeviceToken != "" {
		// A renewal needs a code that can be checked. Without one, or while the account is blocked, the request is a
		// plain trusted login, so asking to renew never locks the remembered device out.
		if renew && token != "" {
			// Looking is not touching: the device stays as it is until the code has been accepted.
			device, valid, lookupErr := acc.trustedDeviceRenewable(ctx, db, trustedDeviceToken)
			if lookupErr == nil && valid {
				if entry.blockedUntil <= now {
					renewing = true
					renewDevice = device
				} else {
					// The code is not even looked at, but the owner still hears that the device asked.
					recordTrustedDeviceEvent(db, acc.ID, device, trustedDeviceEventBlocked, clientIP, now)
				}
			}
		}
		if !renewing {
			replacement, expiresAt, valid, trustedErr := acc.RotateTrustedDevice(ctx, db, trustedDeviceToken)
			if trustedErr == nil && valid {
				verification.TrustedDeviceToken = replacement
				verification.TrustedDeviceExpiresAt = expiresAt
				return verification, nil
			}
		}
	}

	if entry.blockedUntil > now || token == "" {
		return verification, serviceerrors.AuthenticatorRequired()
	}

	secret, err := authenticator.DecryptSecret(entry.secretEnvelope, encodedKey, acc.ID)
	if err != nil {
		return verification, serviceerrors.LoginService(
			serviceerrors.CodeAuthenticatorConfigurationInvalid,
			"AUTHENTICATOR_CONFIGURATION_INVALID",
			err,
		)
	}

	matchedStep, ok := authenticator.MatchingStep(secret, token, now)
	if !ok {
		failureErr := recordAuthenticatorFailure(ctx, db, acc.ID, now)
		if renewing {
			recordTrustedDeviceEvent(db, acc.ID, renewDevice, trustedDeviceEventFailedCode, clientIP, now)
		}
		if failureErr != nil {
			return verification, classifyAuthenticatorDataError(failureErr)
		}
		return verification, serviceerrors.AuthenticatorRequired()
	}
	if entry.lastUsedStep.Valid && matchedStep <= entry.lastUsedStep.Int64 {
		notice := replayedCodeNotice(ctx, db, acc.ID, now)
		if renewing {
			recordTrustedDeviceEvent(db, acc.ID, renewDevice, trustedDeviceEventFailedCode, clientIP, now)
		}
		return verification, serviceerrors.WithNotice(serviceerrors.AuthenticatorRequired(), notice)
	}

	result, err := db.ExecContext(ctx, `UPDATE account_authenticators
		SET last_used_step = ?, failed_attempts = 0, blocked_until = 0
		WHERE account_id = ? AND blocked_until <= ? AND (last_used_step IS NULL OR last_used_step < ?)`,
		matchedStep, acc.ID, now, matchedStep)
	if err != nil {
		return verification, classifyAuthenticatorDataError(err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return verification, classifyAuthenticatorDataError(err)
	}
	if affected != 1 {
		// Another login spent the same code first: for the owner this is a reused code.
		if renewing {
			recordTrustedDeviceEvent(db, acc.ID, renewDevice, trustedDeviceEventFailedCode, clientIP, now)
		}
		return verification, serviceerrors.AuthenticatorRequired()
	}

	verification.VerifiedWithAuthenticator = true
	purpose := purposeGameLogin
	event := ""
	if renewing {
		replacement, expiresAt, renewed, renewErr := acc.renewTrustedDevice(ctx, db, trustedDeviceToken)
		switch {
		case renewErr != nil:
			// The code is spent and proves the owner, so the login goes on; the device keeps its old token.
			logger.Warn(fmt.Sprintf("Trusted device renewal failed for account %d: %v", acc.ID, renewErr))
			event = trustedDeviceEventRenewError
		case renewed:
			verification.TrustedDeviceToken = replacement
			verification.TrustedDeviceExpiresAt = expiresAt
			purpose = purposeGameDeviceRenew
			event = trustedDeviceEventRenewed
		default:
			// Removed, or devices disabled, between the lookup and the renewal.
			event = trustedDeviceEventRenewError
		}
	}
	recordAuthenticatorPurpose(ctx, db, acc.ID, matchedStep, purpose, now)
	if event != "" {
		recordTrustedDeviceEvent(db, acc.ID, renewDevice, event, clientIP, now)
	}
	return verification, nil
}

// hasStaffCharacter reports whether the account owns a character, not deleted, in a staff group. The account type does
// not follow the character group, so a regular account can still own a staff character.
func (acc *Account) hasStaffCharacter(ctx context.Context, db *sql.DB) (bool, error) {
	var found int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM players
		WHERE account_id = ? AND deletion = 0 AND group_id >= ? LIMIT 1`, acc.ID, playerGroupGameMaster).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func loadAccountAuthenticator(ctx context.Context, db *sql.DB, accountID uint32) (*accountAuthenticator, error) {
	entry := &accountAuthenticator{}
	err := db.QueryRowContext(ctx, `SELECT secret_encrypted, last_used_step, blocked_until
		FROM account_authenticators WHERE account_id = ?`, accountID).Scan(
		&entry.secretEnvelope,
		&entry.lastUsedStep,
		&entry.blockedUntil,
	)
	return entry, err
}

func recordAuthenticatorFailure(ctx context.Context, db *sql.DB, accountID uint32, now int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var priorFailures uint32
	var priorBlockedUntil int64
	if err := tx.QueryRowContext(ctx, `SELECT failed_attempts, blocked_until
		FROM account_authenticators WHERE account_id = ? FOR UPDATE`, accountID).Scan(&priorFailures, &priorBlockedUntil); err != nil {
		return err
	}
	if priorBlockedUntil > now {
		return tx.Commit()
	}

	failures := priorFailures + 1
	blockedUntil := int64(0)
	if failures >= authenticatorAttemptLimit {
		shift := failures - authenticatorAttemptLimit
		if shift > 4 {
			shift = 4
		}
		lockDuration := 30 * time.Second * time.Duration(uint64(1)<<shift)
		if lockDuration > authenticatorMaxLock {
			lockDuration = authenticatorMaxLock
		}
		blockedUntil = now + int64(lockDuration/time.Second)
	}

	_, err = tx.ExecContext(ctx, `UPDATE account_authenticators
		SET failed_attempts = ?, blocked_until = ?
		WHERE account_id = ?`, failures, blockedUntil, accountID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func classifyAuthenticatorDataError(err error) error {
	if _, ok := serviceerrors.FromError(err); ok {
		return err
	}
	return serviceerrors.LoginService(
		serviceerrors.CodeAuthenticatorDataUnavailable,
		"AUTHENTICATOR_DATA_UNAVAILABLE",
		fmt.Errorf("failed to read or update account authenticator: %w", err),
	)
}
