//go:build acceptance

package homeassistant_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
)

// webHelper is the helper the suite sets up, changes and removes: a sensor of how fast another one changes.
const (
	webHelper     = "derivative"
	webHelperName = "Suite Web Helper"
	webSubentry   = "Suite Web Part"
	// a repair of the pretend integration's that is walked through to its end, which the sweep's own repair is not
	webRepair = "out_of_blinker_fluid"
)

// entriesOf are the set-ups of an integration, as the web API lists them.
func entriesOf(ctx context.Context, t *testing.T, api *homeassistantwebclient.Client, integration string) []map[string]any {
	t.Helper()

	listed, err := api.Config.GetConfigConfigEntriesEntry(ctx, homeassistantweb.GetConfigConfigEntriesEntryOptions{Domain: integration})
	if err != nil {
		t.Fatal(err)
	}

	return said[[]map[string]any](t, listed.Answer)
}

// An integration is set up by answering its questions, has its options changed the same way, is reloaded and is removed.
func TestAnIntegrationIsSetUpChangedReloadedAndRemovedOverTheWebAPI(t *testing.T) {
	api := web(t)
	ctx := t.Context()
	after := ktenv.CleanupContext(t)

	// what there is to set up names it, as a helper
	helpers, err := api.Config.GetConfigConfigEntriesFlowHandlers(ctx, "helper")
	if err != nil {
		t.Fatal(err)
	}
	if all := said[[]string](t, helpers.Answer); !slices.Contains(all, webHelper) {
		t.Fatalf("%s is not among the helpers there are to set up: %v", webHelper, all)
	}

	// one a run cut short left behind is removed first
	for _, entry := range entriesOf(ctx, t, api, webHelper) {
		if _, err := api.Config.DeleteConfigConfigEntriesEntryByEntryId(ctx, textOf(entry["entry_id"])); err != nil {
			t.Fatal(err)
		}
	}

	// the first question, and its answer
	asked, err := api.Config.PostConfigConfigEntriesFlow(ctx, raw(t, map[string]any{"handler": webHelper}))
	if err != nil {
		t.Fatal(err)
	}
	question := said[map[string]any](t, asked.Answer)
	if question["type"] != "form" || question["step_id"] != "user" {
		t.Fatalf("setting up a %s starts with %v, want a form", webHelper, question)
	}

	// an answer that will not do is asked again, and says what is wrong with it
	if _, err := api.Config.PostConfigConfigEntriesFlowByFlowId(ctx, textOf(question["flow_id"]), raw(t, map[string]any{"name": webHelperName})); !refusedWith(err, http.StatusBadRequest) {
		t.Errorf("an answer with no source = %v, want a 400", err)
	}

	answered, err := api.Config.PostConfigConfigEntriesFlowByFlowId(ctx, textOf(question["flow_id"]), raw(t, map[string]any{"name": webHelperName, "source": "sensor.outside_temperature", "round": 2, "time_window": map[string]any{"seconds": 0}, "unit_time": "h"}))
	if err != nil {
		t.Fatal(err)
	}
	made := said[map[string]any](t, answered.Answer)
	entry := textOf(said[map[string]any](t, made["result"])["entry_id"])
	if made["type"] != "create_entry" || entry == "" {
		t.Fatalf("answering the question ended in %v, want an entry made", made)
	}
	t.Cleanup(func() { _, _ = api.Config.DeleteConfigConfigEntriesEntryByEntryId(after, entry) })

	if listed := entriesOf(ctx, t, api, webHelper); len(listed) != 1 || listed[0]["entry_id"] != entry || listed[0]["title"] != webHelperName {
		t.Errorf("the helpers set up are %v, want the one made", listed)
	}

	// its options are changed by answering a question too
	options, err := api.Config.PostConfigConfigEntriesOptionsFlow(ctx, raw(t, map[string]any{"handler": entry}))
	if err != nil {
		t.Fatal(err)
	}
	changed, err := api.Config.PostConfigConfigEntriesOptionsFlowByFlowId(ctx, flowID(t, options.Answer), raw(t, map[string]any{"source": "sensor.outside_temperature", "round": 4, "time_window": map[string]any{"seconds": 0}, "unit_time": "h"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, changed.Answer); got["type"] != "create_entry" {
		t.Errorf("changing the options ended in %v, want them kept", got)
	}

	reloaded, err := api.Config.PostConfigConfigEntriesEntryByEntryIdReload(ctx, entry)
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, reloaded.Answer); said[bool](t, got["require_restart"]) {
		t.Errorf("reloading answered %v, want no restart needed", got)
	}

	if _, err := api.Config.DeleteConfigConfigEntriesEntryByEntryId(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if listed := entriesOf(ctx, t, api, webHelper); len(listed) != 0 {
		t.Errorf("the helper is still set up after it was removed: %v", listed)
	}
	if _, err := api.Config.PostConfigConfigEntriesEntryByEntryIdReload(ctx, entry); !refusedWith(err, http.StatusNotFound) {
		t.Errorf("reloading what was removed = %v, want a 404", err)
	}
}

// A part is added to an integration that takes parts of its own, by answering its question.
func TestAPartIsAddedToAnIntegrationOverTheWebAPI(t *testing.T) {
	_, ha := live(t)
	api := web(t)
	ctx := t.Context()
	after := ktenv.CleanupContext(t)

	entry := homeassistant.ConfigEntryID(textOf(entriesOf(ctx, t, api, sweepIssues)[0]["entry_id"]))

	// the suite's part, by name, removed before and after
	remove := func(ctx context.Context) {
		parts, err := ha.ConfigEntriesSubentries.List(ctx, homeassistant.ConfigEntriesSubentriesListFields{EntryId: entry})
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range said[[]map[string]any](t, parts.Answer) {
			if part["title"] == webSubentry {
				if _, err := ha.ConfigEntriesSubentries.Delete(ctx, homeassistant.ConfigEntriesSubentriesDeleteFields{EntryId: entry, SubentryId: textOf(part["subentry_id"])}); err != nil {
					t.Errorf("removing the suite's part: %v", err)
				}
			}
		}
	}
	remove(ctx)
	t.Cleanup(func() { remove(after) })

	asked, err := api.Config.PostConfigConfigEntriesSubentriesFlow(ctx, raw(t, map[string]any{"handler": []string{string(entry), "entity"}}))
	if err != nil {
		t.Fatal(err)
	}
	answered, err := api.Config.PostConfigConfigEntriesSubentriesFlowByFlowId(ctx, flowID(t, asked.Answer), raw(t, map[string]any{"name": webSubentry, "state": 15}))
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, answered.Answer); got["type"] != "create_entry" || got["title"] != webSubentry {
		t.Fatalf("answering the question ended in %v, want the part made", got)
	}

	parts, err := ha.ConfigEntriesSubentries.List(ctx, homeassistant.ConfigEntriesSubentriesListFields{EntryId: entry})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, part := range said[[]map[string]any](t, parts.Answer) {
		found = found || part["title"] == webSubentry && part["subentry_type"] == "entity"
	}
	if !found {
		t.Errorf("the part made is not among the integration's: %v", parts.Answer)
	}
}

// A repair is walked through to its end, which puts it right, and the integration is reloaded to raise it again for the next run.
func TestARepairIsWalkedThroughOverTheWebAPI(t *testing.T) {
	_, ha := live(t)
	api := web(t)
	ctx := t.Context()

	raised := func() bool {
		issues, err := ha.Repairs.ListIssues(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, issue := range issues.Answer.Issues {
			if issue.Domain == sweepIssues && issue.IssueId == webRepair {
				return true
			}
		}

		return false
	}
	// raised again by reloading the integration that raises it at each start
	raise := func(ctx context.Context) {
		if _, err := api.Config.PostConfigConfigEntriesEntryByEntryIdReload(ctx, textOf(entriesOf(ctx, t, api, sweepIssues)[0]["entry_id"])); err != nil {
			t.Fatal(err)
		}
	}
	if !raised() {
		raise(ctx)
	}
	if !raised() {
		t.Fatalf("the pretend integration has no repair called %s", webRepair)
	}
	t.Cleanup(func() { raise(ktenv.CleanupContext(t)) })

	asked, err := api.Repairs.PostRepairsIssuesFix(ctx, raw(t, map[string]any{"handler": sweepIssues, "issue_id": webRepair}))
	if err != nil {
		t.Fatal(err)
	}
	question := said[map[string]any](t, asked.Answer)
	if question["type"] != "form" {
		t.Fatalf("the repair starts with %v, want a form to confirm", question)
	}

	done, err := api.Repairs.PostRepairsIssuesFixByFlowId(ctx, textOf(question["flow_id"]), raw(t, map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, done.Answer); got["type"] != "create_entry" {
		t.Errorf("confirming ended in %v, want the repair done", got)
	}
	if raised() {
		t.Error("the repair is still raised after it was walked through")
	}

	// a repair nothing raised cannot be started
	if _, err := api.Repairs.PostRepairsIssuesFix(ctx, raw(t, map[string]any{"handler": sweepIssues, "issue_id": "suite-none"})); !refusedWith(err, http.StatusNotFound) && !refusedWith(err, http.StatusBadRequest) {
		t.Errorf("starting a repair nothing raised = %v, want it refused", err)
	}
}

// A setup that starts with a menu goes on to the form picked, and is stopped; one of an integration set up once already stops at once and
// says why.
func TestASetupOffersAMenuOrStopsOverTheWebAPI(t *testing.T) {
	api := web(t)
	ctx := t.Context()
	after := ktenv.CleanupContext(t)

	asked, err := api.Config.PostConfigConfigEntriesFlow(ctx, raw(t, map[string]any{"handler": "template"}))
	if err != nil {
		t.Fatal(err)
	}
	menu := said[map[string]any](t, asked.Answer)
	flow := textOf(menu["flow_id"])
	t.Cleanup(func() { _, _ = api.Config.DeleteConfigConfigEntriesFlowByFlowId(after, flow) })
	if menu["type"] != "menu" || !strings.Contains(fmt.Sprint(menu["menu_options"]), "sensor") {
		t.Fatalf("setting up a template starts with %v, want a menu with a sensor on it", menu)
	}

	picked, err := api.Config.PostConfigConfigEntriesFlowByFlowId(ctx, flow, raw(t, map[string]any{"next_step_id": "sensor"}))
	if err != nil {
		t.Fatal(err)
	}
	if form := said[map[string]any](t, picked.Answer); form["type"] != "form" || form["step_id"] != "sensor" || len(said[[]any](t, form["data_schema"])) == 0 {
		t.Errorf("picking a sensor goes on to %v, want its form", form)
	}
	if _, err := api.Config.DeleteConfigConfigEntriesFlowByFlowId(ctx, flow); err != nil {
		t.Errorf("stopping the setup: %v", err)
	}
	if _, err := api.Config.GetConfigConfigEntriesFlowByFlowId(ctx, flow); !refusedWith(err, http.StatusNotFound) {
		t.Errorf("reading a stopped setup = %v, want a 404", err)
	}

	stopped, err := api.Config.PostConfigConfigEntriesFlow(ctx, raw(t, map[string]any{"handler": "mqtt"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, stopped.Answer); got["type"] != "abort" || got["reason"] != "single_instance_allowed" {
		t.Errorf("setting up the broker again ended in %v, want it stopped as one set up already", got)
	}
}
