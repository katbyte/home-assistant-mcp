package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

func TestEntityIDsAreFoundInText(t *testing.T) {
	t.Parallel()

	names := newMentions(&home{})
	for text, want := range map[string][]string{
		"{{ states('sensor.outside') }} and {{ states.binary_sensor.door.state }}": {"sensor.outside", "binary_sensor.door"},
		"light.kitchen,switch.kettle":         {"light.kitchen", "switch.kettle"},
		"{{ trigger.event.data.new_state }}":  nil,
		"/local/camera.jpg":                   nil,
		"http://camera.local/stream":          nil,
		"my_light.kitchen and Sensor.outside": nil,
	} {
		if got := names.in(text); !slices.Equal(got, want) {
			t.Errorf("%q named %v, want %v", text, got, want)
		}
	}

	if got := names.within(map[string]any{"action": "light.turn_on", "target": map[string]any{"entity_id": []any{"light.porch", "light.porch"}}, "data": map[string]any{"switch.kettle": "on"}}); !slices.Equal(got, []string{"light.porch", "switch.kettle"}) {
		t.Errorf("a configuration named %v, want the light and the kettle once each, and not the action", got)
	}
}

func TestWhatNamesAnEntityThatIsGoneIsFound(t *testing.T) {
	t.Parallel()

	// the morning automation runs an action on the kettle and a light that is gone, the wake script reads a sensor that is gone in a
	// template, the evening scene sets the kettle and a lamp that is gone, and the kitchen dashboard shows a sensor that is gone
	home := boarding(t)
	home.Answer("get_states", []map[string]any{
		{"entity_id": "switch.kettle", "state": "on", "attributes": map[string]any{"friendly_name": "Kettle Plug Kettle"}},
		{"entity_id": "sensor.door_battery", "state": "4", "attributes": map[string]any{"device_class": "battery", "unit_of_measurement": "%"}},
		{"entity_id": "automation.morning", "state": "on", "attributes": map[string]any{"friendly_name": "Morning", "id": "1"}},
		{"entity_id": "automation.night", "state": "on", "attributes": map[string]any{"friendly_name": "Night", "id": "2"}},
		{"entity_id": "script.wake", "state": "off", "attributes": map[string]any{"friendly_name": "Wake"}},
		{"entity_id": "scene.evening", "state": "unknown", "attributes": map[string]any{"friendly_name": "Evening", "entity_id": []string{"switch.kettle", "light.lamp"}}},
	})
	home.Handle("automation/config", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		if string(fields["entity_id"]) == `"automation.night"` {
			return map[string]any{"config": map[string]any{"triggers": []any{map[string]any{"trigger": "state", "entity_id": "binary_sensor.door_battery_low"}}}}, nil
		}

		return map[string]any{"config": map[string]any{
			"triggers": []any{map[string]any{"trigger": "event", "event_type": "wake"}},
			"actions":  []any{map[string]any{"action": "switch.turn_on", "target": map[string]any{"entity_id": []string{"switch.kettle", "light.porch"}}}, map[string]any{"action": "notify.notify", "data": map[string]any{"message": "{{ trigger.event.data }}"}}},
		}}, nil
	})
	home.Answer("script/config", map[string]any{"config": map[string]any{"sequence": []any{map[string]any{"wait_template": "{{ states('sensor.alarm_time') == 'set' }}"}}}})
	home.Handle("lovelace/config", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		if string(fields["url_path"]) != `"kitchen-board"` {
			return nil, &homeassistanttest.Refusal{Code: "config_not_found", Message: "No config found."}
		}

		return map[string]any{"views": []any{map[string]any{"cards": []any{map[string]any{"type": "tile", "entity": "switch.kettle"}, map[string]any{"type": "picture", "image": "/local/camera.jpg"}, map[string]any{"type": "tile", "entity": "sensor.hob"}}}}}, nil
	})
	s := session(t, home)

	got := s.Call(t, "audit_references", nil)
	found := acctest.Rows(t, got["findings"], "findings")
	said := make([]string, 0, len(found))
	for _, f := range found {
		said = append(said, acctest.Str(f["kind"])+" "+acctest.Str(f["id"])+": "+acctest.Str(f["detail"]))
	}
	// by name: Evening, Kitchen, Morning, Wake
	want := []string{
		`scene scene.evening: the scene "Evening" names light.lamp, which Home Assistant does not have, so the part that names it does nothing: it was renamed or removed, and entity_list finds what it is now`,
		`dashboard kitchen-board: the dashboard "Kitchen" names sensor.hob, which Home Assistant does not have, so the part that names it does nothing: it was renamed or removed, and entity_list finds what it is now`,
		`automation automation.morning: the automation "Morning" names light.porch, which Home Assistant does not have, so the part that names it does nothing: it was renamed or removed, and entity_list finds what it is now`,
		`script script.wake: the script "Wake" names sensor.alarm_time, which Home Assistant does not have, so the part that names it does nothing: it was renamed or removed, and entity_list finds what it is now`,
	}
	if !slices.Equal(said, want) {
		t.Errorf("found\n%s\nwant\n%s", strings.Join(said, "\n"), strings.Join(want, "\n"))
	}
	// the two automations, the script, the scene and the one dashboard with something saved; the night one names a low battery that
	// Home Assistant keeps a record of and has no state for, which is there
	if checked := acctest.Num(t, got["checked"], "checked"); checked != 5 {
		t.Errorf("checked %d, want 5", checked)
	}
}
