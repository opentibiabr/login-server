package grpc_login_server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/opentibiabr/login-server/src/authenticator"
	"github.com/opentibiabr/login-server/src/grpc/login_proto_messages"
	"github.com/opentibiabr/login-server/src/serviceerrors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const renewalSecret = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"

func renewalLoginFixture(t *testing.T) (*GrpcServer, sqlmock.Sqlmock, *login_proto_messages.LoginRequest, [sha256.Size]byte) {
	t.Helper()
	t.Setenv("SERVER_PATH", "")
	t.Setenv("LOGIN_FREE_PREMIUM", "")
	t.Setenv("SERVER_NAME", "Renewal login fixture")
	t.Setenv("SERVER_IP", "127.0.0.1")
	t.Setenv("SERVER_PORT", "7172")
	t.Setenv("VOCATIONS", "None,Sorcerer,Druid,Paladin,Knight")
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	envelope, err := authenticator.EncryptSecret(renewalSecret, key, 42, []byte("0123456789ab"))
	require.NoError(t, err)
	code, err := authenticator.TokenAtTime(renewalSecret, time.Now().Unix())
	require.NoError(t, err)
	raw := []byte("0123456789abcdef0123456789abcdef")

	in := &login_proto_messages.LoginRequest{
		Email: "player@example.invalid", Password: "fixture-password", Token: code,
		TrustedDeviceToken: base64.RawURLEncoding.EncodeToString(raw), RenewTrustedDevice: true, ClientIp: "198.51.100.23",
	}
	expectAccountCredentials(mock, in, 42, 1)
	mock.ExpectQuery(`SELECT id, name, level, sex, vocation`).WillReturnRows(ownedCharacterRows().AddRow(5001, "Zulu", 100, 1, 4, 128, 1, 2, 3, 4, 0, 123))
	mock.ExpectQuery("SELECT secret_encrypted, last_used_step, blocked_until FROM account_authenticators").WithArgs(uint32(42)).
		WillReturnRows(sqlmock.NewRows([]string{"secret_encrypted", "last_used_step", "blocked_until"}).AddRow(envelope, nil, 0))
	return &GrpcServer{DB: db, AuthenticatorEncryptionKey: key}, mock, in, sha256.Sum256(raw)
}

func expectRenewableDevice(mock sqlmock.Sqlmock, hash [sha256.Size]byte) {
	mock.ExpectQuery("SELECT game_mode FROM account_device_policies WHERE account_id = \\?").WithArgs(uint32(42)).
		WillReturnRows(sqlmock.NewRows([]string{"game_mode"}).AddRow("locked"))
	mock.ExpectQuery("SELECT id, device_name FROM account_trusted_devices").WithArgs(uint32(42), hash[:], sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "device_name"}).AddRow(int64(7), "Home PC"))
}

func TestLoginRenewsTheRememberedDeviceWithAFreshCodeAndOpensASession(t *testing.T) {
	ls, mock, in, hash := renewalLoginFixture(t)
	in.TrustDevice = true // a renewal never also enrolls a second device
	expectRenewableDevice(mock, hash)
	mock.ExpectExec("UPDATE account_authenticators").WithArgs(sqlmock.AnyArg(), uint32(42), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id FROM accounts WHERE id = \\? FOR UPDATE").WithArgs(uint32(42)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(42))
	mock.ExpectQuery("SELECT game_mode FROM account_device_policies WHERE account_id = \\?").WithArgs(uint32(42)).
		WillReturnRows(sqlmock.NewRows([]string{"game_mode"}).AddRow("locked"))
	mock.ExpectExec("UPDATE account_trusted_devices").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), uint32(42), hash[:], sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectExec("UPDATE account_authenticators").WithArgs("game_device_renew", sqlmock.AnyArg(), uint32(42), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO account_trusted_device_events").
		WithArgs(uint32(42), int64(7), "Home PC", "renewed", "198.51.100.23", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	sessionHash := &spySessionHash{}
	mock.ExpectExec("INSERT INTO `account_sessions`").WithArgs(sessionHash, uint32(42), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	response, err := ls.Login(context.Background(), in)

	require.NoError(t, err)
	require.Nil(t, response.GetError())
	assert.NotEmpty(t, response.GetSession().GetSessionKey())
	assert.True(t, response.GetTrustedDeviceRenewal())
	assert.NotEmpty(t, response.GetTrustedDeviceToken())
	assert.NotEqual(t, in.TrustedDeviceToken, response.GetTrustedDeviceToken())
	assert.Greater(t, response.GetTrustedDeviceExpiresAt(), uint64(time.Now().Add(29*24*time.Hour).Unix()))
	assert.LessOrEqual(t, response.GetTrustedDeviceExpiresAt(), uint64(time.Now().Add(30*24*time.Hour).Unix()))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestLoginRenewalWithAWrongCodeAnswersTheChallengeAndOpensNoSession(t *testing.T) {
	ls, mock, in, hash := renewalLoginFixture(t)
	in.Token = "000000"
	expectRenewableDevice(mock, hash)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT failed_attempts, blocked_until").WithArgs(uint32(42)).
		WillReturnRows(sqlmock.NewRows([]string{"failed_attempts", "blocked_until"}).AddRow(uint32(0), int64(0)))
	mock.ExpectExec("UPDATE account_authenticators").WithArgs(uint32(1), int64(0), uint32(42)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectExec("INSERT INTO account_trusted_device_events").
		WithArgs(uint32(42), int64(7), "Home PC", "failed_code", "198.51.100.23", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))

	response, err := ls.Login(context.Background(), in)

	require.NoError(t, err)
	require.NotNil(t, response.GetError())
	assert.Equal(t, uint32(serviceerrors.CodeAuthenticatorRequired), response.GetError().GetCode())
	assert.Empty(t, response.GetError().GetAuthenticatorNotice())
	assert.Nil(t, response.GetSession())
	assert.Empty(t, response.GetTrustedDeviceToken())
	assert.False(t, response.GetTrustedDeviceRenewal())
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBuildLoginErrorResponseCarriesTheNoticeOnlyOnAnAuthenticatorChallenge(t *testing.T) {
	const notice = "This code was already used 40 seconds ago to confirm: game login. If this was not you, change your password and contact support."

	challenge := buildLoginErrorResponse(serviceerrors.WithNotice(serviceerrors.AuthenticatorRequired(), notice), false)
	assert.Equal(t, notice, challenge.GetError().GetAuthenticatorNotice())
	assert.Equal(t, serviceerrors.AuthenticatorRequired().Message, challenge.GetError().GetMessage())

	withHint := buildLoginErrorResponse(serviceerrors.WithNotice(serviceerrors.AuthenticatorRequired(), notice), true)
	assert.Equal(t, notice, withHint.GetError().GetAuthenticatorNotice())

	other := buildLoginErrorResponse(serviceerrors.WithNotice(serviceerrors.InvalidCredentials(), notice), false)
	assert.Empty(t, other.GetError().GetAuthenticatorNotice())

	plain := buildLoginErrorResponse(serviceerrors.AuthenticatorRequired(), false)
	assert.Empty(t, plain.GetError().GetAuthenticatorNotice())
}
