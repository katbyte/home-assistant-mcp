package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

func TestWhatNamesAnEntityIsFound(t *testing.T) {
	t.Parallel()

	// the kettle is on the kitchen dashboard and in an automation, and the energy dashboard measures the door's low battery, whose entity_id
	// holds the door battery's whole
	home := boarding(t)
	home.Handle("search/related", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		if string(fields["item_id"]) == `"switch.kettle"` {
			return map[string]any{"automation": []string{"automation.morning", "automation.morning"}, "device": []string{"d-plug"}}, nil
		}

		return map[string]any{}, nil
	})
	home.Answer("energy/get_prefs", map[string]any{"energy_sources": []any{}, "device_consumption": []any{map[string]any{"stat_consumption": "binary_sensor.door_battery_low"}}})
	home.Answer("energy/validate", map[string]any{"energy_sources": []any{}, "device_consumption": []any{[]any{}}, "device_consumption_water": []any{}, "device_consumption_gas": []any{}})
	s := session(t, home)

	got := s.Call(t, "entity_used_by", map[string]any{"devices": []string{"Kettle Plug"}, "entities": []string{"sensor.door_battery", "binary_sensor.door_battery_low"}})
	used := acctest.Rows(t, got["used"], "used")
	if len(used) != 2 || used[0]["entity_id"] != "binary_sensor.door_battery_low" || !acctest.IsBool(used[0]["energy"], true) || used[0]["dashboards"] != nil {
		t.Errorf("the low battery was found used by %v", used)
	}
	if len(used) == 2 && (used[1]["entity_id"] != "switch.kettle" || !slices.Equal(acctest.Texts(used[1]["automations"]), []string{"automation.morning"}) || !slices.Equal(acctest.Texts(used[1]["dashboards"]), []string{"kitchen-board"}) || used[1]["energy"] != nil) {
		t.Errorf("the kettle was found used by %v", used[1])
	}
	if unused := acctest.Texts(got["unused"]); !slices.Equal(unused, []string{"sensor.door_battery"}) {
		t.Errorf("unused was %v, want only the door battery, whose entity_id is inside the low battery's", unused)
	}

	if said := s.CallErr(t, "entity_used_by", map[string]any{}); !strings.Contains(said, "name the entities") {
		t.Errorf("nothing asked for: %s", said)
	}
}

func TestRenamingRewritesEachEntityIDOnce(t *testing.T) {
	t.Parallel()

	rename := renaming(map[homeassistant.EntityID]homeassistant.EntityID{
		"sensor.a":     "sensor.b",
		"sensor.b":     "sensor.a",
		"switch.plug":  "switch.kitchen_plug",
		"sensor.power": "sensor.kitchen_plug_power",
	})
	for in, want := range map[string]string{
		// swapped, each once
		`["sensor.a","sensor.b"]`: `["sensor.b","sensor.a"]`,
		// one inside a longer entity_id, or with a domain before it, is another entity
		`{"entity":"switch.plug_2","other":"binary_switch.plug"}`: `{"entity":"switch.plug_2","other":"binary_switch.plug"}`,
		// one straight after another, sharing the comma between them, and in a template
		`switch.plug,switch.plug {{ states.sensor.power.state }}`: `switch.kitchen_plug,switch.kitchen_plug {{ states.sensor.kitchen_plug_power.state }}`,
	} {
		if got := string(rename([]byte(in))); got != want {
			t.Errorf("%s was rewritten %s, want %s", in, got, want)
		}
	}
}
