//go:build acceptance

package tools_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
)

// webAPI is the suite's own way to the web API, for removing what a test made that only it removes.
func webAPI(t *testing.T) *homeassistantwebclient.Client {
	t.Helper()

	web, err := env.Web()
	if err != nil {
		t.Fatal(err)
	}

	return web
}

// stateSoon is an entity's state once it is the one wanted, as a setup takes a moment to give its entities theirs.
func stateSoon(t *testing.T, entity homeassistant.EntityID, want string) {
	t.Helper()

	last := ""
	for range 100 {
		states, err := ha.Core.GetStates(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(states.Answer, func(s homeassistant.State) bool { return s.EntityId == entity }); i >= 0 {
			if last = states.Answer[i].State; last == want {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s is %q, want %q", entity, last, want)
}

// Journey: a template sensor is set up by picking from a menu and answering a form, its options changed, renamed, disabled and enabled,
// reloaded and removed. Answers a form would refuse are refused before they are sent, and a dry run sends nothing.
func TestJourneyATemplateSensorIsSetUpChangedAndRemoved(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	name := "Tools Suite Gauge " + run
	entity := homeassistant.EntityID("sensor.tools_suite_gauge_" + run)
	web := webAPI(t)

	if dry := call(t, "integration_add", map[string]any{"integration": "template", "dry_run": true}); changesOf(dry) != "would have started setting up template" || dry["step"] != nil {
		t.Errorf("a dry run of setting up a template answered %v", dry)
	}
	menu := acctest.Object(t, call(t, "integration_add", map[string]any{"integration": "template"})["step"], "step")
	flow := acctest.Str(menu["flow_id"])
	t.Cleanup(func() { _, _ = web.Config.DeleteConfigConfigEntriesFlowByFlowId(ktenv.CleanupContext(t), flow) })
	choices := acctest.Rows(t, menu["menu"], "menu")
	if i := slices.IndexFunc(choices, func(c map[string]any) bool { return c["value"] == "sensor" }); menu["kind"] != "menu" || i < 0 || choices[i]["label"] != "Sensor" {
		t.Fatalf("setting up a template starts with %v", menu)
	}

	form := acctest.Object(t, call(t, "integration_flow", map[string]any{"flow_id": flow, "pick": "sensor"})["step"], "step")
	fields := acctest.Rows(t, form["fields"], "fields")
	state := slices.IndexFunc(fields, func(f map[string]any) bool { return f["name"] == "state" })
	section := slices.IndexFunc(fields, func(f map[string]any) bool { return f["kind"] == "section" })
	if form["kind"] != "form" || state < 0 || fields[state]["label"] != "State" || !acctest.IsBool(fields[state]["required"], true) || section < 0 || len(acctest.Rows(t, fields[section]["fields"], "fields")) == 0 {
		t.Fatalf("a template sensor asks %v", form)
	}

	// what the form would refuse is refused before it is sent, and what only Home Assistant knows to refuse it says
	if said := refused(t, "integration_flow", map[string]any{"flow_id": flow, "answers": map[string]any{"name": name, "colour": "red"}}); !strings.Contains(said, "colour is not one of its questions") || !strings.Contains(said, "state is required") {
		t.Errorf("answers the form does not take: %s", said)
	}
	if said := refused(t, "integration_flow", map[string]any{"flow_id": flow, "answers": map[string]any{"name": name, "state": "{{ 21 }}", "state_class": "sometimes"}}); !strings.Contains(said, "the answers were refused: state_class") {
		t.Errorf("a state class there is not: %s", said)
	}
	answers := map[string]any{"name": name, "state": "{{ 21 }}", "unit_of_measurement": "°C", "device_class": "temperature", "state_class": "measurement"}
	if dry := call(t, "integration_flow", map[string]any{"flow_id": flow, "answers": answers, "dry_run": true}); changesOf(dry) != "would have answered the sensor step of setting up template with device_class, name, state, state_class, unit_of_measurement" {
		t.Errorf("a dry run of answering answered %v", dry)
	}
	if still := acctest.Object(t, call(t, "integration_flow", map[string]any{"flow_id": flow})["step"], "step"); still["step"] != "sensor" {
		t.Fatalf("after a dry run the setup is at %v", still)
	}

	made := call(t, "integration_flow", map[string]any{"flow_id": flow, "answers": answers})
	setup := acctest.Object(t, acctest.Object(t, made["step"], "step")["setup"], "setup")
	entry := acctest.Str(setup["entry_id"])
	t.Cleanup(func() { _, _ = web.Config.DeleteConfigConfigEntriesEntryByEntryId(ktenv.CleanupContext(t), entry) })
	if changes := acctest.Texts(made["changes"]); !acctest.IsBool(made["changed"], true) || len(changes) != 2 || changes[1] != `set up template as "`+name+`"` || setup["state"] != "loaded" {
		t.Fatalf("answering the form answered %v", made)
	}
	stateSoon(t, entity, "21")

	// a template is a helper set up as an integration, listed with the helpers and changed through its options
	if listed := acctest.Rows(t, call(t, "helper_list", map[string]any{"kind": "template", "query": name})["helpers"], "helpers"); len(listed) != 1 || listed[0]["id"] != entry || listed[0]["entity_id"] != string(entity) || !acctest.IsBool(listed[0]["integration"], true) {
		t.Errorf("the template sensor is listed with the helpers as %v", listed)
	}
	if said := refused(t, "helper_update", map[string]any{"helper": string(entity), "name": "Other"}); !strings.Contains(said, "integration_options "+entry) {
		t.Errorf("changing the template sensor as a helper: %s", said)
	}

	// its options are changed the same way, and what is left out keeps what the form suggests
	options := acctest.Object(t, call(t, "integration_options", map[string]any{"integration": entry})["step"], "step")
	asked := acctest.Rows(t, options["fields"], "fields")
	if i := slices.IndexFunc(asked, func(f map[string]any) bool { return f["name"] == "state" }); i < 0 || asked[i]["default"] != "{{ 21 }}" {
		t.Fatalf("the sensor's options are %v", options)
	}
	delete(answers, "name")
	delete(answers, "unit_of_measurement")
	answers["state"] = "{{ 22 }}"
	changed := call(t, "integration_flow", map[string]any{"flow_id": options["flow_id"], "answers": answers})
	if want := "answered the sensor step of changing the options of " + name + " with device_class, state, state_class; kept what it suggests for unit_of_measurement; changed the options of " + name; changesOf(changed) != want {
		t.Errorf("changing the options answered %v, want %q", changed, want)
	}
	stateSoon(t, entity, "22")

	// renamed and disabled, which a reload refuses; enabled and reloaded
	renamed := name + " Two"
	off := acctest.Object(t, call(t, "integration_update", map[string]any{"integration": entry, "title": renamed, "enabled": false})["setup"], "setup")
	if off["title"] != renamed || off["state"] != "not_loaded" || off["disabled_by"] != "user" {
		t.Errorf("renaming and disabling the setup answered %v", off)
	}
	if said := refused(t, "integration_reload", map[string]any{"integrations": []any{entry}}); !strings.Contains(said, "is disabled") {
		t.Errorf("reloading a disabled setup: %s", said)
	}
	if on := acctest.Object(t, call(t, "integration_update", map[string]any{"integration": renamed, "enabled": true})["setup"], "setup"); on["state"] != "loaded" || on["disabled_by"] != nil {
		t.Errorf("enabling the setup answered %v", on)
	}
	if again := call(t, "integration_update", map[string]any{"integration": entry, "title": renamed, "enabled": true}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("changing the setup to what it is answered %v", again)
	}
	reloaded := call(t, "integration_reload", map[string]any{"integrations": []any{entry}})
	if setups := acctest.Rows(t, reloaded["setups"], "setups"); changesOf(reloaded) != "reloaded "+renamed || len(setups) != 1 || setups[0]["state"] != "loaded" {
		t.Errorf("reloading answered %v", reloaded)
	}
	stateSoon(t, entity, "22")

	if dry := call(t, "integration_delete", map[string]any{"integrations": []any{entry}, "dry_run": true}); changesOf(dry) != "would have removed "+renamed+" (template) and its 0 devices and 1 entity" {
		t.Errorf("a dry run of removing answered %v", dry)
	}
	call(t, "integration_delete", map[string]any{"integrations": []any{entry}})
	if said := refused(t, "integration_update", map[string]any{"integration": entry, "title": name}); !strings.Contains(said, "integration_list") {
		t.Errorf("changing a removed setup: %s", said)
	}
}

// Journey: a Tasmota plug announces itself over MQTT, is found and looked at, ignored, and offered again once the ignore is removed.
func TestJourneyWhatIsFoundIsIgnoredAndOfferedAgain(t *testing.T) {
	web := webAPI(t)
	// Home Assistant passes over an announcement it heard already, so each run's says something new
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)

	// what a run cut short left behind is stopped and removed, before and after
	tidy := func(ctx context.Context) {
		if found, err := ha.ConfigEntriesFlow.Progress(ctx); err == nil {
			for _, f := range found.Answer {
				if f.Handler == "tasmota" {
					_, _ = web.Config.DeleteConfigConfigEntriesFlowByFlowId(ctx, f.FlowId)
				}
			}
		}
		if setups, err := ha.ConfigEntries.Get(ctx, homeassistant.ConfigEntriesGetFields{Domain: "tasmota"}); err == nil {
			for _, e := range setups.Answer {
				_, _ = web.Config.DeleteConfigConfigEntriesEntryByEntryId(ctx, string(e.EntryId))
			}
		}
	}
	tidy(t.Context())
	t.Cleanup(func() { tidy(ktenv.CleanupContext(t)) })

	// the plug is found once Home Assistant hears it, and again once an ignore of it is removed
	found := func() map[string]any {
		for range 100 {
			rows := acctest.Rows(t, call(t, "integration_discovered", nil)["found"], "found")
			if i := slices.IndexFunc(rows, func(f map[string]any) bool { return f["integration"] == "tasmota" }); i >= 0 {
				return rows[i]
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("the plug is not found")

		return nil
	}
	if _, err := ha.Core.CallService(t.Context(), homeassistant.CallServiceFields{Domain: "mqtt", Service: "publish", ServiceData: map[string]any{"topic": "tasmota/discovery/0123456789AB/config", "payload": `{"dn": "Tools Suite Plug ` + run + `"}`}}); err != nil {
		t.Fatal(err)
	}
	plug := found()
	flow := acctest.Str(plug["flow_id"])
	if plug["source"] != "mqtt" || plug["step"] != "confirm" {
		t.Errorf("the plug is found as %v", plug)
	}
	if look := acctest.Object(t, call(t, "integration_flow", map[string]any{"flow_id": flow})["step"], "step"); look["kind"] != "form" || look["step"] != "confirm" || !strings.Contains(acctest.Str(look["description"]), "Tasmota") {
		t.Errorf("the plug's setup is at %v", look)
	}

	if said := refused(t, "integration_ignore", map[string]any{"flows": []any{flow, "tools-suite-none"}}); !strings.Contains(said, "integration_discovered lists") {
		t.Errorf("ignoring what was not found: %s", said)
	}
	if dry := call(t, "integration_ignore", map[string]any{"flows": []any{flow}, "dry_run": true}); changesOf(dry) != "would have ignored what tasmota found by mqtt" {
		t.Errorf("a dry run of ignoring answered %v", dry)
	}
	if ignored := call(t, "integration_ignore", map[string]any{"flows": []any{flow}}); changesOf(ignored) != "ignored what tasmota found by mqtt" {
		t.Errorf("ignoring answered %v", ignored)
	}
	if setups := everyRow(t, "integration_list", "integrations", map[string]any{"domain": "tasmota"}); len(setups) != 1 || setups[0]["source"] != "ignore" {
		t.Errorf("the plug ignored is set up as %v", setups)
	}
	if slices.ContainsFunc(acctest.Rows(t, call(t, "integration_discovered", nil)["found"], "found"), func(f map[string]any) bool { return f["integration"] == "tasmota" }) {
		t.Error("the plug ignored is still offered")
	}

	if removed := call(t, "integration_delete", map[string]any{"integrations": []any{"tasmota"}}); changesOf(removed) != "stopped ignoring what tasmota found" {
		t.Errorf("removing the ignore answered %v", removed)
	}
	if again := found(); again["flow_id"] == flow {
		t.Errorf("the plug is offered again as the flow it was ignored as: %v", again)
	}
}
