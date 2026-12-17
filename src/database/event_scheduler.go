// Package database provides functionalities for interacting with the database of the system,
// including operations to fetch and update data about boosted creatures and bosses. This package
// encapsulates all SQL queries and data manipulations, making maintenance and future development
// easier.
package database

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/opentibiabr/login-server/src/logger"
	"github.com/opentibiabr/login-server/src/serviceerrors"
)

type jsonEvents struct {
	Events []jsonEvent `json:"events"`
}

type jsonEvent struct {
	Name        string      `json:"name"`
	StartDate   string      `json:"startdate"`
	EndDate     string      `json:"enddate"`
	Colors      jsonColors  `json:"colors"`
	Description string      `json:"description"`
	Details     jsonDetails `json:"details"`
}

type jsonColors struct {
	Light string `json:"colorlight"`
	Dark  string `json:"colordark"`
}

type jsonDetails struct {
	DisplayPriority interface{} `json:"displaypriority"`
	IsSeasonal      interface{} `json:"isseasonal"`
	SpecialEvent    interface{} `json:"specialevent"`
}

func loadEventsSchedule(filePath string) (*jsonEvents, error) {
	jsonFile, err := os.Open(filePath)
	if err != nil {
		logger.Error(err)
		return nil, err
	}
	defer jsonFile.Close()

	byteValue, err := io.ReadAll(jsonFile)
	if err != nil {
		logger.Error(err)
		return nil, err
	}

	var events jsonEvents
	if err = json.Unmarshal(byteValue, &events); err != nil {
		logger.Error(err)
		return nil, err
	}

	logger.Debug(fmt.Sprintf("Unmarshal from JSON done successfully, %d events loaded.", len(events.Events)))
	return &events, nil
}

// parseDateString reads an event date of events.json. Canary reads a slash date with
// sscanf("%d/%d/%d") as MM/DD/YYYY (src/game/scheduling/events_scheduler.cpp), so leading zeros
// such as "012/11/2026" are accepted there too. The calendar reads the numbers the same way, month
// first, and falls back to DD/MM/YYYY only for a date that is not valid as month first (such as
// 13/12/2026). A date that cannot be read is logged once per value, not on every login.
func parseDateString(dateStr string) int {
	if t, err := time.ParseInLocation("2006-01-02", dateStr, time.Local); err == nil {
		return int(t.Unix())
	}

	if t, ok := parseSlashDate(dateStr); ok {
		return int(t.Unix())
	}

	if _, reported := unreadableDates.LoadOrStore(dateStr, struct{}{}); !reported {
		logger.Error(fmt.Errorf("failed to parse date %q: expected MM/DD/YYYY (as the game server) or YYYY-MM-DD", dateStr))
	}
	return 0
}

// unreadableDates holds the dates already reported, so a bad events.json does not log on every request.
var unreadableDates sync.Map

func parseSlashDate(dateStr string) (time.Time, bool) {
	parts := strings.Split(strings.TrimSpace(dateStr), "/")
	if len(parts) != 3 {
		return time.Time{}, false
	}

	var numbers [3]int
	for i, part := range parts {
		if part == "" {
			return time.Time{}, false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return time.Time{}, false
			}
		}
		value, err := strconv.Atoi(part)
		if err != nil {
			return time.Time{}, false
		}
		numbers[i] = value
	}

	if t, ok := calendarDate(numbers[2], numbers[0], numbers[1]); ok {
		return t, true
	}
	return calendarDate(numbers[2], numbers[1], numbers[0])
}

// calendarDate refuses values time.Date would roll over, such as month 13 or 31 February.
func calendarDate(year, month, day int) (time.Time, bool) {
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return time.Time{}, false
	}
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.Local)
	if t.Year() != year || int(t.Month()) != month || t.Day() != day {
		return time.Time{}, false
	}
	return t, true
}

func toInt(value interface{}) int {
	switch typed := value.(type) {
	case float64:
		if math.Trunc(typed) != typed {
			logger.Error(fmt.Errorf("failed to convert %v to int: value is not a whole number", typed))
			return 0
		}
		return int(typed)
	case string:
		parsed, err := strconv.Atoi(typed)
		if err != nil {
			logger.Error(fmt.Errorf("failed to convert %q to int: %w", typed, err))
			return 0
		}
		return parsed
	default:
		return 0
	}
}

func toBool(value interface{}) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case float64:
		return typed != 0
	case string:
		parsed, err := strconv.ParseBool(typed)
		if err == nil {
			return parsed
		}

		number, err := strconv.Atoi(typed)
		if err != nil {
			logger.Error(fmt.Errorf("failed to convert %q to bool: %w", typed, err))
			return false
		}
		return number != 0
	default:
		return false
	}
}

func processEvents(events *jsonEvents) []map[string]interface{} {
	eventList := make([]map[string]interface{}, 0, len(events.Events))

	for _, event := range events.Events {
		eventMap := map[string]interface{}{
			"colorlight":      event.Colors.Light,
			"colordark":       event.Colors.Dark,
			"description":     event.Description,
			"displaypriority": toInt(event.Details.DisplayPriority),
			"enddate":         parseDateString(event.EndDate),
			"isseasonal":      toBool(event.Details.IsSeasonal),
			"name":            event.Name,
			"startdate":       parseDateString(event.StartDate),
			"specialevent":    toBool(event.Details.SpecialEvent),
		}
		eventList = append(eventList, eventMap)
	}

	return eventList
}

// HandleEventSchedule loads and processes an event schedule from the provided path.
func HandleEventSchedule(c *gin.Context, eventPath string) {
	events, err := loadEventsSchedule(eventPath)
	if err != nil {
		writeServiceError(c, serviceerrors.GameData(
			serviceerrors.CodeEventScheduleUnavailable,
			"EVENT_SCHEDULE_UNAVAILABLE",
			err,
		))
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"eventlist":           processEvents(events),
		"lastupdatetimestamp": time.Now().Unix(),
	})
}
