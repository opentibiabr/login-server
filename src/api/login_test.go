package api

import (
	"bytes"
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/opentibiabr/login-server/src/api/models"
	"github.com/opentibiabr/login-server/src/configs"
	"github.com/opentibiabr/login-server/src/grpc/login_proto_messages"
	"github.com/opentibiabr/login-server/src/serviceerrors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
)

var defaultString = "default"
var defaultNumber = uint32(10)

func TestIsSecureLoginRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, test := range []struct {
		name           string
		url            string
		forwarded      string
		remoteAddress  string
		trustedProxies []string
		secure         bool
	}{
		{name: "plain HTTP", url: "http://login.example/login", secure: false},
		{name: "direct HTTPS", url: "https://login.example/login", secure: true},
		{name: "spoofed forwarded scheme", url: "http://login.example/login", forwarded: "https", remoteAddress: "198.51.100.7:1234", secure: false},
		{name: "trusted TLS proxy", url: "http://login.example/login", forwarded: "https", remoteAddress: "10.2.3.4:1234", trustedProxies: []string{"10.0.0.0/8"}, secure: true},
		{name: "untrusted TLS proxy", url: "http://login.example/login", forwarded: "https", remoteAddress: "192.0.2.10:1234", trustedProxies: []string{"10.0.0.0/8"}, secure: false},
		{name: "trusted proxy with prepended client value", url: "http://login.example/login", forwarded: "https, http", remoteAddress: "10.2.3.4:1234", trustedProxies: []string{"10.0.0.0/8"}, secure: false},
		{name: "trusted proxy with appended scheme", url: "http://login.example/login", forwarded: "http, https", remoteAddress: "10.2.3.4:1234", trustedProxies: []string{"10.0.0.0/8"}, secure: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			context, _ := gin.CreateTestContext(httptest.NewRecorder())
			context.Request = httptest.NewRequest(http.MethodPost, test.url, nil)
			context.Request.RemoteAddr = test.remoteAddress
			if test.forwarded != "" {
				context.Request.Header.Set("X-Forwarded-Proto", test.forwarded)
			}
			trustedProxies, err := parseTrustedProxySet(test.trustedProxies)
			require.NoError(t, err)
			assert.Equal(t, test.secure, (&Api{trustedProxies: trustedProxies}).isSecureLoginRequest(context))
		})
	}
}

func TestParseTrustedProxySetRejectsBroadMappedIPv6Prefix(t *testing.T) {
	_, err := parseTrustedProxySet([]string{"::ffff:192.0.2.1/95"})
	require.Error(t, err)

	proxies, err := parseTrustedProxySet([]string{"::ffff:192.0.2.1/120"})
	require.NoError(t, err)
	assert.True(t, proxies.containsRemoteAddress("192.0.2.25:1234"))
	assert.False(t, proxies.containsRemoteAddress("192.0.3.25:1234"))
}

func Test_buildErrorPayloadFromMessage(t *testing.T) {
	type args struct {
		msg *login_proto_messages.LoginResponse
	}
	tests := []struct {
		name string
		args args
		want models.LoginErrorPayload
	}{{
		"default_error_only_message",
		args{&login_proto_messages.LoginResponse{
			Error: &login_proto_messages.Error{
				Code:    10,
				Message: "Failed",
			},
		}},
		models.LoginErrorPayload{
			ErrorCode:    10,
			ErrorMessage: "Failed",
		},
	}, {
		"error_payload_with_more_info",
		args{&login_proto_messages.LoginResponse{
			Error: &login_proto_messages.Error{
				Code:    10,
				Message: "Failed",
			},
			PlayData: &login_proto_messages.PlayData{
				Characters: []*login_proto_messages.Character{
					{WorldId: 0},
					{WorldId: 2},
				},
			},
		}},
		models.LoginErrorPayload{
			ErrorCode:    10,
			ErrorMessage: "Failed",
		},
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := buildErrorPayloadFromMessage(tt.args.msg); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("buildErrorPayloadFromMessage() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_buildPayloadFromMessage(t *testing.T) {
	// The expected world is open PvP (0) whatever the environment running the tests configures.
	t.Setenv("SERVER_PATH", "")
	t.Setenv("SERVER_PVP_TYPE", "")
	request := models.RequestPayload{
		DeviceCookie: "device-cookie",
		Email:        "player@example.invalid",
	}
	msg := &login_proto_messages.LoginResponse{
		TrustedDeviceToken:     "rotated-trusted-device",
		TrustedDeviceExpiresAt: 123456,
		Session: &login_proto_messages.Session{
			IsPremium:    true,
			PremiumUntil: 20,
			SessionKey:   "opaque-session",
			LastLogin:    30,
		},
		PlayData: &login_proto_messages.PlayData{
			Characters: []*login_proto_messages.Character{{
				WorldId: defaultNumber,
				Info: &login_proto_messages.CharacterInfo{
					Name:     defaultString,
					Vocation: defaultString,
					Level:    defaultNumber,
					Sex:      1,
				},
				Outfit: &login_proto_messages.CharacterOutfit{
					LookType: defaultNumber,
					LookHead: defaultNumber,
					LookBody: defaultNumber,
					LookLegs: defaultNumber,
					LookFeet: defaultNumber,
					Addons:   defaultNumber,
				},
			}},
			Worlds: []*login_proto_messages.World{{
				Id:                         defaultNumber,
				Name:                       defaultString,
				ExternalAddress:            "should-not-be-exported",
				ExternalAddressProtected:   defaultString,
				ExternalAddressUnprotected: defaultString,
				ExternalPort:               9999,
				ExternalPortProtected:      defaultNumber,
				ExternalPortUnprotected:    defaultNumber,
				Location:                   defaultString,
			}},
		},
	}

	want := models.ResponsePayload{
		DeviceCookie:           "device-cookie",
		LoginEmail:             "player@example.invalid",
		TrustedDeviceToken:     "rotated-trusted-device",
		TrustedDeviceExpiresAt: 123456,
		PlayData: models.PlayData{
			Characters: []models.CharacterPayload{{
				WorldID: defaultNumber,
				CharacterInfo: models.CharacterInfo{
					Name:             defaultString,
					Level:            defaultNumber,
					Vocation:         defaultString,
					IsMale:           true,
					Tutorial:         false,
					IsMainCharacter:  false,
					IsHidden:         false,
					DailyRewardState: 0,
				},
				Outfit: models.Outfit{
					OutfitID:    defaultNumber,
					HeadColor:   defaultNumber,
					TorsoColor:  defaultNumber,
					LegsColor:   defaultNumber,
					DetailColor: defaultNumber,
					AddonsFlags: defaultNumber,
				},
			}},
			Worlds: []models.World{{
				ID:                         defaultNumber,
				Name:                       defaultString,
				ExternalAddressProtected:   defaultString,
				ExternalAddressUnprotected: defaultString,
				ExternalPortProtected:      defaultNumber,
				ExternalPortUnprotected:    defaultNumber,
				Location:                   defaultString,
				AntiCheatProtection:        false,
				PreviewState:               0,
				PvpType:                    0,
			}},
		},
		Session: models.Session{
			IsPremium:             true,
			PremiumUntil:          20,
			SessionKey:            "opaque-session",
			LastLoginTime:         30,
			FpsTracking:           false,
			IsReturner:            false,
			OptionTracking:        false,
			RecoverySetupComplete: false,
			ReturnerNotification:  false,
			ShowRewardNews:        false,
			Status:                "active",
		},
	}

	payload := buildPayloadFromMessage(msg, request)
	assert.Equal(t, want, payload)

	var jsonPayload map[string]interface{}
	bytes, err := json.Marshal(payload)
	assert.Nil(t, err)
	assert.Nil(t, json.Unmarshal(bytes, &jsonPayload))

	assert.ElementsMatch(t, []string{
		"devicecookie", "loginemail", "playdata", "session", "trusteddevicetoken", "trusteddeviceexpiresat",
	}, mapKeys(jsonPayload))

	session := jsonPayload["session"].(map[string]interface{})
	assert.ElementsMatch(t, []string{
		"fpstracking",
		"ispremium",
		"isreturner",
		"lastlogintime",
		"optiontracking",
		"premiumuntil",
		"recoverysetupcomplete",
		"returnernotification",
		"sessionkey",
		"showrewardnews",
		"status",
	}, mapKeys(session))

	playData := jsonPayload["playdata"].(map[string]interface{})
	world := playData["worlds"].([]interface{})[0].(map[string]interface{})
	assert.ElementsMatch(t, []string{
		"anticheatprotection",
		"externaladdressprotected",
		"externaladdressunprotected",
		"externalportprotected",
		"externalportunprotected",
		"id",
		"location",
		"name",
		"previewstate",
		"pvptype",
	}, mapKeys(world))
	_, hasExternalAddress := world["externaladdress"]
	_, hasExternalPort := world["externalport"]
	assert.False(t, hasExternalAddress)
	assert.False(t, hasExternalPort)

	character := playData["characters"].([]interface{})[0].(map[string]interface{})
	assert.ElementsMatch(t, []string{
		"addonsflags",
		"dailyrewardstate",
		"detailcolor",
		"headcolor",
		"ishidden",
		"ismaincharacter",
		"ismale",
		"legscolor",
		"level",
		"name",
		"outfitid",
		"torsocolor",
		"tutorial",
		"vocation",
		"worldid",
	}, mapKeys(character))
	_, hasTournamentParticipant := character["istournamentparticipant"]
	_, hasTournamentPlayTime := character["remainingdailytournamentplaytime"]
	assert.False(t, hasTournamentParticipant)
	assert.False(t, hasTournamentPlayTime)
}

func Test_buildTemporaryErrorPayload(t *testing.T) {
	assert.Equal(t, models.LoginErrorPayload{
		ErrorCode:    2,
		ErrorMessage: "Internal error. Please try again later or contact customer support if the problem persists.",
	}, buildTemporaryErrorPayload())
}

func Test_hasIncompatibleAuthType(t *testing.T) {
	assert.True(t, (*Api)(nil).hasIncompatibleAuthType())
	assert.True(t, (&Api{}).hasIncompatibleAuthType())

	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.lua")
	err := os.WriteFile(configPath, []byte("authType = \"password\"\n"), 0o600)
	assert.Nil(t, err)

	manager, err := configs.NewLuaConfigManager(configPath)
	assert.Nil(t, err)
	assert.True(t, (&Api{LuaConfigManager: manager}).hasIncompatibleAuthType())

	err = os.WriteFile(configPath, []byte("authType = \"session\"\n"), 0o600)
	assert.Nil(t, err)
	manager, err = configs.NewLuaConfigManager(configPath)
	assert.Nil(t, err)
	assert.False(t, (&Api{LuaConfigManager: manager}).hasIncompatibleAuthType())
}

func mapKeys(data map[string]interface{}) []string {
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	return keys
}

type testLoginService struct {
	login_proto_messages.UnimplementedLoginServiceServer
	response *login_proto_messages.LoginResponse
	request  *login_proto_messages.LoginRequest
}

func (svc *testLoginService) Login(_ context.Context, request *login_proto_messages.LoginRequest) (*login_proto_messages.LoginResponse, error) {
	svc.request = request
	return svc.response, nil
}

func newInMemoryLoginClient(t *testing.T, response *login_proto_messages.LoginResponse) (*grpc.ClientConn, *testLoginService) {
	t.Helper()

	listener := bufconn.Listen(1024 * 1024)

	grpcServer := grpc.NewServer()
	service := &testLoginService{response: response}
	login_proto_messages.RegisterLoginServiceServer(grpcServer, service)
	go func() {
		_ = grpcServer.Serve(listener)
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), time.Second)
	conn, err := grpc.DialContext(
		dialCtx,
		"bufnet",
		grpc.WithContextDialer(func(_ context.Context, _ string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithInsecure(),
		grpc.WithBlock(),
	)
	dialCancel()
	if err != nil {
		t.Fatalf("failed to create grpc client connection: %v", err)
	}

	t.Cleanup(func() {
		_ = conn.Close()
		grpcServer.Stop()
		_ = listener.Close()
	})

	return conn, service
}

type loginResponsePayload struct {
	Session struct {
		SessionKey string `json:"sessionkey"`
	} `json:"session"`
}

func Test_loginHandlerReturnsSessionFlowVariants(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name       string
		sessionKey string
		authType   string
		assertions func(*testing.T, loginResponsePayload)
	}{
		{
			name:       "legacy session key",
			sessionKey: "user@example.com\npassword123",
			authType:   "session",
			assertions: func(t *testing.T, payload loginResponsePayload) {
				assert.Equal(t, "user@example.com\npassword123", payload.Session.SessionKey)
			},
		},
		{
			name:       "random token session key",
			sessionKey: "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
			authType:   "session",
			assertions: func(t *testing.T, payload loginResponsePayload) {
				assert.Equal(t, "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff", payload.Session.SessionKey)
			},
		},
		{
			name:       "public livestream session key",
			sessionKey: "@livestream",
			authType:   "session",
			assertions: func(t *testing.T, payload loginResponsePayload) {
				assert.Equal(t, "@livestream", payload.Session.SessionKey)
			},
		},
		{
			name:       "password protected livestream session key",
			sessionKey: "@livestream\nstream-password",
			authType:   "session",
			assertions: func(t *testing.T, payload loginResponsePayload) {
				assert.Equal(t, "@livestream\nstream-password", payload.Session.SessionKey)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			endpoints := []string{"/", "/login", "/login.php"}

			connection, loginService := newInMemoryLoginClient(t, &login_proto_messages.LoginResponse{
				Session: &login_proto_messages.Session{
					SessionKey: tt.sessionKey,
				},
				PlayData: &login_proto_messages.PlayData{},
			})
			api := &Api{
				GrpcConnection: connection,
			}
			if tt.authType != "" {
				tmpDir := t.TempDir()
				configPath := filepath.Join(tmpDir, "config.lua")
				err := os.WriteFile(configPath, []byte("authType = \""+tt.authType+"\"\n"), 0o600)
				assert.NoError(t, err)
				manager, err := configs.NewLuaConfigManager(configPath)
				assert.NoError(t, err)
				api.LuaConfigManager = manager
			}

			router := gin.New()
			router.POST("/", api.login)
			router.POST("/login", api.login)
			router.POST("/login.php", api.login)

			requestBody, _ := json.Marshal(models.RequestPayload{
				Type:               "login",
				Email:              "user@example.com",
				Password:           "password123",
				Token:              "123456",
				DeviceCookie:       "test-device",
				TrustedDeviceToken: "trusted-device",
				TrustDevice:        true,
				RenewTrustedDevice: true,
				DeviceName:         "OTClient (Windows)",
			})

			for _, endpoint := range endpoints {
				t.Run(endpoint, func(t *testing.T) {
					request := httptest.NewRequest(http.MethodPost, "https://login.example"+endpoint, bytes.NewBuffer(requestBody))

					recorder := httptest.NewRecorder()
					router.ServeHTTP(recorder, request)
					assert.Equal(t, http.StatusOK, recorder.Code)

					var payload loginResponsePayload
					err := json.Unmarshal(recorder.Body.Bytes(), &payload)
					assert.NoError(t, err)
					assert.Equal(t, "123456", loginService.request.GetToken())
					assert.Equal(t, "trusted-device", loginService.request.GetTrustedDeviceToken())
					assert.True(t, loginService.request.GetTrustDevice())
					assert.True(t, loginService.request.GetRenewTrustedDevice())
					assert.Equal(t, "OTClient (Windows)", loginService.request.GetDeviceName())
					assert.Equal(t, "192.0.2.1", loginService.request.GetClientIp(), "a direct peer is the client address")
					tt.assertions(t, payload)
				})
			}
		})
	}
}

func TestLoginHandlerDropsTrustedDeviceCredentialsOverPlainHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	connection, loginService := newInMemoryLoginClient(t, &login_proto_messages.LoginResponse{
		Session:                &login_proto_messages.Session{SessionKey: "opaque-session"},
		PlayData:               &login_proto_messages.PlayData{},
		TrustedDeviceToken:     "must-not-cross-plain-http-response",
		TrustedDeviceExpiresAt: 123456,
		TrustedDeviceRenewal:   true,
	})
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.lua")
	require.NoError(t, os.WriteFile(configPath, []byte("authType = \"session\"\n"), 0o600))
	manager, err := configs.NewLuaConfigManager(configPath)
	require.NoError(t, err)

	router := gin.New()
	router.POST("/login", (&Api{GrpcConnection: connection, LuaConfigManager: manager}).login)
	requestBody, err := json.Marshal(models.RequestPayload{
		Type:               "login",
		Email:              "user@example.com",
		Password:           "password123",
		Token:              "123456",
		TrustedDeviceToken: "must-not-cross-plain-http",
		TrustDevice:        true,
		RenewTrustedDevice: true,
		DeviceName:         "OTClient (Windows)",
	})
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodPost, "http://login.example/login", bytes.NewBuffer(requestBody))
	request.Header.Set("X-Forwarded-Proto", "https")
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, loginService.request.GetTrustedDeviceToken())
	assert.False(t, loginService.request.GetTrustDevice())
	assert.False(t, loginService.request.GetRenewTrustedDevice())
	assert.Empty(t, loginService.request.GetDeviceName())
	var response map[string]interface{}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	assert.NotContains(t, response, "trusteddevicetoken")
	assert.NotContains(t, response, "trusteddeviceexpiresat")
	assert.NotContains(t, response, "trusteddevicerenewal")
}

func TestLoginHandlerAnnouncesRenewalSupportWithTheTrustedDeviceToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	configPath := filepath.Join(t.TempDir(), "config.lua")
	require.NoError(t, os.WriteFile(configPath, []byte("authType = \"session\"\n"), 0o600))
	manager, err := configs.NewLuaConfigManager(configPath)
	require.NoError(t, err)

	for _, test := range []struct {
		name     string
		token    string
		renewal  bool
		wantHint bool
	}{
		{name: "token with the capability", token: "rotated", renewal: true, wantHint: true},
		{name: "token from a server without it", token: "rotated"},
		{name: "capability without a token is not forwarded", renewal: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			connection, _ := newInMemoryLoginClient(t, &login_proto_messages.LoginResponse{
				Session:                &login_proto_messages.Session{SessionKey: "opaque-session"},
				PlayData:               &login_proto_messages.PlayData{},
				TrustedDeviceToken:     test.token,
				TrustedDeviceExpiresAt: 123456,
				TrustedDeviceRenewal:   test.renewal,
			})
			router := gin.New()
			router.POST("/login", (&Api{GrpcConnection: connection, LuaConfigManager: manager}).login)
			body, err := json.Marshal(models.RequestPayload{Type: "login", Email: "user@example.com", Password: "password123"})
			require.NoError(t, err)
			recorder := httptest.NewRecorder()

			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "https://login.example/login", bytes.NewBuffer(body)))

			var response map[string]interface{}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
			if test.wantHint {
				assert.Equal(t, true, response["trusteddevicerenewal"])
			} else {
				assert.NotContains(t, response, "trusteddevicerenewal")
			}
		})
	}
}

func Test_loginHandlerReturnsNamedErrorWhenGrpcConnectionIsMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.lua")
	err := os.WriteFile(configPath, []byte("authType = \"session\"\n"), 0o600)
	require.NoError(t, err)
	manager, err := configs.NewLuaConfigManager(configPath)
	require.NoError(t, err)

	router := gin.New()
	router.POST("/login", (&Api{LuaConfigManager: manager}).login)

	requestBody, _ := json.Marshal(models.RequestPayload{
		Type:     "login",
		Email:    "user@example.com",
		Password: "password123",
	})
	request := httptest.NewRequest(http.MethodPost, "/login", bytes.NewBuffer(requestBody))

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusOK, recorder.Code)

	var payload models.LoginErrorPayload
	err = json.Unmarshal(recorder.Body.Bytes(), &payload)
	assert.NoError(t, err)
	assert.Equal(t, serviceerrors.CodeLoginServiceUnavailable, payload.ErrorCode)
	assert.Equal(t, "Login service error. Please contact support. Error: LOGIN_SERVICE_UNAVAILABLE (LS-3001).", payload.ErrorMessage)
}

func Test_loginHandlerRejectsMissingAuthenticationConfiguration(t *testing.T) {
	gin.SetMode(gin.TestMode)

	router := gin.New()
	router.POST("/login", (&Api{}).login)

	requestBody, err := json.Marshal(models.RequestPayload{
		Type:     "login",
		Email:    "user@example.com",
		Password: "password123",
		Token:    "123456",
	})
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodPost, "/login", bytes.NewBuffer(requestBody))

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	var payload models.LoginErrorPayload
	err = json.Unmarshal(recorder.Body.Bytes(), &payload)
	require.NoError(t, err)
	assert.Equal(t, serviceerrors.CodeSessionAuthenticationRequired, payload.ErrorCode)
}

func Test_loginHandlerRejectsPasswordAuthenticationMode(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.lua")
	err := os.WriteFile(configPath, []byte("authType = \"password\"\n"), 0o600)
	require.NoError(t, err)
	manager, err := configs.NewLuaConfigManager(configPath)
	require.NoError(t, err)

	router := gin.New()
	router.POST("/login", (&Api{LuaConfigManager: manager}).login)

	requestBody, err := json.Marshal(models.RequestPayload{
		Type:     "login",
		Email:    "user@example.com",
		Password: "password123",
		Token:    "123456",
	})
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodPost, "/login", bytes.NewBuffer(requestBody))

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	var payload models.LoginErrorPayload
	err = json.Unmarshal(recorder.Body.Bytes(), &payload)
	require.NoError(t, err)
	assert.Equal(t, serviceerrors.CodeSessionAuthenticationRequired, payload.ErrorCode)
}

func TestLoginHandlerTellsAuthenticatorChallengeWhetherDeviceMayBeRemembered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	configPath := filepath.Join(t.TempDir(), "config.lua")
	require.NoError(t, os.WriteFile(configPath, []byte("authType = \"session\"\n"), 0o600))
	manager, err := configs.NewLuaConfigManager(configPath)
	require.NoError(t, err)
	passwordHash := fmt.Sprintf("%x", sha1.Sum([]byte("password123")))
	const policy = `SELECT game_mode FROM account_device_policies WHERE account_id = ?`

	for _, test := range []struct {
		name       string
		url        string
		errorCode  uint32
		expect     func(sqlmock.Sqlmock)
		wantField  bool
		wantAllows bool
	}{
		{
			name: "open policy", url: "https://login.example/login", errorCode: serviceerrors.CodeAuthenticatorRequired,
			expect: func(mock sqlmock.Sqlmock) {
				expectChallengeAccount(mock, passwordHash)
				mock.ExpectQuery(regexp.QuoteMeta(policy)).WithArgs(uint32(42)).WillReturnRows(sqlmock.NewRows([]string{"game_mode"}).AddRow("open"))
			},
			wantField: true, wantAllows: true,
		},
		{
			name: "account without a saved policy", url: "https://login.example/login", errorCode: serviceerrors.CodeAuthenticatorRequired,
			expect: func(mock sqlmock.Sqlmock) {
				expectChallengeAccount(mock, passwordHash)
				mock.ExpectQuery(regexp.QuoteMeta(policy)).WithArgs(uint32(42)).WillReturnError(sql.ErrNoRows)
			},
			wantField: true, wantAllows: true,
		},
		{
			name: "locked policy", url: "https://login.example/login", errorCode: serviceerrors.CodeAuthenticatorRequired,
			expect: func(mock sqlmock.Sqlmock) {
				expectChallengeAccount(mock, passwordHash)
				mock.ExpectQuery(regexp.QuoteMeta(policy)).WithArgs(uint32(42)).WillReturnRows(sqlmock.NewRows([]string{"game_mode"}).AddRow("locked"))
			},
			wantField: true, wantAllows: false,
		},
		{
			name: "disabled policy", url: "https://login.example/login", errorCode: serviceerrors.CodeAuthenticatorRequired,
			expect: func(mock sqlmock.Sqlmock) {
				expectChallengeAccount(mock, passwordHash)
				mock.ExpectQuery(regexp.QuoteMeta(policy)).WithArgs(uint32(42)).WillReturnRows(sqlmock.NewRows([]string{"game_mode"}).AddRow("disabled"))
			},
			wantField: true, wantAllows: false,
		},
		{
			name: "plain HTTP can never remember a device", url: "http://login.example/login", errorCode: serviceerrors.CodeAuthenticatorRequired,
			expect:    func(sqlmock.Sqlmock) {},
			wantField: true, wantAllows: false,
		},
		{
			name: "policy lookup failure leaves the answer out", url: "https://login.example/login", errorCode: serviceerrors.CodeAuthenticatorRequired,
			expect: func(mock sqlmock.Sqlmock) {
				expectChallengeAccount(mock, passwordHash)
				mock.ExpectQuery(regexp.QuoteMeta(policy)).WithArgs(uint32(42)).WillReturnError(errors.New("policy storage unavailable"))
			},
			wantField: false,
		},
		{
			name: "unrelated error is not annotated", url: "https://login.example/login", errorCode: serviceerrors.CodeInvalidCredentials,
			expect:    func(sqlmock.Sqlmock) {},
			wantField: false,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			test.expect(mock)
			connection, _ := newInMemoryLoginClient(t, &login_proto_messages.LoginResponse{
				Error: &login_proto_messages.Error{Code: test.errorCode, Message: "challenge"},
			})
			router := gin.New()
			router.POST("/login", (&Api{DB: db, GrpcConnection: connection, LuaConfigManager: manager}).login)
			body, err := json.Marshal(models.RequestPayload{Type: "login", Email: "user@example.com", Password: "password123", TrustDevice: true})
			require.NoError(t, err)
			recorder := httptest.NewRecorder()

			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, test.url, bytes.NewBuffer(body)))

			assert.Equal(t, http.StatusOK, recorder.Code)
			var response map[string]interface{}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, float64(test.errorCode), response["errorCode"])
			if test.wantField {
				assert.Equal(t, test.wantAllows, response["trustdeviceallowed"])
			} else {
				assert.NotContains(t, response, "trustdeviceallowed")
			}
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func expectChallengeAccount(mock sqlmock.Sqlmock, passwordHash string) {
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id, type, premdays, lastday, password FROM accounts WHERE email = ? OR name = ? ORDER BY email = ? DESC, id")).
		WithArgs("user@example.com", "user@example.com", "user@example.com").
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "premdays", "lastday", "password"}).AddRow(uint32(42), uint32(1), uint32(0), uint32(0), passwordHash))
}

func TestBuildErrorPayloadsCarryThePasswordChangeRequiredError(t *testing.T) {
	publicErr := serviceerrors.PasswordChangeRequired()

	fromPublic := buildErrorPayloadFromPublicError(publicErr)
	fromMessage := buildErrorPayloadFromMessage(&login_proto_messages.LoginResponse{
		Error: &login_proto_messages.Error{Code: uint32(publicErr.Code), Message: publicErr.Message},
	})

	assert.Equal(t, serviceerrors.CodePasswordChangeRequired, fromPublic.ErrorCode)
	assert.Equal(t, fromPublic, fromMessage)
	assert.Equal(t, serviceerrors.DefaultPasswordChangeRequiredMessage, fromMessage.ErrorMessage)
}

func TestLoginHandlerPassesTheAuthenticatorNoticeToTheClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	configPath := filepath.Join(t.TempDir(), "config.lua")
	require.NoError(t, os.WriteFile(configPath, []byte("authType = \"session\"\n"), 0o600))
	manager, err := configs.NewLuaConfigManager(configPath)
	require.NoError(t, err)
	const notice = "This code was already used 40 seconds ago to confirm: password change on the website. If this was not you, change your password and contact support."

	for _, withNotice := range []bool{true, false} {
		message := &login_proto_messages.Error{Code: serviceerrors.CodeAuthenticatorRequired, Message: "challenge"}
		if withNotice {
			message.AuthenticatorNotice = notice
		}
		connection, _ := newInMemoryLoginClient(t, &login_proto_messages.LoginResponse{Error: message})
		router := gin.New()
		router.POST("/login", (&Api{GrpcConnection: connection, LuaConfigManager: manager}).login)
		body, err := json.Marshal(models.RequestPayload{Type: "login", Email: "user@example.com", Password: "password123"})
		require.NoError(t, err)
		recorder := httptest.NewRecorder()

		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "http://login.example/login", bytes.NewBuffer(body)))

		var response map[string]interface{}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
		assert.Equal(t, float64(serviceerrors.CodeAuthenticatorRequired), response["errorCode"])
		if withNotice {
			assert.Equal(t, notice, response["authenticatornotice"])
		} else {
			assert.NotContains(t, response, "authenticatornotice")
		}
	}
}
