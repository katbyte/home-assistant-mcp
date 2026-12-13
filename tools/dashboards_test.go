package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// The dashboard tools against the stand-in home, which keeps dashboards as Home Assistant does: the Overview made by Home Assistant until cards
// are saved for it, a map a strategy makes, a garden dashboard kept in a YAML file, and a kitchen dashboard with a masonry view and a sections
// view.

// boarding is the stand-in home with dashboards it lists, reads, makes, saves and removes as Home Assistant does.
func boarding(t *testing.T) *homeassistanttest.Home {
	t.Helper()

	home := lived(t)
	var mu sync.Mutex
	boards := []map[string]any{
		{"id": "map", "url_path": "map", "title": "Map", "icon": "mdi:map", "mode": "storage", "show_in_sidebar": true, "require_admin": false},
		{"id": "kitchen", "url_path": "kitchen-board", "title": "Kitchen", "mode": "storage", "show_in_sidebar": true, "require_admin": false},
		{"url_path": "garden-board", "title": "Garden", "mode": "yaml", "show_in_sidebar": true, "require_admin": false},
	}
	saved := map[string]any{
		"map":          map[string]any{"strategy": map[string]any{"type": "map"}},
		"garden-board": map[string]any{"views": []any{map[string]any{"title": "Beds", "cards": []any{}}}},
		"kitchen-board": map[string]any{"title": "Kitchen", "views": []any{
			map[string]any{"title": "Main", "path": "main", "cards": []any{
				map[string]any{"type": "tile", "entity": "switch.kettle"},
				map[string]any{"type": "markdown", "title": "Notes", "content": "milk"},
			}},
			map[string]any{"title": "Rooms", "path": "rooms", "type": "sections", "sections": []any{
				map[string]any{"type": "grid", "cards": []any{map[string]any{"type": "heading", "heading": "Hob"}}},
				map[string]any{"type": "grid", "cards": []any{}},
			}},
		}},
	}
	// the url a command names, "" for none, which is the Overview
	urlOf := func(fields map[string]json.RawMessage) string {
		var url string
		_ = json.Unmarshal(fields["url_path"], &url)

		return url
	}

	home.Handle("lovelace/dashboards/list", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(boards), nil
	})
	home.Handle("lovelace/config", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()
		url := urlOf(fields)
		config, ok := saved[url]
		if !ok && url != "" && !slices.ContainsFunc(boards, func(b map[string]any) bool { return b["url_path"] == url }) {
			return nil, &homeassistanttest.Refusal{Code: "config_not_found", Message: "Unknown config specified: " + url}
		}
		if !ok {
			return nil, &homeassistanttest.Refusal{Code: "config_not_found", Message: "No config found."}
		}

		return config, nil
	})
	home.Handle("lovelace/config/save", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()
		saved[urlOf(fields)] = recordOf(fields)["config"]

		return nil, nil
	})
	home.Handle("lovelace/config/delete", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()
		delete(saved, urlOf(fields))

		return nil, nil
	})
	home.Handle("lovelace/dashboards/create", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()
		record := recordOf(fields)
		record["id"] = record["url_path"]
		boards = append(boards, record)

		return record, nil
	})
	home.Handle("lovelace/dashboards/update", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()
		record := recordOf(fields)
		for _, b := range boards {
			if b["id"] == record["dashboard_id"] {
				for k, v := range record {
					if k != "dashboard_id" {
						b[k] = v
					}
				}

				return b, nil
			}
		}

		return nil, &homeassistanttest.Refusal{Code: "not_found", Message: "no dashboard"}
	})
	home.Handle("lovelace/dashboards/delete", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()
		id := recordOf(fields)["dashboard_id"]
		boards = slices.DeleteFunc(boards, func(b map[string]any) bool { return b["id"] == id })

		return nil, nil
	})

	return home
}

// savedAs is what a dashboard was last saved as, failing the test when it never was.
func savedAs(t *testing.T, home *homeassistanttest.Home) (url string, config map[string]any) {
	t.Helper()

	sent := sentLast(t, home, "lovelace/config/save")
	return text(sent["url_path"]), objectOf(sent["config"])
}

func TestDashboardsAreListedAndRead(t *testing.T) {
	t.Parallel()

	s := session(t, boarding(t))

	listed := acctest.Rows(t, s.Call(t, "dashboard_list", nil)["dashboards"], "dashboards")
	urls := make([]string, 0, len(listed))
	for _, d := range listed {
		urls = append(urls, text(d["url"]))
	}
	if !slices.Equal(urls, []string{"lovelace", "garden-board", "kitchen-board", "map"}) {
		t.Fatalf("the dashboards are listed as %v", urls)
	}
	if listed[0]["made_by"] != "Home Assistant" || listed[3]["made_by"] != "map" || !acctest.IsBool(listed[1]["yaml"], true) {
		t.Errorf("who makes each is listed as %v", listed)
	}
	views := acctest.Rows(t, listed[2]["views"], "views")
	if len(views) != 2 || views[0]["kind"] != "masonry" || acctest.Num(t, views[0]["cards"], "cards") != 2 || views[1]["kind"] != "sections" || acctest.Num(t, views[1]["sections"], "sections") != 2 || acctest.Num(t, views[1]["cards"], "cards") != 1 {
		t.Errorf("the kitchen's views are listed as %v", views)
	}

	// one view, by title, and where each of its cards is
	got := s.Call(t, "dashboard_get", map[string]any{"dashboard": "Kitchen", "view": "rooms"})
	cards := acctest.Rows(t, got["cards"], "cards")
	if acctest.Object(t, got["config"], "config")["title"] != "Rooms" || len(cards) != 1 || acctest.Num(t, cards[0]["view"], "view") != 2 || acctest.Num(t, cards[0]["section"], "section") != 1 || cards[0]["shows"] != "Hob" {
		t.Errorf("the rooms view reads as %v", got)
	}
	if whole := s.Call(t, "dashboard_get", map[string]any{"dashboard": "/kitchen-board"}); len(acctest.Rows(t, whole["cards"], "cards")) != 3 || acctest.Rows(t, whole["cards"], "cards")[0]["shows"] != "switch.kettle" {
		t.Errorf("the whole kitchen reads as %v", whole)
	}
	if over := s.Call(t, "dashboard_get", map[string]any{"dashboard": "Overview"}); over["config"] != nil || len(acctest.Rows(t, over["cards"], "cards")) != 0 {
		t.Errorf("the Overview Home Assistant makes reads as %v", over)
	}

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"dashboard": "Attic"}, "dashboard_list lists them"},
		{map[string]any{"dashboard": "Kitchen", "view": "Pantry"}, `no view of Kitchen has the path, number or title "Pantry"`},
		{map[string]any{"dashboard": "Map", "view": "1"}, "the dashboard Map is made by Home Assistant"},
	} {
		if said := s.CallErr(t, "dashboard_get", c.args); !strings.Contains(said, c.want) {
			t.Errorf("%v: %s, want %q", c.args, said, c.want)
		}
	}
}

func TestDashboardsAreMadeChangedSavedAndRemoved(t *testing.T) {
	t.Parallel()

	home := boarding(t)
	s := session(t, home)

	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"dashboard_create", map[string]any{"title": "Den", "url": "Den"}, "lower case words joined by hyphens"},
		{"dashboard_create", map[string]any{"title": "Kitchen", "url": "kitchen-board"}, "the dashboard url kitchen-board is taken"},
		{"dashboard_update", map[string]any{"dashboard": "lovelace", "title": "Home"}, "the Overview's title and icon are Home Assistant's own"},
		{"dashboard_update", map[string]any{"dashboard": "Garden", "title": "Yard"}, "kept in a YAML file"},
		{"dashboard_update", map[string]any{"dashboard": "Kitchen"}, "nothing was given to change"},
		{"dashboard_save", map[string]any{"dashboard": "Kitchen", "config": map[string]any{"title": "Main"}}, "a dashboard is its views"},
		{"dashboard_save", map[string]any{"dashboard": "Kitchen", "view": "main", "new_view": true, "config": map[string]any{"title": "Main"}}, "not both"},
		{"dashboard_save", map[string]any{"dashboard": "Map", "new_view": true, "config": map[string]any{"title": "More"}}, "the dashboard Map is made by Home Assistant"},
		{"dashboard_delete", map[string]any{"dashboards": []any{"Overview"}}, "the Overview is already made by Home Assistant"},
		{"dashboard_delete", map[string]any{"dashboards": []any{"Garden"}}, "kept in a YAML file"},
	} {
		if said := s.CallErr(t, c.tool, c.args); !strings.Contains(said, c.want) {
			t.Errorf("%s %v: %s, want %q", c.tool, c.args, said, c.want)
		}
	}

	// a url made from the title; a dry run sends nothing
	if dry := s.Call(t, "dashboard_create", map[string]any{"title": "Den", "dry_run": true}); changesSaid(t, dry) != "would have made the dashboard Den at /dashboard-den" || len(home.Sent("lovelace/dashboards/create")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}
	made := s.Call(t, "dashboard_create", map[string]any{"title": "Den", "icon": "mdi:sofa", "sidebar": false})
	if sent := sentOnce(t, home, "lovelace/dashboards/create"); sent["url_path"] != "dashboard-den" || sent["mode"] != "storage" || !acctest.IsBool(sent["show_in_sidebar"], false) {
		t.Errorf("making the den sent %v", sent)
	}
	if d := acctest.Object(t, made["dashboard"], "dashboard"); d["url"] != "dashboard-den" || d["made_by"] != "Home Assistant" || !acctest.IsBool(d["sidebar"], false) {
		t.Errorf("making the den answered %v", made)
	}

	changed := s.Call(t, "dashboard_update", map[string]any{"dashboard": "Den", "title": "Snug", "admin_only": true, "sidebar": false})
	if sent := sentOnce(t, home, "lovelace/dashboards/update"); sent["dashboard_id"] != "dashboard-den" || sent["title"] != "Snug" || !acctest.IsBool(sent["require_admin"], true) || sent["show_in_sidebar"] != nil {
		t.Errorf("renaming the den sent %v", sent)
	}
	if changesSaid(t, changed) != `Den: renamed it "Snug", kept it for administrators` || acctest.Object(t, changed["dashboard"], "dashboard")["title"] != "Snug" {
		t.Errorf("renaming the den answered %v", changed)
	}

	// the Overview taken over is saved with no url, as Home Assistant keeps it
	over := map[string]any{"views": []any{map[string]any{"title": "Home", "cards": []any{map[string]any{"type": "tile", "entity": "sun.sun"}}}}}
	if dry := s.Call(t, "dashboard_save", map[string]any{"dashboard": "lovelace", "config": over, "dry_run": true}); changesSaid(t, dry) != "would have taken over Overview from Home Assistant, with 1 view" || len(home.Sent("lovelace/config/save")) != 0 {
		t.Errorf("a dry run of taking over the Overview answered %v", dry)
	}
	taken := s.Call(t, "dashboard_save", map[string]any{"dashboard": "lovelace", "config": over})
	if url, config := savedAs(t, home); url != "" || len(viewsOf(config)) != 1 || acctest.Object(t, taken["dashboard"], "dashboard")["made_by"] != nil {
		t.Errorf("taking over the Overview saved %q %v and answered %v", url, config, taken)
	}

	// one view replaced, one added, and the whole saved again as it is changes nothing
	view := map[string]any{"title": "Pantry", "path": "pantry", "cards": []any{map[string]any{"type": "tile", "entity": "switch.kettle"}}}
	if one := s.Call(t, "dashboard_save", map[string]any{"dashboard": "Kitchen", "view": "2", "config": view}); changesSaid(t, one) != "changed the view Rooms on Kitchen" {
		t.Errorf("replacing the rooms view answered %v", one)
	}
	if _, config := savedAs(t, home); len(viewsOf(config)) != 2 || viewsOf(config)[1]["path"] != "pantry" || config["title"] != "Kitchen" {
		t.Errorf("replacing the rooms view saved %v", config)
	}
	if more := s.Call(t, "dashboard_save", map[string]any{"dashboard": "Kitchen", "new_view": true, "config": map[string]any{"title": "Larder", "cards": []any{}}}); changesSaid(t, more) != "added the view Larder to Kitchen" || len(acctest.Rows(t, acctest.Object(t, more["dashboard"], "dashboard")["views"], "views")) != 3 {
		t.Errorf("adding a view answered %v", more)
	}
	whole := acctest.Object(t, s.Call(t, "dashboard_get", map[string]any{"dashboard": "Kitchen"})["config"], "config")
	saves := len(home.Sent("lovelace/config/save"))
	if again := s.Call(t, "dashboard_save", map[string]any{"dashboard": "Kitchen", "config": whole}); !acctest.IsBool(again["changed"], false) || len(home.Sent("lovelace/config/save")) != saves {
		t.Errorf("saving it as it is answered %v", again)
	}
	whole["views"] = []any{viewsOf(whole)[2], viewsOf(whole)[1]}
	whole["title"] = "Galley"
	if renamed := s.Call(t, "dashboard_save", map[string]any{"dashboard": "Kitchen", "config": whole}); !slices.Equal(acctest.Strs(t, renamed["changes"], "changes"), []string{"removed the view Main from Kitchen", "changed the title of Kitchen"}) {
		t.Errorf("dropping a view and retitling answered %v", renamed)
	}

	// removing the Overview takes its saved cards away; removing a dashboard removes it by its id
	if gone := s.Call(t, "dashboard_delete", map[string]any{"dashboards": []any{"lovelace", "Snug"}}); len(acctest.Strs(t, gone["changes"], "changes")) != 2 {
		t.Errorf("removing the Overview and the snug answered %v", gone)
	}
	if sent := sentOnce(t, home, "lovelace/config/delete"); sent["url_path"] != nil {
		t.Errorf("removing the Overview's cards sent %v", sent)
	}
	if sent := sentOnce(t, home, "lovelace/dashboards/delete"); sent["dashboard_id"] != "dashboard-den" {
		t.Errorf("removing the snug sent %v", sent)
	}
}

func TestCardsAreAddedChangedMovedAndRemoved(t *testing.T) {
	t.Parallel()

	home := boarding(t)
	s := session(t, home)

	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"dashboard_card_add", map[string]any{"dashboard": "Kitchen", "view": "main", "card": map[string]any{"entity": "sun.sun"}}, "a card needs its type"},
		{"dashboard_card_add", map[string]any{"dashboard": "Kitchen", "view": "rooms", "card": map[string]any{"type": "tile"}}, "the view Rooms is laid out in sections: say which, counting from 1; it has 2"},
		{"dashboard_card_add", map[string]any{"dashboard": "Kitchen", "view": "main", "section": 1, "card": map[string]any{"type": "tile"}}, "the view Main has no sections"},
		{"dashboard_card_add", map[string]any{"dashboard": "Kitchen", "view": "rooms", "section": 3, "card": map[string]any{"type": "tile"}}, "the view Rooms has 2 sections"},
		{"dashboard_card_add", map[string]any{"dashboard": "Kitchen", "view": "main", "position": 4, "card": map[string]any{"type": "tile"}}, "the view Main has 2 cards, so a new one goes from 1 to 3"},
		{"dashboard_card_add", map[string]any{"dashboard": "Overview", "view": "1", "card": map[string]any{"type": "tile"}}, "the dashboard Overview is made by Home Assistant"},
		{"dashboard_card_add", map[string]any{"dashboard": "Garden", "view": "1", "card": map[string]any{"type": "tile"}}, "kept in a YAML file"},
		{"dashboard_card_update", map[string]any{"dashboard": "Kitchen", "view": "main", "card": 3, "config": map[string]any{"type": "tile"}}, "the view Main has 2 cards, counting from 1, so it has no card 3"},
		{"dashboard_card_move", map[string]any{"dashboard": "Kitchen", "view": "main", "card": 1, "position": 3}, "the card can go from place 1 to 2 of the view Main"},
		{"dashboard_card_move", map[string]any{"dashboard": "Kitchen", "view": "main", "card": 1, "to_view": "rooms"}, "the view Rooms is laid out in sections"},
		{"dashboard_card_remove", map[string]any{"dashboard": "Kitchen", "view": "main", "cards": []any{}}, "name the cards to remove"},
	} {
		if said := s.CallErr(t, c.tool, c.args); !strings.Contains(said, c.want) {
			t.Errorf("%s %v: %s, want %q", c.tool, c.args, said, c.want)
		}
	}
	if sent := home.Sent("lovelace/config/save"); len(sent) != 0 {
		t.Fatalf("what was refused saved %v", sent)
	}

	// added at a place in a section; a dry run saves nothing
	sun := map[string]any{"type": "tile", "entity": "sun.sun"}
	if dry := s.Call(t, "dashboard_card_add", map[string]any{"dashboard": "Kitchen", "view": "Rooms", "section": 1, "position": 1, "card": sun, "dry_run": true}); changesSaid(t, dry) != "would have added a tile card to section 1 of the view Rooms on Kitchen, as card 1" || len(home.Sent("lovelace/config/save")) != 0 {
		t.Errorf("a dry run of adding a card answered %v", dry)
	}
	added := s.Call(t, "dashboard_card_add", map[string]any{"dashboard": "Kitchen", "view": "Rooms", "section": 1, "position": 1, "card": sun})
	if cards := acctest.Rows(t, added["cards"], "cards"); len(cards) != 2 || cards[0]["shows"] != "sun.sun" || cards[1]["shows"] != "Hob" {
		t.Errorf("adding a card answered %v", added)
	}
	if url, config := savedAs(t, home); url != "kitchen-board" || len(cardsOf(viewsOf(config)[0])) != 2 {
		t.Errorf("adding a card saved %q %v", url, config)
	}

	// replaced whole; the same again changes nothing
	notes := map[string]any{"type": "markdown", "title": "Shopping", "content": "eggs"}
	if changed := s.Call(t, "dashboard_card_update", map[string]any{"dashboard": "Kitchen", "view": "main", "card": 2, "config": notes}); changesSaid(t, changed) != "changed card 2 of the view Main on Kitchen, a markdown card" || acctest.Rows(t, changed["cards"], "cards")[1]["shows"] != "Shopping" {
		t.Errorf("changing the notes answered %v", changed)
	}
	saves := len(home.Sent("lovelace/config/save"))
	if again := s.Call(t, "dashboard_card_update", map[string]any{"dashboard": "Kitchen", "view": "main", "card": 2, "config": notes}); !acctest.IsBool(again["changed"], false) || len(home.Sent("lovelace/config/save")) != saves {
		t.Errorf("the same card again answered %v", again)
	}

	// moved within its view, then to the other section of the sections view
	if swapped := s.Call(t, "dashboard_card_move", map[string]any{"dashboard": "Kitchen", "view": "main", "card": 2, "position": 1}); changesSaid(t, swapped) != "moved card 2 of the view Main to place 1 of the view Main on Kitchen, a markdown card" || acctest.Rows(t, swapped["cards"], "cards")[0]["shows"] != "Shopping" {
		t.Errorf("moving the notes first answered %v", swapped)
	}
	if stay := s.Call(t, "dashboard_card_move", map[string]any{"dashboard": "Kitchen", "view": "main", "card": 1, "position": 1}); !acctest.IsBool(stay["changed"], false) {
		t.Errorf("moving a card to where it is answered %v", stay)
	}
	moved := s.Call(t, "dashboard_card_move", map[string]any{"dashboard": "Kitchen", "view": "main", "card": 1, "to_view": "rooms", "to_section": 2})
	if cards := acctest.Rows(t, moved["cards"], "cards"); len(cards) != 4 || cards[0]["shows"] != "switch.kettle" || cards[3]["shows"] != "Shopping" || acctest.Num(t, cards[3]["section"], "section") != 2 {
		t.Errorf("moving the notes to the rooms answered %v", moved)
	}

	// removed, each as it was, so it can be added back
	gone := s.Call(t, "dashboard_card_remove", map[string]any{"dashboard": "Kitchen", "view": "rooms", "section": 1, "cards": []any{2, 1, 2}})
	removed := acctest.Rows(t, gone["removed"], "removed")
	if len(removed) != 2 || removed[0]["entity"] != "sun.sun" || removed[1]["heading"] != "Hob" || len(acctest.Strs(t, gone["changes"], "changes")) != 2 {
		t.Errorf("removing the first section's cards answered %v", gone)
	}
	if cards := acctest.Rows(t, gone["cards"], "cards"); len(cards) != 1 || cards[0]["shows"] != "Shopping" {
		t.Errorf("after removing, the rooms read back as %v", cards)
	}
}

func TestACardIsSaidWithAOrAn(t *testing.T) {
	t.Parallel()

	for card, want := range map[string]string{"tile": "a tile card", "entities": "an entities card", "": "an untyped card"} {
		if got := aCard(map[string]any{"type": card}); got != want {
			t.Errorf("a %q card is said %q, want %q", card, got, want)
		}
	}
}
