package configs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// EnvWorldsFileKey names a JSON file with the worlds that share the accounts of the main world. Without it the
// login-server keeps serving only the main world, configured by the SERVER_* variables.
const EnvWorldsFileKey = "WORLDS_FILE"

// MainWorldID is the id sent for the world of the SERVER_* variables.
const MainWorldID uint32 = 0

const maxAdditionalWorlds = 32

// World is an additional world. Its characters live in another schema of the same database server, reached with the same
// MYSQL_* credentials; the accounts are the ones of the main schema.
type World struct {
	ID       uint32 `json:"id"`
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Port     int    `json:"port"`
	Location string `json:"location"`
	Database string `json:"database"`
	// WorldType is the `worldType` of the config.lua of that world.
	WorldType string `json:"worldType"`
}

// PvpType returns the client code of the world type. The file is validated when it is loaded.
func (world World) PvpType() uint32 {
	code, _ := PvpTypeFromWorldType(world.WorldType)
	return code
}

var schemaNamePattern = regexp.MustCompile(`^[A-Za-z0-9_$-]{1,64}$`)

// LoadWorlds reads the additional worlds. A file that is configured but invalid is an error: serving a login without the
// characters of a world would look like lost characters to the players.
func LoadWorlds(mainWorldName, mainDatabase string) ([]World, error) {
	path := strings.TrimSpace(GetEnvStr(EnvWorldsFileKey, ""))
	if path == "" {
		return nil, nil
	}

	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", EnvWorldsFileKey, err)
	}

	worlds, err := parseWorlds(content, mainWorldName, mainDatabase)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", EnvWorldsFileKey, path, err)
	}
	return worlds, nil
}

func parseWorlds(content []byte, mainWorldName, mainDatabase string) ([]World, error) {
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()

	var worlds []World
	if err := decoder.Decode(&worlds); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected content after the world list")
	}
	if len(worlds) > maxAdditionalWorlds {
		return nil, fmt.Errorf("at most %d additional worlds are supported", maxAdditionalWorlds)
	}

	ids := map[uint32]bool{MainWorldID: true}
	names := map[string]bool{normalizeWorldName(mainWorldName): true}
	databases := map[string]bool{mainDatabase: true}
	for index := range worlds {
		world := &worlds[index]
		world.Name = strings.TrimSpace(world.Name)
		name := normalizeWorldName(world.Name)
		switch {
		case ids[world.ID]:
			return nil, fmt.Errorf("world %q: id %d is already used (%d is the main world)", world.Name, world.ID, MainWorldID)
		case name == "" || names[name]:
			return nil, fmt.Errorf("world %d: name %q is empty or already used", world.ID, world.Name)
		case strings.TrimSpace(world.IP) == "":
			return nil, fmt.Errorf("world %q: ip is empty", world.Name)
		case world.Port < 1 || world.Port > 65535:
			return nil, fmt.Errorf("world %q: port %d is out of range", world.Name, world.Port)
		case !schemaNamePattern.MatchString(world.Database) || databases[world.Database]:
			return nil, fmt.Errorf("world %q: database is invalid or already used", world.Name)
		}
		if _, known := PvpTypeFromWorldType(world.WorldType); !known {
			return nil, fmt.Errorf("world %q: unknown worldType %q", world.Name, world.WorldType)
		}
		ids[world.ID] = true
		names[name] = true
		databases[world.Database] = true
	}

	return worlds, nil
}

func normalizeWorldName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}
