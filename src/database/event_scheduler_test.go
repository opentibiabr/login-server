package database

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadEventsScheduleFromJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"events": [{
			"name": "Double XP",
			"startdate": "2024-11-12",
			"enddate": "2024-11-17",
			"description": "Double experience.",
			"colors": {
				"colordark": "#001122",
				"colorlight": "#334455"
			},
			"details": {
				"displaypriority": 6,
				"isseasonal": 1,
				"specialevent": 0
			}
		}]
	}`), 0o644))

	events, err := loadEventsSchedule(path)
	require.NoError(t, err)

	payload := processEvents(events)
	require.Len(t, payload, 1)
	assert.Equal(t, "Double XP", payload[0]["name"])
	assert.Equal(t, "Double experience.", payload[0]["description"])
	assert.Equal(t, "#001122", payload[0]["colordark"])
	assert.Equal(t, "#334455", payload[0]["colorlight"])
	assert.Equal(t, 6, payload[0]["displaypriority"])
	assert.Equal(t, true, payload[0]["isseasonal"])
	assert.Equal(t, false, payload[0]["specialevent"])
	assert.Equal(t, int(time.Date(2024, 11, 12, 0, 0, 0, 0, time.Local).Unix()), payload[0]["startdate"])
	assert.Equal(t, int(time.Date(2024, 11, 17, 0, 0, 0, 0, time.Local).Unix()), payload[0]["enddate"])
}

func TestParseDateString(t *testing.T) {
	day := func(year int, month time.Month, d int) int {
		return int(time.Date(year, month, d, 0, 0, 0, 0, time.Local).Unix())
	}

	// A slash date is month first, as the game server reads it.
	assert.Equal(t, day(2026, time.December, 11), parseDateString("12/11/2026"))
	assert.Equal(t, day(2026, time.December, 13), parseDateString("12/13/2026"))
	assert.Equal(t, day(2024, time.March, 4), parseDateString("03/04/2024"))
	assert.Equal(t, day(2024, time.November, 17), parseDateString("11/17/2024"))
	assert.Equal(t, day(2026, time.December, 8), parseDateString("12/8/2026"))
	// Day first only when month first is not a date.
	assert.Equal(t, day(2026, time.December, 13), parseDateString("13/12/2026"))
	assert.Equal(t, day(2024, time.April, 3), parseDateString("2024-04-03"))
	assert.Equal(t, 0, parseDateString("31/31/2024"))
	// Leading zeros are read like the game server's sscanf("%d/%d/%d") does.
	assert.Equal(t, day(2026, time.December, 11), parseDateString("012/11/2026"))
	assert.Equal(t, day(2026, time.December, 11), parseDateString("12/011/2026"))
	// Values time.Date would roll over are refused, in both orders.
	assert.Equal(t, 0, parseDateString("02/30/2026"))
	assert.Equal(t, 0, parseDateString("30/02/2026"))
	assert.Equal(t, 0, parseDateString("12/-1/2026"))
	assert.Equal(t, 0, parseDateString("12/11"))
	assert.Equal(t, 0, parseDateString(""))
}

func TestParseDateStringReportsABadDateOnce(t *testing.T) {
	const bad = "not-a-date-report-once"
	unreadableDates.Delete(bad)
	assert.Equal(t, 0, parseDateString(bad))
	_, reported := unreadableDates.Load(bad)
	assert.True(t, reported)
	assert.Equal(t, 0, parseDateString(bad))
}

func TestProcessEventsMatchesTheGameWindow(t *testing.T) {
	// An event from the server save of 11/12 to the server save of 13/12, written as the game reads it.
	events := &jsonEvents{}
	events.Events = append(events.Events, jsonEvent{Name: "Double Experience", StartDate: "12/11/2026", EndDate: "12/13/2026"})
	payload := processEvents(events)
	require.Len(t, payload, 1)
	assert.Equal(t, int(time.Date(2026, time.December, 11, 0, 0, 0, 0, time.Local).Unix()), payload[0]["startdate"])
	assert.Equal(t, int(time.Date(2026, time.December, 13, 0, 0, 0, 0, time.Local).Unix()), payload[0]["enddate"])
}

func TestToInt(t *testing.T) {
	assert.Equal(t, 10, toInt(float64(10)))
	assert.Equal(t, 0, toInt(float64(10.5)))
	assert.Equal(t, 42, toInt("42"))
	assert.Equal(t, 0, toInt("abc"))
}

func TestToBool(t *testing.T) {
	assert.True(t, toBool(true))
	assert.True(t, toBool(float64(1)))
	assert.True(t, toBool("true"))
	assert.True(t, toBool("1"))
	assert.False(t, toBool("0"))
	assert.False(t, toBool("abc"))
}
