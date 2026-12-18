package database

import (
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/opentibiabr/login-server/src/serviceerrors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenewalEventFailureNeverChangesTheLogin(t *testing.T) {
	tableMissing := &mysqlDriver.MySQLError{Number: 1146, Message: "Table 'account_trusted_device_events' doesn't exist"}
	denied := &mysqlDriver.MySQLError{Number: 1142, Message: "INSERT command denied"}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "table not migrated yet", err: tableMissing},
		{name: "grant missing", err: denied},
		{name: "any other failure", err: errors.New("deadlock")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRenewalFixture(t)
			f.expectAuthenticator(int64(98))
			f.expectRenewableLookup("open", true)
			f.expectCodeAccepted()
			f.expectRenewalTransaction("open", 1)
			f.expectPurpose("game_device_renew", nil)
			f.expectEvent("renewed", tc.err)

			verification, err := f.verify(f.code, true)

			require.NoError(t, err)
			assert.True(t, verification.VerifiedWithAuthenticator)
			assert.NotEmpty(t, verification.TrustedDeviceToken)
			assert.NoError(t, f.mock.ExpectationsWereMet())
		})
	}
}

func TestRenewalEventFailureKeepsTheWrongCodeAnswer(t *testing.T) {
	f := newRenewalFixture(t)
	f.expectAuthenticator(nil)
	f.expectRenewableLookup("open", true)
	f.expectFailureRecorded()
	f.expectEvent("failed_code", errors.New("storage unavailable"))

	verification, err := f.verify("000000", true)

	assertPublicError(t, err, serviceerrors.CodeAuthenticatorRequired, "AUTHENTICATOR_REQUIRED")
	assert.Equal(t, SecondFactorVerification{}, verification)
	assert.NoError(t, f.mock.ExpectationsWereMet())
}

func TestRenewalWithACodeSpentByAConcurrentLoginIsAFailedCode(t *testing.T) {
	f := newRenewalFixture(t)
	f.expectAuthenticator(nil)
	f.expectRenewableLookup("open", true)
	f.mock.ExpectExec(regexp.QuoteMeta(stepUpdate)).
		WithArgs(f.step, uint32(42), f.now.Unix(), f.step).
		WillReturnResult(sqlmock.NewResult(0, 0))
	f.expectEvent("failed_code", nil)
	f.expectNothingMore()

	verification, err := f.verify(f.code, true)

	assertPublicError(t, err, serviceerrors.CodeAuthenticatorRequired, "AUTHENTICATOR_REQUIRED")
	assert.Equal(t, SecondFactorVerification{}, verification)
	f.assertOnlyDeviceTransactionUnmet(t)
}

func TestNoRenewalEventWithoutARenewalOfAValidDevice(t *testing.T) {
	t.Run("plain code login", func(t *testing.T) {
		f := newRenewalFixture(t)
		f.expectAuthenticator(nil)
		expectGameDevicePolicy(f.mock, "open", nil)
		f.mock.ExpectQuery(regexp.QuoteMeta(gameDeviceSelect)).
			WithArgs(uint32(42), f.tokenHash[:], f.now.Unix()).
			WillReturnRows(sqlmock.NewRows([]string{"expires_at"}).AddRow(uint64(f.now.Unix() + 100)))
		f.mock.ExpectExec(regexp.QuoteMeta(gameDeviceUpdate)).
			WithArgs(sqlmock.AnyArg(), f.now.Unix(), uint32(42), f.tokenHash[:], f.now.Unix()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		f.mock.ExpectCommit()

		_, err := f.verify(f.code, false)

		require.NoError(t, err)
		assert.NoError(t, f.mock.ExpectationsWereMet(), "no event row is written")
	})
	t.Run("wrong code for an unknown device", func(t *testing.T) {
		f := newRenewalFixture(t)
		f.expectAuthenticator(nil)
		f.expectRenewableLookup("open", false)
		expectGameDevicePolicy(f.mock, "open", nil)
		f.mock.ExpectQuery(regexp.QuoteMeta(gameDeviceSelect)).
			WithArgs(uint32(42), f.tokenHash[:], f.now.Unix()).
			WillReturnError(sql.ErrNoRows)
		f.mock.ExpectRollback()
		f.expectFailureRecorded()

		_, err := f.verify("000000", true)

		assertPublicError(t, err, serviceerrors.CodeAuthenticatorRequired, "AUTHENTICATOR_REQUIRED")
		assert.NoError(t, f.mock.ExpectationsWereMet(), "no event row is written")
	})
	t.Run("blocked with devices disabled", func(t *testing.T) {
		f := newRenewalFixture(t)
		f.mock.ExpectQuery(regexp.QuoteMeta(authenticatorSelect)).WithArgs(uint32(42)).
			WillReturnRows(authenticatorRow(f.envelope, nil, f.now.Unix()+30))
		f.expectRenewableLookup("disabled", false)
		expectGameDevicePolicy(f.mock, "disabled", nil)
		f.mock.ExpectRollback()

		_, err := f.verify(f.code, true)

		assertPublicError(t, err, serviceerrors.CodeAuthenticatorRequired, "AUTHENTICATOR_REQUIRED")
		assert.NoError(t, f.mock.ExpectationsWereMet(), "no event row is written")
	})
}

func TestRenewalEventStoresACanonicalAddressAndASafeDeviceName(t *testing.T) {
	db, mock := newAuthenticatorMock(t)
	long := strings.Repeat("x", 100)
	mock.ExpectExec(regexp.QuoteMeta(eventInsert)).
		WithArgs(uint32(42), int64(3), "Home PCevil", "blocked", "2001:db8::1", int64(50)).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(regexp.QuoteMeta(eventInsert)).
		WithArgs(uint32(42), nil, strings.Repeat("x", trustedDeviceNameLength), "renewed", "", int64(51)).
		WillReturnResult(sqlmock.NewResult(1, 1))

	recordTrustedDeviceEvent(db, 42, trustedDeviceRef{id: 3, name: " Home PC\n\x00evil "}, trustedDeviceEventBlocked, "2001:0db8:0000::0001", 50)
	recordTrustedDeviceEvent(db, 42, trustedDeviceRef{name: long}, trustedDeviceEventRenewed, "not an address", 51)
	recordTrustedDeviceEvent(nil, 42, trustedDeviceRef{id: 3}, trustedDeviceEventRenewed, "203.0.113.9", 52)

	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNormalizeEventIP(t *testing.T) {
	for input, want := range map[string]string{
		"203.0.113.9":          "203.0.113.9",
		"::ffff:203.0.113.9":   "203.0.113.9",
		"2001:0DB8:0000::0001": "2001:db8::1",
		"203.0.113.9:7171":     "",
		"":                     "",
		"<script>":             "",
	} {
		assert.Equal(t, want, normalizeEventIP(input), input)
	}
}
