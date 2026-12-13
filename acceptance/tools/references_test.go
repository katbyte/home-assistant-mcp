//go:build acceptance

package tools_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// Journey: a toggle named by an automation and a dashboard is removed, and the audit finds both naming what is not there.
func TestJourneyWhatNamesAnEntityThatIsGoneIsAudited(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	toggle := acctest.Str(acctest.Object(t, call(t, "helper_create", map[string]any{"kind": "toggle", "name": "Tools Suite Gone " + run})["helper"], "helper")["entity_id"])
	t.Cleanup(func() { _, _ = suite.Invoke("helper_delete", map[string]any{"helpers": []string{toggle}}) })

	automation := acctest.Str(call(t, "automation_save", map[string]any{"config": map[string]any{
		"alias":    "Tools Suite Gone " + run,
		"triggers": []any{map[string]any{"trigger": "state", "entity_id": toggle, "to": "on"}},
		"actions":  []any{map[string]any{"action": "persistent_notification.create", "data": map[string]any{"message": "{{ states('" + toggle + "') }}"}}},
	}})["entity_id"])
	removedAfter(t, automation)

	url := "tools-suite-gone-" + run
	call(t, "dashboard_create", map[string]any{"title": "Tools Suite Gone " + run, "url": url})
	t.Cleanup(func() {
		got, _ := ha.LovelaceDashboards.List(ktenv.CleanupContext(t))
		for _, d := range got.Answer {
			if d.UrlPath == url {
				_, _ = ha.LovelaceDashboards.Delete(ktenv.CleanupContext(t), homeassistant.LovelaceDashboardsDeleteFields{DashboardId: d.Id})
			}
		}
	})
	call(t, "dashboard_save", map[string]any{"dashboard": url, "config": map[string]any{"views": []any{map[string]any{"title": "Home", "cards": []any{map[string]any{"type": "tile", "entity": toggle}}}}}})

	// what names the toggle, as the audit finds it
	naming := func() map[string]string {
		t.Helper()

		out := map[string]string{}
		for _, f := range acctest.Rows(t, call(t, "audit_references", map[string]any{"limit": 500})["findings"], "findings") {
			if id := acctest.Str(f["id"]); (id == automation || id == url) && strings.Contains(acctest.Str(f["detail"]), toggle) {
				out[id] = acctest.Str(f["check"])
			}
		}

		return out
	}
	if found := naming(); len(found) != 0 {
		t.Fatalf("while the toggle is there, the audit found %v", found)
	}

	call(t, "helper_delete", map[string]any{"helpers": []string{toggle}})
	if found := naming(); len(found) != 2 || found[automation] != "entity_missing" || found[url] != "entity_missing" {
		t.Errorf("with the toggle gone, the audit found %v, want the automation and the dashboard", found)
	}
}
