package tools

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// helperDomains are the domains the helper tools keep helpers under.
var helperDomains = []string{"input_boolean", "input_button", "input_number", "input_select", "input_text", "input_datetime", "counter", "timer", "schedule"}

// helping is the stand-in's home with helpers in it that it lists, makes, changes and removes as Home Assistant does: a toggle with no start,
// so that it keeps its state over a restart; a number that starts at 0; a counter with no lowest value; a schedule; and a button and a timer
// that go by the same name. Each helper's entity is in the entity registry.
func helping(t *testing.T) *homeassistanttest.Home {
	t.Helper()

	home := lived(t)
	var mu sync.Mutex
	kept := map[string][]map[string]any{
		"input_boolean": {{"id": "guest_mode", "name": "Guest Mode", "icon": "mdi:account"}},
		"input_button":  {{"id": "spare", "name": "Spare"}},
		"input_number":  {{"id": "target", "name": "Target", "min": -5.0, "max": 30.0, "step": 0.5, "initial": 0.0, "mode": "slider"}},
		"counter":       {{"id": "cups", "name": "Cups", "initial": 0, "step": 1, "minimum": nil, "maximum": 10, "restore": true}},
		"timer":         {{"id": "spare", "name": "Spare", "duration": "0:05:00", "restore": false}},
		"schedule":      {{"id": "heating", "name": "Heating", "monday": []any{map[string]any{"from": "06:00:00", "to": "08:00:00"}}}},
	}

	// a power sum set up as a group, which only a read of the helper integrations answers
	setups := []map[string]any{
		{"entry_id": "e-mqtt", "domain": "mqtt", "title": "Broker", "state": "loaded", "source": "user"},
		{"entry_id": "e-sum", "domain": "group", "title": "Plugs Power", "state": "loaded", "source": "user", "supports_options": true},
	}
	home.Handle("config_entries/get", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		if strings.Contains(string(fields["type_filter"]), `"helper"`) {
			return setups[1:], nil
		}

		return setups, nil
	})
	home.Answer("get_states", []map[string]any{{"entity_id": "input_boolean.guest_mode", "state": "off", "attributes": map[string]any{}}, {"entity_id": "counter.cups", "state": "3", "attributes": map[string]any{}}, {"entity_id": "sensor.plugs_power", "state": "412.5", "attributes": map[string]any{}}})

	base := []map[string]any{
		{"entity_id": "switch.kettle", "device_id": "d-plug", "platform": "mqtt", "config_entry_id": "e-mqtt", "original_name": "Kettle", "unique_id": "u1"},
		{"entity_id": "sensor.plugs_power", "platform": "group", "config_entry_id": "e-sum", "unique_id": "e-sum"},
	}
	home.Handle("config/entity_registry/list", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()
		entities := slices.Clone(base)
		for _, domain := range helperDomains {
			for _, record := range kept[domain] {
				entities = append(entities, map[string]any{"entity_id": domain + "." + text(record["id"]), "platform": domain, "unique_id": record["id"]})
			}
		}

		return entities, nil
	})

	for _, domain := range helperDomains {
		home.Handle(domain+"/list", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
			mu.Lock()
			defer mu.Unlock()

			return append([]map[string]any{}, kept[domain]...), nil
		})
		home.Handle(domain+"/create", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
			mu.Lock()
			defer mu.Unlock()
			record := recordOf(fields)
			record["id"] = strings.ToLower(strings.ReplaceAll(text(record["name"]), " ", "_"))
			kept[domain] = append(kept[domain], record)

			return record, nil
		})
		home.Handle(domain+"/update", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
			mu.Lock()
			defer mu.Unlock()
			record := recordOf(fields)
			id := record[domain+"_id"]
			delete(record, domain+"_id")
			record["id"] = id
			for i, was := range kept[domain] {
				if was["id"] == id {
					kept[domain][i] = record
				}
			}

			return record, nil
		})
		home.Handle(domain+"/delete", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
			mu.Lock()
			defer mu.Unlock()
			id := recordOf(fields)[domain+"_id"]
			kept[domain] = slices.DeleteFunc(kept[domain], func(r map[string]any) bool { return r["id"] == id })

			return nil, nil
		})
	}

	return home
}

// recordOf is what a command was sent with, as a record, without the message's own number and type.
func recordOf(fields map[string]json.RawMessage) map[string]any {
	record := map[string]any{}
	for name, raw := range fields {
		if name == "id" || name == "type" {
			continue
		}
		var v any
		_ = json.Unmarshal(raw, &v)
		record[name] = v
	}

	return record
}

// sentLast is what a command was last sent with, as a record, failing the test when it was never sent.
func sentLast(t *testing.T, home *homeassistanttest.Home, command string) map[string]any {
	t.Helper()

	sent := home.Sent(command)
	if len(sent) == 0 {
		t.Fatalf("%s was never sent", command)
	}

	return recordOf(sent[len(sent)-1])
}

func TestHelpersAreListedByKindWithTheirEntities(t *testing.T) {
	t.Parallel()

	s := session(t, helping(t))

	rows := acctest.Rows(t, s.Call(t, "helper_list", map[string]any{})["helpers"], "helpers")
	order := make([]string, 0, len(rows))
	for _, row := range rows {
		order = append(order, acctest.Str(row["kind"])+" "+acctest.Str(row["name"]))
	}
	if want := []string{"toggle Guest Mode", "button Spare", "number Target", "counter Cups", "timer Spare", "schedule Heating", "group Plugs Power"}; !slices.Equal(order, want) {
		t.Errorf("listed %v, want %v", order, want)
	}
	if sum := rows[6]; sum["id"] != "e-sum" || sum["entity_id"] != "sensor.plugs_power" || sum["state"] != "412.5" || !acctest.IsBool(sum["integration"], true) {
		t.Errorf("the group set up as an integration is listed as %v", sum)
	}
	if toggle := rows[0]; toggle["entity_id"] != "input_boolean.guest_mode" || toggle["state"] != "off" || toggle["icon"] != "mdi:account" || toggle["settings"] != nil {
		t.Errorf("the toggle is listed as %v", toggle)
	}
	if counter := acctest.Object(t, rows[3]["settings"], "settings"); counter["maximum"] != float64(10) || counter["minimum"] != nil || rows[3]["state"] != "3" {
		t.Errorf("the counter is listed as %v", rows[3])
	}

	if got := acctest.Rows(t, s.Call(t, "helper_list", map[string]any{"kind": "input_number"})["helpers"], "helpers"); len(got) != 1 || got[0]["name"] != "Target" {
		t.Errorf("the numbers, asked for by domain, are %v", got)
	}
	if got := acctest.Rows(t, s.Call(t, "helper_list", map[string]any{"query": "guest"})["helpers"], "helpers"); len(got) != 1 || got[0]["kind"] != "toggle" {
		t.Errorf("the helpers called guest are %v", got)
	}
	if got := acctest.Rows(t, s.Call(t, "helper_list", map[string]any{"kind": "group"})["helpers"], "helpers"); len(got) != 1 || got[0]["name"] != "Plugs Power" {
		t.Errorf("the groups are %v", got)
	}
	if said := s.CallErr(t, "helper_list", map[string]any{"kind": "slider"}); !strings.Contains(said, "it is one of toggle, button, number") || !strings.Contains(said, "set up as one: group") {
		t.Errorf("a kind there is none of: %s", said)
	}
	if said := s.CallErr(t, "helper_update", map[string]any{"helper": "plugs power", "name": "All"}); !strings.Contains(said, "integration_options e-sum changes it") {
		t.Errorf("changing a group set up as an integration: %s", said)
	}
}

func TestAHelperIsMadeWithItsSettingsChecked(t *testing.T) {
	t.Parallel()

	home := helping(t)
	s := session(t, home)

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"kind": "counter", "name": "Mugs", "settings": map[string]any{"colour": "red"}}, "colour is not a setting of a counter, which takes initial, minimum, maximum, step and restore"},
		{map[string]any{"kind": "button", "name": "Bell", "settings": map[string]any{"initial": true}}, "a button takes no settings beyond its name and icon"},
		{map[string]any{"kind": "number", "name": "Level", "settings": map[string]any{"min": 0}}, "a number needs min and max"},
		{map[string]any{"kind": "counter", "name": "Mugs", "settings": map[string]any{"initial": 2.5}}, "initial is a whole number, not 2.5"},
		{map[string]any{"kind": "counter", "name": "Mugs", "settings": map[string]any{"step": "two"}}, "step is a whole number, not text"},
		{map[string]any{"kind": "toggle", "name": " "}, "a toggle needs a name"},
	} {
		if said := s.CallErr(t, "helper_create", c.args); !strings.Contains(said, c.want) {
			t.Errorf("%v was refused with %q, want %q", c.args, said, c.want)
		}
	}
	if len(home.Sent("counter/create")) != 0 || len(home.Sent("input_number/create")) != 0 {
		t.Fatal("something refused was sent")
	}

	if dry := s.Call(t, "helper_create", map[string]any{"kind": "counter", "name": "Mugs", "dry_run": true}); changesSaid(t, dry) != `would have made the counter "Mugs"` || dry["helper"] != nil || len(home.Sent("counter/create")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}

	made := s.Call(t, "helper_create", map[string]any{"kind": "counter", "name": "Mugs", "icon": "mdi:cup", "settings": map[string]any{"initial": 3, "maximum": nil}})
	if sent := sentLast(t, home, "counter/create"); !maps.Equal(sent, map[string]any{"name": "Mugs", "icon": "mdi:cup", "initial": float64(3)}) {
		t.Errorf("sent %v, want the name, icon and start, and no maximum", sent)
	}
	helper := acctest.Object(t, made["helper"], "helper")
	if changesSaid(t, made) != `made the counter "Mugs"` || helper["id"] != "mugs" || helper["entity_id"] != "counter.mugs" || helper["kind"] != "counter" {
		t.Errorf("made %v", made)
	}
}

func TestAHelperIsChangedWithNothingElseLost(t *testing.T) {
	t.Parallel()

	home := helping(t)
	s := session(t, home)

	// a toggle with no start keeps none, and so keeps its state over a restart
	changed := s.Call(t, "helper_update", map[string]any{"helper": "Guest Mode", "icon": "mdi:account-group"})
	if sent := sentLast(t, home, "input_boolean/update"); !maps.Equal(sent, map[string]any{"input_boolean_id": "guest_mode", "name": "Guest Mode", "icon": "mdi:account-group"}) {
		t.Errorf("sent %v", sent)
	}
	if changesSaid(t, changed) != `changed the toggle "Guest Mode" (input_boolean.guest_mode): made its icon mdi:account-group` || acctest.Object(t, changed["helper"], "helper")["icon"] != "mdi:account-group" {
		t.Errorf("changed %v", changed)
	}

	// a number that starts at 0 still does
	s.Call(t, "helper_update", map[string]any{"helper": "input_number.target", "settings": map[string]any{"max": 40}})
	if sent := sentLast(t, home, "input_number/update"); sent["initial"] != float64(0) || sent["min"] != float64(-5) || sent["max"] != float64(40) || sent["step"] != 0.5 {
		t.Errorf("sent %v, want everything but max kept", sent)
	}

	// a limit taken away is left out, and one there is none of is sent as none
	cups := s.Call(t, "helper_update", map[string]any{"helper": "cups", "settings": map[string]any{"maximum": nil, "step": 2}})
	sent := sentLast(t, home, "counter/update")
	if _, kept := sent["maximum"]; kept || sent["step"] != float64(2) || !acctest.IsBool(sent["restore"], true) {
		t.Errorf("sent %v", sent)
	}
	if changesSaid(t, cups) != `changed the counter "Cups" (counter.cups): took its maximum away, set its step to 2` {
		t.Errorf("changed %v", cups)
	}
	if again := s.Call(t, "helper_update", map[string]any{"helper": "Cups", "settings": map[string]any{"maximum": nil, "step": 2}}); !acctest.IsBool(again["changed"], false) || len(home.Sent("counter/update")) != 1 {
		t.Errorf("the same change again answered %v", again)
	}

	heating := s.Call(t, "helper_update", map[string]any{"helper": "Heating", "name": "Warmth", "settings": map[string]any{"tuesday": []any{map[string]any{"from": "07:00:00", "to": "08:00:00"}}}, "dry_run": true})
	if changesSaid(t, heating) != `would have changed the schedule "Heating" (schedule.heating): renamed it "Warmth", changed its tuesday` || len(home.Sent("schedule/update")) != 0 {
		t.Errorf("a dry run answered %v", heating)
	}

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"helper": "Spare", "name": "Extra"}, `2 helpers go by "Spare": ask for one by its entity_id, the button "Spare" (input_button.spare) and the timer "Spare" (timer.spare)`},
		{map[string]any{"helper": "Nobody", "name": "Extra"}, "helper_list lists them"},
		{map[string]any{"helper": "Target", "settings": map[string]any{"min": "low"}}, "min is a number, not text"},
		{map[string]any{"helper": "Target", "settings": map[string]any{"options": []any{"a"}}}, "options is not a setting of a number"},
		{map[string]any{"helper": "Target", "settings": map[string]any{"max": nil}}, "a number needs min and max"},
		{map[string]any{"helper": "Target"}, "nothing was given to change"},
	} {
		if said := s.CallErr(t, "helper_update", c.args); !strings.Contains(said, c.want) {
			t.Errorf("%v was refused with %q, want %q", c.args, said, c.want)
		}
	}
	if renamed := s.Call(t, "helper_update", map[string]any{"helper": "timer.spare", "name": "Egg Timer"}); acctest.Object(t, renamed["helper"], "helper")["name"] != "Egg Timer" {
		t.Errorf("renamed %v", renamed)
	}
}

func TestHelpersAreRemovedOnlyWhenEveryOneIsFound(t *testing.T) {
	t.Parallel()

	home := helping(t)
	s := session(t, home)

	if said := s.CallErr(t, "helper_delete", map[string]any{"helpers": []string{"Guest Mode", "Nobody"}}); !strings.Contains(said, `"Nobody"`) || len(home.Sent("input_boolean/delete")) != 0 {
		t.Errorf("one not found was refused with %q", said)
	}

	dry := s.Call(t, "helper_delete", map[string]any{"helpers": []string{"input_boolean.guest_mode", "Guest Mode"}, "dry_run": true})
	if changesSaid(t, dry) != `would have removed the toggle "Guest Mode" (input_boolean.guest_mode)` || len(home.Sent("input_boolean/delete")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}

	gone := s.Call(t, "helper_delete", map[string]any{"helpers": []string{"Guest Mode", "counter.cups"}})
	if changesSaid(t, gone) != `removed the toggle "Guest Mode" (input_boolean.guest_mode); removed the counter "Cups" (counter.cups)` {
		t.Errorf("removed %v", gone)
	}
	if sent := sentLast(t, home, "input_boolean/delete"); sent["input_boolean_id"] != "guest_mode" {
		t.Errorf("sent %v", sent)
	}
	if left := acctest.Rows(t, s.Call(t, "helper_list", map[string]any{})["helpers"], "helpers"); len(left) != 5 {
		t.Errorf("%d helpers are left, want 4 made in the app and the group", len(left))
	}
}
