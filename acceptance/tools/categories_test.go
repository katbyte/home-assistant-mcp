//go:build acceptance

package tools_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// Journey: a category of helpers and one of automations are made with the same name, a toggle of the suite's own is put in the helpers' one
// by that name, the empty one is found by audit_categories, the name is refused as meaning two until its page is given, the toggle is taken
// out again, and both categories are removed.
func TestJourneyCategoriesAreMadeFilledChangedAndRemoved(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	name := "Tools Suite Modes " + run

	toggle := acctest.Str(acctest.Object(t, call(t, "helper_create", map[string]any{"kind": "toggle", "name": "Tools Suite Sorted " + run})["helper"], "helper")["entity_id"])
	t.Cleanup(func() { call(t, "helper_delete", map[string]any{"helpers": []string{toggle}}) })

	ids := map[string]string{}
	for _, scope := range []string{"helpers", "automation"} {
		made := acctest.Object(t, call(t, "category_create", map[string]any{"scope": scope, "name": name, "icon": "mdi:shape"})["category"], "category")
		ids[scope] = acctest.Str(made["category_id"])
		t.Cleanup(func() {
			_, _ = ha.ConfigCategoryRegistry.Delete(ktenv.CleanupContext(t), homeassistant.ConfigCategoryRegistryDeleteFields{CategoryId: ids[scope], Scope: scope})
		})
	}

	if said := changesOf(call(t, "entity_update", map[string]any{"entities": []string{toggle}, "category": name})); said != toggle+": put it in the category "+name {
		t.Errorf("filing the toggle said %q", said)
	}
	listed := acctest.Rows(t, call(t, "category_list", map[string]any{"query": run})["categories"], "categories")
	if len(listed) != 2 || listed[0]["scope"] != "automation" || len(acctest.Texts(listed[0]["entities"])) != 0 || listed[1]["scope"] != "helpers" || !slices.Equal(acctest.Texts(listed[1]["entities"]), []string{toggle}) {
		t.Errorf("the categories were listed as %v", listed)
	}
	if !slices.ContainsFunc(findings(t, "audit_categories", nil)["empty"], func(f map[string]any) bool { return f["id"] == ids["automation"] }) {
		t.Error("audit_categories did not find the empty category of automations")
	}

	if said := refused(t, "category_update", map[string]any{"category": name, "name": "Tools Suite Kinds " + run}); !strings.Contains(said, "2 categories are named") {
		t.Errorf("a name two pages have: %s", said)
	}
	renamed := acctest.Object(t, call(t, "category_update", map[string]any{"category": name, "scope": "helpers", "name": "Tools Suite Kinds " + run, "icon": "none"})["category"], "category")
	if renamed["name"] != "Tools Suite Kinds "+run || renamed["icon"] != nil || !slices.Equal(acctest.Texts(renamed["entities"]), []string{toggle}) {
		t.Errorf("renaming answered %v", renamed)
	}

	if said := changesOf(call(t, "entity_update", map[string]any{"entities": []string{toggle}, "category": "none"})); said != toggle+": took it out of its category" {
		t.Errorf("taking the toggle out said %q", said)
	}

	if said := changesOf(call(t, "category_delete", map[string]any{"categories": []string{ids["helpers"], ids["automation"]}})); !strings.Contains(said, "removed the category Tools Suite Kinds "+run+" of helpers, which had nothing in it") {
		t.Errorf("removing said %q", said)
	}
	if left := acctest.Rows(t, call(t, "category_list", map[string]any{"query": run})["categories"], "categories"); len(left) != 0 {
		t.Errorf("after removing, listed %v", left)
	}
}
