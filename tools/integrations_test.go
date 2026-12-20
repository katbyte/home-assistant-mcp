package tools

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// The integration tools against the stand-in home: a broker with options, a bridge that would be reconfigured, a disabled weather, two
// speakers of one title, something ignored, and a template sensor set up through a menu and a form.

// integrating is the stand-in home with setups to change and flows to answer.
func integrating(t *testing.T) *homeassistanttest.Home {
	t.Helper()

	home := lived(t)
	entries := []map[string]any{
		{"entry_id": "e-mqtt", "domain": "mqtt", "title": "Broker", "state": "loaded", "source": "user", "supports_options": true, "supports_reconfigure": true},
		{"entry_id": "e-hue", "domain": "hue", "title": "Bridge", "state": "setup_retry", "source": "zeroconf"},
		{"entry_id": "e-old", "domain": "met", "title": "Weather", "state": "not_loaded", "source": "user", "disabled_by": "user"},
		{"entry_id": "e-ign", "domain": "tasmota", "title": "tasmota", "state": "not_loaded", "source": "ignore"},
		{"entry_id": "e-cast1", "domain": "cast", "title": "Speaker", "state": "loaded", "source": "zeroconf"},
		{"entry_id": "e-cast2", "domain": "cast", "title": "Speaker", "state": "loaded", "source": "zeroconf"},
	}
	home.Answer("config_entries/get", entries)
	home.Handle("config_entries/get_single", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		var id string
		_ = json.Unmarshal(fields["entry_id"], &id)
		for _, e := range entries {
			if e["entry_id"] == id {
				return map[string]any{"config_entry": e}, nil
			}
		}

		return nil, &homeassistanttest.Refusal{Code: "not_found", Message: "Config entry not found"}
	})
	home.Answer("config_entries/update", map[string]any{"config_entry": entries[0], "require_restart": false})
	home.Answer("config_entries/disable", map[string]any{"require_restart": true})
	home.Answer("config_entries/ignore_flow", nil)
	home.Answer("config_entries/flow/progress", []map[string]any{
		{"flow_id": "f-reauth", "handler": "tuya", "step_id": "reauth_confirm", "context": map[string]any{"source": "reauth", "entry_id": "e-bad", "unique_id": "u-tuya"}},
		{"flow_id": "f-found", "handler": "hue", "step_id": "link", "context": map[string]any{"source": "zeroconf", "unique_id": "u-hue", "title_placeholders": map[string]any{"name": "Hall Bridge"}, "discovery_key": map[string]any{"domain": "zeroconf", "key": []string{"_hue._tcp.local.", "Hall Bridge._hue._tcp.local."}, "version": 1}}},
	})
	home.Handle("frontend/get_translations", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		var category string
		_ = json.Unmarshal(fields["category"], &category)

		return map[string]any{"resources": map[string]map[string]string{
			"config": {
				"component.template.config.step.user.title":                                 "Template helper",
				"component.template.config.step.user.menu_options.sensor":                   "Template a sensor",
				"component.template.config.step.sensor.data.name":                           "Name",
				"component.template.config.step.sensor.data_description.state":              "The {what} to show",
				"component.template.config.step.sensor.sections.advanced.name":              "Advanced options",
				"component.template.config.step.sensor.sections.advanced.data.availability": "Availability",
			},
			"options":  {"component.mqtt.options.step.broker.data.password": "Password"},
			"selector": {"component.template.selector.sensor_device_class.options.temperature": "Temperature"},
		}[category]}, nil
	})

	// a template sensor: a menu, then a form, then made
	var mu sync.Mutex
	at := ""
	menu := map[string]any{"type": "menu", "flow_id": "f-tpl", "handler": "template", "step_id": "user", "menu_options": []string{"binary_sensor", "sensor"}}
	form := map[string]any{
		"type": "form", "flow_id": "f-tpl", "handler": "template", "step_id": "sensor", "last_step": true, "description_placeholders": map[string]string{"what": "value"},
		"data_schema": []map[string]any{
			{"name": "name", "required": true, "selector": map[string]any{"text": map[string]any{}}},
			{"name": "state", "required": true, "selector": map[string]any{"template": map[string]any{}}},
			{"name": "device_class", "optional": true, "selector": map[string]any{"select": map[string]any{"options": []string{"temperature", "humidity"}, "translation_key": "sensor_device_class"}}},
			{"name": "advanced", "required": true, "type": "expandable", "expanded": false, "schema": []map[string]any{{"name": "availability", "optional": true, "selector": map[string]any{"template": map[string]any{}}}}},
		},
	}
	gone := func() (int, any) { return http.StatusNotFound, map[string]any{"message": "Invalid flow specified"} }
	home.WebAnswer(http.MethodGet, "/api/config/config_entries/flow_handlers", http.StatusOK, []string{"template", "met", "mqtt", "hue"})
	home.WebHandle(http.MethodPost, "/api/config/config_entries/flow", func(body json.RawMessage) (int, any) {
		var asked map[string]any
		_ = json.Unmarshal(body, &asked)
		if asked["entry_id"] != nil {
			return http.StatusOK, map[string]any{"type": "form", "flow_id": "f-again", "handler": asked["handler"], "step_id": "reconfigure", "data_schema": []map[string]any{{"name": "host", "required": true, "selector": map[string]any{"text": map[string]any{}}}}}
		}
		mu.Lock()
		defer mu.Unlock()
		at = "user"

		return http.StatusOK, menu
	})
	home.WebHandleUnder(http.MethodGet, "/api/config/config_entries/flow/", func(id string, _ json.RawMessage) (int, any) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case id != "f-tpl" || at == "":
			return gone()
		case at == "user":
			return http.StatusOK, menu
		}

		return http.StatusOK, form
	})
	home.WebHandleUnder(http.MethodPost, "/api/config/config_entries/flow/", func(id string, body json.RawMessage) (int, any) {
		mu.Lock()
		defer mu.Unlock()
		if id != "f-tpl" || at == "" {
			return gone()
		}
		var answers map[string]any
		_ = json.Unmarshal(body, &answers)
		if at == "user" {
			at = "sensor"

			return http.StatusOK, form
		}
		at = ""

		return http.StatusOK, map[string]any{"type": "create_entry", "flow_id": "f-tpl", "handler": "template", "title": answers["name"], "result": map[string]any{"entry_id": "e-tpl", "domain": "template", "title": answers["name"], "state": "loaded", "source": "user", "supports_options": true}}
	})
	home.WebHandleUnder(http.MethodDelete, "/api/config/config_entries/flow/", func(id string, _ json.RawMessage) (int, any) {
		mu.Lock()
		defer mu.Unlock()
		if id != "f-tpl" || at == "" {
			return gone()
		}
		at = ""

		return http.StatusOK, map[string]any{"message": "Flow aborted"}
	})

	// the broker's options: an address, a password it has, and a choice of numbers
	options := map[string]any{
		"type": "form", "flow_id": "f-opt", "handler": "e-mqtt", "step_id": "broker",
		"data_schema": []map[string]any{
			{"name": "broker", "required": true, "selector": map[string]any{"text": map[string]any{}}, "description": map[string]any{"suggested_value": "core-broker"}},
			{"name": "password", "optional": true, "selector": map[string]any{"text": map[string]any{"type": "password"}}, "description": map[string]any{"suggested_value": "hunter2"}},
			{"name": "qos", "optional": true, "type": "select", "default": 0, "options": [][]any{{0, "At most once"}, {1, "At least once"}, {2, "Exactly once"}}},
		},
	}
	home.WebAnswer(http.MethodPost, "/api/config/config_entries/options/flow", http.StatusOK, options)
	home.WebHandleUnder(http.MethodGet, "/api/config/config_entries/options/flow/", func(id string, _ json.RawMessage) (int, any) {
		if id != "f-opt" {
			return gone()
		}

		return http.StatusOK, options
	})
	home.WebHandleUnder(http.MethodPost, "/api/config/config_entries/options/flow/", func(string, json.RawMessage) (int, any) {
		return http.StatusOK, map[string]any{"type": "create_entry", "flow_id": "f-opt", "handler": "e-mqtt", "title": ""}
	})

	home.WebAnswer(http.MethodPost, "/api/config/config_entries/entry/e-mqtt/reload", http.StatusOK, map[string]any{"require_restart": false})
	home.WebAnswer(http.MethodDelete, "/api/config/config_entries/entry/e-ign", http.StatusOK, map[string]any{"require_restart": false})
	home.WebAnswer(http.MethodDelete, "/api/config/config_entries/entry/e-hue", http.StatusOK, map[string]any{"require_restart": true})

	return home
}

// webSentOnce is the one body sent to a web address, read as a record, failing the test unless it was sent just once.
func webSentOnce(t *testing.T, home *homeassistanttest.Home, method, path string) map[string]any {
	t.Helper()

	sent := home.WebSent(method, path)
	if len(sent) != 1 {
		t.Fatalf("%s %s was sent %d times, want once", method, path, len(sent))
	}
	var out map[string]any
	_ = json.Unmarshal(sent[0], &out)

	return out
}

// changesSaid is what a write tool said it changed, a line at a time joined with "; ".
func changesSaid(t *testing.T, answer map[string]any) string {
	t.Helper()

	return strings.Join(acctest.Strs(t, answer["changes"], "changes"), "; ")
}

func TestASetupIsStartedAnsweredAndChecked(t *testing.T) {
	t.Parallel()

	home := integrating(t)
	s := session(t, home)

	if said := s.CallErr(t, "integration_add", map[string]any{"integration": "nope"}); !strings.Contains(said, "configuration.yaml") {
		t.Errorf("an integration there is none of: %s", said)
	}
	if dry := s.Call(t, "integration_add", map[string]any{"integration": "Template", "dry_run": true}); changesSaid(t, dry) != "would have started setting up template" || len(home.WebSent(http.MethodPost, "/api/config/config_entries/flow")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}

	// a menu, in the integration's words
	menu := acctest.Object(t, s.Call(t, "integration_add", map[string]any{"integration": "template"})["step"], "step")
	choices := acctest.Rows(t, menu["menu"], "menu")
	if menu["kind"] != "menu" || menu["title"] != "Template helper" || len(choices) != 2 || choices[1]["label"] != "Template a sensor" || choices[0]["label"] != nil {
		t.Errorf("the template's first step is %v", menu)
	}
	if said := s.CallErr(t, "integration_flow", map[string]any{"flow_id": "f-tpl", "pick": "lamp"}); !strings.Contains(said, "binary_sensor, sensor") {
		t.Errorf("picking what the menu does not offer: %s", said)
	}

	// a form, its section, and a choice labelled from the integration's own words
	form := acctest.Object(t, s.Call(t, "integration_flow", map[string]any{"flow_id": "f-tpl", "pick": "sensor"})["step"], "step")
	fields := acctest.Rows(t, form["fields"], "fields")
	if len(fields) != 4 || fields[0]["label"] != "Name" || !acctest.IsBool(fields[0]["required"], true) || fields[1]["description"] != "The value to show" {
		t.Fatalf("the sensor's questions are %v", fields)
	}
	if kinds := acctest.Rows(t, fields[2]["choices"], "choices"); len(kinds) != 2 || kinds[0]["label"] != "Temperature" || kinds[1]["label"] != nil {
		t.Errorf("the device classes offered are %v", kinds)
	}
	if section := fields[3]; section["kind"] != "section" || section["label"] != "Advanced options" || acctest.Rows(t, section["fields"], "fields")[0]["label"] != "Availability" {
		t.Errorf("the section is %v", section)
	}

	// what the form would refuse is refused before anything is sent
	for _, c := range []struct {
		answers map[string]any
		said    []string
	}{
		{map[string]any{"name": "Den", "colour": 1}, []string{"colour is not one of its questions", "state is required"}},
		{map[string]any{"name": "Den", "state": "{{ 1 }}", "device_class": "sound"}, []string{"device_class cannot be sound: it is one of temperature, humidity"}},
		{map[string]any{"name": "Den", "state": "{{ 1 }}", "advanced": "yes"}, []string{"advanced is a section"}},
	} {
		said := s.CallErr(t, "integration_flow", map[string]any{"flow_id": "f-tpl", "answers": c.answers})
		for _, want := range c.said {
			if !strings.Contains(said, want) {
				t.Errorf("%v: %s, want %q", c.answers, said, want)
			}
		}
	}
	good := map[string]any{"flow_id": "f-tpl", "answers": map[string]any{"name": "Den", "state": "{{ 1 }}", "device_class": "temperature"}}
	if dry := s.Call(t, "integration_flow", map[string]any{"flow_id": "f-tpl", "answers": good["answers"], "dry_run": true}); changesSaid(t, dry) != "would have answered the sensor step of setting up template with device_class, name, state" {
		t.Errorf("a dry run answered %v", dry)
	}
	if n := len(home.WebSent(http.MethodPost, "/api/config/config_entries/flow/f-tpl")); n != 1 {
		t.Fatalf("the flow was sent %d answers, want only the pick", n)
	}

	made := s.Call(t, "integration_flow", good)
	if changes := acctest.Strs(t, made["changes"], "changes"); !acctest.IsBool(made["changed"], true) || len(changes) != 2 || changes[1] != `set up template as "Den"` {
		t.Errorf("answering the form answered %v", made)
	}
	if setup := acctest.Object(t, acctest.Object(t, made["step"], "step")["setup"], "setup"); setup["entry_id"] != "e-tpl" || !acctest.IsBool(setup["options"], true) {
		t.Errorf("the setup made is %v", setup)
	}
	sent := home.WebSent(http.MethodPost, "/api/config/config_entries/flow/f-tpl")
	if !strings.Contains(string(sent[1]), `"advanced":{}`) {
		t.Errorf("the answers sent are %s, want the section left out sent empty", sent[1])
	}

	// one stopped is gone
	s.Call(t, "integration_add", map[string]any{"integration": "template"})
	if stopped := s.Call(t, "integration_flow", map[string]any{"flow_id": "f-tpl", "stop": true}); acctest.Object(t, stopped["step"], "step")["kind"] != "stopped" {
		t.Errorf("stopping answered %v", stopped)
	}
	if said := s.CallErr(t, "integration_flow", map[string]any{"flow_id": "f-tpl"}); !strings.Contains(said, "finished or was stopped") {
		t.Errorf("a stopped flow: %s", said)
	}
	if said := s.CallErr(t, "integration_flow", map[string]any{"flow_id": "f-tpl", "pick": "sensor", "stop": true}); !strings.Contains(said, "only one") {
		t.Errorf("a pick and a stop: %s", said)
	}
}

func TestOptionsAreChangedWithoutShowingSecrets(t *testing.T) {
	t.Parallel()

	home := integrating(t)
	s := session(t, home)

	if said := s.CallErr(t, "integration_options", map[string]any{"integration": "Weather"}); !strings.Contains(said, "has no options") {
		t.Errorf("a setup with no options: %s", said)
	}
	if said := s.CallErr(t, "integration_options", map[string]any{"integration": "Bridge", "reconfigure": true}); !strings.Contains(said, "cannot be reconfigured") {
		t.Errorf("a setup that cannot be reconfigured: %s", said)
	}

	started := s.Call(t, "integration_options", map[string]any{"integration": "mqtt"})
	if data, _ := json.Marshal(started); strings.Contains(string(data), "hunter2") {
		t.Fatalf("the broker's password is shown: %s", data)
	}
	fields := acctest.Rows(t, acctest.Object(t, started["step"], "step")["fields"], "fields")
	if fields[0]["default"] != "core-broker" || !acctest.IsBool(fields[1]["secret"], true) || fields[1]["label"] != "Password" {
		t.Errorf("the broker's options are %v", fields)
	}
	if qos := acctest.Rows(t, fields[2]["choices"], "choices"); len(qos) != 3 || qos[1]["label"] != "At least once" || acctest.Num(t, qos[1]["value"], "value") != 1 {
		t.Errorf("the choices of qos are %v", qos)
	}

	if said := s.CallErr(t, "integration_flow", map[string]any{"flow_id": "f-opt", "answers": map[string]any{"broker": "mq", "qos": 3}}); !strings.Contains(said, "qos cannot be 3: it is one of 0, 1, 2") {
		t.Errorf("a choice not offered: %s", said)
	}
	if data, _ := json.Marshal(s.Call(t, "integration_flow", map[string]any{"flow_id": "f-opt", "answers": map[string]any{"broker": "mq", "password": "s3cret", "qos": 1}})); strings.Contains(string(data), "s3cret") || !strings.Contains(string(data), "changed the options of Broker") || !strings.Contains(string(data), "the broker step of changing the options of Broker") {
		t.Errorf("changing the options answered %s", data)
	}
	if sent := webSentOnce(t, home, http.MethodPost, "/api/config/config_entries/options/flow/f-opt"); sent["password"] != "s3cret" {
		t.Errorf("the options sent are %v", sent)
	}

	// what a form suggests is sent when left out, as the app's form does, and "" clears it
	if said := changesSaid(t, s.Call(t, "integration_flow", map[string]any{"flow_id": "f-opt", "answers": map[string]any{"qos": 1}, "dry_run": true})); !strings.Contains(said, "would have kept what it suggests for broker, password") {
		t.Errorf("a dry run leaving out what is suggested said %q", said)
	}
	if data, _ := json.Marshal(s.Call(t, "integration_flow", map[string]any{"flow_id": "f-opt", "answers": map[string]any{"qos": 1}})); strings.Contains(string(data), "hunter2") {
		t.Errorf("keeping the password showed it: %s", data)
	}
	s.Call(t, "integration_flow", map[string]any{"flow_id": "f-opt", "answers": map[string]any{"qos": 1, "password": ""}})
	sent := home.WebSent(http.MethodPost, "/api/config/config_entries/options/flow/f-opt")
	var kept, cleared map[string]any
	_, _ = json.Unmarshal(sent[1], &kept), json.Unmarshal(sent[2], &cleared)
	if kept["broker"] != "core-broker" || kept["password"] != "hunter2" || cleared["broker"] != "core-broker" || cleared["password"] != nil {
		t.Errorf("leaving out what is suggested sent %v, and clearing the password sent %v", kept, cleared)
	}

	again := s.Call(t, "integration_options", map[string]any{"integration": "Broker", "reconfigure": true})
	if sent := webSentOnce(t, home, http.MethodPost, "/api/config/config_entries/flow"); sent["handler"] != "mqtt" || sent["entry_id"] != "e-mqtt" || acctest.Object(t, again["step"], "step")["step"] != "reconfigure" {
		t.Errorf("reconfiguring sent %v and answered %v", sent, again)
	}
}

func TestSetupsAreChangedReloadedAndRemoved(t *testing.T) {
	t.Parallel()

	home := integrating(t)
	s := session(t, home)

	if said := s.CallErr(t, "integration_update", map[string]any{"integration": "speaker", "title": "Hi-fi"}); !strings.Contains(said, "Speaker (e-cast1) or Speaker (e-cast2)") {
		t.Errorf("a title two setups have: %s", said)
	}
	if said := s.CallErr(t, "integration_update", map[string]any{"integration": "mqtt"}); !strings.Contains(said, "nothing was given") {
		t.Errorf("changing nothing: %s", said)
	}

	changed := s.Call(t, "integration_update", map[string]any{"integration": "Broker", "title": "Home Broker", "polling": false, "enabled": false, "new_entities": true})
	if changes := acctest.Strs(t, changed["changes"], "changes"); len(changes) != 2 || changes[0] != `Broker: renamed it "Home Broker", stopped it polling, disabled it and its devices and entities` || changes[1] != restartNote || !acctest.IsBool(changed["restart_needed"], true) {
		t.Errorf("changing the broker answered %v", changed)
	}
	if sent := sentOnce(t, home, "config_entries/update"); sent["title"] != "Home Broker" || !acctest.IsBool(sent["pref_disable_polling"], true) || len(sent) != 3 {
		t.Errorf("changing the broker sent %v, want only its title and polling", sent)
	}
	if sent := sentOnce(t, home, "config_entries/disable"); sent["disabled_by"] != "user" {
		t.Errorf("disabling the broker sent %v", sent)
	}

	s.Call(t, "integration_update", map[string]any{"integration": "Weather", "enabled": true})
	if sent := home.Sent("config_entries/disable"); len(sent) != 2 || string(sent[1]["disabled_by"]) != "null" {
		t.Errorf("enabling the weather sent %v", sent)
	}

	if said := s.CallErr(t, "integration_reload", map[string]any{"integrations": []any{"Broker", "Weather"}}); !strings.Contains(said, "Weather is disabled") {
		t.Errorf("reloading a disabled setup: %s", said)
	}
	reloaded := s.Call(t, "integration_reload", map[string]any{"integrations": []any{"Broker", "mqtt"}})
	if len(home.WebSent(http.MethodPost, "/api/config/config_entries/entry/e-mqtt/reload")) != 1 || len(acctest.Rows(t, reloaded["setups"], "setups")) != 1 {
		t.Errorf("reloading the broker answered %v", reloaded)
	}

	removed := s.Call(t, "integration_delete", map[string]any{"integrations": []any{"tasmota", "Bridge"}})
	if changes := acctest.Strs(t, removed["changes"], "changes"); !slices.Equal(changes, []string{"stopped ignoring what tasmota found", "removed Bridge (hue) and its 1 device and 0 entities", restartNote}) {
		t.Errorf("removing answered %v", changes)
	}
}

func TestWhatWasFoundIsListedAndIgnored(t *testing.T) {
	t.Parallel()

	home := integrating(t)
	s := session(t, home)

	found := acctest.Rows(t, s.Call(t, "integration_discovered", nil)["found"], "found")
	if len(found) != 2 || found[0]["name"] != "Hall Bridge" || found[0]["source"] != "zeroconf" || found[1]["source"] != "reauth" || found[1]["entry_id"] != "e-bad" {
		t.Errorf("what was found is listed as %v", found)
	}

	for flow, want := range map[string]string{"f-reauth": "signed in again", "f-none": "integration_discovered lists"} {
		if said := s.CallErr(t, "integration_ignore", map[string]any{"flows": []any{"f-found", flow}}); !strings.Contains(said, want) {
			t.Errorf("ignoring %s: %s, want %q", flow, said, want)
		}
	}
	if dry := s.Call(t, "integration_ignore", map[string]any{"flows": []any{"f-found"}, "dry_run": true}); changesSaid(t, dry) != `would have ignored "Hall Bridge", which hue found by zeroconf` || len(home.Sent("config_entries/ignore_flow")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}
	s.Call(t, "integration_ignore", map[string]any{"flows": []any{"f-found"}})
	if sent := sentOnce(t, home, "config_entries/ignore_flow"); sent["flow_id"] != "f-found" || sent["title"] != "Hall Bridge" {
		t.Errorf("ignoring sent %v", sent)
	}
}

// The words a flow is read in are only a help: with none, the questions are still answered by name.
func TestAFlowIsReadWithoutItsWords(t *testing.T) {
	t.Parallel()

	home := integrating(t)
	home.Refuse("frontend/get_translations", "unknown_error", "no words")
	s := session(t, home)

	menu := acctest.Object(t, s.Call(t, "integration_add", map[string]any{"integration": "template"})["step"], "step")
	if names := slices.Collect(maps.Keys(menu)); menu["kind"] != "menu" || menu["title"] != nil || len(acctest.Rows(t, menu["menu"], "menu")) != 2 {
		t.Errorf("the menu read without words is %v (%v)", menu, names)
	}
}
