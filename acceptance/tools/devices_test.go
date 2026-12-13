//go:build acceptance

package tools_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// announced announces a pretend device of the test's own, taken back with everything the broker kept of it when the test ends, so changing
// and removing it touches nothing the other tests stand on, and answers it and its id. It is new each run: Home Assistant gives a device and
// its entities the settings they had when they come back, so one changed by a run before would not start as announced.
func announced(t *testing.T) (spare testenv.Device, id string) {
	t.Helper()

	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	spare = testenv.Device{Slug: "tools_suite_spare_" + run, Name: "Tools Suite Spare " + run, Model: "Spare 1", Parts: []testenv.Part{
		{Kind: "switch", Slug: "relay", Name: "Relay", Says: "OFF"},
		{Kind: "sensor", Slug: "temperature", Name: "Temperature", Class: "temperature", Unit: "°C", Says: "20.5"},
	}}

	devices := testenv.Pretending(ha)
	if err := devices.Announce(t.Context(), spare); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = devices.Forget(ktenv.CleanupContext(t), spare) })

	for _, row := range everyRow(t, "device_list", "devices", map[string]any{"query": spare.Name}) {
		if row["name"] == spare.Name {
			// removed too, for a test that stops before it removes it
			t.Cleanup(func() {
				_ = planting.Call(ktenv.CleanupContext(t), "config/device_registry/remove", []any{map[string]any{"device_id": row["id"]}}, nil)
			})

			return spare, acctest.Str(row["id"])
		}
	}
	t.Fatal("the spare device is not listed once announced")

	return spare, ""
}

// labelled makes a label, removed when the test ends, and answers its id.
func labelled(t *testing.T, name string) string {
	t.Helper()

	var made struct {
		LabelID string `json:"label_id"`
	}
	if err := planting.Call(t.Context(), "config/label_registry/create", []any{map[string]any{"name": name}}, &made); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = planting.Call(ktenv.CleanupContext(t), "config/label_registry/delete", []any{map[string]any{"label_id": made.LabelID}}, nil)
	})

	return made.LabelID
}

// Journey: a new device is named and put in a room with a label; its thermometer is renamed, given an icon found for it, a new entity_id and
// other names, shown in Fahrenheit to one place, hidden from Assist and the dashboards and back, and kept while it is provided; the device is
// disabled, enabled and removed.
// At each step what the tool says is what Home Assistant then holds.
func TestJourneyADeviceAndItsEntitiesAreTidiedAndRemoved(t *testing.T) {
	spare, device := announced(t)
	area, _ := room(t)
	label := labelled(t, "Tools Suite Label")

	shed := spare.Name + " Shed"
	named := call(t, "device_update", map[string]any{"devices": []any{device}, "name": shed, "area": area, "add_labels": []any{"Tools Suite Label"}})
	rows := acctest.Rows(t, named["devices"], "devices")
	if len(rows) != 1 || rows[0]["name"] != shed || rows[0]["area"] != suiteRoom || !slices.Equal(acctest.Texts(rows[0]["labels"]), []string{label}) {
		t.Fatalf("naming and moving the device answered %v", named)
	}
	if again := call(t, "device_update", map[string]any{"devices": []any{shed}, "area": suiteRoom}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("moving it where it is answered %v", again)
	}
	if said := refused(t, "device_update", map[string]any{"devices": []any{device, "Bed Light"}, "name": "Two"}); !strings.Contains(said, "one at a time") {
		t.Errorf("naming two devices one name: %s", said)
	}

	// an icon for its thermometer, found by what it is
	sensor := string(spare.Entity("temperature"))
	icons := call(t, "icon_suggest", map[string]any{"entity": sensor})
	suggested := acctest.Rows(t, icons["suggestions"], "suggestions")
	if icons["default"] != "mdi:thermometer" || len(suggested) == 0 || !strings.Contains(acctest.Str(suggested[0]["icon"]), "thermometer") {
		t.Fatalf("suggesting an icon for the thermometer answered %v", icons)
	}
	if lamps := acctest.Rows(t, call(t, "icon_suggest", map[string]any{"words": "desk lamp", "limit": 3})["suggestions"], "suggestions"); len(lamps) != 3 || lamps[0]["icon"] != "mdi:desk-lamp" {
		t.Errorf("suggesting an icon for a desk lamp answered %v", lamps)
	}

	renamed := "sensor." + spare.Slug + "_shed"
	t.Cleanup(func() {
		_, _ = suite.Invoke("entity_update", map[string]any{"entities": []any{renamed}, "entity_id": sensor})
	})
	tidied := call(t, "entity_update", map[string]any{"entities": []any{sensor}, "name": "Shed", "icon": suggested[0]["icon"], "entity_id": renamed, "aliases": []any{"shed temperature"}, "unit": "°F", "precision": 1})
	entity := acctest.Rows(t, tidied["entities"], "entities")
	if len(entity) != 1 || entity[0]["entity_id"] != renamed || entity[0]["name"] != shed+" Shed" || entity[0]["icon"] != suggested[0]["icon"] || !slices.Equal(acctest.Texts(entity[0]["aliases"]), []string{shed + " Shed", "shed temperature"}) || entity[0]["unit"] != "°F" {
		t.Fatalf("tidying the thermometer answered %v", tidied)
	}
	if got := call(t, "entity_get", map[string]any{"entity_id": renamed}); got["state"] != "68.9" {
		t.Errorf("20.5 °C shown in Fahrenheit to one place is %v", got["state"])
	}

	// hidden from Assist and the dashboards, a dry run first, and shown again
	if dry := call(t, "entity_update", map[string]any{"entities": []any{renamed}, "voice": false, "hidden": true, "dry_run": true}); !strings.HasPrefix(changesOf(dry), renamed+": would have hidden it") || acctest.Rows(t, dry["entities"], "entities")[0]["hidden_by"] != nil {
		t.Errorf("a dry run of hiding it answered %v", dry)
	}
	hidden := acctest.Rows(t, call(t, "entity_update", map[string]any{"entities": []any{renamed}, "voice": false, "hidden": true})["entities"], "entities")[0]
	if !acctest.IsBool(hidden["voice"], false) || hidden["hidden_by"] != "user" {
		t.Errorf("hiding it answered %v", hidden)
	}
	shown := acctest.Rows(t, call(t, "entity_update", map[string]any{"entities": []any{renamed}, "voice": true, "hidden": false, "reset_icon": true})["entities"], "entities")[0]
	if !acctest.IsBool(shown["voice"], true) || shown["hidden_by"] != nil || shown["icon"] != nil {
		t.Errorf("showing it again answered %v", shown)
	}
	if said := refused(t, "entity_update", map[string]any{"entities": []any{"light.bed_light"}, "unit": "°F"}); !strings.Contains(said, "sensor") {
		t.Errorf("a unit for a light: %s", said)
	}

	// still provided, its entity is not removed, nor once disabled, as its integration would provide it again once enabled
	if said := refused(t, "entity_delete", map[string]any{"entities": []any{renamed}}); !strings.Contains(said, "still provided by mqtt") {
		t.Errorf("removing an entity still provided: %s", said)
	}
	off := call(t, "device_update", map[string]any{"devices": []any{device}, "enabled": false})
	if rows := acctest.Rows(t, off["devices"], "devices"); rows[0]["disabled_by"] != "user" || acctest.Str(off["note"]) == "" {
		t.Errorf("disabling it answered %v", off)
	}
	if said := refused(t, "entity_delete", map[string]any{"entities": []any{renamed}}); !strings.Contains(said, "mqtt, which provides it, is running") {
		t.Errorf("removing an entity disabled with its device: %s", said)
	}
	if on := call(t, "device_update", map[string]any{"devices": []any{device}, "enabled": true}); acctest.Rows(t, on["devices"], "devices")[0]["disabled_by"] != nil {
		t.Errorf("enabling it answered %v", on)
	}

	// the device is removed
	if dry := call(t, "device_delete", map[string]any{"devices": []any{device}, "dry_run": true}); !strings.HasPrefix(changesOf(dry), "would have removed") {
		t.Errorf("a dry run of removing the device answered %v", dry)
	}
	call(t, "device_get", map[string]any{"device": device})
	if removed := call(t, "device_delete", map[string]any{"devices": []any{device}}); !acctest.IsBool(removed["changed"], true) {
		t.Errorf("removing the device answered %v", removed)
	}
	if !acctest.Eventually(func() bool { return len(everyRow(t, "device_list", "devices", map[string]any{"query": shed})) == 0 }) {
		t.Error("the device is listed once removed")
	}
}

// What a removed integration left behind is removed; what is still provided, or written only in configuration.yaml, is not.
func TestEntityDeleteRemovesOnlyWhatIsLeftBehind(t *testing.T) {
	const behind = "sensor.suite_left_behind"

	if said := refused(t, "entity_delete", map[string]any{"entities": []any{"light.bed_light"}}); !strings.Contains(said, "light.bed_light is still provided by demo") {
		t.Errorf("removing a light still provided: %s", said)
	}
	if said := refused(t, "entity_delete", map[string]any{"entities": []any{"sun.sun"}}); !strings.Contains(said, "entity_list") && !strings.Contains(said, "configuration.yaml") {
		t.Errorf("removing an entity with no record: %s", said)
	}

	states, err := ha.Core.GetStates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(states.Answer, func(s homeassistant.State) bool { return s.EntityId == behind }) {
		t.Skip(behind + " was removed by a run before this one; a new test server has it")
	}
	got := call(t, "entity_get", map[string]any{"entity_id": behind})
	if got["state"] != "unavailable" || got["integration"] != "suite_custom" {
		t.Fatalf("the entity left behind is %v", got)
	}

	// asked with one still provided, neither is removed
	if said := refused(t, "entity_delete", map[string]any{"entities": []any{behind, "light.bed_light"}}); !strings.Contains(said, "nor any other") {
		t.Errorf("removing it with a light still provided: %s", said)
	}
	call(t, "entity_get", map[string]any{"entity_id": behind})

	if dry := call(t, "entity_delete", map[string]any{"entities": []any{behind}, "dry_run": true}); changesOf(dry) != "would have removed "+behind+", left behind by suite_custom" {
		t.Errorf("a dry run of removing it answered %v", dry)
	}
	call(t, "entity_get", map[string]any{"entity_id": behind})
	if removed := call(t, "entity_delete", map[string]any{"entities": []any{behind}}); !acctest.IsBool(removed["changed"], true) {
		t.Errorf("removing it answered %v", removed)
	}
	if said := refused(t, "entity_get", map[string]any{"entity_id": behind}); said == "" {
		t.Error("it is read once removed")
	}
}
