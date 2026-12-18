package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/opentibiabr/login-server/src/api/models"
	"github.com/opentibiabr/login-server/src/configs"
	"github.com/opentibiabr/login-server/src/grpc/login_proto_messages"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientAddressTrustsForwardingHeadersOnlyFromTrustedProxies(t *testing.T) {
	proxies, err := parseTrustedProxySet([]string{"127.0.0.1", "10.0.0.0/8", "::1"})
	require.NoError(t, err)
	for _, tc := range []struct {
		name      string
		remote    string
		forwarded []string
		realIP    string
		want      string
	}{
		{name: "direct client", remote: "198.51.100.7:5555", want: "198.51.100.7"},
		{name: "direct client cannot forge the header", remote: "198.51.100.7:5555", forwarded: []string{"203.0.113.1"}, want: "198.51.100.7"},
		{name: "direct client cannot forge X-Real-IP", remote: "198.51.100.7:5555", realIP: "203.0.113.1", want: "198.51.100.7"},
		{name: "trusted proxy forwards the client", remote: "127.0.0.1:40000", forwarded: []string{"198.51.100.7"}, want: "198.51.100.7"},
		{name: "a value prepended by the client is skipped", remote: "127.0.0.1:40000", forwarded: []string{"203.0.113.1, 198.51.100.7"}, want: "198.51.100.7"},
		{name: "chained trusted proxies are skipped", remote: "127.0.0.1:40000", forwarded: []string{"198.51.100.7, 10.1.2.3"}, want: "198.51.100.7"},
		{name: "repeated headers are read as one chain", remote: "127.0.0.1:40000", forwarded: []string{"203.0.113.1", "198.51.100.7"}, want: "198.51.100.7"},
		{name: "IPv6 client behind the proxy", remote: "[::1]:40000", forwarded: []string{"2001:DB8::7"}, want: "2001:db8::7"},
		{name: "malformed hop falls back to the peer", remote: "127.0.0.1:40000", forwarded: []string{"garbage"}, want: "127.0.0.1"},
		{name: "proxy without the header", remote: "127.0.0.1:40000", want: "127.0.0.1"},
		{name: "unparsable peer", remote: "not-an-address", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "http://login.example/login", nil)
			request.RemoteAddr = tc.remote
			for _, value := range tc.forwarded {
				request.Header.Add("X-Forwarded-For", value)
			}
			if tc.realIP != "" {
				request.Header.Set("X-Real-IP", tc.realIP)
			}
			assert.Equal(t, tc.want, proxies.clientAddress(request))
		})
	}
	assert.Equal(t, "", proxies.clientAddress(nil))
	assert.Equal(t, "", (*Api)(nil).clientAddress(nil))
}

func TestLoginHandlerSendsTheForwardedClientAddressBehindATrustedProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	connection, loginService := newInMemoryLoginClient(t, &login_proto_messages.LoginResponse{
		Session:  &login_proto_messages.Session{SessionKey: "opaque-session"},
		PlayData: &login_proto_messages.PlayData{},
	})
	configPath := filepath.Join(t.TempDir(), "config.lua")
	require.NoError(t, os.WriteFile(configPath, []byte("authType = \"session\"\n"), 0o600))
	manager, err := configs.NewLuaConfigManager(configPath)
	require.NoError(t, err)
	proxies, err := parseTrustedProxySet([]string{"127.0.0.1"})
	require.NoError(t, err)

	router := gin.New()
	router.POST("/login", (&Api{GrpcConnection: connection, LuaConfigManager: manager, trustedProxies: proxies}).login)
	body, err := json.Marshal(models.RequestPayload{Type: "login", Email: "user@example.com", Password: "password123", Token: "123456"})
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodPost, "http://login.example/login", bytes.NewBuffer(body))
	request.RemoteAddr = "127.0.0.1:40000"
	request.Header.Set("X-Forwarded-Proto", "https")
	request.Header.Set("X-Forwarded-For", "203.0.113.1, 198.51.100.7")
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "198.51.100.7", loginService.request.GetClientIp())
}
