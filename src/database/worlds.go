package database

import (
	"time"

	"github.com/opentibiabr/login-server/src/configs"
)

// WorldTimeout limits the time that a login waits for an additional world, so one with a locked table is left out and
// does not stop the login to the others.
var WorldTimeout = 3 * time.Second

// worldTable names a table of the world. The main world uses the default schema of the connection; the schema of an
// additional world is validated when the world list is loaded.
func worldTable(world configs.World, table string) string {
	if world.Database == "" {
		return table
	}
	return "`" + world.Database + "`." + table
}
