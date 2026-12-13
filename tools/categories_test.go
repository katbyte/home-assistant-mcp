package tools

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// sorting is the stand-in server with two automations, one of them in the category Lights, a script, a toggle and a template sensor, which
// are helpers, and an empty category of helpers, keeping what the tools do to them as Home Assistant would.
type sorting struct {
	*homeassistanttest.Home

	mu         sync.Mutex
	entities   []map[string]any
	categories map[string][]map[string]any
	made       int
}

func sorted(t *testing.T) *sorting {
	t.Helper()

	s := &sorting{Home: lived(t), entities: []map[string]any{
		{"entity_id": "automation.porch", "platform": "automation", "categories": map[string]any{}},
		{"entity_id": "automation.hall", "platform": "automation", "categories": map[string]any{"automation": "c-lights"}},
		{"entity_id": "script.bed", "platform": "script", "categories": map[string]any{}},
		{"entity_id": "input_boolean.guest", "platform": "input_boolean", "categories": map[string]any{}},
		{"entity_id": "sensor.tpl", "platform": "template", "categories": map[string]any{}},
		{"entity_id": "switch.kettle", "platform": "mqtt", "categories": map[string]any{}},
	}, categories: map[string][]map[string]any{
		"automation": {{"category_id": "c-lights", "name": "Lights", "icon": "mdi:lightbulb"}},
		"helpers":    {{"category_id": "c-modes", "name": "Modes"}},
	}}
	s.Answer("homeassistant/expose_entity/list", map[string]any{"exposed_entities": map[string]any{}})
	s.Answer("manifest/list", []map[string]any{{"domain": "template", "integration_type": "helper"}, {"domain": "mqtt", "integration_type": "hub"}})

	entity := func(id any) map[string]any {
		return s.entities[slices.IndexFunc(s.entities, func(e map[string]any) bool { return e["entity_id"] == id })]
	}
	s.Handle("config/entity_registry/list", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		s.mu.Lock()
		defer s.mu.Unlock()

		return s.entities, nil
	})
	s.Handle("config/entity_registry/get", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		s.mu.Lock()
		defer s.mu.Unlock()

		return maps.Clone(entity(recordOf(sent)["entity_id"])), nil
	})
	s.Handle("config/entity_registry/update", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)

		s.mu.Lock()
		defer s.mu.Unlock()
		e := entity(asked["entity_id"])
		filed := maps.Clone(objectOf(e["categories"]))
		for scope, id := range objectOf(asked["categories"]) {
			if id == nil {
				delete(filed, scope)
			} else {
				filed[scope] = id
			}
		}
		e["categories"] = filed

		return map[string]any{"entity_entry": e}, nil
	})

	s.Handle("config/category_registry/list", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		s.mu.Lock()
		defer s.mu.Unlock()

		return slices.Clone(s.categories[fmt.Sprint(recordOf(sent)["scope"])]), nil
	})
	s.Handle("config/category_registry/create", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)

		s.mu.Lock()
		defer s.mu.Unlock()
		s.made++
		made := map[string]any{"category_id": fmt.Sprintf("c-new%d", s.made), "name": asked["name"], "icon": asked["icon"]}
		scope := fmt.Sprint(asked["scope"])
		s.categories[scope] = append(s.categories[scope], made)

		return made, nil
	})
	s.Handle("config/category_registry/update", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)

		s.mu.Lock()
		defer s.mu.Unlock()
		for _, c := range s.categories[fmt.Sprint(asked["scope"])] {
			if c["category_id"] == asked["category_id"] {
				for _, field := range []string{"name", "icon"} {
					if v, ok := asked[field]; ok {
						c[field] = v
					}
				}

				return c, nil
			}
		}

		return nil, &homeassistanttest.Refusal{Code: "not_found", Message: "Category ID doesn't exist"}
	})
	s.Handle("config/category_registry/delete", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)
		scope := fmt.Sprint(asked["scope"])

		s.mu.Lock()
		defer s.mu.Unlock()
		s.categories[scope] = slices.DeleteFunc(s.categories[scope], func(c map[string]any) bool { return c["category_id"] == asked["category_id"] })
		for _, e := range s.entities {
			if filed := objectOf(e["categories"]); filed[scope] == asked["category_id"] {
				delete(filed, scope)
			}
		}

		return nil, nil
	})

	return s
}

// inCategories is each category listed as its scope, name and what is in it, such as "automation Lights: automation.hall".
func inCategories(t *testing.T, s *acctest.Suite) []string {
	t.Helper()

	listed := acctest.Rows(t, s.Call(t, "category_list", map[string]any{})["categories"], "categories")
	out := make([]string, 0, len(listed))
	for _, c := range listed {
		out = append(out, fmt.Sprintf("%s %s: %s", c["scope"], c["name"], strings.Join(acctest.Texts(c["entities"]), " ")))
	}

	return out
}

func TestCategoriesAreListedAndAudited(t *testing.T) {
	t.Parallel()

	s := session(t, sorted(t).Home)

	if listed := inCategories(t, s); !slices.Equal(listed, []string{"automation Lights: automation.hall", "helpers Modes: "}) {
		t.Errorf("the categories were listed as %q", listed)
	}
	if said := s.CallErr(t, "category_list", map[string]any{"scope": "lights"}); !strings.Contains(said, "categories are for automation, script, scene or helpers, not lights") {
		t.Errorf("a page there is none of: %s", said)
	}

	found := map[string]string{}
	for _, f := range acctest.Rows(t, s.Call(t, "audit_categories", map[string]any{})["findings"], "findings") {
		found[fmt.Sprintf("%s %s", f["check"], f["id"])] = fmt.Sprint(f["detail"])
	}
	want := map[string]string{
		"empty c-modes":             "the category Modes of helpers has nothing in it",
		"in_no_category automation": "automations are in no category, 1 of 2, while 1 category is set up for them",
		"in_no_category helpers":    "helpers are in no category, 2 of 2, while 1 category is set up for them",
	}
	if !maps.Equal(found, want) {
		t.Errorf("audit_categories found %v", found)
	}
}

func TestCategoriesAreMadeFilledChangedAndRemoved(t *testing.T) {
	t.Parallel()

	home := sorted(t)
	s := session(t, home.Home)

	if said := s.CallErr(t, "entity_update", map[string]any{"entities": []string{"switch.kettle"}, "category": "Lights"}); !strings.Contains(said, "switch.kettle is not an automation, script, scene or helper") {
		t.Errorf("a switch put in a category: %s", said)
	}
	if said := s.CallErr(t, "entity_update", map[string]any{"entities": []string{"script.bed"}, "category": "Lights"}); !strings.Contains(said, `no category has the id or the name "Lights"`) {
		t.Errorf("a script put in a category of automations: %s", said)
	}

	porch := s.Call(t, "entity_update", map[string]any{"entities": []string{"automation.porch"}, "category": "lights"})
	if changesSaid(t, porch) != "automation.porch: put it in the category Lights" {
		t.Errorf("filing the porch answered %v", porch)
	}
	if sent := sentLast(t, home.Home, "config/entity_registry/update"); !maps.Equal(objectOf(sent["categories"]), map[string]any{"automation": "c-lights"}) {
		t.Errorf("filing the porch was sent as %v", sent)
	}
	s.Call(t, "entity_update", map[string]any{"entities": []string{"input_boolean.guest", "sensor.tpl"}, "category": "Modes"})
	s.Call(t, "entity_update", map[string]any{"entities": []string{"automation.hall"}, "category": "none"})
	if sent := sentLast(t, home.Home, "config/entity_registry/update"); !maps.Equal(objectOf(sent["categories"]), map[string]any{"automation": nil}) {
		t.Errorf("taking the hall out was sent as %v", sent)
	}
	if listed := inCategories(t, s); !slices.Equal(listed, []string{"automation Lights: automation.porch", "helpers Modes: input_boolean.guest sensor.tpl"}) {
		t.Errorf("after filing, the categories were listed as %q", listed)
	}

	if said := s.CallErr(t, "category_create", map[string]any{"scope": "automation", "name": " lights "}); !strings.Contains(said, `already named "Lights"`) {
		t.Errorf("a name taken: %s", said)
	}
	dry := s.Call(t, "category_create", map[string]any{"scope": "script", "name": "Lights", "dry_run": true})
	if changesSaid(t, dry) != "would have made the category Lights for scripts" || len(home.Sent("config/category_registry/create")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}
	made := s.Call(t, "category_create", map[string]any{"scope": "script", "name": "Lights"})
	if objectOf(made["category"])["category_id"] != "c-new1" || sentLast(t, home.Home, "config/category_registry/create")["scope"] != "script" {
		t.Errorf("making a category of scripts answered %v", made)
	}

	if said := s.CallErr(t, "category_update", map[string]any{"category": "Lights", "name": "Lamps"}); !strings.Contains(said, `2 categories are named "Lights": ask for one by its id, c-lights or c-new1`) {
		t.Errorf("a name two pages have: %s", said)
	}
	renamed := s.Call(t, "category_update", map[string]any{"category": "Lights", "scope": "automation", "name": "Lamps", "icon": "none"})
	if changesSaid(t, renamed) != `Lights of automations: renamed it "Lamps", took its icon away` || objectOf(renamed["category"])["name"] != "Lamps" {
		t.Errorf("renaming answered %v", renamed)
	}
	if sent := sentLast(t, home.Home, "config/category_registry/update"); sent["icon"] != nil || sent["scope"] != "automation" {
		t.Errorf("renaming was sent as %v", sent)
	}

	removed := s.Call(t, "category_delete", map[string]any{"categories": []string{"Lamps", "c-modes"}})
	if changesSaid(t, removed) != "removed the category Lamps of automations, which 1 automation was in; removed the category Modes of helpers, which 2 helpers were in" {
		t.Errorf("removing answered %v", removed)
	}
	if listed := inCategories(t, s); !slices.Equal(listed, []string{"script Lights: "}) {
		t.Errorf("after removing, the categories were listed as %q", listed)
	}
}
