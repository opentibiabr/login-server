package configs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const validWorlds = `[{"id":1,"name":"Second","ip":"10.0.0.1","port":7272,"location":"BRA","database":"canary-w2","worldType":"no-pvp"}]`

func TestLoadWorldsWithoutFileKeepsTheMainWorldOnly(t *testing.T) {
	t.Setenv(EnvWorldsFileKey, "")
	worlds, err := LoadWorlds("Main", "canary")
	require.NoError(t, err)
	assert.Empty(t, worlds)
}

func TestLoadWorldsReadsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worlds.json")
	require.NoError(t, os.WriteFile(path, []byte(validWorlds), 0o600))
	t.Setenv(EnvWorldsFileKey, path)

	worlds, err := LoadWorlds("Main", "canary")
	require.NoError(t, err)
	require.Len(t, worlds, 1)
	assert.Equal(t, World{ID: 1, Name: "Second", IP: "10.0.0.1", Port: 7272, Location: "BRA", Database: "canary-w2", WorldType: "no-pvp"}, worlds[0])
	assert.Equal(t, PvpTypeOptional, worlds[0].PvpType())
}

func TestLoadWorldsReportsAMissingFile(t *testing.T) {
	t.Setenv(EnvWorldsFileKey, filepath.Join(t.TempDir(), "absent.json"))
	_, err := LoadWorlds("Main", "canary")
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestParseWorldsRejectsInvalidEntries(t *testing.T) {
	entry := func(id, name, ip, port, database, worldType string) string {
		return `{"id":` + id + `,"name":"` + name + `","ip":"` + ip + `","port":` + port + `,"database":"` + database + `","worldType":"` + worldType + `"}`
	}
	valid := entry("1", "Second", "10.0.0.1", "7272", "w2", "pvp")
	tests := map[string]string{
		"not json":           `{`,
		"trailing content":   `[` + valid + `] []`,
		"unknown field":      `[{"id":1,"mysqlPass":"x"}]`,
		"main world id":      `[` + entry("0", "Second", "10.0.0.1", "7272", "w2", "pvp") + `]`,
		"repeated id":        `[` + valid + `,` + entry("1", "Third", "10.0.0.1", "7373", "w3", "pvp") + `]`,
		"name of main world": `[` + entry("1", "main", "10.0.0.1", "7272", "w2", "pvp") + `]`,
		"repeated name":      `[` + valid + `,` + entry("2", "SECOND", "10.0.0.1", "7373", "w3", "pvp") + `]`,
		"empty ip":           `[` + entry("1", "Second", "", "7272", "w2", "pvp") + `]`,
		"port out of range":  `[` + entry("1", "Second", "10.0.0.1", "70000", "w2", "pvp") + `]`,
		"unsafe schema name": `[` + entry("1", "Second", "10.0.0.1", "7272", "w2`.`x", "pvp") + `]`,
		"main schema":        `[` + entry("1", "Second", "10.0.0.1", "7272", "canary", "pvp") + `]`,
		"empty schema name":  `[` + entry("1", "Second", "10.0.0.1", "7272", "", "pvp") + `]`,
		"repeated schema":    `[` + valid + `,` + entry("2", "Third", "10.0.0.1", "7373", "w2", "pvp") + `]`,
		"unknown world type": `[` + entry("1", "Second", "10.0.0.1", "7272", "w2", "chaos") + `]`,
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parseWorlds([]byte(content), "Main", "canary")
			assert.Error(t, err)
		})
	}

	worlds, err := parseWorlds([]byte(`[`+valid+`]`), "Main", "canary")
	require.NoError(t, err)
	assert.Len(t, worlds, 1)
}
