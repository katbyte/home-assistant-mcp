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

// boardNamed is the dashboard listed with the url, or nil.
func boardNamed(t *testing.T, url string) map[string]any {
	t.Helper()

	for _, d := range acctest.Rows(t, call(t, "dashboard_list", nil)["dashboards"], "dashboards") {
		if d["url"] == url {
			return d
		}
	}

	return nil
}

// Journey: a dashboard is made, renamed and taken over with a masonry view and a sections view; cards are added, moved between them, changed
// and removed, then a view replaced and another added; the Overview is taken over and given back to Home Assistant; and the dashboard is
// removed. A dry run comes first each time, and changes nothing.
func TestJourneyADashboardIsMadeLaidOutAndRemoved(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	title, url := "Tools Suite Board "+run, "tools-suite-"+run

	if over := boardNamed(t, "lovelace"); over == nil || over["made_by"] != "Home Assistant" || over["title"] != "Overview" {
		t.Errorf("the test server's Overview is listed as %v", over)
	}
	if maps := boardNamed(t, "map"); maps == nil || maps["made_by"] != "map" {
		t.Errorf("the test server's map is listed as %v", maps)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"dashboard_create", map[string]any{"title": title, "url": "Board"}, "lower case words joined by hyphens"},
		{"dashboard_get", map[string]any{"dashboard": "Tools Suite Nowhere " + run}, "dashboard_list lists them"},
		{"dashboard_card_add", map[string]any{"dashboard": "map", "view": "1", "card": map[string]any{"type": "tile"}}, "the dashboard Map is made by Home Assistant"},
	} {
		if said := refused(t, c.tool, c.args); !strings.Contains(said, c.want) {
			t.Errorf("%s %v: %s, want %q", c.tool, c.args, said, c.want)
		}
	}

	if dry := call(t, "dashboard_create", map[string]any{"title": title, "url": url, "dry_run": true}); changesOf(dry) != "would have made the dashboard "+title+" at /"+url || boardNamed(t, url) != nil {
		t.Fatalf("a dry run of making the dashboard answered %v", dry)
	}
	made := acctest.Object(t, call(t, "dashboard_create", map[string]any{"title": title, "url": url, "icon": "mdi:test-tube"})["dashboard"], "dashboard")
	t.Cleanup(func() {
		got, _ := ha.LovelaceDashboards.List(ktenv.CleanupContext(t))
		for _, d := range got.Answer {
			if d.UrlPath == url {
				_, _ = ha.LovelaceDashboards.Delete(ktenv.CleanupContext(t), homeassistant.LovelaceDashboardsDeleteFields{DashboardId: d.Id})
			}
		}
	})
	if made["url"] != url || made["made_by"] != "Home Assistant" || made["icon"] != "mdi:test-tube" || !acctest.IsBool(made["sidebar"], true) {
		t.Errorf("the dashboard made reads back as %v", made)
	}
	if said := refused(t, "dashboard_create", map[string]any{"title": "Another", "url": url}); !strings.Contains(said, "the dashboard url "+url+" is taken") {
		t.Errorf("a url taken: %s", said)
	}
	renamed := call(t, "dashboard_update", map[string]any{"dashboard": url, "title": title + " Two", "sidebar": false})
	if d := acctest.Object(t, renamed["dashboard"], "dashboard"); d["title"] != title+" Two" || !acctest.IsBool(d["sidebar"], false) {
		t.Errorf("renaming the dashboard answered %v", renamed)
	}
	title += " Two"

	// taken over with a view of cards and a view of sections
	laid := map[string]any{"views": []any{
		map[string]any{"title": "Main", "path": "main", "cards": []any{map[string]any{"type": "tile", "entity": "sun.sun"}, map[string]any{"type": "markdown", "title": "Notes", "content": "the tools suite"}}},
		map[string]any{"title": "Rooms", "path": "rooms", "type": "sections", "sections": []any{map[string]any{"type": "grid", "cards": []any{map[string]any{"type": "heading", "heading": "Hall"}}}}},
	}}
	if dry := call(t, "dashboard_save", map[string]any{"dashboard": url, "config": laid, "dry_run": true}); changesOf(dry) != "would have taken over "+title+" from Home Assistant, with 2 views" || acctest.Object(t, dry["dashboard"], "dashboard")["made_by"] != "Home Assistant" {
		t.Errorf("a dry run of laying it out answered %v", dry)
	}
	saved := call(t, "dashboard_save", map[string]any{"dashboard": url, "config": laid})
	views := acctest.Rows(t, acctest.Object(t, saved["dashboard"], "dashboard")["views"], "views")
	if len(views) != 2 || views[1]["kind"] != "sections" || acctest.Num(t, views[0]["cards"], "cards") != 2 || len(acctest.Rows(t, saved["cards"], "cards")) != 3 {
		t.Errorf("laying it out answered %v", saved)
	}
	if again := call(t, "dashboard_save", map[string]any{"dashboard": url, "config": laid}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("saving it as it is answered %v", again)
	}

	// cards added, moved, changed and removed, each read back from what Home Assistant saved
	if said := refused(t, "dashboard_card_add", map[string]any{"dashboard": url, "view": "rooms", "card": map[string]any{"type": "tile", "entity": "sun.sun"}}); !strings.Contains(said, "is laid out in sections: say which") {
		t.Errorf("a card for a sections view with no section: %s", said)
	}
	where := map[string]any{"dashboard": url, "view": "Rooms", "section": 1}
	clock := map[string]any{"type": "clock"}
	if dry := call(t, "dashboard_card_add", union(where, map[string]any{"card": clock, "dry_run": true})); changesOf(dry) != "would have added a clock card to section 1 of the view Rooms on "+title+", as card 2" || len(acctest.Rows(t, dry["cards"], "cards")) != 1 {
		t.Errorf("a dry run of adding a card answered %v", dry)
	}
	if added := call(t, "dashboard_card_add", union(where, map[string]any{"card": clock})); len(acctest.Rows(t, added["cards"], "cards")) != 2 || acctest.Rows(t, added["cards"], "cards")[1]["type"] != "clock" {
		t.Errorf("adding a card answered %v", added)
	}
	moved := call(t, "dashboard_card_move", map[string]any{"dashboard": url, "view": "main", "card": 2, "to_view": "rooms", "to_section": 1, "position": 1})
	if cards := acctest.Rows(t, moved["cards"], "cards"); len(cards) != 4 || cards[1]["shows"] != "Notes" || acctest.Num(t, cards[1]["section"], "section") != 1 || acctest.Num(t, cards[1]["card"], "card") != 1 {
		t.Errorf("moving the notes to the rooms answered %v", moved)
	}
	notes := map[string]any{"type": "markdown", "title": "Shopping", "content": "eggs"}
	if changed := call(t, "dashboard_card_update", union(where, map[string]any{"card": 1, "config": notes})); changesOf(changed) != "changed card 1 of section 1 of the view Rooms on "+title+", a markdown card" || acctest.Rows(t, changed["cards"], "cards")[0]["shows"] != "Shopping" {
		t.Errorf("changing the notes answered %v", changed)
	}
	gone := call(t, "dashboard_card_remove", union(where, map[string]any{"cards": []any{3, 1}}))
	if removed := acctest.Rows(t, gone["removed"], "removed"); len(removed) != 2 || removed[0]["title"] != "Shopping" || removed[1]["type"] != "clock" || len(acctest.Rows(t, gone["cards"], "cards")) != 1 {
		t.Errorf("removing two cards answered %v", gone)
	}
	got := call(t, "dashboard_get", map[string]any{"dashboard": title, "view": "rooms"})
	if cards := acctest.Rows(t, got["cards"], "cards"); len(cards) != 1 || cards[0]["shows"] != "Hall" || acctest.Object(t, got["config"], "config")["path"] != "rooms" {
		t.Errorf("the rooms read back as %v", got)
	}

	// a view replaced and another added
	pantry := map[string]any{"title": "Pantry", "path": "pantry", "cards": []any{map[string]any{"type": "tile", "entity": "sun.sun"}}}
	if one := call(t, "dashboard_save", map[string]any{"dashboard": url, "view": "main", "config": pantry}); changesOf(one) != "changed the view Main on "+title {
		t.Errorf("replacing the main view answered %v", one)
	}
	more := call(t, "dashboard_save", map[string]any{"dashboard": url, "new_view": true, "config": map[string]any{"title": "Larder", "path": "larder", "cards": []any{}}})
	titles := make([]string, 0, 3)
	for _, v := range acctest.Rows(t, acctest.Object(t, more["dashboard"], "dashboard")["views"], "views") {
		titles = append(titles, acctest.Str(v["title"]))
	}
	if !slices.Equal(titles, []string{"Pantry", "Rooms", "Larder"}) {
		t.Errorf("after a view replaced and one added, the views are %v", titles)
	}

	// the Overview taken over, then given back to Home Assistant
	t.Cleanup(func() {
		_, _ = ha.LovelaceConfig.Delete(ktenv.CleanupContext(t), homeassistant.LovelaceConfigDeleteFields{})
	})
	overview := map[string]any{"views": []any{map[string]any{"title": "Tools Suite", "cards": []any{map[string]any{"type": "tile", "entity": "sun.sun"}}}}}
	if taken := call(t, "dashboard_save", map[string]any{"dashboard": "lovelace", "config": overview}); changesOf(taken) != "took over Overview from Home Assistant, with 1 views" || acctest.Object(t, taken["dashboard"], "dashboard")["made_by"] != nil {
		t.Errorf("taking over the Overview answered %v", taken)
	}
	if back := call(t, "dashboard_delete", map[string]any{"dashboards": []any{"lovelace"}}); !acctest.IsBool(back["changed"], true) || boardNamed(t, "lovelace")["made_by"] != "Home Assistant" {
		t.Errorf("giving the Overview back answered %v", back)
	}

	if dry := call(t, "dashboard_delete", map[string]any{"dashboards": []any{url}, "dry_run": true}); changesOf(dry) != "would have removed the dashboard "+title+" at /"+url || boardNamed(t, url) == nil {
		t.Errorf("a dry run of removing the dashboard answered %v", dry)
	}
	if removed := call(t, "dashboard_delete", map[string]any{"dashboards": []any{title}}); !acctest.IsBool(removed["changed"], true) || boardNamed(t, url) != nil {
		t.Errorf("removing the dashboard answered %v, and it is listed as %v", removed, boardNamed(t, url))
	}
}
