//go:build acceptance

package homeassistant_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
)

// brokenKey is the automation the tests here write, which fails at its last step.
const brokenKey = "suite_broken"

// broken writes an automation that turns the pretend light on and then calls an action no integration has, removed when the test ends, and
// answers its entity once Home Assistant runs it.
func broken(t *testing.T, api *homeassistantwebclient.Client, ha *homeassistantclient.Client) homeassistant.EntityID {
	t.Helper()
	ctx := t.Context()

	config := map[string]any{
		"alias": "Suite Broken", "description": "fails at its last step", "mode": "queued", "max": 3,
		"triggers":   []any{map[string]any{"trigger": "event", "event_type": "suite_broken_go"}},
		"conditions": []any{map[string]any{"condition": "template", "value_template": "{{ true }}"}},
		"actions": []any{
			map[string]any{"variables": map[string]any{"step": 1}},
			map[string]any{"action": "light.turn_on", "target": map[string]any{"entity_id": string(sweepLight)}},
			map[string]any{"action": "suite_nothing.nothing"},
		},
	}
	if _, err := api.Config.PostConfigAutomationConfigByConfigKey(ctx, brokenKey, raw(t, config)); err != nil {
		t.Fatalf("writing the automation: %v", err)
	}
	t.Cleanup(func() { _, _ = api.Config.DeleteConfigAutomationConfigByConfigKey(ktenv.CleanupContext(t), brokenKey) })

	const entity = homeassistant.EntityID("automation.suite_broken")
	for range 50 {
		if stateOf(ctx, t, ha, entity) == "on" {
			return entity
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("%s is not on ten seconds after it was written", entity)

	return ""
}

// lightOff turns the pretend light off, so that an automation turning it on is a change.
func lightOff(ctx context.Context, t *testing.T, ha *homeassistantclient.Client) {
	t.Helper()

	if _, err := ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "light", Service: "turn_off", Target: new(homeassistant.FieldsTarget{EntityId: sweepLight})}); err != nil {
		t.Fatalf("turning %s off: %v", sweepLight, err)
	}
}

// ran sets off an automation, its conditions checked as when its trigger sets it off, and answers its run once that has finished.
func ran(ctx context.Context, t *testing.T, ha *homeassistantclient.Client, entity homeassistant.EntityID, key string) homeassistant.TraceListResultItem {
	t.Helper()

	before, err := ha.Trace.List(ctx, homeassistant.TraceListFields{Domain: "automation", ItemId: key})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "automation", Service: "trigger", ServiceData: map[string]any{"skip_condition": false}, Target: new(homeassistant.FieldsTarget{EntityId: entity})}); err != nil {
		t.Fatalf("setting off %s: %v", entity, err)
	}

	for range 50 {
		runs, err := ha.Trace.List(ctx, homeassistant.TraceListFields{Domain: "automation", ItemId: key})
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range runs.Answer {
			old := slices.ContainsFunc(before.Answer, func(r homeassistant.TraceListResultItem) bool { return r.RunId == run.RunId })
			if !old && run.State == "stopped" {
				return run
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("%s has no finished run ten seconds after it was set off", entity)

	return homeassistant.TraceListResultItem{}
}

// An automation that fails says, in its list of runs and in the run itself, which step failed and why, and what each step before it did.
func TestABrokenAutomationsRunSaysWhereItFailed(t *testing.T) {
	_, ha := live(t)
	api := web(t)
	ctx := t.Context()

	entity := broken(t, api, ha)
	lightOff(ctx, t, ha)
	run := ran(ctx, t, ha, entity, brokenKey)
	if run.ScriptExecution != "error" || run.LastStep != "action/2" || run.Error != "Action suite_nothing.nothing not found" {
		t.Errorf("the run ended %s at %s with %q, want error at action/2 for want of the action", run.ScriptExecution, run.LastStep, run.Error)
	}

	got, err := ha.Trace.Get(ctx, homeassistant.TraceGetFields{Domain: "automation", ItemId: brokenKey, RunId: run.RunId})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"trigger", "condition/0", "action/0", "action/1", "action/2"} {
		if len(got.Answer.Trace[step]) == 0 {
			t.Errorf("the run has nothing at %s: %v", step, got.Answer.Trace)
		}
	}
	if steps := got.Answer.Trace["action/2"]; len(steps) == 0 || steps[0].Error != run.Error {
		t.Errorf("the failed step says %+v, want why it failed", steps)
	}
	if steps := got.Answer.Trace["action/1"]; len(steps) == 0 || steps[0].ChildId == nil || steps[0].ChildId.ItemId != "suite_automation" {
		t.Errorf("turning the light on set off %+v, want the suite's own automation", steps)
	}
	if got.Answer.Config["alias"] != "Suite Broken" {
		t.Errorf("the run was of %v, want the automation as it was written", got.Answer.Config)
	}

	// the file holds what was written, every part of it
	written, err := api.Config.GetConfigAutomationConfigByConfigKey(ctx, brokenKey)
	if err != nil {
		t.Fatal(err)
	}
	config := said[map[string]any](t, written.Answer)
	for _, part := range []string{"alias", "description", "mode", "max", "triggers", "conditions", "actions"} {
		if config[part] == nil {
			t.Errorf("the automation reads back without its %s: %v", part, config)
		}
	}
}

// An automation's parts are checked each on its own, and the ones that are wrong say where.
func TestAnAutomationsPartsAreCheckedOneByOne(t *testing.T) {
	_, ha := live(t)

	checked, err := ha.Core.ValidateConfig(t.Context(), homeassistant.ValidateConfigFields{
		Triggers:   []any{map[string]any{"trigger": "suite_nonsense"}},
		Conditions: []any{map[string]any{"condition": "state", "entity_id": string(sweepLight), "state": "on"}},
		Actions:    []any{map[string]any{"action": "light.turn_on", "suite_bogus": 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if c := checked.Answer.Conditions; c == nil || !c.Valid {
		t.Errorf("the conditions were checked as %+v, want them valid", c)
	}
	if c := checked.Answer.Triggers; c == nil || c.Valid || !strings.Contains(c.Error, "suite_nonsense") {
		t.Errorf("the triggers were checked as %+v, want the one that is no trigger named", c)
	}
	if c := checked.Answer.Actions; c == nil || c.Valid || !strings.Contains(c.Error, "suite_bogus") {
		t.Errorf("the actions were checked as %+v, want the setting no action takes named", c)
	}
}

// The logbook says that an automation turned the light on.
func TestTheLogbookSaysWhatAnAutomationChanged(t *testing.T) {
	_, ha := live(t)
	api := web(t)
	ctx := t.Context()

	lightOff(ctx, t, ha)
	start := time.Now().Add(-time.Second)
	ran(ctx, t, ha, broken(t, api, ha), brokenKey)

	// what happened is written to the database a moment after it happens
	for range 50 {
		events, err := ha.Logbook.GetEvents(ctx, homeassistant.LogbookGetEventsFields{StartTime: homeassistant.Time{Time: start}, EntityIds: []homeassistant.EntityID{sweepLight}})
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(events.Answer, func(e homeassistant.LogbookGetEventsResultItem) bool {
			return e.State == "on" && e.ContextEntityId == "automation.suite_broken"
		}) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Errorf("the logbook does not say that automation.suite_broken turned %s on", sweepLight)
}

// suiteBlueprintAddress is where Home Assistant serves the suites' blueprint from itself, as a site on the web serves one.
var suiteBlueprintAddress = testenv.Local("suite_import_blueprint.yaml")

// A blueprint is fetched from an address, which saves nothing, then saved, listed with what it asks for, and removed.
func TestABlueprintIsImportedFromAnAddressSavedAndRemoved(t *testing.T) {
	_, ha := live(t)
	ctx := t.Context()

	fetched, err := ha.Blueprint.Import(ctx, homeassistant.BlueprintImportFields{Url: suiteBlueprintAddress})
	if err != nil {
		t.Fatal(err)
	}
	got := fetched.Answer
	if got == nil || got.Blueprint == nil || got.Blueprint.Metadata == nil || got.Blueprint.Metadata.Name != "Suite Imported Blueprint" || got.RawData == "" || got.SuggestedFilename != "127.0.0.1/suite_import_blueprint" {
		t.Fatalf("fetching the blueprint answered %+v", got)
	}

	const path = "suite/imported.yaml"
	t.Cleanup(func() {
		_, _ = ha.Blueprint.Delete(ktenv.CleanupContext(t), homeassistant.BlueprintDeleteFields{Domain: "automation", Path: path})
	})
	if _, err := ha.Blueprint.Save(ctx, homeassistant.BlueprintSaveFields{Domain: "automation", Path: path, Yaml: got.RawData, SourceUrl: suiteBlueprintAddress}); err != nil {
		t.Fatal(err)
	}

	listed, err := ha.Blueprint.List(ctx, homeassistant.BlueprintListFields{Domain: "automation"})
	if err != nil {
		t.Fatal(err)
	}
	saved := listed.Answer[path].Metadata
	if saved == nil || saved.SourceUrl != suiteBlueprintAddress || saved.Input["light"].Selector == nil {
		t.Errorf("the saved blueprint is listed as %+v", saved)
	}

	if _, err := ha.Blueprint.Delete(ctx, homeassistant.BlueprintDeleteFields{Domain: "automation", Path: path}); err != nil {
		t.Fatal(err)
	}
}

// A script that stops with a response answers it to the call that ran it.
func TestAScriptAnswersWhatItWasAskedFor(t *testing.T) {
	_, ha := live(t)
	api := web(t)
	ctx := t.Context()

	const key = "suite_answering"
	script := map[string]any{"alias": "Suite Answering", "sequence": []any{
		map[string]any{"variables": map[string]any{"answer": map[string]any{"doubled": "{{ given * 2 }}"}}},
		map[string]any{"stop": "done", "response_variable": "answer"},
	}}
	if _, err := api.Config.PostConfigScriptConfigByConfigKey(ctx, key, raw(t, script)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = api.Config.DeleteConfigScriptConfigByConfigKey(ktenv.CleanupContext(t), key) })
	for i := 0; stateOf(ctx, t, ha, "script."+key) != "off"; i++ {
		if i == 50 {
			t.Fatalf("script.%s is not there ten seconds after it was written", key)
		}
		time.Sleep(200 * time.Millisecond)
	}

	answered, err := ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "script", Service: key, ServiceData: map[string]any{"given": 21}, ReturnResponse: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	if response, ok := answered.Answer.Response.(map[string]any); !ok || response["doubled"] != float64(42) {
		t.Errorf("the script answered %#v, want 42 doubled from 21", answered.Answer.Response)
	}
}
