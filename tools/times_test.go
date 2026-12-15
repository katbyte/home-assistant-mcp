package tools

import (
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// kolkata is a home in India, whose clocks never change, so its offset is the same whenever a test runs.
var kolkata = map[string]any{"version": homeassistanttest.Release, "location_name": "Stand-in", "state": "RUNNING", "time_zone": "Asia/Kolkata", "config_dir": "/config", "components": []string{"mqtt", "zha"}}

// The times an answer gives are in the home's own zone, a time given with no offset is read in it, and ZHA's times, which say no zone, are
// the home's. Set to UTC, the answers are in UTC and ZHA's times are still read as the home's.
func TestTimesAreToldInTheHomesZone(t *testing.T) {
	t.Parallel()

	home := meshed(t)
	home.Answer("get_config", kolkata)
	// 2026-12-09T00:01:00Z
	home.Answer("history/history_during_period", map[string]any{"light.porch": []map[string]any{{"s": "on", "lu": 1796774460.0}}})
	porch := map[string]any{"entities": []string{"light.porch"}, "start": "2026-12-09T05:00:00"}

	s := session(t, home)
	history := acctest.Rows(t, s.Call(t, "history_get", porch)["rows"], "rows")
	if len(history) != 1 || history[0]["at"] != "2026-12-09T05:31:00+05:30" {
		t.Errorf("history_get in the home's zone: %v", history)
	}
	if sent, err := time.Parse(time.RFC3339, acctest.Str(sentLast(t, home, "history/history_during_period")["start_time"])); err != nil || !sent.Equal(time.Date(2026, 12, 8, 23, 30, 0, 0, time.UTC)) {
		t.Errorf("a start with no offset was sent as %v, want 05:00 in the home's zone", sent)
	}
	if door := rowNamed(t, s.Call(t, "zigbee_list", nil)["devices"], "Door Remote"); door["last_seen"] != "2026-12-13T03:15:34+05:30" {
		t.Errorf("ZHA's last seen in the home's zone: %v", door)
	}

	utc := everything
	utc.TimeZone = "UTC"
	s = sessionWith(t, home, utc)
	history = acctest.Rows(t, s.Call(t, "history_get", porch)["rows"], "rows")
	if len(history) != 1 || history[0]["at"] != "2026-12-09T00:01:00Z" {
		t.Errorf("history_get in UTC: %v", history)
	}
	if sent, err := time.Parse(time.RFC3339, acctest.Str(sentLast(t, home, "history/history_during_period")["start_time"])); err != nil || !sent.Equal(time.Date(2026, 12, 9, 5, 0, 0, 0, time.UTC)) {
		t.Errorf("set to UTC, a start with no offset was sent as %v, want 05:00 in UTC", sent)
	}
	if door := rowNamed(t, s.Call(t, "zigbee_list", nil)["devices"], "Door Remote"); door["last_seen"] != "2026-12-12T21:45:34Z" {
		t.Errorf("ZHA's last seen, read as the home's, told in UTC: %v", door)
	}
}

// Set to a zone the home is not in, a due time given with no offset is sent with the offset of the zone set, which Home Assistant would
// otherwise take to be the home's.
func TestATimeIsSentInTheZoneSet(t *testing.T) {
	t.Parallel()

	p := planned(t)
	p.Answer("get_config", kolkata)
	utc := everything
	utc.TimeZone = "UTC"

	sessionWith(t, p.Home, utc).Call(t, "todo_item_add", map[string]any{"list": "Chores", "summary": "Bins", "due": "2026-12-31T18:00:00"})
	if sent := todoSent(p.Home, "add_item"); len(sent) != 1 || sent[0]["due_datetime"] != "2026-12-31T18:00:00Z" {
		t.Errorf("a due time with no offset was sent as %v", sent)
	}
}

func TestAZoneThatIsNoneIsRefused(t *testing.T) {
	t.Parallel()

	if _, err := Describe(Options{TimeZone: "Mars/Olympus"}); err == nil || !strings.Contains(err.Error(), `--time-zone "Mars/Olympus" is no time zone`) {
		t.Errorf("a zone that is none: %v", err)
	}
}

// rowNamed is the row of a list whose name is the one given, failing the test when there is none.
func rowNamed(t *testing.T, rows any, name string) map[string]any {
	t.Helper()

	for _, row := range acctest.RowsOf(rows) {
		if row["name"] == name {
			return row
		}
	}
	t.Fatalf("no row is named %q in %v", name, rows)

	return nil
}
