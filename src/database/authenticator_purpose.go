package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/opentibiabr/login-server/src/logger"
)

const (
	purposeGameLogin       = "game_login"
	purposeGameDeviceRenew = "game_device_renew"

	// A code reuse is explained only while the earlier use is this recent.
	authenticatorNoticeWindow = 5 * time.Minute
	// The purpose bookkeeping is advice for the owner; it must never hold a login up.
	authenticatorPurposeTimeout = 2 * time.Second

	mysqlUnknownColumn = 1054
)

// Shared with the website: the key that whoever accepts a code stores, and the label shown to a player.
var authenticatorPurposeLabels = map[string]string{
	"game_login":            "game login",
	"game_device_renew":     "renewal of a trusted game device",
	"website_login":         "website sign-in",
	"change_password":       "password change on the website",
	"change_email":          "e-mail change on the website",
	"recovery_key":          "new recovery key",
	"disable_authenticator": "removal of two-factor authentication",
	"device_policy":         "change of the trusted-device settings",
	"remove_trusted_device": "removal of a trusted device",
	"renew_trusted_device":  "renewal of a trusted device",
	"delete_character":      "character deletion",
	"change_name":           "character name change",
	"change_sex":            "character sex change",
	"char_bazaar":           "character bazaar action",
	"referral_payout":       "referral payout",
	"reseller":              "reseller action",
	"register":              "recovery key registration",
	"other":                 "an account action",
}

// recordAuthenticatorPurpose remembers what the accepted code of step confirmed, so a second use of the same code can
// be explained. It is best effort: an older database without the columns, or any other failure, never fails a login.
func recordAuthenticatorPurpose(ctx context.Context, db *sql.DB, accountID uint32, step int64, purpose string, now int64) {
	writeCtx, cancel := context.WithTimeout(ctx, authenticatorPurposeTimeout)
	defer cancel()
	_, err := db.ExecContext(writeCtx, `UPDATE account_authenticators
		SET last_used_purpose = ?, last_used_at = ?
		WHERE account_id = ? AND last_used_step = ?`, purpose, now, accountID, step)
	if err != nil {
		logAuthenticatorPurposeError("record", accountID, err)
	}
}

// replayedCodeNotice explains a code that was already used, when it is known and recent. It answers an empty string
// when nothing is known (columns missing, nothing recorded, too old), so the plain challenge stays unchanged.
func replayedCodeNotice(ctx context.Context, db *sql.DB, accountID uint32, now int64) string {
	readCtx, cancel := context.WithTimeout(ctx, authenticatorPurposeTimeout)
	defer cancel()
	var purpose sql.NullString
	var usedAt sql.NullInt64
	err := db.QueryRowContext(readCtx, `SELECT last_used_purpose, last_used_at
		FROM account_authenticators WHERE account_id = ?`, accountID).Scan(&purpose, &usedAt)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			logAuthenticatorPurposeError("read", accountID, err)
		}
		return ""
	}
	if !purpose.Valid || purpose.String == "" || !usedAt.Valid {
		return ""
	}
	return formatReplayedCodeNotice(purpose.String, usedAt.Int64, now)
}

func formatReplayedCodeNotice(purpose string, usedAt int64, now int64) string {
	age := now - usedAt
	if age < 0 {
		age = 0
	}
	if time.Duration(age)*time.Second > authenticatorNoticeWindow {
		return ""
	}
	label, known := authenticatorPurposeLabels[purpose]
	if !known {
		label = authenticatorPurposeLabels["other"]
	}
	return fmt.Sprintf("This code was already used %s to confirm: %s. If this was not you, change your password and contact support.",
		describeCodeAge(age), label)
}

func describeCodeAge(seconds int64) string {
	if seconds < 60 {
		return pluralAgo(seconds, "second")
	}
	return pluralAgo(seconds/60, "minute")
}

func pluralAgo(count int64, unit string) string {
	if count == 1 {
		return fmt.Sprintf("1 %s ago", unit)
	}
	return fmt.Sprintf("%d %ss ago", count, unit)
}

func logAuthenticatorPurposeError(action string, accountID uint32, err error) {
	var mysqlErr *mysqlDriver.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == mysqlUnknownColumn {
		logger.Debug(fmt.Sprintf("Authenticator purpose not %sed for account %d: the columns are not migrated yet", action, accountID))
		return
	}
	logger.Warn(fmt.Sprintf("Authenticator purpose could not be %sed for account %d: %v", action, accountID, err))
}
