//go:build acceptance

package tools_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// suiteBlueprintAddress is where the test server serves the suites' blueprint from itself, as a site on the web serves one.
var suiteBlueprintAddress = testenv.Local("suite_import_blueprint.yaml")

// lightSet sets the pretend light by an action, as a person would in the app.
func lightSet(t *testing.T, service string, data map[string]any) {
	t.Helper()

	fields := homeassistant.CallServiceFields{Domain: "light", Service: service, ServiceData: data, Target: &homeassistant.FieldsTarget{EntityId: suiteLight}}
	if _, err := ha.Core.CallService(t.Context(), fields); err != nil {
		t.Fatal(err)
	}
}

// lightOffAfter turns the pretend light off when the test ends.
func lightOffAfter(t *testing.T) {
	t.Helper()

	t.Cleanup(func() {
		_, _ = ha.Core.CallService(ktenv.CleanupContext(t), homeassistant.CallServiceFields{Domain: "light", Service: "turn_off", Target: &homeassistant.FieldsTarget{EntityId: suiteLight}})
	})
}

// changesOf is what a write tool said it changed, as one line.
func changesOf(got map[string]any) string { return strings.Join(acctest.Texts(got["changes"]), "; ") }

// A script written in configuration.yaml is read whole, and said to be one no tool can change.
func TestScriptGetReadsOneWrittenInTheConfiguration(t *testing.T) {
	got := call(t, "script_get", map[string]any{"script": "suite_script"})
	if got["entity_id"] != "script.suite_script" || got["name"] != "Suite Script" || !acctest.IsBool(got["editable"], false) || got["state"] != "off" {
		t.Errorf("the suite's script is %v", got)
	}
	if config := acctest.Object(t, got["config"], "config"); len(acctest.RowsOfAny(config["sequence"])) != 1 {
		t.Errorf("its config reads %v, want its one action", config)
	}

	if said := refused(t, "script_save", map[string]any{"script": "suite_script", "config": map[string]any{"alias": "Suite Script", "sequence": []any{}}}); !strings.Contains(said, "configuration.yaml") {
		t.Errorf("changing one written in configuration.yaml: %s", said)
	}
	if said := refused(t, "script_get", map[string]any{"script": "tools_suite_nowhere"}); !strings.Contains(said, "entity_list") {
		t.Errorf("a script that is not there: %s", said)
	}
}

// Journey: a script that asks for a number is made, run and answers, its run read step by step, what it did found in the logbook and the
// history, changed, and removed; at each step what the tool says is what Home Assistant then holds.
func TestJourneyAScriptIsMadeRunTracedAndRemoved(t *testing.T) {
	lightOffAfter(t)
	lightSet(t, "turn_off", nil)
	started := time.Now().UTC().Add(-time.Second).Format(time.RFC3339)

	config := map[string]any{"alias": "Tools Suite Doubler", "fields": map[string]any{"given": map[string]any{"description": "a number", "required": true}}, "sequence": []any{
		map[string]any{"action": "light.turn_on", "target": map[string]any{"entity_id": suiteLight}},
		map[string]any{"variables": map[string]any{"answer": map[string]any{"doubled": "{{ given * 2 }}"}}},
		map[string]any{"stop": "done", "response_variable": "answer"},
	}}
	if dry := call(t, "script_save", map[string]any{"config": config, "dry_run": true}); dry["entity_id"] != "script.tools_suite_doubler" || !strings.HasPrefix(changesOf(dry), "would have made") {
		t.Errorf("a dry run of a new script answered %v", dry)
	}
	made := call(t, "script_save", map[string]any{"config": config})
	t.Cleanup(func() { _, _ = suite.Invoke("script_delete", map[string]any{"scripts": []any{"tools_suite_doubler"}}) })
	entity := acctest.Str(made["entity_id"])
	if entity != "script.tools_suite_doubler" || made["id"] != "tools_suite_doubler" || made["state"] != "off" || changesOf(made) != "made the script Tools Suite Doubler" {
		t.Fatalf("saving the script answered %v", made)
	}
	if said := refused(t, "script_save", map[string]any{"config": config}); !strings.Contains(said, "is there already") {
		t.Errorf("saving a second script under its id: %s", said)
	}

	got := call(t, "script_get", map[string]any{"script": entity})
	if !acctest.IsBool(got["editable"], true) || acctest.Object(t, got["fields"], "fields")["given"] == nil {
		t.Errorf("reading the script answered %v", got)
	}

	// run, it answers what it was asked for and turns the light on
	ran := call(t, "script_run", map[string]any{"script": entity, "variables": map[string]any{"given": 21}})
	run := acctest.Object(t, ran["run"], "run")
	if acctest.DecimalOr0(acctest.Object(t, ran["response"], "response")["doubled"]) != 42 || run["outcome"] != "finished" {
		t.Fatalf("running the script answered %v", ran)
	}
	if light := call(t, "entity_get", map[string]any{"entity_id": suiteLight}); light["state"] != "on" {
		t.Errorf("the script left the light %v", light["state"])
	}

	// its run says step by step what it did
	steps := call(t, "automation_trace", map[string]any{"automation": entity, "run_id": run["run_id"]})
	taken := acctest.Rows(t, steps["steps"], "steps")
	paths := make([]string, 0, len(taken))
	for _, step := range taken {
		paths = append(paths, acctest.Str(step["path"]))
	}
	if strings.Join(paths, " ") != "sequence/0 sequence/1 sequence/2" {
		t.Errorf("the run's steps are %v", paths)
	}

	// the logbook says the script turned the light on, and the history that it went from off to on
	var by []string
	if !acctest.Eventually(func() bool {
		rows := acctest.RowsOf(call(t, "logbook_list", map[string]any{"entities": []string{suiteLight}, "start": started})["rows"])
		by = make([]string, 0, len(rows))
		for _, row := range rows {
			by = append(by, acctest.Str(row["by"]))
		}

		return slices.Contains(by, entity)
	}) {
		t.Errorf("the logbook says the light was changed by %v, want %s", by, entity)
	}
	history := acctest.Rows(t, call(t, "history_get", map[string]any{"entities": []string{suiteLight}, "start": started})["rows"], "rows")
	if len(history) < 2 || history[len(history)-1]["state"] != "on" {
		t.Errorf("the light's history is %v, want it ending on", history)
	}

	// changed, it runs one at a time, and saving it again unchanged changes nothing
	got = call(t, "script_get", map[string]any{"script": entity})
	changed := acctest.Object(t, got["config"], "config")
	changed["mode"] = "queued"
	if saved := call(t, "script_save", map[string]any{"script": entity, "config": changed}); changesOf(saved) != "changed the mode of "+entity || acctest.Object(t, saved["after"], "after")["mode"] != "queued" {
		t.Errorf("changing its mode answered %v", saved)
	}
	if again := call(t, "script_save", map[string]any{"script": entity, "config": changed}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("saving it unchanged answered %v", again)
	}

	if dry := call(t, "script_delete", map[string]any{"scripts": []any{entity}, "dry_run": true}); !strings.HasPrefix(changesOf(dry), "would have removed") {
		t.Errorf("a dry run of removing it answered %v", dry)
	}
	call(t, "script_get", map[string]any{"script": entity})
	if removed := call(t, "script_delete", map[string]any{"scripts": []any{entity}}); !acctest.IsBool(removed["changed"], true) {
		t.Errorf("removing it answered %v", removed)
	}
	if said := refused(t, "script_run", map[string]any{"script": entity}); !strings.Contains(said, "entity_list") {
		t.Errorf("running it once removed: %s", said)
	}
}

// Journey: the light is set as wanted, kept as a scene, changed, and set back by the scene; a scene written in configuration.yaml is read and
// left alone.
func TestJourneyASceneIsCapturedAppliedAndRemoved(t *testing.T) {
	lightOffAfter(t)
	lightSet(t, "turn_on", map[string]any{"brightness": 100})

	made := call(t, "scene_save", map[string]any{"name": "Tools Suite Evening", "capture": []string{suiteLight}})
	entity := acctest.Str(made["entity_id"])
	t.Cleanup(func() { _, _ = suite.Invoke("scene_delete", map[string]any{"scenes": []any{acctest.Str(made["id"])}}) })
	captured := acctest.Object(t, acctest.Object(t, made["after"], "after")["entities"], "entities")
	light := acctest.Object(t, captured[suiteLight], suiteLight)
	if entity != "scene.tools_suite_evening" || light["state"] != "on" || acctest.DecimalOr0(light["brightness"]) != 100 || light["friendly_name"] != nil {
		t.Fatalf("capturing the scene answered %v", made)
	}

	got := call(t, "scene_get", map[string]any{"scene": entity})
	if !slices.Equal(acctest.Texts(got["entities"]), []string{suiteLight}) || !acctest.IsBool(got["editable"], true) {
		t.Errorf("reading the scene answered %v", got)
	}

	lightSet(t, "turn_off", nil)
	if applied := call(t, "scene_apply", map[string]any{"scene": entity}); acctest.Object(t, applied["states"], "states")[suiteLight] != "on" {
		t.Errorf("applying the scene answered %v", applied)
	}
	if now := call(t, "entity_get", map[string]any{"entity_id": suiteLight}); acctest.DecimalOr0(acctest.Object(t, now["attributes"], "attributes")["brightness"]) != 100 {
		t.Errorf("the scene set the light to %v", now["attributes"])
	}
	if set := call(t, "scene_apply", map[string]any{"entities": map[string]any{suiteLight: "off"}}); acctest.Object(t, set["states"], "states")[suiteLight] != "off" {
		t.Errorf("setting the light with no scene answered %v", set)
	}

	// the suite's own, written in configuration.yaml
	suiteScene := call(t, "scene_get", map[string]any{"scene": "suite_scene"})
	if suiteScene["entity_id"] != "scene.suite_scene" || !acctest.IsBool(suiteScene["editable"], false) || !slices.Equal(acctest.Texts(suiteScene["entities"]), []string{suiteLight}) {
		t.Errorf("the suite's scene is %v", suiteScene)
	}
	if said := refused(t, "scene_delete", map[string]any{"scenes": []any{"suite_scene", entity}}); !strings.Contains(said, "configuration.yaml") {
		t.Errorf("removing one written in configuration.yaml: %s", said)
	}
	call(t, "scene_get", map[string]any{"scene": entity})

	if removed := call(t, "scene_delete", map[string]any{"scenes": []any{entity}}); !acctest.IsBool(removed["changed"], true) {
		t.Errorf("removing it answered %v", removed)
	}
	if said := refused(t, "scene_apply", map[string]any{"scene": entity}); !strings.Contains(said, "entity_list") {
		t.Errorf("applying it once removed: %s", said)
	}
}

// Journey: a blueprint is fetched from an address and looked at, imported, an automation made from it and run, and the blueprint kept while it
// is in use and removed after.
func TestJourneyABlueprintIsImportedUsedAndRemoved(t *testing.T) {
	lightOffAfter(t)
	lightSet(t, "turn_off", nil)
	const path = "tools_suite/imported.yaml"

	looked := call(t, "blueprint_import", map[string]any{"url": suiteBlueprintAddress, "path": path, "dry_run": true})
	inputs := acctest.Rows(t, looked["inputs"], "inputs")
	if looked["name"] != "Suite Imported Blueprint" || looked["domain"] != "automation" || len(inputs) != 1 || inputs[0]["key"] != "light" || inputs[0]["selector"] == nil {
		t.Fatalf("a dry run of importing it answered %v", looked)
	}

	imported := call(t, "blueprint_import", map[string]any{"url": suiteBlueprintAddress, "path": path})
	t.Cleanup(func() {
		_, _ = suite.Invoke("blueprint_delete", map[string]any{"domain": "automation", "paths": []any{path}})
	})
	if changesOf(imported) != "saved the automation blueprint "+path {
		t.Fatalf("importing it answered %v", imported)
	}
	if said := refused(t, "blueprint_import", map[string]any{"url": suiteBlueprintAddress, "path": path}); !strings.Contains(said, "already") {
		t.Errorf("importing it again: %s", said)
	}
	if again := call(t, "blueprint_import", map[string]any{"url": suiteBlueprintAddress, "path": path, "replace": true}); changesOf(again) != "replaced the automation blueprint "+path {
		t.Errorf("importing it again to replace it answered %v", again)
	}

	made := call(t, "automation_save", map[string]any{"config": map[string]any{"alias": "Tools Suite From Blueprint", "use_blueprint": map[string]any{"path": path, "input": map[string]any{"light": suiteLight}}}})
	automation := acctest.Str(made["entity_id"])
	removedAfter(t, acctest.Str(made["id"]))
	if made["state"] != "on" {
		t.Fatalf("making an automation from it answered %v", made)
	}
	if ran := acctest.Object(t, call(t, "automation_run", map[string]any{"automation": automation})["run"], "run"); ran["outcome"] != "finished" {
		t.Errorf("the automation made from it ran as %v", ran)
	}
	if got := call(t, "entity_get", map[string]any{"entity_id": suiteLight}); got["state"] != "on" {
		t.Errorf("the automation made from it left the light %v", got["state"])
	}

	var listed map[string]any
	for _, row := range everyRow(t, "blueprint_list", "blueprints", map[string]any{"domain": "automation"}) {
		if row["path"] == path {
			listed = row
		}
	}
	if listed == nil || listed["source_url"] != suiteBlueprintAddress || !slices.Equal(acctest.Texts(listed["used_by"]), []string{automation}) {
		t.Errorf("the blueprint is listed as %v", listed)
	}
	if said := refused(t, "blueprint_delete", map[string]any{"domain": "automation", "paths": []any{path}}); !strings.Contains(said, automation) {
		t.Errorf("removing it while in use: %s", said)
	}

	call(t, "automation_delete", map[string]any{"automations": []any{automation}})
	if removed := call(t, "blueprint_delete", map[string]any{"domain": "automation", "paths": []any{path}}); !acctest.IsBool(removed["changed"], true) {
		t.Errorf("removing it answered %v", removed)
	}
	for _, row := range everyRow(t, "blueprint_list", "blueprints", map[string]any{"domain": "automation"}) {
		if row["path"] == path {
			t.Errorf("it is listed once removed: %v", row)
		}
	}
}

// A template and a condition are tried against the home as it is, and one Home Assistant cannot read says why.
func TestTemplatesAndConditionsAreTriedAgainstTheHome(t *testing.T) {
	lightOffAfter(t)
	lightSet(t, "turn_on", map[string]any{"brightness": 100})

	rendered := call(t, "template_render", map[string]any{"template": "{{ states('" + suiteLight + "') }}\n{{ level * 2 }}", "variables": map[string]any{"level": 21}})
	if rendered["rendered"] != "on\n42" {
		t.Errorf("rendering a template answered %q", rendered["rendered"])
	}
	if said := refused(t, "template_render", map[string]any{"template": "{{ tools_suite_nothing.x }}"}); !strings.Contains(said, "tools_suite_nothing") {
		t.Errorf("a template that fails: %s", said)
	}

	on := map[string]any{"condition": "state", "entity_id": suiteLight, "state": "on"}
	off := map[string]any{"condition": "state", "entity_id": suiteLight, "state": "off"}
	if got := call(t, "condition_test", map[string]any{"condition": on}); !acctest.IsBool(got["passes"], true) {
		t.Errorf("the light is on, and a condition that it is answered %v", got)
	}
	if got := call(t, "condition_test", map[string]any{"condition": []any{on, off}}); !acctest.IsBool(got["passes"], false) {
		t.Errorf("a list with a condition that fails answered %v", got)
	}
	templated := map[string]any{"condition": "template", "value_template": "{{ level > 20 }}"}
	if got := call(t, "condition_test", map[string]any{"condition": templated, "variables": map[string]any{"level": 21}}); !acctest.IsBool(got["passes"], true) {
		t.Errorf("a template condition given its variable answered %v", got)
	}
	if said := refused(t, "condition_test", map[string]any{"condition": map[string]any{"condition": "tools_suite_nonsense"}}); !strings.Contains(said, "tools_suite_nonsense") {
		t.Errorf("a condition that is not one: %s", said)
	}
}
