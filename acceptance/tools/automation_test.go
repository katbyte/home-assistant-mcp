//go:build acceptance

package tools_test

import (
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// suiteLight is the pretend light the tests' automations turn on.
const suiteLight = "light.bed_light"

// brokenAutomation is an automation that turns the pretend light on and then calls an action no integration has.
func brokenAutomation(alias string) map[string]any {
	return map[string]any{
		"alias":       alias,
		"description": "fails at its last step",
		"triggers":    []any{map[string]any{"trigger": "event", "event_type": "tools_suite_never"}},
		"actions": []any{
			map[string]any{"action": "light.turn_on", "target": map[string]any{"entity_id": suiteLight}},
			map[string]any{"action": "tools_suite.nothing"},
		},
	}
}

// removedAfter has an automation removed when the test ends, whatever became of it.
func removedAfter(t *testing.T, id string) {
	t.Helper()

	t.Cleanup(func() {
		_, _ = ha.Core.CallService(ktenv.CleanupContext(t), homeassistant.CallServiceFields{Domain: "light", Service: "turn_off", Target: &homeassistant.FieldsTarget{EntityId: suiteLight}})
		_, _ = suite.Invoke("automation_delete", map[string]any{"automations": []any{id}})
	})
}

// An automation written in configuration.yaml is read whole, and said to be one no tool can change.
func TestAutomationGetReadsOneWrittenInTheConfiguration(t *testing.T) {
	got := call(t, "automation_get", map[string]any{"automation": "suite_automation"})

	if got["entity_id"] != "automation.suite_automation" || got["name"] != "Suite Automation" || got["state"] != "on" || !acctest.IsBool(got["editable"], false) {
		t.Errorf("the suite's automation is %v", got)
	}
	config := acctest.Object(t, got["config"], "config")
	if len(acctest.RowsOfAny(config["triggers"])) != 1 || len(acctest.RowsOfAny(config["actions"])) != 1 {
		t.Errorf("its config reads %v, want its trigger and its action", config)
	}

	if said := refused(t, "automation_get", map[string]any{"automation": "automation.tools_suite_nowhere"}); !strings.Contains(said, "entity_list") {
		t.Errorf("an automation that is not there: %s", said)
	}
	if said := refused(t, "automation_save", map[string]any{"automation": "suite_automation", "config": brokenAutomation("Suite Automation")}); !strings.Contains(said, "configuration.yaml") {
		t.Errorf("changing one written in configuration.yaml: %s", said)
	}
	if said := refused(t, "automation_delete", map[string]any{"automations": []any{"automation.suite_automation"}}); !strings.Contains(said, "configuration.yaml") {
		t.Errorf("removing one written in configuration.yaml: %s", said)
	}
}

// A config is checked part by part, and what it names that is not there is said apart from what Home Assistant refuses.
func TestAutomationCheckSaysWhatIsRefusedAndWhatIsMissing(t *testing.T) {
	bad := call(t, "automation_check", map[string]any{"config": map[string]any{
		"triggers": []any{map[string]any{"trigger": "tools_suite_nonsense"}},
		"actions":  []any{map[string]any{"action": "light.turn_on", "target": map[string]any{"entity_id": suiteLight}}},
	}})
	problems := acctest.Rows(t, bad["problems"], "problems")
	if !acctest.IsBool(bad["valid"], false) || len(problems) != 1 || problems[0]["part"] != "triggers" || !strings.Contains(acctest.Str(problems[0]["message"]), "tools_suite_nonsense") {
		t.Errorf("a trigger that is not one is checked as %v", bad)
	}

	missing := call(t, "automation_check", map[string]any{"config": brokenAutomation("Tools Suite Missing")})
	warnings := acctest.Rows(t, missing["warnings"], "warnings")
	if !acctest.IsBool(missing["valid"], true) || len(warnings) != 1 || warnings[0]["part"] != "action" || warnings[0]["at"] != "actions[1].action" {
		t.Errorf("an action no integration has is checked as %v", missing)
	}

	saved := call(t, "automation_check", map[string]any{"automation": "automation.suite_automation"})
	if !acctest.IsBool(saved["valid"], true) || saved["warnings"] != nil {
		t.Errorf("the suite's own automation is checked as %v", saved)
	}

	if said := refused(t, "automation_check", nil); !strings.Contains(said, "one of the two") {
		t.Errorf("a check of nothing: %s", said)
	}
}

// A dry run says what would be and leaves Home Assistant as it was.
func TestAutomationWritesInADryRunChangeNothing(t *testing.T) {
	made := call(t, "automation_save", map[string]any{"config": brokenAutomation("Tools Suite Dry"), "dry_run": true})
	if !acctest.IsBool(made["changed"], true) || !strings.HasPrefix(strings.Join(acctest.Texts(made["changes"]), ""), "would have made") || made["entity_id"] != nil {
		t.Errorf("a dry run of a new automation answered %v", made)
	}
	if rows := everyRow(t, "entity_list", "entities", map[string]any{"domain": "automation", "query": "tools_suite_dry"}); len(rows) != 0 {
		t.Errorf("a dry run made %v", rows)
	}

	off := call(t, "automation_update", map[string]any{"automation": "suite_automation", "enabled": false, "dry_run": true})
	if !acctest.IsBool(off["changed"], true) || off["state"] != "on" {
		t.Errorf("a dry run of turning the suite's automation off answered %v", off)
	}
	if got := call(t, "automation_get", map[string]any{"automation": "suite_automation"}); got["state"] != "on" {
		t.Errorf("a dry run turned the suite's automation %v", got["state"])
	}
}

// Journey: an automation is made broken, set off, found failing by its trace, read, fixed, set off again, renamed, turned off and on, and
// removed; at each step what the tool says is what Home Assistant then holds.
func TestJourneyABrokenAutomationIsTracedFixedAndRemoved(t *testing.T) {
	saved := call(t, "automation_save", map[string]any{"config": brokenAutomation("Tools Suite Broken")})
	id := acctest.Str(saved["id"])
	removedAfter(t, id)
	entity := acctest.Str(saved["entity_id"])
	warnings := acctest.Rows(t, saved["warnings"], "warnings")
	if !acctest.IsBool(saved["changed"], true) || entity != "automation.tools_suite_broken" || saved["state"] != "on" || len(warnings) != 1 || !strings.Contains(acctest.Str(warnings[0]["message"]), "tools_suite.nothing") {
		t.Fatalf("saving the broken automation answered %v", saved)
	}
	if after := acctest.Object(t, saved["after"], "after"); after["id"] != id || after["description"] != "fails at its last step" {
		t.Errorf("it reads back as %v", after)
	}

	// set off, it fails at the action no integration has
	ran := call(t, "automation_run", map[string]any{"automation": entity})
	run := acctest.Object(t, ran["run"], "run")
	if run["outcome"] != "error" || run["last_step"] != "action/1" || !strings.Contains(acctest.Str(run["error"]), "tools_suite.nothing") {
		t.Fatalf("running it answered %v", ran)
	}
	if got := call(t, "entity_get", map[string]any{"entity_id": suiteLight}); got["state"] != "on" {
		t.Errorf("its first step left the light %v", got["state"])
	}

	// its runs list the one that failed, and that run says step by step what happened
	runs := call(t, "automation_trace", map[string]any{"automation": id})
	if rows := acctest.Rows(t, runs["runs"], "runs"); len(rows) != 1 || rows[0]["run_id"] != run["run_id"] {
		t.Errorf("its runs are %v, want the one that failed", runs)
	}
	steps := call(t, "automation_trace", map[string]any{"automation": entity, "run_id": run["run_id"]})
	taken := acctest.Rows(t, steps["steps"], "steps")
	paths := make([]string, 0, len(taken))
	var failed []string
	for _, step := range taken {
		paths = append(paths, acctest.Str(step["path"]))
		if step["error"] != nil {
			failed = append(failed, acctest.Str(step["path"]))
		}
	}
	if strings.Join(paths, " ") != "trigger action/0 action/1" || strings.Join(failed, " ") != "action/1" {
		t.Errorf("the run's steps are %v with %v failing, want trigger, two actions and the second failing", paths, failed)
	}
	if config := acctest.Object(t, steps["config"], "config"); config["alias"] != "Tools Suite Broken" {
		t.Errorf("the run ran with %v", config)
	}

	// fixed, by reading it and saving it back with the broken action taken out
	got := call(t, "automation_get", map[string]any{"automation": entity})
	if !acctest.IsBool(got["editable"], true) {
		t.Fatalf("an automation saved by automation_save is not editable: %v", got)
	}
	config := acctest.Object(t, got["config"], "config")
	config["actions"] = acctest.RowsOfAny(config["actions"])[:1]
	fixed := call(t, "automation_save", map[string]any{"automation": entity, "config": config})
	if !acctest.IsBool(fixed["changed"], true) || strings.Join(acctest.Texts(fixed["changes"]), "") != "changed the actions of "+entity || fixed["warnings"] != nil {
		t.Errorf("saving the fix answered %v", fixed)
	}
	if again := call(t, "automation_save", map[string]any{"automation": id, "config": config}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("saving it unchanged answered %v", again)
	}
	if run := acctest.Object(t, call(t, "automation_run", map[string]any{"automation": entity})["run"], "run"); run["outcome"] != "finished" || run["error"] != nil {
		t.Errorf("the fixed automation ran as %v", run)
	}

	// renamed and made to queue, which keeps its entity_id; turned off and on
	updated := call(t, "automation_update", map[string]any{"automation": entity, "alias": "Tools Suite Fixed", "mode": "queued"})
	if !acctest.IsBool(updated["changed"], true) || len(acctest.Texts(updated["changes"])) != 2 || updated["name"] != "Tools Suite Fixed" || updated["mode"] != "queued" || updated["entity_id"] != entity {
		t.Errorf("renaming it answered %v", updated)
	}
	if off := call(t, "automation_update", map[string]any{"automation": entity, "enabled": false}); off["state"] != "off" {
		t.Errorf("turning it off answered %v", off)
	}
	if on := call(t, "automation_update", map[string]any{"automation": entity, "enabled": true}); on["state"] != "on" {
		t.Errorf("turning it on answered %v", on)
	}

	// removed: a dry run leaves it, and then it is gone and its id finds nothing
	if dry := call(t, "automation_delete", map[string]any{"automations": []any{entity}, "dry_run": true}); !acctest.IsBool(dry["changed"], true) || !strings.HasPrefix(strings.Join(acctest.Texts(dry["changes"]), ""), "would have removed") {
		t.Errorf("a dry run of removing it answered %v", dry)
	}
	call(t, "automation_get", map[string]any{"automation": id})
	removed := call(t, "automation_delete", map[string]any{"automations": []any{entity}})
	if !acctest.IsBool(removed["changed"], true) {
		t.Errorf("removing it answered %v", removed)
	}
	if said := refused(t, "automation_get", map[string]any{"automation": id}); !strings.Contains(said, "entity_list") {
		t.Errorf("reading it once removed: %s", said)
	}
}

// What Home Assistant refuses is refused before anything is saved, naming the part.
func TestAutomationSaveRefusesWhatHomeAssistantWould(t *testing.T) {
	said := refused(t, "automation_save", map[string]any{"config": map[string]any{"alias": "Tools Suite Refused", "triggers": []any{map[string]any{"trigger": "tools_suite_nonsense"}}, "actions": []any{}}})
	if !strings.Contains(said, "nothing was saved") || !strings.Contains(said, "triggers") {
		t.Errorf("saving an automation with a trigger that is not one: %s", said)
	}
	if rows := everyRow(t, "entity_list", "entities", map[string]any{"domain": "automation", "query": "tools_suite_refused"}); len(rows) != 0 {
		t.Errorf("a refused automation was saved: %v", rows)
	}
}
