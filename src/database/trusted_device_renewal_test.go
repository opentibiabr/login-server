package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/opentibiabr/login-server/src/authenticator"
	"github.com/opentibiabr/login-server/src/serviceerrors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	renewPolicySelect = `SELECT game_mode FROM account_device_policies WHERE account_id = ?`
	renewDeviceSelect = `SELECT id, device_name FROM account_trusted_devices
		WHERE account_id = ? AND purpose = 'game' AND token_hash = ? AND expires_at > ?`
	renewDeviceUpdate = `UPDATE account_trusted_devices
		SET token_hash = ?, last_used_at = ?, expires_at = ?
		WHERE account_id = ? AND purpose = 'game' AND token_hash = ? AND expires_at > ?`
	stepUpdate = `UPDATE account_authenticators
		SET last_used_step = ?, failed_attempts = 0, blocked_until = 0
		WHERE account_id = ? AND blocked_until <= ? AND (last_used_step IS NULL OR last_used_step < ?)`
	purposeUpdate = `UPDATE account_authenticators
		SET last_used_purpose = ?, last_used_at = ?
		WHERE account_id = ? AND last_used_step = ?`
	purposeSelect = `SELECT last_used_purpose, last_used_at
		FROM account_authenticators WHERE account_id = ?`
	eventInsert = `INSERT INTO account_trusted_device_events
		(account_id, device_id, device_name, event, ip, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`

	renewTestDeviceID   = int64(7)
	renewTestDeviceName = "Home PC"
	renewTestClientIP   = "203.0.113.9"

	renewTestKeyBytes = "0123456789abcdef0123456789abcdef"
	renewTestSecret   = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
)

type renewalFixture struct {
	db        *sql.DB
	mock      sqlmock.Sqlmock
	now       time.Time
	key       string
	envelope  string
	code      string
	token     string
	tokenHash [sha256.Size]byte
	step      int64
}

// newRenewalFixture fixes both clocks at the same instant (TOTP step 100) and prepares a valid code and a remembered
// device token.
func newRenewalFixture(t *testing.T) *renewalFixture {
	t.Helper()
	db, mock := newAuthenticatorMock(t)
	f := &renewalFixture{db: db, mock: mock, now: time.Unix(3_000, 0), step: 100}
	previousAuthenticator, previousDevice := authenticatorNow, trustedDeviceNow
	authenticatorNow = func() time.Time { return f.now }
	trustedDeviceNow = func() time.Time { return f.now }
	t.Cleanup(func() { authenticatorNow, trustedDeviceNow = previousAuthenticator, previousDevice })

	f.key = base64.StdEncoding.EncodeToString([]byte(renewTestKeyBytes))
	var err error
	f.envelope, err = authenticator.EncryptSecret(renewTestSecret, f.key, 42, []byte("0123456789ab"))
	require.NoError(t, err)
	f.code, err = authenticator.TokenAtTime(renewTestSecret, f.now.Unix())
	require.NoError(t, err)
	raw := []byte("0123456789abcdef0123456789abcdef")
	f.token = base64.RawURLEncoding.EncodeToString(raw)
	f.tokenHash = sha256.Sum256(raw)
	return f
}

func (f *renewalFixture) expectAuthenticator(lastUsed interface{}) {
	f.mock.ExpectQuery(regexp.QuoteMeta(authenticatorSelect)).WithArgs(uint32(42)).
		WillReturnRows(authenticatorRow(f.envelope, lastUsed, 0))
}

// expectRenewableLookup is the read that decides whether a renewal request is honored; it takes no transaction.
func (f *renewalFixture) expectRenewableLookup(mode string, deviceFound bool) {
	f.mock.ExpectQuery(regexp.QuoteMeta(renewPolicySelect)).WithArgs(uint32(42)).
		WillReturnRows(sqlmock.NewRows([]string{"game_mode"}).AddRow(mode))
	if mode != "open" && mode != "locked" {
		return
	}
	rows := sqlmock.NewRows([]string{"id", "device_name"})
	if deviceFound {
		rows.AddRow(renewTestDeviceID, renewTestDeviceName)
	}
	f.mock.ExpectQuery(regexp.QuoteMeta(renewDeviceSelect)).WithArgs(uint32(42), f.tokenHash[:], f.now.Unix()).WillReturnRows(rows)
}

// expectEvent is the row queued for the owner's security e-mail about this renewal.
func (f *renewalFixture) expectEvent(event string, err error) {
	exec := f.mock.ExpectExec(regexp.QuoteMeta(eventInsert)).
		WithArgs(uint32(42), renewTestDeviceID, renewTestDeviceName, event, renewTestClientIP, f.now.Unix())
	if err != nil {
		exec.WillReturnError(err)
		return
	}
	exec.WillReturnResult(sqlmock.NewResult(1, 1))
}

func (f *renewalFixture) expectCodeAccepted() {
	f.mock.ExpectExec(regexp.QuoteMeta(stepUpdate)).
		WithArgs(f.step, uint32(42), f.now.Unix(), f.step).
		WillReturnResult(sqlmock.NewResult(0, 1))
}

func (f *renewalFixture) expectPurpose(purpose string, err error) {
	exec := f.mock.ExpectExec(regexp.QuoteMeta(purposeUpdate)).WithArgs(purpose, f.now.Unix(), uint32(42), f.step)
	if err != nil {
		exec.WillReturnError(err)
		return
	}
	exec.WillReturnResult(sqlmock.NewResult(0, 1))
}

// expectNothingMore proves that the trusted device was not written: it queues the first statement of a device
// rotation or renewal, and the test then asserts that this expectation is the only one left unmet.
func (f *renewalFixture) expectNothingMore() {
	f.mock.ExpectBegin()
}

func (f *renewalFixture) assertOnlyDeviceTransactionUnmet(t *testing.T) {
	t.Helper()
	err := f.mock.ExpectationsWereMet()
	require.Error(t, err, "the trusted device was touched")
	assert.Contains(t, err.Error(), "ExpectedBegin")
	assert.NotContains(t, err.Error(), "ExpectedExec")
	assert.NotContains(t, err.Error(), "ExpectedQuery")
}

func (f *renewalFixture) expectFailureRecorded() {
	f.mock.ExpectBegin()
	f.mock.ExpectQuery("SELECT failed_attempts, blocked_until").WithArgs(uint32(42)).
		WillReturnRows(sqlmock.NewRows([]string{"failed_attempts", "blocked_until"}).AddRow(uint32(0), int64(0)))
	f.mock.ExpectExec("UPDATE account_authenticators").
		WithArgs(uint32(1), int64(0), uint32(42)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
}

func (f *renewalFixture) expectRenewalTransaction(mode string, affected int64) {
	expectGameDevicePolicy(f.mock, mode, nil)
	f.mock.ExpectExec(regexp.QuoteMeta(renewDeviceUpdate)).
		WithArgs(sqlmock.AnyArg(), f.now.Unix(), f.now.Unix()+int64(trustedDeviceDuration/time.Second), uint32(42), f.tokenHash[:], f.now.Unix()).
		WillReturnResult(sqlmock.NewResult(0, affected))
	if affected == 1 {
		f.mock.ExpectCommit()
	} else {
		f.mock.ExpectRollback()
	}
}

func (f *renewalFixture) verify(code string, renew bool) (SecondFactorVerification, error) {
	return (&Account{ID: 42, Type: 1}).VerifyLoginSecondFactorRenewing(context.Background(), f.db, code, f.token, renew, renewTestClientIP, f.key)
}

func TestRenewalWithFreshCodeReplacesTheTokenOfTheSameDeviceForAFullDuration(t *testing.T) {
	for _, mode := range []string{"open", "locked"} {
		t.Run(mode, func(t *testing.T) {
			f := newRenewalFixture(t)
			f.expectAuthenticator(int64(98))
			f.expectRenewableLookup(mode, true)
			f.expectCodeAccepted()
			f.expectRenewalTransaction(mode, 1)
			f.expectPurpose("game_device_renew", nil)
			f.expectEvent("renewed", nil)

			verification, err := f.verify(f.code, true)

			require.NoError(t, err)
			assert.True(t, verification.VerifiedWithAuthenticator, "a renewal opens the session like a code login")
			assert.NotEmpty(t, verification.TrustedDeviceToken)
			assert.NotEqual(t, f.token, verification.TrustedDeviceToken)
			assert.Equal(t, uint64(f.now.Unix()+30*24*3600), verification.TrustedDeviceExpiresAt)
			assert.NoError(t, f.mock.ExpectationsWereMet())
		})
	}
}

func TestRenewalStoresOnlyTheHashOfTheNewToken(t *testing.T) {
	f := newRenewalFixture(t)
	hash := &recordedDeviceHash{}
	f.expectAuthenticator(nil)
	f.expectRenewableLookup("open", true)
	f.expectCodeAccepted()
	expectGameDevicePolicy(f.mock, "open", nil)
	f.mock.ExpectExec(regexp.QuoteMeta(renewDeviceUpdate)).
		WithArgs(hash, f.now.Unix(), f.now.Unix()+30*24*3600, uint32(42), f.tokenHash[:], f.now.Unix()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.expectPurpose("game_device_renew", nil)
	f.expectEvent("renewed", nil)

	verification, err := f.verify(f.code, true)

	require.NoError(t, err)
	raw, err := base64.RawURLEncoding.DecodeString(verification.TrustedDeviceToken)
	require.NoError(t, err)
	assert.Len(t, raw, trustedDeviceTokenBytes)
	want := sha256.Sum256(raw)
	assert.Equal(t, want[:], hash.value)
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

func TestRenewalWithWrongCodeCountsTheFailureAndKeepsTheDeviceToken(t *testing.T) {
	f := newRenewalFixture(t)
	f.expectAuthenticator(nil)
	f.expectRenewableLookup("open", true)
	f.expectFailureRecorded()
	f.expectEvent("failed_code", nil)
	f.expectNothingMore()

	verification, err := f.verify("000000", true)

	assertPublicError(t, err, serviceerrors.CodeAuthenticatorRequired, "AUTHENTICATOR_REQUIRED")
	assert.Equal(t, SecondFactorVerification{}, verification)
	f.assertOnlyDeviceTransactionUnmet(t)
}

func (f *renewalFixture) expectPlainRotation(mode string) {
	expectGameDevicePolicy(f.mock, mode, nil)
	f.mock.ExpectQuery(regexp.QuoteMeta(gameDeviceSelect)).
		WithArgs(uint32(42), f.tokenHash[:], f.now.Unix()).
		WillReturnRows(sqlmock.NewRows([]string{"expires_at"}).AddRow(uint64(f.now.Unix() + 100)))
	f.mock.ExpectExec(regexp.QuoteMeta(gameDeviceUpdate)).
		WithArgs(sqlmock.AnyArg(), f.now.Unix(), uint32(42), f.tokenHash[:], f.now.Unix()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
}

func TestRenewalWithoutCodeIsAPlainTrustedLogin(t *testing.T) {
	for _, mode := range []string{"open", "locked"} {
		t.Run(mode, func(t *testing.T) {
			f := newRenewalFixture(t)
			f.expectAuthenticator(nil)
			f.expectPlainRotation(mode)

			verification, err := f.verify("", true)

			require.NoError(t, err)
			assert.False(t, verification.VerifiedWithAuthenticator)
			assert.NotEmpty(t, verification.TrustedDeviceToken)
			assert.NotEqual(t, f.token, verification.TrustedDeviceToken)
			assert.Equal(t, uint64(f.now.Unix()+100), verification.TrustedDeviceExpiresAt, "no code, no new expiry")
			assert.NoError(t, f.mock.ExpectationsWereMet())
		})
	}
}

func TestRenewalWhileTheAccountIsCodeBlockedIsAPlainTrustedLogin(t *testing.T) {
	f := newRenewalFixture(t)
	f.mock.ExpectQuery(regexp.QuoteMeta(authenticatorSelect)).WithArgs(uint32(42)).
		WillReturnRows(authenticatorRow(f.envelope, nil, f.now.Unix()+30))
	f.expectRenewableLookup("open", true)
	f.expectEvent("blocked", nil)
	f.expectPlainRotation("open")

	verification, err := f.verify(f.code, true)

	require.NoError(t, err)
	assert.False(t, verification.VerifiedWithAuthenticator)
	assert.NotEmpty(t, verification.TrustedDeviceToken)
	assert.Equal(t, uint64(f.now.Unix()+100), verification.TrustedDeviceExpiresAt)
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

func TestRenewalWhileBlockedWithAnUnusableDeviceStillAsksForACode(t *testing.T) {
	f := newRenewalFixture(t)
	f.mock.ExpectQuery(regexp.QuoteMeta(authenticatorSelect)).WithArgs(uint32(42)).
		WillReturnRows(authenticatorRow(f.envelope, nil, f.now.Unix()+30))
	f.expectRenewableLookup("disabled", false)
	expectGameDevicePolicy(f.mock, "disabled", nil)
	f.mock.ExpectRollback()

	verification, err := f.verify(f.code, true)

	assertPublicError(t, err, serviceerrors.CodeAuthenticatorRequired, "AUTHENTICATOR_REQUIRED")
	assert.Equal(t, SecondFactorVerification{}, verification)
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

func TestRenewalRefusesAReplayedCodeAndKeepsTheDeviceToken(t *testing.T) {
	f := newRenewalFixture(t)
	f.expectAuthenticator(int64(100))
	f.expectRenewableLookup("open", true)
	f.mock.ExpectQuery(regexp.QuoteMeta(purposeSelect)).WithArgs(uint32(42)).
		WillReturnRows(sqlmock.NewRows([]string{"last_used_purpose", "last_used_at"}).AddRow("change_password", f.now.Unix()-40))
	f.expectEvent("failed_code", nil)
	f.expectNothingMore()

	verification, err := f.verify(f.code, true)

	assertPublicError(t, err, serviceerrors.CodeAuthenticatorRequired, "AUTHENTICATOR_REQUIRED")
	publicErr, _ := serviceerrors.FromError(err)
	assert.Equal(t, "This code was already used 40 seconds ago to confirm: password change on the website. If this was not you, change your password and contact support.", publicErr.Notice)
	assert.Equal(t, SecondFactorVerification{}, verification)
	f.assertOnlyDeviceTransactionUnmet(t)
}

func TestRenewalIsIgnoredWhenDevicesAreDisabled(t *testing.T) {
	f := newRenewalFixture(t)
	f.expectAuthenticator(nil)
	f.expectRenewableLookup("disabled", false)
	// The plain device path then refuses the credential under the account lock, as it always did, and the code
	// is checked like in any login.
	expectGameDevicePolicy(f.mock, "disabled", nil)
	f.mock.ExpectRollback()
	f.expectCodeAccepted()
	f.expectPurpose("game_login", nil)

	verification, err := f.verify(f.code, true)

	require.NoError(t, err)
	assert.True(t, verification.VerifiedWithAuthenticator)
	assert.Empty(t, verification.TrustedDeviceToken)
	assert.Zero(t, verification.TrustedDeviceExpiresAt)
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

func TestRenewalIsIgnoredForAnUnknownOrExpiredDeviceToken(t *testing.T) {
	f := newRenewalFixture(t)
	f.expectAuthenticator(nil)
	f.expectRenewableLookup("open", false)
	expectGameDevicePolicy(f.mock, "open", nil)
	f.mock.ExpectQuery(regexp.QuoteMeta(gameDeviceSelect)).
		WithArgs(uint32(42), f.tokenHash[:], f.now.Unix()).
		WillReturnError(sql.ErrNoRows)
	f.mock.ExpectRollback()
	f.expectCodeAccepted()
	f.expectPurpose("game_login", nil)

	verification, err := f.verify(f.code, true)

	require.NoError(t, err)
	assert.True(t, verification.VerifiedWithAuthenticator)
	assert.Empty(t, verification.TrustedDeviceToken)
	assert.Zero(t, verification.TrustedDeviceExpiresAt)
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

func TestRenewalIsNotRequestedWithoutTheFlag(t *testing.T) {
	f := newRenewalFixture(t)
	hash := &recordedDeviceHash{}
	f.expectAuthenticator(nil)
	expectGameDevicePolicy(f.mock, "open", nil)
	f.mock.ExpectQuery(regexp.QuoteMeta(gameDeviceSelect)).
		WithArgs(uint32(42), f.tokenHash[:], f.now.Unix()).
		WillReturnRows(sqlmock.NewRows([]string{"expires_at"}).AddRow(uint64(f.now.Unix() + 100)))
	f.mock.ExpectExec(regexp.QuoteMeta(gameDeviceUpdate)).
		WithArgs(hash, f.now.Unix(), uint32(42), f.tokenHash[:], f.now.Unix()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()

	verification, err := f.verify(f.code, false)

	require.NoError(t, err)
	assert.False(t, verification.VerifiedWithAuthenticator)
	assert.Equal(t, uint64(f.now.Unix()+100), verification.TrustedDeviceExpiresAt, "the plain rotation keeps the expiry")
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

func TestRenewalContinuesAsACodeLoginWhenTheDeviceVanishedAfterTheCode(t *testing.T) {
	f := newRenewalFixture(t)
	f.expectAuthenticator(nil)
	f.expectRenewableLookup("open", true)
	f.expectCodeAccepted()
	f.expectRenewalTransaction("open", 0)
	f.expectPurpose("game_login", nil)
	f.expectEvent("renew_error", nil)

	verification, err := f.verify(f.code, true)

	require.NoError(t, err)
	assert.True(t, verification.VerifiedWithAuthenticator)
	assert.Empty(t, verification.TrustedDeviceToken)
	assert.Zero(t, verification.TrustedDeviceExpiresAt)
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

func TestRenewalContinuesAsACodeLoginWhenTheRenewalWriteFails(t *testing.T) {
	f := newRenewalFixture(t)
	f.expectAuthenticator(nil)
	f.expectRenewableLookup("open", true)
	f.expectCodeAccepted()
	f.mock.ExpectBegin().WillReturnError(errors.New("storage unavailable"))
	f.expectPurpose("game_login", nil)
	f.expectEvent("renew_error", nil)

	verification, err := f.verify(f.code, true)

	require.NoError(t, err)
	assert.True(t, verification.VerifiedWithAuthenticator)
	assert.Empty(t, verification.TrustedDeviceToken)
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

func TestRenewalDoesNotExtendADeviceWhenTheLockedPolicyChangesToDisabled(t *testing.T) {
	f := newRenewalFixture(t)
	f.expectAuthenticator(nil)
	f.expectRenewableLookup("open", true)
	f.expectCodeAccepted()
	expectGameDevicePolicy(f.mock, "disabled", nil)
	f.mock.ExpectRollback()
	f.expectPurpose("game_login", nil)
	f.expectEvent("renew_error", nil)

	verification, err := f.verify(f.code, true)

	require.NoError(t, err)
	assert.True(t, verification.VerifiedWithAuthenticator)
	assert.Empty(t, verification.TrustedDeviceToken)
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

func TestAcceptedCodeRecordsItsPurposeBestEffort(t *testing.T) {
	unknownColumn := &mysqlDriver.MySQLError{Number: 1054, Message: "Unknown column 'last_used_purpose' in 'field list'"}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "recorded"},
		{name: "columns not migrated yet", err: unknownColumn},
		{name: "any other failure", err: errors.New("deadlock")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRenewalFixture(t)
			f.expectAuthenticator(int64(98))
			f.expectCodeAccepted()
			f.expectPurpose("game_login", tc.err)

			verification, err := (&Account{ID: 42, Type: 1}).VerifyLoginSecondFactor(context.Background(), f.db, f.code, "", f.key)

			require.NoError(t, err)
			assert.True(t, verification.VerifiedWithAuthenticator)
			assert.NoError(t, f.mock.ExpectationsWereMet())
		})
	}
}

func TestReplayedCodeNoticeIsBestEffortAndOptional(t *testing.T) {
	unknownColumn := &mysqlDriver.MySQLError{Number: 1054, Message: "Unknown column 'last_used_purpose' in 'field list'"}
	for _, tc := range []struct {
		name string
		rows *sqlmock.Rows
		err  error
		want string
	}{
		{name: "columns not migrated yet", err: unknownColumn},
		{name: "storage failure", err: errors.New("storage unavailable")},
		{name: "nothing recorded", rows: sqlmock.NewRows([]string{"p", "t"}).AddRow(nil, nil)},
		{name: "empty purpose", rows: sqlmock.NewRows([]string{"p", "t"}).AddRow("", int64(2_990))},
		{name: "no time", rows: sqlmock.NewRows([]string{"p", "t"}).AddRow("game_login", nil)},
		{name: "too old", rows: sqlmock.NewRows([]string{"p", "t"}).AddRow("game_login", int64(2_000))},
		{
			name: "recent", rows: sqlmock.NewRows([]string{"p", "t"}).AddRow("website_login", int64(2_990)),
			want: "This code was already used 10 seconds ago to confirm: website sign-in. If this was not you, change your password and contact support.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRenewalFixture(t)
			f.expectAuthenticator(int64(100))
			query := f.mock.ExpectQuery(regexp.QuoteMeta(purposeSelect)).WithArgs(uint32(42))
			if tc.err != nil {
				query.WillReturnError(tc.err)
			} else {
				query.WillReturnRows(tc.rows)
			}

			_, err := (&Account{ID: 42, Type: 1}).VerifyLoginSecondFactor(context.Background(), f.db, f.code, "", f.key)

			assertPublicError(t, err, serviceerrors.CodeAuthenticatorRequired, "AUTHENTICATOR_REQUIRED")
			publicErr, _ := serviceerrors.FromError(err)
			assert.Equal(t, tc.want, publicErr.Notice)
			assert.NoError(t, f.mock.ExpectationsWereMet())
		})
	}
}

func TestReplayNoticeDescribesTheAgeAndTheAction(t *testing.T) {
	const now = int64(10_000)
	for _, tc := range []struct {
		name    string
		purpose string
		usedAt  int64
		want    string
	}{
		{name: "just now", purpose: "game_login", usedAt: now, want: "0 seconds ago to confirm: game login"},
		{name: "one second", purpose: "game_login", usedAt: now - 1, want: "1 second ago to confirm: game login"},
		{name: "seconds", purpose: "game_device_renew", usedAt: now - 59, want: "59 seconds ago to confirm: renewal of a trusted game device"},
		{name: "one minute", purpose: "change_email", usedAt: now - 60, want: "1 minute ago to confirm: e-mail change on the website"},
		{name: "minutes", purpose: "delete_character", usedAt: now - 200, want: "3 minutes ago to confirm: character deletion"},
		{name: "edge of the window", purpose: "reseller", usedAt: now - 300, want: "5 minutes ago to confirm: reseller action"},
		{name: "after the window", purpose: "reseller", usedAt: now - 301},
		{name: "clock ahead of this host", purpose: "change_name", usedAt: now + 5, want: "0 seconds ago to confirm: character name change"},
		{name: "unknown purpose uses the generic label", purpose: "something_new", usedAt: now - 5, want: "5 seconds ago to confirm: an account action"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			notice := formatReplayedCodeNotice(tc.purpose, tc.usedAt, now)
			if tc.want == "" {
				assert.Empty(t, notice)
				return
			}
			assert.Equal(t, "This code was already used "+tc.want+". If this was not you, change your password and contact support.", notice)
			for _, r := range notice {
				assert.Less(t, r, rune(128), "the notice must be ASCII")
			}
			assert.False(t, strings.Contains(strings.ToLower(notice), "utc"))
		})
	}
}

func TestEverySharedPurposeKeyHasAnEnglishLabel(t *testing.T) {
	for _, key := range []string{
		"game_login", "game_device_renew", "website_login", "change_password", "change_email", "recovery_key",
		"disable_authenticator", "device_policy", "remove_trusted_device", "renew_trusted_device", "delete_character",
		"change_name", "change_sex", "char_bazaar", "referral_payout", "reseller", "register", "other",
	} {
		assert.NotEmpty(t, authenticatorPurposeLabels[key], key)
	}
	assert.Len(t, authenticatorPurposeLabels, 18)
}
