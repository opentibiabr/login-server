package database

import "github.com/opentibiabr/login-server/src/configs"

// worldTable names a table of the world. The main world uses the default schema of the connection; the schema of an
// additional world is validated when the world list is loaded.
func worldTable(world configs.World, table string) string {
	if world.Database == "" {
		return table
	}
	return "`" + world.Database + "`." + table
}
