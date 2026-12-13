package tools

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// The device and entity tools against a stand-in that keeps devices, entities, labels and what Assist sees as Home Assistant does.

// registrar is a stand-in that keeps the records of devices and entities, changed and removed as Home Assistant changes and removes them.
type registrar struct {
	*homeassistanttest.Home

	mu       sync.Mutex
	devices  []map[string]any
	entities []map[string]any
	states   []map[string]any
	exposed  map[string]bool
}

// registering is a registrar with a plug and a door sensor of a broker that lets a device go, a bulb of a bridge that does not, and what is
// left behind: an entity its integration no longer provides, restored from its record, and one of an integration that was removed.
func registering(t *testing.T) *registrar {
	t.Helper()

	k := &registrar{Home: lived(t), exposed: map[string]bool{"switch.kettle": true, "sensor.door_battery": false}}
	k.devices = []map[string]any{
		{"id": "d-plug", "name": "Plug", "name_by_user": "Kettle Plug", "area_id": "kitchen", "primary_config_entry": "e-mqtt", "config_entries": []string{"e-mqtt"}, "labels": []string{}},
		{"id": "d-door", "name": "Door Sensor", "primary_config_entry": "e-mqtt", "config_entries": []string{"e-mqtt"}, "labels": []string{}},
		{"id": "d-gone", "name": "Old Bulb", "primary_config_entry": "e-hue", "config_entries": []string{"e-hue"}, "labels": []string{}},
	}
	k.entities = []map[string]any{
		{"entity_id": "switch.kettle", "device_id": "d-plug", "platform": "mqtt", "config_entry_id": "e-mqtt", "original_name": "Kettle", "aliases": []any{nil}, "labels": []string{}, "options": map[string]any{}},
		{"entity_id": "sensor.door_battery", "device_id": "d-door", "platform": "mqtt", "config_entry_id": "e-mqtt", "original_name": "Battery", "aliases": []string{}, "labels": []string{}, "options": map[string]any{"sensor": map[string]any{"display_precision": 2, "suite_kept": "kept"}}},
		{"entity_id": "binary_sensor.door", "device_id": "d-door", "platform": "mqtt", "config_entry_id": "e-mqtt", "original_name": "Door", "aliases": []string{}, "labels": []string{}, "options": map[string]any{}},
		{"entity_id": "sensor.spare_power", "platform": "mqtt", "config_entry_id": "e-mqtt", "disabled_by": "user", "aliases": []string{}, "labels": []string{}, "options": map[string]any{}},
		{"entity_id": "sensor.left_behind", "platform": "mqtt", "config_entry_id": "e-mqtt", "aliases": []string{}, "labels": []string{}, "options": map[string]any{}},
		{"entity_id": "sensor.removed_zigbee", "platform": "zha", "config_entry_id": "e-removed", "aliases": []string{}, "labels": []string{}, "options": map[string]any{}},
	}
	k.states = []map[string]any{
		{"entity_id": "switch.kettle", "state": "on", "attributes": map[string]any{"friendly_name": "Kettle Plug Kettle"}},
		{"entity_id": "sensor.door_battery", "state": "4", "attributes": map[string]any{"device_class": "battery", "unit_of_measurement": "%"}},
		{"entity_id": "binary_sensor.door", "state": "unavailable", "attributes": map[string]any{"device_class": "door"}},
		{"entity_id": "sensor.left_behind", "state": "unavailable", "attributes": map[string]any{"restored": true}},
		{"entity_id": "sun.sun", "state": "above_horizon", "attributes": map[string]any{}},
	}

	k.Answer("config_entries/get", []map[string]any{
		{"entry_id": "e-mqtt", "domain": "mqtt", "title": "Broker", "state": "loaded", "source": "user", "supports_remove_device": true},
		{"entry_id": "e-hue", "domain": "hue", "title": "Bridge", "state": "loaded", "source": "zeroconf", "supports_remove_device": false},
	})
	k.Answer("config/label_registry/list", []map[string]any{{"label_id": "outside", "name": "Outside"}, {"label_id": "noisy", "name": "Noisy"}})
	k.Handle("config/device_registry/list", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) { return k.copied(&k.devices), nil })
	k.Handle("config/entity_registry/list", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) { return k.copied(&k.entities), nil })
	k.Handle("get_states", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) { return k.copied(&k.states), nil })
	k.Handle("config/device_registry/update", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		return k.change(&k.devices, "id", fields["device_id"], fields), nil
	})
	k.Handle("config/device_registry/remove", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		var id string
		_ = json.Unmarshal(fields["device_id"], &id)
		k.mu.Lock()
		defer k.mu.Unlock()

		k.devices = slices.DeleteFunc(k.devices, func(d map[string]any) bool { return d["id"] == id })
		k.entities = slices.DeleteFunc(k.entities, func(e map[string]any) bool { return e["device_id"] == id })

		return nil, nil
	})
	k.Handle("config/entity_registry/get", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		var id string
		_ = json.Unmarshal(fields["entity_id"], &id)
		k.mu.Lock()
		defer k.mu.Unlock()

		if i := slices.IndexFunc(k.entities, func(e map[string]any) bool { return e["entity_id"] == id }); i >= 0 {
			return maps.Clone(k.entities[i]), nil
		}

		return nil, &homeassistanttest.Refusal{Code: "not_found", Message: "Entity not found"}
	})
	k.Handle("config/entity_registry/update", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		fields := maps.Clone(sent)
		var domain string
		_ = json.Unmarshal(fields["options_domain"], &domain)
		options, renamed := fields["options"], fields["new_entity_id"]
		delete(fields, "options_domain")
		delete(fields, "options")
		delete(fields, "new_entity_id")

		e := k.change(&k.entities, "entity_id", fields["entity_id"], fields)
		k.mu.Lock()
		defer k.mu.Unlock()

		if domain != "" {
			var set map[string]any
			_ = json.Unmarshal(options, &set)
			if kept, ok := e["options"].(map[string]any); ok {
				kept[domain] = set
			}
		}
		if renamed != nil {
			var was, now string
			_ = json.Unmarshal(fields["entity_id"], &was)
			_ = json.Unmarshal(renamed, &now)
			e["entity_id"] = now
			for _, s := range k.states {
				if s["entity_id"] == was {
					s["entity_id"] = now
				}
			}
		}

		return map[string]any{"entity_entry": e}, nil
	})
	k.Handle("config/entity_registry/remove", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		var id string
		_ = json.Unmarshal(fields["entity_id"], &id)
		k.mu.Lock()
		defer k.mu.Unlock()

		k.entities = slices.DeleteFunc(k.entities, func(e map[string]any) bool { return e["entity_id"] == id })
		k.states = slices.DeleteFunc(k.states, func(s map[string]any) bool { return s["entity_id"] == id })

		return nil, nil
	})
	k.Handle("homeassistant/expose_entity/list", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		k.mu.Lock()
		defer k.mu.Unlock()

		out := map[string]any{}
		for id, seen := range k.exposed {
			out[id] = map[string]any{"conversation": seen}
		}

		return map[string]any{"exposed_entities": out}, nil
	})
	k.Handle("homeassistant/expose_entity", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		var ids []string
		var seen bool
		_ = json.Unmarshal(fields["entity_ids"], &ids)
		_ = json.Unmarshal(fields["should_expose"], &seen)
		k.mu.Lock()
		defer k.mu.Unlock()

		for _, id := range ids {
			k.exposed[id] = seen
		}

		return nil, nil
	})
	k.Answer("frontend/get_icons", map[string]any{"resources": map[string]any{"sensor": map[string]any{"_": map[string]any{"default": "mdi:eye"}, "battery": map[string]any{"default": "mdi:battery"}}}})
	k.WebAnswer(http.MethodGet, "/static/mdi/iconList.json", http.StatusOK, []map[string]any{
		{"name": "battery", "keywords": []string{"power"}},
		{"name": "battery-10", "keywords": []string{"power"}},
		{"name": "car-battery", "keywords": []string{"automotive"}},
		{"name": "thermometer", "keywords": []string{"weather", "temperature"}},
		{"name": "oil-temperature", "keywords": []string{"automotive"}},
		{"name": "desk", "keywords": []string{"furniture"}},
		{"name": "lamp", "keywords": []string{"home automation"}},
		{"name": "desk-lamp", "keywords": []string{"home automation"}},
		{"name": "kettle", "keywords": []string{"tea", "home automation"}},
	})

	return k
}

// copied is a copy of a list of records, each copied, to answer with while the registrar goes on changing them.
func (k *registrar) copied(list *[]map[string]any) []map[string]any {
	k.mu.Lock()
	defer k.mu.Unlock()

	out := make([]map[string]any, 0, len(*list))
	for _, one := range *list {
		out = append(out, maps.Clone(one))
	}

	return out
}

// change sets the fields sent on the record they name, null clearing one, and answers it.
func (k *registrar) change(list *[]map[string]any, key string, id json.RawMessage, fields map[string]json.RawMessage) map[string]any {
	var named string
	_ = json.Unmarshal(id, &named)
	k.mu.Lock()
	defer k.mu.Unlock()

	i := slices.IndexFunc(*list, func(r map[string]any) bool { return r[key] == named })
	if i < 0 {
		return nil
	}
	for field, raw := range fields {
		var value any
		_ = json.Unmarshal(raw, &value)
		(*list)[i][field] = value
	}

	return (*list)[i]
}

// sentTo is each record sent a command, read as what it was sent.
func sentTo(k *registrar, command string) []map[string]any {
	sent := k.Sent(command)
	out := make([]map[string]any, 0, len(sent))
	for _, fields := range sent {
		one := map[string]any{}
		for name, raw := range fields {
			var value any
			_ = json.Unmarshal(raw, &value)
			one[name] = value
		}
		out = append(out, one)
	}

	return out
}

func TestDevicesAreRenamedMovedLabelledAndRemoved(t *testing.T) {
	t.Parallel()

	k := registering(t)
	s := session(t, k.Home)

	// moved and labelled together, by name; what is already so is not sent
	moved := s.Call(t, "device_update", map[string]any{"devices": []any{"Kettle Plug", "d-door"}, "area": "kitchen", "add_labels": []any{"Outside"}})
	if changes := acctest.Strs(t, moved["changes"], "changes"); len(changes) != 2 || changes[0] != "Kettle Plug (d-plug): labelled outside" || changes[1] != "Door Sensor (d-door): moved it to Kitchen, labelled outside" {
		t.Errorf("moving and labelling answered %v", moved)
	}
	rows := acctest.Rows(t, moved["devices"], "devices")
	if len(rows) != 2 || rows[1]["area"] != "Kitchen" || !slices.Equal(acctest.Texts(rows[1]["labels"]), []string{"outside"}) {
		t.Errorf("the devices read back as %v", rows)
	}
	if sent := sentTo(k, "config/device_registry/update"); len(sent) != 2 || sent[0]["area_id"] != nil || sent[1]["area_id"] != "kitchen" {
		t.Errorf("sent %v", sent)
	}

	// a dry run sends nothing; a name is one device's; a label that is not there is an error
	dry := s.Call(t, "device_update", map[string]any{"devices": []any{"d-plug"}, "area": "none", "name": "Kettle", "enabled": false, "dry_run": true})
	if !acctest.IsBool(dry["changed"], true) || acctest.Strs(t, dry["changes"], "changes")[0] != `Kettle Plug (d-plug): would have renamed it "Kettle", taken it out of Kitchen, disabled it` {
		t.Errorf("a dry run answered %v", dry)
	}
	if len(k.Sent("config/device_registry/update")) != 2 {
		t.Error("a dry run sent a change")
	}
	if said := s.CallErr(t, "device_update", map[string]any{"devices": []any{"d-plug", "d-door"}, "name": "Both"}); !strings.Contains(said, "one at a time") {
		t.Errorf("one name for two devices: %s", said)
	}
	if said := s.CallErr(t, "device_update", map[string]any{"devices": []any{"d-plug"}, "add_labels": []any{"Upstairs"}}); !strings.Contains(said, `"Upstairs"`) {
		t.Errorf("a label that is not there: %s", said)
	}

	// a name given back clears the one its owner gave it
	s.Call(t, "device_update", map[string]any{"devices": []any{"d-plug"}, "reset_name": true})
	if sent := sentTo(k, "config/device_registry/update"); sent[len(sent)-1]["name_by_user"] != nil || len(sent[len(sent)-1]) != 2 {
		t.Errorf("giving the name back sent %v", sent[len(sent)-1])
	}

	// a device of an integration that does not let one go is refused, with every other asked with it
	if said := s.CallErr(t, "device_delete", map[string]any{"devices": []any{"d-door", "Old Bulb"}}); !strings.Contains(said, "the hue integration does not let a device be removed") {
		t.Errorf("removing a bridge's bulb: %s", said)
	}
	if len(k.Sent("config/device_registry/remove")) != 0 {
		t.Error("a device was removed with one that could not be")
	}
	removed := s.Call(t, "device_delete", map[string]any{"devices": []any{"d-door"}})
	if !acctest.IsBool(removed["changed"], true) || acctest.Strs(t, removed["changes"], "changes")[0] != "removed Door Sensor (d-door) and its 2 entities" {
		t.Errorf("removing the door sensor answered %v", removed)
	}
}

func TestEntitiesAreChangedAsTheirSettingsAre(t *testing.T) {
	t.Parallel()

	k := registering(t)
	s := session(t, k.Home)

	// a sensor's unit and decimal places are sent with the settings it has, which are kept
	shown := s.Call(t, "entity_update", map[string]any{"entities": []any{"sensor.door_battery"}, "unit": "suite", "precision": 0, "icon": "mdi:battery", "aliases": []any{"door battery"}})
	sent := sentTo(k, "config/entity_registry/update")
	if len(sent) != 1 {
		t.Fatalf("sent %v", sent)
	}
	if options, ok := sent[0]["options"].(map[string]any); !ok || sent[0]["options_domain"] != "sensor" || !maps.Equal(options, map[string]any{"display_precision": float64(0), "unit_of_measurement": "suite", "suite_kept": "kept"}) {
		t.Errorf("sent %v", sent)
	}
	if row := acctest.Rows(t, shown["entities"], "entities")[0]; row["icon"] != "mdi:battery" || !slices.Equal(acctest.Texts(row["aliases"]), []string{"door battery"}) || !acctest.IsBool(row["voice"], false) {
		t.Errorf("the battery read back as %v", row)
	}

	// hidden from Assist and the dashboards, given another name beside its own, and renamed, then read back by its new entity_id
	moved := s.Call(t, "entity_update", map[string]any{"entities": []any{"switch.kettle"}, "voice": false, "hidden": true, "aliases": []any{"the kettle"}, "entity_id": "switch.kettle_plug"})
	if sent := sentTo(k, "config/entity_registry/update"); fmt.Sprint(sent[len(sent)-1]["aliases"]) != "[<nil> the kettle]" {
		t.Errorf("the aliases were sent as %v, want its own name kept first", sent[len(sent)-1]["aliases"])
	}
	if exposed := sentTo(k, "homeassistant/expose_entity"); len(exposed) != 1 || !acctest.IsBool(exposed[0]["should_expose"], false) || !slices.Equal(acctest.Texts(exposed[0]["assistants"]), []string{"conversation"}) {
		t.Errorf("what Assist sees was sent %v", exposed)
	}
	row := acctest.Rows(t, moved["entities"], "entities")[0]
	if row["entity_id"] != "switch.kettle_plug" || row["hidden_by"] != "user" || !acctest.IsBool(row["voice"], false) || !slices.Equal(acctest.Texts(row["aliases"]), []string{"Kettle Plug Kettle", "the kettle"}) {
		t.Errorf("the kettle read back as %v", row)
	}

	// what cannot be: a unit for a switch, one name for two, a new domain, one with no record
	for _, c := range []struct {
		args map[string]any
		said string
	}{
		{map[string]any{"entities": []any{"binary_sensor.door"}, "unit": "x"}, "binary_sensor.door is not one"},
		{map[string]any{"entities": []any{"switch.kettle_plug", "binary_sensor.door"}, "name": "Both"}, "one at a time"},
		{map[string]any{"entities": []any{"switch.kettle_plug"}, "entity_id": "light.kettle"}, "keeps its domain"},
		{map[string]any{"entities": []any{"sun.sun"}, "icon": "mdi:sun"}, "configuration.yaml"},
		{map[string]any{"entities": []any{"switch.kettle_plug"}}, "nothing was given"},
	} {
		if said := s.CallErr(t, "entity_update", c.args); !strings.Contains(said, c.said) {
			t.Errorf("%v: %s, want %q", c.args, said, c.said)
		}
	}
	if len(k.Sent("config/entity_registry/update")) != 2 {
		t.Error("a refused change was sent")
	}
}

func TestOnlyWhatIsLeftBehindIsRemoved(t *testing.T) {
	t.Parallel()

	k := registering(t)
	s := session(t, k.Home)

	for entity, said := range map[string]string{
		"binary_sensor.door": "still provided by mqtt",
		"sensor.spare_power": "mqtt, which provides it, is running",
	} {
		if got := s.CallErr(t, "entity_delete", map[string]any{"entities": []any{"sensor.left_behind", entity}}); !strings.Contains(got, said) {
			t.Errorf("removing %s: %s", entity, got)
		}
	}
	if len(k.Sent("config/entity_registry/remove")) != 0 {
		t.Error("an entity was removed with one that could not be")
	}

	dry := s.Call(t, "entity_delete", map[string]any{"entities": []any{"sensor.left_behind", "sensor.removed_zigbee"}, "dry_run": true})
	if changes := acctest.Strs(t, dry["changes"], "changes"); len(changes) != 2 || changes[0] != "would have removed sensor.left_behind, left behind by mqtt" || len(k.Sent("config/entity_registry/remove")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}
	s.Call(t, "entity_delete", map[string]any{"entities": []any{"sensor.left_behind", "sensor.removed_zigbee"}})
	if sent := sentTo(k, "config/entity_registry/remove"); len(sent) != 2 || sent[1]["entity_id"] != "sensor.removed_zigbee" {
		t.Errorf("sent %v", sent)
	}
}

func TestADeviceNameSharedIsAskedForWithItsArea(t *testing.T) {
	t.Parallel()

	// a sink plug in the kitchen and one in the attic, and two lamps in the attic
	home := lived(t)
	home.Answer("config/device_registry/list", []map[string]any{
		{"id": "d-plug", "name": "Plug", "name_by_user": "Kettle Plug", "area_id": "kitchen"},
		{"id": "d-sink", "name": "Sink Plug", "area_id": "kitchen"},
		{"id": "d-tap", "name": "Sink Plug", "area_id": "attic"},
		{"id": "d-lamp", "name": "Lamp", "area_id": "attic"},
		{"id": "d-lamp-2", "name": "Lamp", "area_id": "attic"},
	})
	s := session(t, home)

	for asked, id := range map[string]string{"Kettle Plug": "d-plug", "kitchen kettle plug": "d-plug", "Kitchen Sink Plug": "d-sink", "attic sink plug": "d-tap"} {
		if got := s.Call(t, "device_get", map[string]any{"device": asked}); got["id"] != id {
			t.Errorf("%q found %v, want %s", asked, got["id"], id)
		}
	}

	for asked, said := range map[string]string{
		"sink plug":  `2 devices are named "sink plug": ask for one as "Kitchen Sink Plug" or "Attic Sink Plug", with its area in front of its name or by its id`,
		"lamp":       `2 devices are named "lamp": ask for one as "d-lamp" or "d-lamp-2"`,
		"attic lamp": `2 devices are named "attic lamp": ask for one as "d-lamp" or "d-lamp-2"`,
	} {
		if got := s.CallErr(t, "device_get", map[string]any{"device": asked}); !strings.Contains(got, said) {
			t.Errorf("%q was refused with %s, want %s", asked, got, said)
		}
	}
}

func TestIconsAreSuggestedByNameAndKind(t *testing.T) {
	t.Parallel()

	k := registering(t)
	s := session(t, k.Home)

	// an entity's own name and kind are looked for, not its device's
	got := s.Call(t, "icon_suggest", map[string]any{"entity": "sensor.door_battery"})
	suggested := acctest.Rows(t, got["suggestions"], "suggestions")
	if got["default"] != "mdi:battery" || !slices.Equal(acctest.Texts(got["words"]), []string{"battery"}) || len(suggested) != 3 || suggested[0]["icon"] != "mdi:battery" {
		t.Errorf("icons for the door's battery: %v", got)
	}

	// the plainest icon that has all the words comes first, and one known by a word counts as one named by it
	lamps := acctest.Rows(t, s.Call(t, "icon_suggest", map[string]any{"words": "the desk lamp", "limit": 2})["suggestions"], "suggestions")
	if len(lamps) != 2 || lamps[0]["icon"] != "mdi:desk-lamp" || lamps[1]["icon"] != "mdi:desk" {
		t.Errorf("icons for a desk lamp: %v", lamps)
	}
	if warm := acctest.Rows(t, s.Call(t, "icon_suggest", map[string]any{"words": "temperature"})["suggestions"], "suggestions"); warm[0]["icon"] != "mdi:thermometer" {
		t.Errorf("icons for a temperature: %v", warm)
	}

	if said := s.CallErr(t, "icon_suggest", map[string]any{}); !strings.Contains(said, "give the entity") {
		t.Errorf("nothing to look for: %s", said)
	}
	if n := len(k.WebSent(http.MethodGet, "/static/mdi/iconList.json")); n != 1 {
		t.Errorf("the icon list was read %d times, want once", n)
	}
}
