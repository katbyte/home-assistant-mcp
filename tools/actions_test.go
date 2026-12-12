package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// acting is the stand-in's home with things to act on: the kettle's switch and a hall light in the kitchen on the ground floor, a porch light
// labelled outside, and a lock that cannot open itself. Running an action that turns things on or off sets what its target reaches.
type acting struct {
	*homeassistanttest.Home
	mu     sync.Mutex
	states []map[string]any
}

// reaches is what a target reaches, as Home Assistant would work it out for the acting home.
func reaches(raw json.RawMessage) []string {
	var target map[string][]string
	_ = json.Unmarshal(raw, &target)

	by := map[string][]string{"area_id:kitchen": {"switch.kettle", "light.hall", "light.cellar"}, "floor_id:ground": {"switch.kettle", "light.hall", "light.cellar"}, "label_id:outside": {"light.porch"}, "device_id:d-plug": {"switch.kettle"}}
	out := slices.Clone(target["entity_id"])
	for kind, ids := range target {
		for _, id := range ids {
			out = append(out, by[kind+":"+id]...)
		}
	}
	slices.Sort(out)

	return slices.Compact(out)
}

func newActing(t *testing.T) *acting {
	t.Helper()

	a := &acting{Home: lived(t)}
	a.states = []map[string]any{
		{"entity_id": "switch.kettle", "state": "on", "attributes": map[string]any{"friendly_name": "Kettle Plug Kettle"}},
		{"entity_id": "light.hall", "state": "off", "attributes": map[string]any{"friendly_name": "Hall", "supported_features": 32}},
		{"entity_id": "light.porch", "state": "off", "attributes": map[string]any{"friendly_name": "Porch"}},
		{"entity_id": "lock.front", "state": "locked", "attributes": map[string]any{"friendly_name": "Front Door", "supported_features": 0}},
		{"entity_id": "light.cellar", "state": "unavailable", "attributes": map[string]any{"friendly_name": "Cellar"}},
	}
	a.Answer("config/entity_registry/list", []map[string]any{
		{"entity_id": "switch.kettle", "device_id": "d-plug", "platform": "mqtt", "config_entry_id": "e-mqtt", "original_name": "Kettle", "unique_id": "u1"},
		{"entity_id": "light.hall", "area_id": "kitchen", "platform": "hue", "config_entry_id": "e-hue", "unique_id": "u2"},
		{"entity_id": "light.porch", "platform": "hue", "config_entry_id": "e-hue", "labels": []string{"outside"}, "unique_id": "u3"},
		{"entity_id": "lock.front", "platform": "mqtt", "config_entry_id": "e-mqtt", "unique_id": "u4"},
		{"entity_id": "light.cellar", "area_id": "kitchen", "platform": "hue", "config_entry_id": "e-hue", "unique_id": "u5"},
	})
	a.Answer("config/label_registry/list", []map[string]any{{"label_id": "outside", "name": "Outside"}})
	a.Handle("get_states", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		a.mu.Lock()
		defer a.mu.Unlock()

		return slices.Clone(a.states), nil
	})

	number := map[string]any{"number": map[string]any{"min": 0, "max": 100}}
	a.Answer("get_services", map[string]any{
		"light": map[string]any{
			"turn_on":  map[string]any{"fields": map[string]any{"brightness_pct": map[string]any{"selector": number, "example": 50}, "advanced_fields": map[string]any{"collapsed": true, "fields": map[string]any{"transition": map[string]any{"selector": number}}}}, "target": map[string]any{"entity": []any{map[string]any{"domain": []string{"light"}}}}},
			"turn_off": map[string]any{"fields": map[string]any{}, "target": map[string]any{"entity": []any{map[string]any{"domain": []string{"light"}}}}},
		},
		"homeassistant": map[string]any{"turn_on": map[string]any{"fields": map[string]any{}, "target": map[string]any{}}, "turn_off": map[string]any{"fields": map[string]any{}, "target": map[string]any{}}, "stop": map[string]any{"fields": map[string]any{}}},
		"input_number":  map[string]any{"set_value": map[string]any{"fields": map[string]any{"value": map[string]any{"required": true, "selector": number}}, "target": map[string]any{"entity": []any{map[string]any{"domain": []string{"input_number"}}}}}},
		"notify":        map[string]any{"persistent_notification": map[string]any{"fields": map[string]any{"message": map[string]any{"required": true, "selector": map[string]any{"text": nil}}}}},
		"lock":          map[string]any{"open": map[string]any{"fields": map[string]any{}, "target": map[string]any{"entity": []any{map[string]any{"domain": []string{"lock"}, "supported_features": []int{1}}}}}},
		"weather":       map[string]any{"get_forecasts": map[string]any{"fields": map[string]any{"type": map[string]any{"required": true}}, "target": map[string]any{"entity": []any{map[string]any{"domain": []string{"weather"}}}}, "response": map[string]any{"optional": false}}},
		"script":        map[string]any{"bedtime": map[string]any{"fields": map[string]any{}, "response": map[string]any{"optional": true}}},
	})
	a.Answer("frontend/get_translations", map[string]any{"resources": map[string]any{
		"component.light.services.turn_on.name":                       "Turn on",
		"component.light.services.turn_on.description":                "Turns on one or more lights.",
		"component.light.services.turn_on.fields.brightness_pct.name": "Brightness",
		"component.weather.services.get_forecasts.name":               "Get forecasts",
	}})
	a.Handle("extract_from_target", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		return map[string]any{"referenced_entities": reaches(sent["target"]), "referenced_devices": []string{}, "referenced_areas": []string{}, "missing_devices": []string{}, "missing_areas": []string{}, "missing_floors": []string{}, "missing_labels": []string{}}, nil
	})
	a.Handle("call_service", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		var domain, service string
		_ = json.Unmarshal(sent["domain"], &domain)
		_ = json.Unmarshal(sent["service"], &service)

		a.mu.Lock()
		defer a.mu.Unlock()
		if to, turning := strings.CutPrefix(service, "turn_"); turning {
			for _, entity := range reaches(sent["target"]) {
				for _, s := range a.states {
					if s["entity_id"] == entity && s["state"] != "unavailable" && (domain == "homeassistant" || strings.HasPrefix(entity, domain+".")) {
						s["state"] = to
					}
				}
			}
		}
		if service == "bedtime" {
			return map[string]any{"context": map[string]any{"id": "c1"}, "response": map[string]any{"slept": 8}}, nil
		}

		return map[string]any{"context": map[string]any{"id": "c1"}}, nil
	})

	return a
}

func TestActionsAreListedWithWhatTheyTake(t *testing.T) {
	t.Parallel()

	s := session(t, newActing(t).Home)

	lights := s.Call(t, "service_list", map[string]any{"domain": "light"})
	rows := acctest.Rows(t, lights["actions"], "actions")
	if len(rows) != 2 || rows[0]["action"] != "light.turn_off" || rows[1]["action"] != "light.turn_on" {
		t.Fatalf("the lights' actions are %v", rows)
	}
	on := rows[1]
	if on["name"] != "Turn on" || on["description"] != "Turns on one or more lights." || !slices.Equal(acctest.Texts(on["target"]), []string{"light"}) {
		t.Errorf("light.turn_on is listed as %v", on)
	}
	fields := acctest.Rows(t, on["fields"], "fields")
	if len(fields) != 2 || fields[0]["name"] != "brightness_pct" || fields[0]["label"] != "Brightness" || fields[0]["kind"] != "number" || acctest.Num(t, fields[0]["example"], "example") != 50 || fields[1]["name"] != "transition" {
		t.Errorf("light.turn_on's fields, the folded one among them, are %v", fields)
	}

	found := acctest.Rows(t, s.Call(t, "service_list", map[string]any{"query": "forecast"})["actions"], "actions")
	if len(found) != 1 || found[0]["action"] != "weather.get_forecasts" || !acctest.IsBool(found[0]["answers"], true) || !acctest.IsBool(acctest.Rows(t, found[0]["fields"], "fields")[0]["required"], true) {
		t.Errorf("looking for forecasts found %v", found)
	}

	for _, row := range acctest.Rows(t, s.Call(t, "service_list", nil)["actions"], "actions") {
		switch row["action"] {
		case "homeassistant.turn_off":
			if !slices.Equal(acctest.Texts(row["target"]), []string{"any"}) {
				t.Errorf("an action that acts on any entity says %v", row["target"])
			}
		case "notify.persistent_notification":
			if row["target"] != nil {
				t.Errorf("an action that takes no target says %v", row["target"])
			}
		}
	}
}

func TestAnActionIsCheckedThenRunOnWhatItsTargetReaches(t *testing.T) {
	t.Parallel()

	home := newActing(t)
	s := session(t, home.Home)

	for args, want := range map[string]string{
		`{"action": "turn_on"}`:            `an action is named by its domain and its name, as light.turn_on, not "turn_on"`,
		`{"action": "light.flash"}`:        "there is no action light.flash: service_list lists them",
		`{"action": "homeassistant.stop"}`: "homeassistant.stop is not run: nothing here could start Home Assistant again",
		`{"action": "input_number.set_value", "target": {"entities": ["light.hall"]}}`:                              "input_number.set_value needs value in its data",
		`{"action": "notify.persistent_notification", "data": {"message": "hi"}, "target": {"areas": ["Kitchen"]}}`: "notify.persistent_notification takes no target",
		`{"action": "light.turn_on", "target": {"entities": ["light.gone"]}}`:                                       "there is no entity light.gone: entity_list finds one",
		`{"action": "light.turn_on", "target": {"floors": ["Roof"]}}`:                                               `no floor has the id or the name "Roof": floor_list lists them`,
		`{"action": "lock.open", "target": {"entities": ["lock.front"]}}`:                                           "the target reaches nothing lock.open acts on that is available now, so it was not run",
		`{"action": "light.turn_on", "target": {"devices": ["Kettle Plug"]}}`:                                       "the target reaches nothing light.turn_on acts on that is available now, so it was not run",
	} {
		var in map[string]any
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			t.Fatal(err)
		}
		if said := s.CallErr(t, "service_call", in); !strings.Contains(said, want) {
			t.Errorf("%s was refused with %q, want %q", args, said, want)
		}
	}
	if sent := home.Sent("call_service"); len(sent) != 0 {
		t.Fatalf("an action refused was run: %v", sent)
	}

	// the light in the kitchen that can be reached, and not the kettle's switch there, which is no light
	kitchen := map[string]any{"action": "light.turn_on", "target": map[string]any{"areas": []string{"Kitchen"}}, "data": map[string]any{"brightness_pct": 50}}
	dry := s.Call(t, "service_call", union(kitchen, map[string]any{"dry_run": true}))
	if acted := acctest.Rows(t, dry["acts_on"], "acts_on"); changesSaid(t, dry) != "would have run light.turn_on on light.hall" || len(acted) != 1 || acted[0]["name"] != "Hall" || acted[0]["state"] != "off" || len(home.Sent("call_service")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}
	if asked := sentLast(t, home.Home, "extract_from_target"); !acctest.IsBool(asked["expand_group"], true) || !slices.Equal(acctest.Texts(objectOf(asked["target"])["area_id"]), []string{"kitchen"}) {
		t.Errorf("asked what the target reaches with %v", asked)
	}

	lit := s.Call(t, "service_call", kitchen)
	if acted := acctest.Rows(t, lit["acts_on"], "acts_on"); changesSaid(t, lit) != "ran light.turn_on on light.hall" || acted[0]["state"] != "on" {
		t.Errorf("turning the kitchen's light on answered %v", lit)
	}
	sent := sentLast(t, home.Home, "call_service")
	if target := objectOf(sent["target"]); len(target) != 1 || !slices.Equal(acctest.Texts(target["area_id"]), []string{"kitchen"}) || acctest.Num(t, objectOf(sent["service_data"])["brightness_pct"], "brightness_pct") != 50 || sent["return_response"] != nil {
		t.Errorf("sent %v", sent)
	}

	// a floor and a label together, for an action that acts on anything
	off := s.Call(t, "service_call", map[string]any{"action": "homeassistant.turn_off", "target": map[string]any{"floors": []string{"Ground"}, "labels": []string{"Outside"}}})
	if changesSaid(t, off) != "ran homeassistant.turn_off on light.hall, light.porch and switch.kettle" {
		t.Errorf("turning off the ground floor and outside answered %v", off)
	}
	for _, row := range acctest.Rows(t, off["acts_on"], "acts_on") {
		if row["state"] != "off" {
			t.Errorf("%s is %v after it was turned off", row["entity_id"], row["state"])
		}
	}
	if target := objectOf(sentLast(t, home.Home, "call_service")["target"]); !slices.Equal(acctest.Texts(target["floor_id"]), []string{"ground"}) || !slices.Equal(acctest.Texts(target["label_id"]), []string{"outside"}) {
		t.Errorf("sent the target %v", target)
	}

	on := s.Call(t, "service_call", map[string]any{"action": "homeassistant.turn_on", "target": map[string]any{"devices": []string{"Kettle Plug"}}})
	if acted := acctest.Rows(t, on["acts_on"], "acts_on"); changesSaid(t, on) != "ran homeassistant.turn_on on switch.kettle" || acted[0]["state"] != "on" || !slices.Equal(acctest.Texts(objectOf(sentLast(t, home.Home, "call_service")["target"])["device_id"]), []string{"d-plug"}) {
		t.Errorf("turning the kettle's plug on answered %v", on)
	}

	// one that acts on a target given none is run with a note, since Home Assistant would do nothing
	if bare := s.Call(t, "service_call", map[string]any{"action": "light.turn_off", "dry_run": true}); !strings.Contains(acctest.Str(bare["note"]), "no target was given") {
		t.Errorf("an action given no target answered %v", bare)
	}
	if old := s.Call(t, "service_call", map[string]any{"action": "light.turn_off", "data": map[string]any{"entity_id": "all"}, "dry_run": true}); old["note"] != nil {
		t.Errorf("an action given its target in its data answered %v", old)
	}

	// an action with no target, and one that answers
	if told := s.Call(t, "service_call", map[string]any{"action": "notify.persistent_notification", "data": map[string]any{"message": "hi"}}); changesSaid(t, told) != "ran notify.persistent_notification" || len(acctest.Rows(t, told["acts_on"], "acts_on")) != 0 || sentLast(t, home.Home, "call_service")["target"] != nil {
		t.Errorf("a notification answered %v", told)
	}
	slept := s.Call(t, "service_call", map[string]any{"action": "script.bedtime"})
	if response := objectOf(slept["response"]); acctest.Num(t, response["slept"], "slept") != 8 || !acctest.IsBool(sentLast(t, home.Home, "call_service")["return_response"], true) {
		t.Errorf("a script that answers answered %v", slept)
	}
}
