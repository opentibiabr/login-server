package configs

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/opentibiabr/login-server/src/logger"
)

type serverConfigCopy struct {
	path    string
	manager *LuaConfigManager
}

var (
	lastGoodServerConfigMu sync.RWMutex
	lastGoodServerConfig   = map[string]serverConfigCopy{}
)

// loadServerConfig returns the game server configuration of serverPath. Logins read it every time, so after it was read
// once with a serverName, a later failure (file unreadable, gone or being rewritten) is logged and that last good copy
// is returned instead of stopping every login. Without a good copy the failure is returned.
func loadServerConfig(serverPath string) (*LuaConfigManager, error) {
	lastGoodServerConfigMu.RLock()
	last, found := lastGoodServerConfig[serverPath]
	lastGoodServerConfigMu.RUnlock()

	current, err := readServerConfig(serverPath)
	// A config.lua that disappears must not hand the world over to the shipped config.lua.dist.
	if err == nil && found && current.path != last.path && filepath.Base(last.path) == "config.lua" {
		err = &ConfigurationError{
			Code:    ConfigErrorCodeServerConfigNotFound,
			Name:    ConfigErrorServerConfigNotFound,
			Message: fmt.Sprintf("%s is gone", last.path),
		}
	}
	if err != nil {
		if !found {
			return nil, err
		}
		logger.Error(fmt.Errorf("using the last good Canary config: %w", err))
		return last.manager, nil
	}

	lastGoodServerConfigMu.Lock()
	lastGoodServerConfig[serverPath] = current
	lastGoodServerConfigMu.Unlock()

	return current.manager, nil
}

func readServerConfig(serverPath string) (serverConfigCopy, error) {
	configPath, err := findServerConfigPath(serverPath)
	if err != nil {
		return serverConfigCopy{}, err
	}

	manager, err := NewLuaConfigManager(configPath)
	if err != nil {
		return serverConfigCopy{}, &ConfigurationError{
			Code:    ConfigErrorCodeServerConfigInvalid,
			Name:    ConfigErrorServerConfigInvalid,
			Message: fmt.Sprintf("failed to load Canary config from %s", configPath),
			Cause:   err,
		}
	}

	if strings.TrimSpace(manager.GetString("serverName")) == "" {
		return serverConfigCopy{}, &ConfigurationError{
			Code:    ConfigErrorCodeServerConfigInvalid,
			Name:    ConfigErrorServerConfigInvalid,
			Message: fmt.Sprintf("Canary config %s does not define serverName", configPath),
		}
	}

	return serverConfigCopy{path: configPath, manager: manager}, nil
}
