package grpc_login_server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/opentibiabr/login-server/src/grpc/login_proto_messages"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The server configuration is read on every login. Losing it after a good read must not stop logins.
func TestLoginKeepsWorkingWhenTheServerConfigStopsBeingReadable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.lua")
	require.NoError(t, os.WriteFile(path, []byte("serverName = \"Spy login fixture\"\n"), 0o600))

	login := func() *login_proto_messages.LoginResponse {
		server, mock, in := spyLoginFixture(t, 1, ownedCharacterRows(), true)
		t.Setenv("SERVER_PATH", dir)
		expectSpyNormalSession(mock)
		response, err := server.Login(context.Background(), in)
		require.NoError(t, err)
		return response
	}
	require.Nil(t, login().GetError())

	require.NoError(t, os.Remove(path))
	response := login()

	assert.Nil(t, response.GetError())
	assert.NotNil(t, response.GetSession())
}
