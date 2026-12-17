package tools

import (
	"cmp"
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

// The automation, script, scene and blueprint tools against a stand-in that keeps them as Home Assistant does.

// keeper is a stand-in that keeps automations, scripts and scenes as Home Assistant does: each kind in a file the web API reads and writes by
// key, run as entities whose states are made from what the files hold. A porch light is there for them to act on.
type keeper struct {
	*homeassistanttest.Home

	mu    sync.Mutex
	files map[string]map[string]map[string]any
	// made is the entity_id each was first run as, by kind and key: renamed, it keeps it, as the entity registry does
	made  map[string]string
	porch map[string]any
	runs  map[string][]map[string]any
}

// slugged is a name as Home Assistant makes an entity_id of it.
func slugged(name string) string { return strings.ReplaceAll(strings.ToLower(name), " ", "_") }

// keeping is a keeper with nothing saved yet and the porch light off.
func keeping(t *testing.T) *keeper {
	t.Helper()

	k := &keeper{Home: lived(t), files: map[string]map[string]map[string]any{"automation": {}, "script": {}, "scene": {}}, made: map[string]string{}, porch: map[string]any{"state": "off"}, runs: map[string][]map[string]any{}}
	k.Handle("get_states", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) { return k.states(), nil })
	k.Answer("get_services", map[string]any{"light": map[string]any{"turn_on": map[string]any{}, "turn_off": map[string]any{}}, "scene": map[string]any{"apply": map[string]any{}, "turn_on": map[string]any{}}, "automation": map[string]any{"trigger": map[string]any{}, "turn_on": map[string]any{}, "turn_off": map[string]any{}}})
	k.Handle("validate_config", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		out := map[string]any{}
		for _, part := range []string{"triggers", "conditions", "actions"} {
			raw, ok := fields[part]
			if !ok || string(raw) == "null" {
				continue
			}
			out[part] = map[string]any{"valid": true, "error": nil}
			if strings.Contains(string(raw), "bogus") {
				out[part] = map[string]any{"valid": false, "error": "extra keys not allowed @ data['bogus']"}
			}
		}

		return out, nil
	})
	k.Handle("slugify", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		var text string
		_ = json.Unmarshal(fields["text"], &text)

		return map[string]any{"slug": slugged(text)}, nil
	})
	k.Handle("call_service", k.call)
	k.Handle("trace/list", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		var domain, item string
		_ = json.Unmarshal(fields["domain"], &domain)
		_ = json.Unmarshal(fields["item_id"], &item)
		k.mu.Lock()
		defer k.mu.Unlock()

		return append([]map[string]any{}, k.runs[domain+"."+item]...), nil
	})

	for kind := range k.files {
		base := "/api/config/" + kind + "/config/"
		k.WebHandleUnder(http.MethodGet, base, func(key string, _ json.RawMessage) (int, any) {
			k.mu.Lock()
			defer k.mu.Unlock()

			if config, ok := k.files[kind][key]; ok {
				return http.StatusOK, config
			}

			return http.StatusNotFound, map[string]any{"message": "Resource not found"}
		})
		k.WebHandleUnder(http.MethodPost, base, func(key string, body json.RawMessage) (int, any) {
			var config map[string]any
			if err := json.Unmarshal(body, &config); err != nil {
				return http.StatusBadRequest, map[string]any{"message": "Invalid JSON specified."}
			}
			if _, ok := config["suite_refused"]; ok {
				return http.StatusBadRequest, map[string]any{"message": "Message malformed: extra keys not allowed @ data['suite_refused']"}
			}
			k.mu.Lock()
			defer k.mu.Unlock()

			k.files[kind][key] = config

			return http.StatusOK, map[string]any{"result": "ok"}
		})
		k.WebHandleUnder(http.MethodDelete, base, func(key string, _ json.RawMessage) (int, any) {
			k.mu.Lock()
			defer k.mu.Unlock()

			if _, ok := k.files[kind][key]; !ok {
				return http.StatusNotFound, map[string]any{"message": "Resource not found"}
			}
			delete(k.files[kind], key)

			return http.StatusOK, map[string]any{"result": "ok"}
		})
	}

	return k
}

// entityOf is the entity_id a thing saved runs as: what it was first run as, or one made from its name. The caller holds the lock.
func (k *keeper) entityOf(kind, key string) string {
	if id, ok := k.made[kind+" "+key]; ok {
		return id
	}

	id := kind + "." + key
	if kind != "script" {
		id = kind + "." + slugged(text(cmp.Or(k.files[kind][key]["alias"], k.files[kind][key]["name"])))
	}
	k.made[kind+" "+key] = id

	return id
}

// states is the porch light and an entity for each thing saved.
func (k *keeper) states() []map[string]any {
	k.mu.Lock()
	defer k.mu.Unlock()

	porch := map[string]any{"friendly_name": "Porch", "supported_color_modes": []string{"brightness"}}
	for name, value := range k.porch {
		if name != "state" {
			porch[name] = value
		}
	}
	out := make([]map[string]any, 0, 1+len(k.files["automation"])+len(k.files["script"])+len(k.files["scene"]))
	out = append(out, map[string]any{"entity_id": "light.porch", "state": k.porch["state"], "attributes": porch})

	for key, config := range k.files["automation"] {
		alias := text(config["alias"])
		out = append(out, map[string]any{"entity_id": k.entityOf("automation", key), "state": "on", "attributes": map[string]any{"id": key, "friendly_name": alias, "last_triggered": nil, "current": 0}})
	}
	for key, config := range k.files["script"] {
		out = append(out, map[string]any{"entity_id": k.entityOf("script", key), "state": "off", "attributes": map[string]any{"friendly_name": text(config["alias"]), "last_triggered": nil}})
	}
	for key, config := range k.files["scene"] {
		var set []string
		if entities, ok := config["entities"].(map[string]any); ok {
			set = slices.Sorted(maps.Keys(entities))
		}
		out = append(out, map[string]any{"entity_id": k.entityOf("scene", key), "state": "unknown", "attributes": map[string]any{"id": key, "friendly_name": text(config["name"]), "entity_id": set}})
	}

	return out
}

// set sets the porch light as a scene's entities say, as a bare state or a record of state and attributes.
func (k *keeper) set(entities any) {
	k.mu.Lock()
	defer k.mu.Unlock()

	set, ok := entities.(map[string]any)
	if !ok {
		return
	}
	switch porch := set["light.porch"].(type) {
	case string:
		k.porch = map[string]any{"state": porch}
	case map[string]any:
		k.porch = maps.Clone(porch)
	}
}

// call does what an action does to the stand-in: a scene sets the porch light, and a script or an automation runs, keeping a run.
func (k *keeper) call(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
	var call struct {
		Domain      string         `json:"domain"`
		Service     string         `json:"service"`
		ServiceData map[string]any `json:"service_data"`
		Target      struct {
			EntityID any `json:"entity_id"`
		} `json:"target"`
	}
	raw, _ := json.Marshal(fields)
	_ = json.Unmarshal(raw, &call)

	var response any
	switch call.Domain + "." + call.Service {
	case "scene.apply":
		k.set(call.ServiceData["entities"])
	case "scene.turn_on":
		k.mu.Lock()
		var entities any
		for key, config := range k.files["scene"] {
			if k.entityOf("scene", key) == text(call.Target.EntityID) {
				entities = config["entities"]
			}
		}
		k.mu.Unlock()
		k.set(entities)
	case "automation.trigger":
		k.ran("automation", text(call.Target.EntityID))
	default:
		if call.Domain != "script" {
			break
		}
		k.mu.Lock()
		_, ok := k.files["script"][call.Service]
		k.mu.Unlock()
		if !ok {
			return nil, &homeassistanttest.Refusal{Code: "not_found", Message: "Service script." + call.Service + " not found."}
		}
		k.ran("script", "script."+call.Service)
		if given, ok := call.ServiceData["given"].(float64); ok {
			response = map[string]any{"doubled": given * 2}
		}
	}

	return map[string]any{"context": map[string]any{"id": "c-1", "parent_id": nil, "user_id": nil}, "response": response}, nil
}

// ran keeps a finished run of the automation or script an entity is.
func (k *keeper) ran(domain, entity string) {
	k.mu.Lock()
	defer k.mu.Unlock()

	key := strings.TrimPrefix(entity, domain+".")
	if domain == "automation" {
		for id := range k.files["automation"] {
			if k.entityOf("automation", id) == entity {
				key = id
			}
		}
	}
	runs := k.runs[domain+"."+key]
	run := map[string]any{"run_id": fmt.Sprintf("run-%d", len(runs)+1), "domain": domain, "item_id": key, "state": "stopped", "script_execution": "finished", "last_step": "sequence/0", "timestamp": map[string]any{"start": "2026-12-11T10:00:00+00:00", "finish": "2026-12-11T10:00:01+00:00"}}
	k.runs[domain+"."+key] = append(runs, run)
}

// held is what the stand-in's file of a kind holds under a key, nil for nothing.
func (k *keeper) held(kind, key string) map[string]any {
	k.mu.Lock()
	defer k.mu.Unlock()

	return k.files[kind][key]
}

// keys is every key the stand-in's file of a kind holds.
func (k *keeper) keys(kind string) []string {
	k.mu.Lock()
	defer k.mu.Unlock()

	return slices.Sorted(maps.Keys(k.files[kind]))
}

// porchLight is the action every config here takes.
var porchLight = map[string]any{"action": "light.turn_on", "target": map[string]any{"entity_id": "light.porch"}}

func TestAScriptIsMadeRunChangedAndRemoved(t *testing.T) {
	t.Parallel()

	k := keeping(t)
	s := session(t, k.Home)
	config := map[string]any{"alias": "Porch On", "fields": map[string]any{"given": map[string]any{"description": "a number"}}, "sequence": []any{
		porchLight,
		map[string]any{"variables": map[string]any{"answer": map[string]any{"doubled": "{{ given * 2 }}"}}},
		map[string]any{"stop": "done", "response_variable": "answer"},
	}}

	// the id is made from its alias as Home Assistant makes one, and a script is saved without an id inside it
	made := s.Call(t, "script_save", map[string]any{"config": config})
	if made["entity_id"] != "script.porch_on" || made["state"] != "off" || !slices.Equal(acctest.Strs(t, made["changes"], "changes"), []string{"made the script Porch On"}) {
		t.Errorf("script_save made %v", made)
	}
	if held := k.held("script", "porch_on"); held == nil || held["id"] != nil || held["alias"] != "Porch On" {
		t.Errorf("the file holds %v under porch_on", held)
	}
	if said := s.CallErr(t, "script_save", map[string]any{"config": config}); !strings.Contains(said, "script.porch_on is there already") {
		t.Errorf("saving a second script under one id: %s", said)
	}

	got := s.Call(t, "script_get", map[string]any{"script": "porch_on"})
	if !acctest.IsBool(got["editable"], true) || acctest.Object(t, got["fields"], "fields")["given"] == nil || len(acctest.RowsOfAny(acctest.Object(t, got["config"], "config")["sequence"])) != 3 {
		t.Errorf("script_get: %v", got)
	}

	// what it answered, and the run it made
	ran := s.Call(t, "script_run", map[string]any{"script": "script.porch_on", "variables": map[string]any{"given": 21}})
	if acctest.DecimalOr0(acctest.Object(t, ran["response"], "response")["doubled"]) != 42 || acctest.Object(t, ran["run"], "run")["outcome"] != "finished" {
		t.Errorf("script_run: %v", ran)
	}

	changed := s.Call(t, "script_save", map[string]any{"script": "porch_on", "config": map[string]any{"alias": "Porch On", "mode": "queued", "sequence": []any{porchLight}}})
	if !slices.Equal(acctest.Strs(t, changed["changes"], "changes"), []string{"changed the fields, mode and sequence of script.porch_on"}) || k.held("script", "porch_on")["mode"] != "queued" {
		t.Errorf("changing the script: %v", changed)
	}

	removed := s.Call(t, "script_delete", map[string]any{"scripts": []string{"porch_on"}})
	if !acctest.IsBool(removed["changed"], true) || len(k.keys("script")) != 0 {
		t.Errorf("script_delete answered %v and left %v", removed, k.keys("script"))
	}
}

// A device's trigger, condition or action names its entity by the id Home Assistant keeps for it, not its entity_id: one that is there is
// not warned of, and one that is disabled is warned of by its entity_id.
func TestAnEntityNamedByItsKeptIDIsFound(t *testing.T) {
	t.Parallel()

	k := keeping(t)
	k.Answer("config/entity_registry/list", []map[string]any{
		{"id": "5043668549e6d009fe662492808f40ff", "entity_id": "switch.kettle", "device_id": "d-plug", "platform": "mqtt", "config_entry_id": "e-mqtt", "unique_id": "u1"},
		{"id": "9b1c0f2e7d4a4c8e8f3a6b5d2e1c0a9f", "entity_id": "sensor.spare_power", "device_id": "d-off", "platform": "mqtt", "config_entry_id": "e-mqtt", "disabled_by": "device", "unique_id": "u5"},
	})

	actions := []any{
		map[string]any{"device_id": "d-plug", "domain": "switch", "entity_id": "5043668549e6d009fe662492808f40ff", "type": "turn_off"},
		map[string]any{"condition": "device", "device_id": "d-off", "domain": "sensor", "entity_id": "9b1c0f2e7d4a4c8e8f3a6b5d2e1c0a9f", "type": "is_power", "above": 1},
	}
	config := map[string]any{"alias": "Kettle Off", "triggers": []any{map[string]any{"trigger": "event", "event_type": "go"}}, "actions": actions}
	got := session(t, k.Home).Call(t, "automation_check", map[string]any{"config": config})

	warnings := acctest.Rows(t, got["warnings"], "warnings")
	warned := make([]string, 0, len(warnings))
	for _, w := range warnings {
		warned = append(warned, acctest.Str(w["message"]))
	}
	if !slices.Equal(warned, []string{"sensor.spare_power is disabled (by device), so it has no state to act on"}) {
		t.Errorf("entities named by their kept ids warned %v", warned)
	}
}

func TestAnAutomationIsCheckedBeforeItIsSaved(t *testing.T) {
	t.Parallel()

	k := keeping(t)
	s := session(t, k.Home)

	// what Home Assistant refuses is an error naming the part, and nothing is written
	refused := map[string]any{"alias": "Broken", "triggers": []any{map[string]any{"trigger": "event", "event_type": "go"}}, "actions": []any{map[string]any{"action": "light.turn_on", "bogus": 1}}}
	if said := s.CallErr(t, "automation_save", map[string]any{"config": refused}); !strings.Contains(said, "actions: extra keys not allowed") {
		t.Errorf("a config Home Assistant refuses: %s", said)
	}
	if keys := k.keys("automation"); len(keys) != 0 {
		t.Errorf("a refused automation was written under %v", keys)
	}

	// what it names that is not there is saved, with a warning of each
	config := map[string]any{"alias": "Porch At Dusk", "triggers": []any{map[string]any{"trigger": "event", "event_type": "go"}}, "actions": []any{porchLight, map[string]any{"action": "light.turn_on", "target": map[string]any{"entity_id": "light.shed"}}, map[string]any{"action": "notify.nobody"}}}
	made := s.Call(t, "automation_save", map[string]any{"config": config})
	warnings := acctest.Rows(t, made["warnings"], "warnings")
	warned := make([]string, 0, len(warnings))
	for _, w := range warnings {
		warned = append(warned, acctest.Str(w["message"]))
	}
	if made["entity_id"] != "automation.porch_at_dusk" || !slices.Equal(warned, []string{"light.shed does not exist", "no integration offers the action notify.nobody"}) {
		t.Errorf("automation_save made %v warning %v", made, warned)
	}
	keys := k.keys("automation")
	if len(keys) != 1 || k.held("automation", keys[0])["id"] != keys[0] || acctest.Object(t, made["after"], "after")["id"] != keys[0] {
		t.Fatalf("the file holds %v, and the save read back %v", keys, made["after"])
	}

	// renamed, it keeps its entity_id
	renamed := s.Call(t, "automation_update", map[string]any{"automation": keys[0], "alias": "Porch At Night"})
	if !slices.Equal(acctest.Strs(t, renamed["changes"], "changes"), []string{`renamed automation.porch_at_dusk from "Porch At Dusk" to "Porch At Night"`}) || renamed["name"] != "Porch At Night" {
		t.Errorf("automation_update: %v", renamed)
	}
	got := s.Call(t, "automation_get", map[string]any{"automation": "automation.porch_at_dusk"})
	if got["id"] != keys[0] || acctest.Object(t, got["config"], "config")["alias"] != "Porch At Night" {
		t.Errorf("automation_get: %v", got)
	}

	ran := s.Call(t, "automation_run", map[string]any{"automation": keys[0], "wait": 1})
	if run := acctest.Object(t, ran["run"], "run"); run["run_id"] != "run-1" || run["outcome"] != "finished" {
		t.Errorf("automation_run: %v", ran)
	}

	s.Call(t, "automation_delete", map[string]any{"automations": []string{"automation.porch_at_dusk"}})
	if keys := k.keys("automation"); len(keys) != 0 {
		t.Errorf("automation_delete left %v", keys)
	}
}

func TestASceneIsCapturedFromHowThingsAreAndApplied(t *testing.T) {
	t.Parallel()

	k := keeping(t)
	s := session(t, k.Home)
	k.set(map[string]any{"light.porch": map[string]any{"state": "on", "brightness": 120}})

	// a capture keeps what the light is set to, and not what it is
	s.Call(t, "scene_save", map[string]any{"name": "Evening", "capture": []string{"light.porch"}})
	keys := k.keys("scene")
	if len(keys) != 1 {
		t.Fatalf("the file holds %v", keys)
	}
	entities := acctest.Object(t, k.held("scene", keys[0])["entities"], "entities")
	porch := acctest.Object(t, entities["light.porch"], "light.porch")
	if porch["state"] != "on" || acctest.DecimalOr0(porch["brightness"]) != 120 || porch["friendly_name"] != nil || porch["supported_color_modes"] != nil {
		t.Errorf("the scene keeps the porch light as %v", porch)
	}

	got := s.Call(t, "scene_get", map[string]any{"scene": "scene.evening"})
	if !slices.Equal(acctest.Strs(t, got["entities"], "entities"), []string{"light.porch"}) || !acctest.IsBool(got["editable"], true) {
		t.Errorf("scene_get: %v", got)
	}

	k.set(map[string]any{"light.porch": "off"})
	applied := s.Call(t, "scene_apply", map[string]any{"scene": "scene.evening"})
	if acctest.Object(t, applied["states"], "states")["light.porch"] != "on" {
		t.Errorf("applying the scene: %v", applied)
	}

	set := s.Call(t, "scene_apply", map[string]any{"entities": map[string]any{"light.porch": "off"}})
	if acctest.Object(t, set["states"], "states")["light.porch"] != "off" {
		t.Errorf("setting the light with no scene: %v", set)
	}

	if said := s.CallErr(t, "scene_save", map[string]any{"name": "Nothing", "capture": []string{"light.shed"}}); !strings.Contains(said, "light.shed has no state to capture") {
		t.Errorf("capturing an entity that is not there: %s", said)
	}
}

func TestADryRunChangesNothing(t *testing.T) {
	t.Parallel()

	k := keeping(t)
	k.files["script"]["kept"] = map[string]any{"alias": "Kept", "sequence": []any{porchLight}}
	k.files["scene"]["s-1"] = map[string]any{"id": "s-1", "name": "Kept Scene", "entities": map[string]any{"light.porch": "on"}}
	k.Answer("blueprint/list", map[string]any{})
	s := session(t, k.Home)

	for tool, args := range map[string]map[string]any{
		"script_save":      {"id": "new_one", "config": map[string]any{"alias": "New", "sequence": []any{porchLight}}},
		"script_run":       {"script": "kept"},
		"script_delete":    {"scripts": []string{"kept"}},
		"automation_save":  {"config": map[string]any{"alias": "New", "triggers": []any{}, "actions": []any{porchLight}}},
		"scene_save":       {"name": "Now", "capture": []string{"light.porch"}},
		"scene_apply":      {"scene": "scene.kept_scene"},
		"scene_delete":     {"scenes": []string{"scene.kept_scene"}},
		"blueprint_import": {"yaml": "blueprint: {}", "domain": "automation", "path": "me/new.yaml"},
	} {
		args["dry_run"] = true
		got := s.Call(t, tool, args)
		if changes := acctest.Strs(t, got["changes"], "changes"); !acctest.IsBool(got["changed"], true) || len(changes) == 0 || !strings.HasPrefix(changes[0], "would have ") {
			t.Errorf("a dry run of %s says %v", tool, changes)
		}
	}

	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		for _, kind := range []string{"automation", "script", "scene"} {
			for _, key := range []string{"new_one", "kept", "s-1"} {
				if sent := k.WebSent(method, "/api/config/"+kind+"/config/"+key); len(sent) > 0 {
					t.Errorf("a dry run sent %s %s %s", method, kind, key)
				}
			}
		}
	}
	if sent := k.Sent("call_service"); len(sent) > 0 || len(k.Sent("blueprint/save")) > 0 {
		t.Errorf("a dry run called %d actions", len(sent))
	}
	if len(k.keys("automation")) != 0 || len(k.keys("script")) != 1 || len(k.keys("scene")) != 1 {
		t.Errorf("a dry run changed the files: %v %v %v", k.keys("automation"), k.keys("script"), k.keys("scene"))
	}
}

func TestABlueprintIsImportedAndOneInUseIsKept(t *testing.T) {
	t.Parallel()

	home := lived(t)
	metadata := map[string]any{"name": "Motion Light", "domain": "automation", "description": "", "input": map[string]any{"light": map[string]any{"name": "Light", "selector": map[string]any{"entity": map[string]any{"domain": []string{"light"}}}}}}
	home.Answer("blueprint/import", map[string]any{"suggested_filename": "someone/motion_light", "raw_data": "blueprint: ...", "blueprint": map[string]any{"metadata": metadata}, "validation_errors": nil, "exists": false})
	var mu sync.Mutex
	kept := map[string]any{"me/used.yaml": map[string]any{"metadata": map[string]any{"name": "Used", "domain": "automation", "input": map[string]any{}}}}
	home.Handle("blueprint/list", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()

		return maps.Clone(kept), nil
	})
	home.Handle("blueprint/save", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		var path string
		_ = json.Unmarshal(fields["path"], &path)
		mu.Lock()
		defer mu.Unlock()

		kept[path] = map[string]any{"metadata": metadata}

		return nil, nil
	})
	home.Answer("blueprint/delete", nil)
	home.Handle("search/related", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		if string(fields["item_id"]) == `"me/used.yaml"` {
			return map[string]any{"automation": []string{"automation.hall"}}, nil
		}

		return map[string]any{}, nil
	})
	s := session(t, home)

	imported := s.Call(t, "blueprint_import", map[string]any{"url": "https://example.com/motion_light.yaml"})
	saved := home.Sent("blueprint/save")
	if imported["path"] != "someone/motion_light.yaml" || len(saved) != 1 || string(saved[0]["source_url"]) != `"https://example.com/motion_light.yaml"` || string(saved[0]["yaml"]) != `"blueprint: ..."` {
		t.Errorf("blueprint_import answered %v and sent %v", imported, saved)
	}

	listed := s.Call(t, "blueprint_list", map[string]any{"domain": "automation"})
	rows := acctest.Rows(t, listed["blueprints"], "blueprints")
	if len(rows) != 2 || rows[0]["path"] != "me/used.yaml" || !slices.Equal(acctest.Strs(t, rows[0]["used_by"], "used_by"), []string{"automation.hall"}) || rows[1]["used_by"] != nil {
		t.Errorf("blueprint_list: %v", rows)
	}

	if said := s.CallErr(t, "blueprint_delete", map[string]any{"domain": "automation", "paths": []string{"me/used.yaml"}}); !strings.Contains(said, "automation.hall is made from") {
		t.Errorf("removing a blueprint in use: %s", said)
	}
	if sent := home.Sent("blueprint/delete"); len(sent) != 0 {
		t.Error("a blueprint in use was removed")
	}
	if said := s.CallErr(t, "blueprint_import", map[string]any{"yaml": "blueprint: ...", "domain": "automation", "path": "me/used.yaml"}); !strings.Contains(said, "kept at me/used.yaml already") {
		t.Errorf("importing over a blueprint kept: %s", said)
	}
}

func TestTheLogbookHistoryTemplatesAndConditionsAreRead(t *testing.T) {
	t.Parallel()

	home := lived(t)
	home.Answer("logbook/get_events", []map[string]any{
		{"when": 1796774400.0, "entity_id": "light.porch", "name": "Porch", "state": "on", "context_id": "c-1", "context_entity_id": "automation.porch", "context_message": "triggered by event 'go'"},
		{"when": 1796774460.0, "entity_id": "light.porch", "name": "Porch", "state": "off", "context_id": "c-2", "context_domain": "light", "context_service": "turn_off"},
	})
	home.Answer("history/history_during_period", map[string]any{"light.porch": []map[string]any{{"s": "off", "lu": 1796774400.0}, {"s": "on", "a": map[string]any{"brightness": 120}, "lu": 1796774460.0}}})
	home.WebAnswer(http.MethodPost, "/api/template", http.StatusOK, "on\nat 120")
	home.Answer("test_condition", map[string]any{"result": true})
	s := session(t, home)

	logbook := acctest.Rows(t, s.Call(t, "logbook_list", map[string]any{"entities": []string{"light.porch"}})["rows"], "rows")
	if len(logbook) != 2 || logbook[0]["by"] != "light.turn_off" || logbook[1]["by"] != "automation.porch" || logbook[1]["by_why"] != "triggered by event 'go'" {
		t.Errorf("logbook_list, latest first: %v", logbook)
	}

	history := acctest.Rows(t, s.Call(t, "history_get", map[string]any{"entities": []string{"light.porch"}, "attributes": true})["rows"], "rows")
	if len(history) != 2 || history[1]["state"] != "on" || history[1]["at"] != "2026-12-09T00:01:00Z" || acctest.DecimalOr0(acctest.Object(t, history[1]["attributes"], "attributes")["brightness"]) != 120 {
		t.Errorf("history_get: %v", history)
	}
	if said := s.CallErr(t, "history_get", map[string]any{"entities": []string{"light.porch"}, "start": "yesterday"}); !strings.Contains(said, "is not a time") {
		t.Errorf("a start that is not a time: %s", said)
	}

	// what a template renders is answered as it came, its lines kept
	rendered := s.Call(t, "template_render", map[string]any{"template": "{{ states('light.porch') }}\nat {{ level }}", "variables": map[string]any{"level": 120}})
	if rendered["rendered"] != "on\nat 120" || !strings.Contains(string(home.WebSent(http.MethodPost, "/api/template")[0]), `"level":120`) {
		t.Errorf("template_render: %v", rendered)
	}
	home.WebAnswer(http.MethodPost, "/api/template", http.StatusBadRequest, map[string]any{"message": "Error rendering template: UndefinedError: 'nope' is undefined"})
	if said := s.CallErr(t, "template_render", map[string]any{"template": "{{ nope.x }}"}); !strings.Contains(said, "'nope' is undefined") {
		t.Errorf("a template that fails: %s", said)
	}

	// a list of conditions must all pass, as an automation's do
	tested := s.Call(t, "condition_test", map[string]any{"condition": []any{map[string]any{"condition": "state", "entity_id": "light.porch", "state": "on"}}})
	sent := home.Sent("test_condition")
	if !acctest.IsBool(tested["passes"], true) || len(sent) != 1 || !strings.Contains(string(sent[0]["condition"]), `"condition":"and"`) {
		t.Errorf("condition_test answered %v and sent %v", tested, sent)
	}
}
