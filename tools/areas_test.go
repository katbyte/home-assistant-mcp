package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// The area, floor, label and zone tools against the stand-in home, with a kitchen on the ground floor, an attic in the loft, two labels and
// two zones of one name.

// sentOnce is the one record a command was sent, read as what it was sent, failing the test unless it was sent just once.
func sentOnce(t *testing.T, home *homeassistanttest.Home, command string) map[string]any {
	t.Helper()

	sent := home.Sent(command)
	if len(sent) != 1 {
		t.Fatalf("%s was sent %d times, want once", command, len(sent))
	}
	out := map[string]any{}
	for name, raw := range sent[0] {
		var value any
		_ = json.Unmarshal(raw, &value)
		out[name] = value
	}

	return out
}

// laidOut is the stand-in home with labels and zones, and answers to what makes and changes them.
func laidOut(t *testing.T) *homeassistanttest.Home {
	t.Helper()

	home := lived(t)
	home.Answer("config/area_registry/list", []map[string]any{
		{"area_id": "kitchen", "name": "Kitchen", "floor_id": "ground", "icon": "mdi:stove", "aliases": []string{"galley"}, "labels": []string{"noisy"}, "temperature_entity_id": "sensor.kitchen_temperature"},
		{"area_id": "attic", "name": "Attic", "floor_id": "loft"},
	})
	home.Answer("config/label_registry/list", []map[string]any{{"label_id": "noisy", "name": "Noisy", "color": "red"}, {"label_id": "outside", "name": "Outside"}})
	home.Answer("zone/list", []map[string]any{
		{"id": "work", "name": "Work", "latitude": 1.5, "longitude": 2.5, "radius": 100, "passive": false},
		{"id": "school_1", "name": "School", "latitude": 3.5, "longitude": 4.5, "radius": 50, "passive": false},
		{"id": "school_2", "name": "School", "latitude": 5.5, "longitude": 6.5, "radius": 50, "passive": false},
	})
	home.Handle("get_states", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		return []map[string]any{
			{"entity_id": "sensor.kitchen_temperature", "state": "19", "attributes": map[string]any{"device_class": "temperature", "unit_of_measurement": "°C"}},
			{"entity_id": "sensor.kitchen_humidity", "state": "55", "attributes": map[string]any{"device_class": "humidity", "unit_of_measurement": "%"}},
		}, nil
	})
	home.Answer("config/area_registry/create", map[string]any{"area_id": "den", "name": "Den", "floor_id": "ground"})
	home.Answer("config/area_registry/update", map[string]any{"area_id": "kitchen", "name": "Galley"})
	home.Answer("config/area_registry/delete", "success")
	home.Answer("config/floor_registry/delete", nil)
	home.Answer("config/label_registry/update", map[string]any{"label_id": "noisy", "name": "Noisy"})
	home.Answer("config/label_registry/delete", "success")
	home.Answer("zone/update", map[string]any{"id": "work", "name": "Work", "latitude": 1.6, "longitude": 2.6, "radius": 100})

	return home
}

func TestAreasAreMadeChangedAndRemoved(t *testing.T) {
	t.Parallel()

	home := laidOut(t)
	s := session(t, home)

	// what Home Assistant would refuse is refused before anything is sent: a name taken but for case and spaces, a sensor of another kind
	for _, c := range []struct {
		args map[string]any
		said string
	}{
		{map[string]any{"name": "kit chen"}, `the area kitchen is already named "Kitchen"`},
		{map[string]any{"name": "Den", "temperature": "sensor.kitchen_humidity"}, "not a temperature sensor"},
		{map[string]any{"name": "Den", "floor": "Basement"}, "floor_list lists them"},
	} {
		if said := s.CallErr(t, "area_create", c.args); !strings.Contains(said, c.said) {
			t.Errorf("%v: %s, want %q", c.args, said, c.said)
		}
	}

	if dry := s.Call(t, "area_create", map[string]any{"name": "Den", "dry_run": true}); !acctest.IsBool(dry["changed"], true) || dry["area"] != nil || len(home.Sent("config/area_registry/create")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}
	made := s.Call(t, "area_create", map[string]any{"name": " Den ", "floor": "Ground", "labels": []any{"Outside"}, "aliases": []any{"snug", " snug", ""}, "humidity": "sensor.kitchen_humidity"})
	sent := sentOnce(t, home, "config/area_registry/create")
	if sent["name"] != "Den" || sent["floor_id"] != "ground" || !slices.Equal(acctest.Texts(sent["labels"]), []string{"outside"}) || !slices.Equal(acctest.Texts(sent["aliases"]), []string{"snug"}) || sent["humidity_entity_id"] != "sensor.kitchen_humidity" {
		t.Errorf("making the den sent %v", sent)
	}
	if area := acctest.Object(t, made["area"], "area"); area["area_id"] != "den" || area["floor"] != "Ground" {
		t.Errorf("making the den answered %v", made)
	}

	// only what changes is sent, and none clears
	changed := s.Call(t, "area_update", map[string]any{"area": "kitchen", "name": "Galley", "floor": "none", "reset_icon": true, "aliases": []any{}, "remove_labels": []any{"noisy"}, "temperature": "none", "humidity": "sensor.kitchen_humidity"})
	sent = sentOnce(t, home, "config/area_registry/update")
	for _, cleared := range []string{"floor_id", "icon", "temperature_entity_id"} {
		if v, ok := sent[cleared]; !ok || v != nil {
			t.Errorf("%s was sent as %v, want null", cleared, v)
		}
	}
	if sent["name"] != "Galley" || len(acctest.Texts(sent["aliases"])) != 0 || sent["aliases"] == nil || len(acctest.Texts(sent["labels"])) != 0 || sent["humidity_entity_id"] != "sensor.kitchen_humidity" {
		t.Errorf("changing the kitchen sent %v", sent)
	}
	if acctest.Strs(t, changed["changes"], "changes")[0] != `Kitchen: renamed it "Galley", took it off its floor, took its icon away, gave it the aliases none, took the labels noisy off, has no sensor say its temperature, has sensor.kitchen_humidity say its humidity` {
		t.Errorf("changing the kitchen answered %v", changed)
	}
	if same := s.Call(t, "area_update", map[string]any{"area": "Attic", "floor": "loft"}); !acctest.IsBool(same["changed"], false) || len(home.Sent("config/area_registry/update")) != 1 {
		t.Errorf("changing the attic to what it is answered %v", same)
	}
	if said := s.CallErr(t, "area_update", map[string]any{"area": "Attic"}); !strings.Contains(said, "nothing was given") {
		t.Errorf("changing nothing: %s", said)
	}

	removed := s.Call(t, "area_delete", map[string]any{"areas": []any{"Kitchen", "kitchen"}})
	if changes := acctest.Strs(t, removed["changes"], "changes"); len(changes) != 1 || changes[0] != "removed the area Kitchen and left 1 device and 0 entities in no area" {
		t.Errorf("removing the kitchen answered %v", removed)
	}
}

func TestFloorsAreListedLowestFirstAndRemoved(t *testing.T) {
	t.Parallel()

	home := laidOut(t)
	s := session(t, home)

	floors := acctest.Rows(t, s.Call(t, "floor_list", nil)["floors"], "floors")
	if len(floors) != 2 || floors[0]["name"] != "Ground" || acctest.Num(t, floors[0]["areas"], "areas") != 1 || floors[1]["name"] != "Loft" || floors[1]["level"] != nil {
		t.Errorf("the floors are listed as %v", floors)
	}

	if said := s.CallErr(t, "floor_update", map[string]any{"floor": "Ground", "name": "loft"}); !strings.Contains(said, "already named") {
		t.Errorf("a floor renamed as another: %s", said)
	}
	removed := s.Call(t, "floor_delete", map[string]any{"floors": []any{"loft"}})
	if acctest.Strs(t, removed["changes"], "changes")[0] != "removed the floor Loft and left 1 area on no floor" || sentOnce(t, home, "config/floor_registry/delete")["floor_id"] != "loft" {
		t.Errorf("removing the loft answered %v", removed)
	}
}

func TestLabelsAreColoredClearedAndTakenOffEverything(t *testing.T) {
	t.Parallel()

	home := laidOut(t)
	s := session(t, home)

	labels := acctest.Rows(t, s.Call(t, "label_list", nil)["labels"], "labels")
	if len(labels) != 2 || labels[0]["name"] != "Noisy" || acctest.Num(t, labels[0]["areas"], "areas") != 1 {
		t.Errorf("the labels are listed as %v", labels)
	}

	if said := s.CallErr(t, "label_create", map[string]any{"name": "Shiny", "color": "gold"}); !strings.Contains(said, "a label cannot be \"gold\"") {
		t.Errorf("a color there is not: %s", said)
	}
	s.Call(t, "label_update", map[string]any{"label": "noisy", "color": "none", "description": "loud things"})
	if sent := sentOnce(t, home, "config/label_registry/update"); sent["color"] != nil || sent["description"] != "loud things" || len(sent) != 3 {
		t.Errorf("changing the label sent %v, want its color cleared and nothing sent for its icon", sent)
	}

	removed := s.Call(t, "label_delete", map[string]any{"labels": []any{"Noisy"}})
	if acctest.Strs(t, removed["changes"], "changes")[0] != "removed the label Noisy, which was on 0 devices, 0 entities and 1 area" {
		t.Errorf("removing the label answered %v", removed)
	}
}

func TestZonesAreListedWithoutWhereTheyAre(t *testing.T) {
	t.Parallel()

	home := laidOut(t)
	s := session(t, home)

	for _, z := range acctest.Rows(t, s.Call(t, "zone_list", nil)["zones"], "zones") {
		if _, ok := z["latitude"]; ok {
			t.Errorf("a zone is listed with where it is: %v", z)
		}
	}

	// two of one name are asked for by id
	if said := s.CallErr(t, "zone_update", map[string]any{"zone": "School", "radius": 80}); !strings.Contains(said, "school_1 or school_2") {
		t.Errorf("a name two zones have: %s", said)
	}
	if said := s.CallErr(t, "zone_create", map[string]any{"name": "Gym", "latitude": 1}); !strings.Contains(said, "longitude") {
		t.Errorf("a zone with no longitude: %s", said)
	}

	moved := s.Call(t, "zone_update", map[string]any{"zone": "work", "latitude": 1.6, "longitude": 2.6})
	if acctest.Strs(t, moved["changes"], "changes")[0] != "Work: moved it" || strings.Contains(strings.Join(acctest.Strs(t, moved["changes"], "changes"), " "), "1.6") {
		t.Errorf("moving the zone answered %v", moved)
	}
	if sent := sentOnce(t, home, "zone/update"); sent["latitude"] != 1.6 || sent["longitude"] != 2.6 || sent["zone_id"] != "work" {
		t.Errorf("moving the zone sent %v", sent)
	}
}
