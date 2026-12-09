package configs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const goodServerConfig = "serverName = \"Canary\"\nworldType = \"retro-pvp\"\n"

// readServerWith writes a good configuration, reads it once and returns its path.
func readServerWith(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.lua")
	require.NoError(t, os.WriteFile(path, []byte(goodServerConfig), 0o600))
	t.Setenv(EnvServerPathKey, dir)
	t.Setenv(EnvServerPvpTypeKey, "")
	require.NoError(t, ValidateGameServerName(GameServerConfigs{Name: "Canary"}))
	return path
}

func TestServerConfigKeepsTheLastGoodCopy(t *testing.T) {
	tests := []struct {
		name      string
		breakFile func(t *testing.T, path string)
	}{
		{name: "read permission lost", breakFile: func(t *testing.T, path string) {
			require.NoError(t, os.Chmod(path, 0))
			t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
			if file, err := os.Open(path); err == nil {
				require.NoError(t, file.Close())
				t.Skip("this system or user can read a file without read permission")
			}
		}},
		{name: "file removed", breakFile: func(t *testing.T, path string) {
			require.NoError(t, os.Remove(path))
		}},
		{name: "file rewritten without a server name", breakFile: func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte("authType = \"session\"\n"), 0o600))
		}},
		{name: "file removed while the dist copy exists", breakFile: func(t *testing.T, path string) {
			dist := []byte("serverName = \"Dist\"\nworldType = \"no-pvp\"\n")
			require.NoError(t, os.WriteFile(path+".dist", dist, 0o600))
			require.NoError(t, os.Remove(path))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := readServerWith(t)

			tt.breakFile(t, path)

			assert.NoError(t, ValidateGameServerName(GameServerConfigs{Name: "Canary"}))
			assert.Equal(t, PvpTypeRetroOpen, GetServerPvpType())
		})
	}
}

func TestServerConfigLateDistReadDoesNotReplaceConfigLua(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.lua")
	t.Setenv(EnvServerPathKey, dir)
	t.Setenv(EnvServerPvpTypeKey, "")
	require.NoError(t, os.WriteFile(path+".dist", []byte("serverName = \"Dist\"\n"), 0o600))
	// One login reads the dist copy before config.lua exists, and records it after another login kept config.lua.
	late, lateErr := readServerConfig(dir)
	require.NoError(t, lateErr)
	require.NoError(t, os.WriteFile(path, []byte(goodServerConfig), 0o600))
	require.NoError(t, ValidateGameServerName(GameServerConfigs{Name: "Canary"}))

	manager, err := keepServerConfig(dir, late, nil)

	require.NoError(t, err)
	assert.Equal(t, "Canary", manager.GetString("serverName"))
	require.NoError(t, os.Remove(path))
	assert.NoError(t, ValidateGameServerName(GameServerConfigs{Name: "Canary"}))
}

func TestServerConfigAppliesTheNextGoodRead(t *testing.T) {
	path := readServerWith(t)
	require.NoError(t, os.Remove(path))
	require.NoError(t, ValidateGameServerName(GameServerConfigs{Name: "Canary"}))

	require.NoError(t, os.WriteFile(path, []byte("serverName = \"Other\"\nworldType = \"no-pvp\"\n"), 0o600))

	var configErr *ConfigurationError
	require.ErrorAs(t, ValidateGameServerName(GameServerConfigs{Name: "Canary"}), &configErr)
	assert.Equal(t, ConfigErrorCodeServerNameMismatch, configErr.Code)
	assert.Equal(t, PvpTypeOptional, GetServerPvpType())
}
