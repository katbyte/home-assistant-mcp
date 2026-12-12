//go:build acceptance

package tools_test

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
)

// union is a tool's arguments with more beside them.
func union(args, more map[string]any) map[string]any {
	out := maps.Clone(args)
	maps.Copy(out, more)

	return out
}

// tidyHelpers removes the helpers this suite made, this run's or ones a run cut short left behind.
func tidyHelpers(t *testing.T) {
	t.Helper()

	rows := acctest.Rows(t, call(t, "helper_list", map[string]any{"query": "Tools Suite"})["helpers"], "helpers")
	mine := make([]string, 0, len(rows))
	for _, row := range rows {
		mine = append(mine, cmp.Or(acctest.Str(row["entity_id"]), acctest.Str(row["id"])))
	}
	if len(mine) > 0 {
		call(t, "helper_delete", map[string]any{"helpers": mine})
	}
}

// Journey: one helper of every kind is made with its settings and read back with its entity and state, changed without losing what was not
// changed, refused what it cannot be, found in the list, and all of them removed in one call.
func TestJourneyAHelperOfEveryKindIsMadeChangedAndRemoved(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	tidyHelpers(t)
	t.Cleanup(func() { tidyHelpers(t) })

	made := map[string]map[string]any{}
	for _, c := range []struct {
		kind     string
		settings map[string]any
		state    string
	}{
		// no start, so it keeps its state over a restart, which a change must not take from it
		{"toggle", nil, "off"},
		{"button", nil, "unknown"},
		{"number", map[string]any{"min": -5, "max": 30, "step": 0.5, "initial": 0, "mode": "box", "unit_of_measurement": "°C", "device_class": "temperature"}, "0.0"},
		{"dropdown", map[string]any{"options": []any{"low", "high"}, "initial": "high"}, "high"},
		{"text", map[string]any{"min": 1, "max": 12, "pattern": "[a-z]+", "initial": "hi"}, "hi"},
		{"datetime", map[string]any{"has_date": true, "has_time": false, "initial": "2026-12-25"}, "2026-12-25"},
		{"counter", map[string]any{"initial": 3, "minimum": 0, "step": 1, "restore": false}, "3"},
		{"timer", map[string]any{"duration": "00:02:30", "restore": true}, "idle"},
		{"schedule", map[string]any{"monday": []any{map[string]any{"from": "07:00:00", "to": "09:00:00", "data": map[string]any{"mode": "comfort"}}}}, ""},
	} {
		name := "Tools Suite " + c.kind + " " + run
		args := map[string]any{"kind": c.kind, "name": name, "icon": "mdi:test-tube"}
		if c.settings != nil {
			args["settings"] = c.settings
		}

		if dry := call(t, "helper_create", union(args, map[string]any{"dry_run": true})); dry["helper"] != nil || !strings.HasPrefix(changesOf(dry), "would have made the ") {
			t.Errorf("a dry run of making a %s answered %v", c.kind, dry)
		}
		got := call(t, "helper_create", args)
		helper := acctest.Object(t, got["helper"], "helper")
		if helper["kind"] != c.kind || helper["name"] != name || helper["icon"] != "mdi:test-tube" || acctest.Str(helper["entity_id"]) == "" {
			t.Fatalf("a %s was made as %v", c.kind, helper)
		}
		if c.state != "" && helper["state"] != c.state {
			t.Errorf("the %s made is %q, want %q", c.kind, helper["state"], c.state)
		}
		made[c.kind] = helper
	}
	if settings := acctest.Object(t, made["number"]["settings"], "settings"); settings["device_class"] != "temperature" || settings["initial"] != float64(0) || settings["mode"] != "box" {
		t.Errorf("the number was made with %v", settings)
	}
	if made["toggle"]["settings"] != nil {
		t.Errorf("the toggle was made with %v, want nothing", made["toggle"]["settings"])
	}

	// a toggle with no start still has none, and a number that starts at 0 still does
	call(t, "helper_update", map[string]any{"helper": made["toggle"]["entity_id"], "icon": "mdi:toggle-switch"})
	toggle := acctest.Rows(t, call(t, "helper_list", map[string]any{"kind": "toggle", "query": run})["helpers"], "helpers")[0]
	if toggle["icon"] != "mdi:toggle-switch" || toggle["settings"] != nil {
		t.Errorf("the toggle reads back as %v, want its new icon and still no start", toggle)
	}
	number := acctest.Object(t, call(t, "helper_update", map[string]any{"helper": made["number"]["entity_id"], "settings": map[string]any{"max": 40}})["helper"], "helper")
	if settings := acctest.Object(t, number["settings"], "settings"); settings["max"] != float64(40) || settings["initial"] != float64(0) || settings["min"] != float64(-5) || settings["unit_of_measurement"] != "°C" {
		t.Errorf("the number reads back with %v", settings)
	}

	// what only Home Assistant knows to refuse, it says
	if said := refused(t, "helper_update", map[string]any{"helper": made["number"]["entity_id"], "settings": map[string]any{"max": -10}}); !strings.Contains(said, "not greater than minimum") {
		t.Errorf("a number whose highest is under its lowest: %s", said)
	}
	if said := refused(t, "helper_create", map[string]any{"kind": "counter", "name": "Tools Suite odd " + run, "settings": map[string]any{"step": 1.5}}); !strings.Contains(said, "step is a whole number, not 1.5") {
		t.Errorf("a counter that steps by a half: %s", said)
	}

	counter := call(t, "helper_update", map[string]any{"helper": made["counter"]["name"], "settings": map[string]any{"minimum": nil, "step": 2}})
	settings := acctest.Object(t, acctest.Object(t, counter["helper"], "helper")["settings"], "settings")
	if !strings.Contains(changesOf(counter), "took its minimum away, set its step to 2") || settings["minimum"] != nil || settings["step"] != float64(2) || settings["initial"] != float64(3) {
		t.Errorf("the counter was changed with %v and reads back with %v", changesOf(counter), settings)
	}
	if again := call(t, "helper_update", map[string]any{"helper": made["counter"]["name"], "settings": map[string]any{"minimum": nil, "step": 2}}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("the same change again answered %v", again)
	}

	renamed := "Tools Suite heating " + run
	schedule := acctest.Object(t, call(t, "helper_update", map[string]any{"helper": made["schedule"]["id"], "name": renamed, "settings": map[string]any{"tuesday": []any{map[string]any{"from": "18:00:00", "to": "24:00:00"}}}})["helper"], "helper")
	days := acctest.Object(t, schedule["settings"], "settings")
	if monday := acctest.Rows(t, days["monday"], "monday"); schedule["name"] != renamed || len(monday) != 1 || acctest.Object(t, monday[0]["data"], "data")["mode"] != "comfort" || len(acctest.RowsOfAny(days["tuesday"])) != 1 {
		t.Errorf("the schedule reads back as %v, want renamed with Monday kept and Tuesday added", schedule)
	}

	if dry := call(t, "helper_update", map[string]any{"helper": made["dropdown"]["entity_id"], "settings": map[string]any{"options": []any{"off", "low", "high"}}, "dry_run": true}); !strings.HasPrefix(changesOf(dry), "would have changed the dropdown") {
		t.Errorf("a dry run of a change answered %v", dry)
	}
	dropdown := acctest.Rows(t, call(t, "helper_list", map[string]any{"kind": "input_select", "query": run})["helpers"], "helpers")[0]
	if options := acctest.Texts(acctest.Object(t, dropdown["settings"], "settings")["options"]); len(options) != 2 {
		t.Errorf("a dry run changed the dropdown's options to %v", options)
	}

	// every one is listed, and every one is removed at once
	listed := acctest.Rows(t, call(t, "helper_list", map[string]any{"query": run})["helpers"], "helpers")
	entities := make([]string, 0, len(listed))
	for _, row := range listed {
		entities = append(entities, acctest.Str(row["entity_id"]))
	}
	if len(listed) != 9 {
		t.Fatalf("listed %d of the 9 made: %v", len(listed), entities)
	}
	if dry := call(t, "helper_delete", map[string]any{"helpers": entities, "dry_run": true}); len(acctest.Texts(dry["changes"])) != 9 {
		t.Errorf("a dry run of removing them answered %v", dry)
	}
	gone := call(t, "helper_delete", map[string]any{"helpers": entities})
	if lines := acctest.Texts(gone["changes"]); len(lines) != 9 || !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, `removed the date and time "Tools Suite datetime`) }) {
		t.Errorf("removing them answered %v", lines)
	}
	if left := acctest.Rows(t, call(t, "helper_list", map[string]any{"query": run})["helpers"], "helpers"); len(left) != 0 {
		t.Errorf("%d are still listed after they were removed", len(left))
	}
	if said := refused(t, "helper_update", map[string]any{"helper": entities[0], "name": "Back"}); !strings.Contains(said, "helper_list lists them") {
		t.Errorf("changing one removed: %s", said)
	}
}
