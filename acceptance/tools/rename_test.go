//go:build acceptance

package tools_test

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// Journey: a toggle named by an automation and a dashboard is found used by both, given a new entity_id with them following it, and given
// back the one Home Assistant makes from its name, with them following again.
func TestJourneyAnEntityIsRenamedWithWhatNamesIt(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	toggle := acctest.Str(acctest.Object(t, call(t, "helper_create", map[string]any{"kind": "toggle", "name": "Tools Suite Renamed " + run})["helper"], "helper")["entity_id"])
	moved := "input_boolean.tools_suite_moved_" + run
	t.Cleanup(func() {
		_, _ = suite.Invoke("helper_delete", map[string]any{"helpers": []string{toggle}})
		_, _ = suite.Invoke("helper_delete", map[string]any{"helpers": []string{moved}})
	})

	automation := acctest.Str(call(t, "automation_save", map[string]any{"config": map[string]any{
		"alias":    "Tools Suite Renamed " + run,
		"triggers": []any{map[string]any{"trigger": "state", "entity_id": toggle, "to": "on"}},
		"actions":  []any{map[string]any{"action": "persistent_notification.create", "data": map[string]any{"message": "{{ states('" + toggle + "') }}"}}},
	}})["entity_id"])
	removedAfter(t, automation)

	url := "tools-suite-renamed-" + run
	call(t, "dashboard_create", map[string]any{"title": "Tools Suite Renamed " + run, "url": url})
	t.Cleanup(func() {
		got, _ := ha.LovelaceDashboards.List(ktenv.CleanupContext(t))
		for _, d := range got.Answer {
			if d.UrlPath == url {
				_, _ = ha.LovelaceDashboards.Delete(ktenv.CleanupContext(t), homeassistant.LovelaceDashboardsDeleteFields{DashboardId: d.Id})
			}
		}
	})
	call(t, "dashboard_save", map[string]any{"dashboard": url, "config": map[string]any{"views": []any{map[string]any{"title": "Home", "cards": []any{map[string]any{"type": "tile", "entity": toggle}}}}}})

	// what names the toggle, under whichever entity_id it has
	usedBy := func(id string) {
		t.Helper()

		used := acctest.Rows(t, call(t, "entity_used_by", map[string]any{"entities": []string{id}})["used"], "used")
		if len(used) != 1 || !slices.Equal(acctest.Texts(used[0]["automations"]), []string{automation}) || !slices.Equal(acctest.Texts(used[0]["dashboards"]), []string{url}) {
			t.Errorf("%s was found used by %v", id, used)
		}
	}
	// whether the automation and the dashboard name an entity_id and not the other
	follow := func(id, not string) {
		t.Helper()

		config := acctest.Object(t, call(t, "automation_get", map[string]any{"automation": automation})["config"], "config")
		board := acctest.Object(t, call(t, "dashboard_get", map[string]any{"dashboard": url})["config"], "config")
		for what, record := range map[string]map[string]any{"the automation": config, "the dashboard": board} {
			raw, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if saved := string(raw); !strings.Contains(saved, `"`+id+`"`) || strings.Contains(saved, `"`+not+`"`) || strings.Contains(saved, "'"+not+"'") {
				t.Errorf("%s names %s and not %s: %s", what, id, not, saved)
			}
		}
	}
	usedBy(toggle)

	renamed := call(t, "entity_update", map[string]any{"entities": []string{toggle}, "entity_id": moved, "update_uses": true})
	want := []string{toggle + ": made its entity_id " + moved, "changed " + automation + " to name the new entity_ids", "changed the dashboard " + url + " to name the new entity_ids"}
	if said := acctest.Strs(t, renamed["changes"], "changes"); !slices.Equal(said, want) {
		t.Errorf("renaming said %q, want %q", said, want)
	}
	follow(moved, toggle)
	usedBy(moved)

	back := call(t, "entity_update", map[string]any{"entities": []string{moved}, "reset_entity_id": true, "update_uses": true})
	if said := acctest.Strs(t, back["changes"], "changes"); len(said) != 3 || said[0] != moved+": made its entity_id "+toggle {
		t.Errorf("giving it back the entity_id Home Assistant makes said %q", said)
	}
	follow(toggle, moved)
}
