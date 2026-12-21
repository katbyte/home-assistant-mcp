package tools

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/go-kt/mcp/server"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// market is a stand-in home with a Marketplace: a card that is installed and behind, an integration that is set up, one that is not installed,
// one that needs a newer Home Assistant, and a repository added by hand.
type market struct {
	*homeassistanttest.Home

	mu       sync.Mutex
	rows     []map[string]any
	accepted bool
	github   bool
}

func marketed(t *testing.T) *market {
	t.Helper()

	row := func(id, full, name, category string, stars int, more map[string]any) map[string]any {
		r := map[string]any{"id": id, "full_name": full, "name": name, "category": category, "stars": stars, "description": name + " for the home", "authors": []string{"@" + strings.Split(full, "/")[0]}, "available_version": "2.0.0", "installed_version": "", "installed": false, "can_install": true, "custom": false, "status": "default", "topics": []string{"lovelace"}, "last_updated": "2026-12-01T10:00:00+00:00", "domain": nil, "downloads": 0, "new": false, "pending_upgrade": false, "config_flow": false, "homeassistant": nil, "local_path": "/config/www/community/" + name}
		maps.Copy(r, more)

		return r
	}
	m := &market{Home: lived(t), github: true, rows: []map[string]any{
		row("101", "graphs/apex-card", "Apex Card", "plugin", 900, nil),
		row("102", "cards/bubble", "Bubble", "plugin", 500, map[string]any{"installed": true, "installed_version": "1.0.0", "pending_upgrade": true, "status": "pending-upgrade"}),
		row("103", "lights/hue-extra", "Hue Extra", "integration", 300, map[string]any{"installed": true, "installed_version": "2.0.0", "status": "installed", "domain": "hue", "config_flow": true}),
		row("104", "meters/hydro", "Hydro", "integration", 50, map[string]any{"domain": "hydro", "config_flow": true}),
		row("105", "new/shiny", "Shiny", "theme", 10, map[string]any{"can_install": false, "homeassistant": "2027.1.0"}),
		row("106", "mine/own", "Own", "plugin", 1, map[string]any{"custom": true}),
	}}

	find := func(sent map[string]json.RawMessage, field string) (map[string]any, *homeassistanttest.Refusal) {
		id := fmt.Sprint(recordOf(sent)[field])
		for _, r := range m.rows {
			if r["id"] == id {
				return r, nil
			}
		}

		return nil, &homeassistanttest.Refusal{Code: "repository_not_found", Message: "The Marketplace does not know the repository with ID " + id + "."}
	}
	m.Handle("marketplace/info", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		m.mu.Lock()
		defer m.mu.Unlock()

		return map[string]any{"categories": []string{"integration", "plugin", "template", "theme"}, "disabled_reason": nil, "github_connected": m.github, "has_pending_tasks": false, "lovelace_mode": "storage", "stage": "running", "startup": false, "version": "2026.12.1", "warning_accepted": m.accepted}, nil
	})
	m.Handle("marketplace/warning/accept", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.accepted = true

		return nil, nil
	})
	m.Answer("marketplace/repositories/removed", []map[string]any{
		{"repository": "Lights/Hue-Extra", "reason": "Deprecated by the owner", "link": nil, "removal_type": "remove", "acknowledged": false},
		{"repository": "gone/elsewhere", "reason": nil, "link": nil, "removal_type": "remove", "acknowledged": true},
	})
	m.Handle("marketplace/repositories/list", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		m.mu.Lock()
		defer m.mu.Unlock()

		return m.rows, nil
	})
	m.Handle("marketplace/repository/info", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		m.mu.Lock()
		defer m.mu.Unlock()
		r, refused := find(sent, "repository_id")
		if refused != nil {
			return nil, refused
		}

		info := map[string]any{"additional_info": "# " + fmt.Sprint(r["name"]) + "\n" + strings.Repeat("words ", 6000), "beta": false, "default_branch": "main", "hide_default_branch": false, "issues": 4, "releases": []string{"2.0.0", "1.0.0"}, "ref": "2.0.0", "replaces_built_in": r["domain"] == "hue", "selected_tag": nil, "update_entity_id": "update.x_" + fmt.Sprint(r["id"]), "version_or_commit": "version"}
		maps.Copy(info, r)

		return info, nil
	})
	m.Handle("marketplace/repository/install", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if !m.accepted {
			return nil, &homeassistanttest.Refusal{Code: "warning_not_accepted", Message: "Open the Marketplace and read the warning first, installing and updating work once it is accepted."}
		}
		r, refused := find(sent, "repository")
		if refused != nil {
			return nil, refused
		}
		asked := recordOf(sent)
		if r["domain"] == "hydro" && asked["version"] == "0.0.1" {
			return nil, &homeassistanttest.Refusal{Code: "error", Message: "Installing version 0.0.1 of meters/hydro failed: no such release"}
		}

		r["installed"], r["installed_version"], r["pending_upgrade"], r["status"] = true, r["available_version"], false, "installed"
		if version, given := asked["version"]; given {
			r["installed_version"] = version
			switch v := fmt.Sprint(version); {
			case v == "main" || strings.HasPrefix(v, "3db3905"):
				// as the real one does, a branch or a commit is listed by its short commit
				r["installed_version"] = "3db3905"
			case v == "9.9.9":
				// one it takes but installs something else of
				r["installed_version"] = r["available_version"]
			}
		}
		if r["category"] == "integration" {
			r["status"] = "pending-restart"
		}

		return nil, nil
	})
	m.Handle("marketplace/repository/uninstall", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		m.mu.Lock()
		defer m.mu.Unlock()
		r, refused := find(sent, "repository")
		if refused != nil {
			return nil, refused
		}
		r["installed"], r["installed_version"], r["status"] = false, "", "default"

		return nil, nil
	})
	m.Handle("marketplace/repositories/detect", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		switch asked := fmt.Sprint(recordOf(sent)["repository"]); asked {
		case "both/kinds":
			return map[string]any{"categories": []string{"plugin", "theme"}}, nil
		case "ha/core":
			return nil, &homeassistanttest.Refusal{Code: "core_repository", Message: "The integrations of Home Assistant itself come with Home Assistant, there is nothing to add."}
		default:
			return map[string]any{"categories": []string{"plugin"}}, nil
		}
	})
	m.Handle("marketplace/repositories/add", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		m.mu.Lock()
		defer m.mu.Unlock()
		asked := recordOf(sent)
		full := strings.TrimPrefix(fmt.Sprint(asked["repository"]), "https://github.com/")
		m.rows = append(m.rows, row(strconv.Itoa(200+len(m.rows)), full, "Added", fmt.Sprint(asked["category"]), 0, map[string]any{"custom": true, "new": true, "status": "new"}))

		return nil, nil
	})
	m.Handle("marketplace/repositories/remove", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		m.mu.Lock()
		defer m.mu.Unlock()
		r, refused := find(sent, "repository")
		if refused != nil {
			return nil, refused
		}
		for i := range m.rows {
			if m.rows[i]["id"] == r["id"] {
				m.rows = append(m.rows[:i], m.rows[i+1:]...)

				break
			}
		}

		return nil, nil
	})

	return m
}

// offered is the repositories a list answered, in order.
func offered(t *testing.T, answer map[string]any) string {
	t.Helper()

	rows := acctest.Rows(t, answer["repositories"], "repositories")
	said := make([]string, 0, len(rows))
	for _, r := range rows {
		said = append(said, fmt.Sprint(r["repository"]))
	}

	return strings.Join(said, " ")
}

func TestTheMarketplaceIsListedAndRead(t *testing.T) {
	t.Parallel()

	home := marketed(t)
	s := session(t, home.Home)

	all := s.Call(t, "marketplace_list", nil)
	if got := offered(t, all); got != "cards/bubble lights/hue-extra graphs/apex-card meters/hydro new/shiny mine/own" || all["total"] != 6.0 {
		t.Errorf("the list was %q of %v", got, all["total"])
	}
	if state := objectOf(all["marketplace"]); state["stage"] != "running" || !acctest.IsBool(state["github_connected"], true) || !acctest.IsBool(state["warning_accepted"], false) || state["version"] != "2026.12.1" || state["dashboard_mode"] != "storage" {
		t.Errorf("the Marketplace was said to be %v", state)
	}
	first := acctest.Rows(t, all["repositories"], "repositories")[0]
	if first["installed_version"] != "1.0.0" || first["available_version"] != "2.0.0" || !acctest.IsBool(first["update_waiting"], true) || first["category"] != "plugin" || first["stars"] != 500.0 || first["updated"] != "2026-12-01T10:00:00Z" {
		t.Errorf("the installed card was listed as %v", first)
	}
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"installed": true}, "cards/bubble lights/hue-extra"},
		{map[string]any{"category": "integration"}, "lights/hue-extra meters/hydro"},
		{map[string]any{"query": "APEX"}, "graphs/apex-card"},
		{map[string]any{"query": "hydro"}, "meters/hydro"},
		{map[string]any{"limit": 2, "offset": 4}, "new/shiny mine/own"},
	} {
		if got := offered(t, s.Call(t, "marketplace_list", c.args)); got != c.want {
			t.Errorf("marketplace_list %v: %q, want %q", c.args, got, c.want)
		}
	}

	// one the Marketplace took off its list says so, and why
	for _, row := range acctest.Rows(t, s.Call(t, "marketplace_list", map[string]any{"installed": true})["repositories"], "repositories") {
		if want := map[string]any{"cards/bubble": nil, "lights/hue-extra": "Deprecated by the owner"}[acctest.Str(row["repository"])]; row["removed_from_list"] != want {
			t.Errorf("%v is said to be taken off the list for %v, want %v", row["repository"], row["removed_from_list"], want)
		}
	}
	if said := s.CallErr(t, "marketplace_list", map[string]any{"category": "card"}); !strings.Contains(said, "category is one of integration, plugin, template, theme, not card") {
		t.Errorf("a wrong category said %q", said)
	}

	got := s.Call(t, "marketplace_get", map[string]any{"repository": "https://github.com/Lights/Hue-Extra"})
	if got["repository"] != "lights/hue-extra" || !acctest.IsBool(got["replaces_built_in"], true) || !acctest.IsBool(got["set_up_in_app"], true) || got["default_branch"] != "main" || got["open_issues"] != 4.0 || got["update"] != "update.x_103" || strings.Join(acctest.Strs(t, got["versions"], "versions"), " ") != "2.0.0 1.0.0" || strings.Join(acctest.Strs(t, got["authors"], "authors"), " ") != "@lights" || got["readme"] != nil {
		t.Errorf("the integration was read as %v", got)
	}
	if sentLast(t, home.Home, "marketplace/repository/info")["repository_id"] != "103" {
		t.Errorf("it was asked for as %v", sentLast(t, home.Home, "marketplace/repository/info"))
	}
	long := s.Call(t, "marketplace_get", map[string]any{"repository": "Shiny", "readme": true})
	if text := fmt.Sprint(long["readme"]); len(text) != readmeMost || !strings.HasPrefix(text, "# Shiny") || !acctest.IsBool(long["readme_cut"], true) || !acctest.IsBool(long["cannot_install"], true) || long["needs_version"] != "2027.1.0" {
		t.Errorf("the theme was read as %d characters, cut %v, %v", len(text), long["readme_cut"], long["needs_version"])
	}
	if said := s.CallErr(t, "marketplace_get", map[string]any{"repository": "nobody/nothing"}); !strings.Contains(said, `no Marketplace repository has the id or the name "nobody/nothing": marketplace_list lists them`) {
		t.Errorf("an unknown repository said %q", said)
	}

	// a server that only reads answers what the list knows and says what it left out, asking Home Assistant for nothing more
	conn, err := homeassistantws.New(home.Address(), homeassistanttest.Token, homeassistantws.ReadsOnly(homeassistant.IsRead))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	web, err := homeassistantwebclient.New(home.Address(), homeassistanttest.Token)
	if err != nil {
		t.Fatal(err)
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, &mcp.ServerOptions{Capabilities: server.FixedTools()})
	if _, err := RegisterAll(srv, conn, web, Options{Toolsets: []string{"marketplace"}}); err != nil {
		t.Fatal(err)
	}
	reader, err := acctest.Connect(t.Context(), srv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Session.Close() })
	asked := len(home.Sent("marketplace/repository/info"))
	part := reader.Call(t, "marketplace_get", map[string]any{"repository": "Shiny", "readme": true})
	if part["repository"] != "new/shiny" || part["needs_version"] != "2027.1.0" || strings.Join(acctest.Strs(t, part["authors"], "authors"), " ") != "@new" || part["readme"] != nil || part["versions"] != nil || !strings.Contains(fmt.Sprint(part["left_out"]), "only with --enable-write") || len(home.Sent("marketplace/repository/info")) != asked {
		t.Errorf("a server that only reads answered %v", part)
	}

	// a home without the Marketplace says so, whichever tool is asked
	none := session(t, lived(t))
	for tool, args := range map[string]map[string]any{"marketplace_list": nil, "marketplace_get": {"repository": "x/y"}, "marketplace_install": {"repository": "x/y"}, "marketplace_uninstall": {"repositories": []string{"x/y"}}} {
		if said := none.CallErr(t, tool, args); !strings.Contains(said, "this Home Assistant has no Marketplace set up") {
			t.Errorf("%s without a Marketplace said %q", tool, said)
		}
	}
}

func TestMarketplaceRepositoriesAreInstalledAndUninstalled(t *testing.T) {
	t.Parallel()

	home := marketed(t)
	s := session(t, home.Home)

	if said := s.CallErr(t, "marketplace_install", map[string]any{"repository": "graphs/apex-card"}); !strings.Contains(said, "first-run warning has not been accepted") || !strings.Contains(said, "accept_warning") {
		t.Errorf("installing before the warning said %q", said)
	}
	if said := s.CallErr(t, "marketplace_install", map[string]any{"repository": "Shiny", "accept_warning": true}); !strings.Contains(said, "new/shiny asks for a newer Home Assistant than this one") {
		t.Errorf("installing what cannot be said %q", said)
	}
	dry := s.Call(t, "marketplace_install", map[string]any{"repository": "graphs/apex-card", "accept_warning": true, "dry_run": true})
	if said := changesSaid(t, dry); said != "would have accepted the Marketplace's first-run warning; would have installed 2.0.0 of graphs/apex-card" || len(home.Sent("marketplace/repository/install"))+len(home.Sent("marketplace/warning/accept")) != 0 {
		t.Errorf("a dry run said %q", said)
	}

	card := s.Call(t, "marketplace_install", map[string]any{"repository": "graphs/apex-card", "accept_warning": true})
	if said := changesSaid(t, card); said != "accepted the Marketplace's first-run warning; installed 2.0.0 of graphs/apex-card" {
		t.Errorf("installing a card said %q", said)
	}
	if now := objectOf(card["repository"]); !acctest.IsBool(now["installed"], true) || now["installed_version"] != "2.0.0" || now["restart_needed"] != nil {
		t.Errorf("the card read back as %v", now)
	}
	if sent := sentLast(t, home.Home, "marketplace/repository/install"); sent["repository"] != "101" || sent["version"] != nil || sent["confirm_replace_built_in"] != nil {
		t.Errorf("the install was sent as %v", sent)
	}
	if again := s.Call(t, "marketplace_install", map[string]any{"repository": "graphs/apex-card"}); !acctest.IsBool(again["changed"], false) || len(home.Sent("marketplace/repository/install")) != 1 {
		t.Errorf("installing it again answered %v", again)
	}

	updated := s.Call(t, "marketplace_install", map[string]any{"repository": "Bubble"})
	if said := changesSaid(t, updated); said != "installed 2.0.0 of cards/bubble, which was at 1.0.0" || objectOf(updated["repository"])["update_waiting"] != nil {
		t.Errorf("updating said %q and read back %v", said, updated["repository"])
	}
	if said := changesSaid(t, s.Call(t, "marketplace_install", map[string]any{"repository": "Bubble", "version": "1.0.0"})); said != "installed 1.0.0 of cards/bubble, which was at 2.0.0" || sentLast(t, home.Home, "marketplace/repository/install")["version"] != "1.0.0" {
		t.Errorf("going back a version said %q", said)
	}

	// a branch and a commit are listed by the commit, which is no error; a release listed as another version is
	if said := changesSaid(t, s.Call(t, "marketplace_install", map[string]any{"repository": "Bubble", "version": "main"})); said != "installed main of cards/bubble, which was at 1.0.0; main is at 3db3905" {
		t.Errorf("installing a branch said %q", said)
	}
	if said := changesSaid(t, s.Call(t, "marketplace_install", map[string]any{"repository": "Bubble", "version": "3db3905c0ffee"})); said != "installed 3db3905c0ffee of cards/bubble, which was at 3db3905" {
		t.Errorf("installing a commit said %q", said)
	}
	if said := s.CallErr(t, "marketplace_install", map[string]any{"repository": "Bubble", "version": "9.9.9"}); !strings.Contains(said, "lists cards/bubble at 2.0.0, not 9.9.9") {
		t.Errorf("a release listed as another version said %q", said)
	}
	s.Call(t, "marketplace_install", map[string]any{"repository": "Bubble", "version": "1.0.0"})

	hydro := s.Call(t, "marketplace_install", map[string]any{"repository": "meters/hydro", "replace_built_in": true})
	if said := changesSaid(t, hydro); said != "installed 2.0.0 of meters/hydro; Home Assistant has to restart before this takes effect" || !acctest.IsBool(objectOf(hydro["repository"])["restart_needed"], true) || !acctest.IsBool(sentLast(t, home.Home, "marketplace/repository/install")["confirm_replace_built_in"], true) {
		t.Errorf("installing an integration said %q", said)
	}
	if said := s.CallErr(t, "marketplace_install", map[string]any{"repository": "meters/hydro", "version": "0.0.1"}); !strings.Contains(said, "installing meters/hydro: Installing version 0.0.1 of meters/hydro failed: no such release") {
		t.Errorf("a refused install said %q", said)
	}

	for _, c := range []struct {
		asked []string
		want  string
	}{
		{nil, "give the repositories"},
		{[]string{"new/shiny"}, "new/shiny is not installed"},
		{[]string{"cards/bubble", "lights/hue-extra"}, "lights/hue-extra is still set up as the integration hue"},
	} {
		if said := s.CallErr(t, "marketplace_uninstall", map[string]any{"repositories": c.asked}); !strings.Contains(said, c.want) {
			t.Errorf("marketplace_uninstall %v: %s, want %q", c.asked, said, c.want)
		}
	}
	if len(home.Sent("marketplace/repository/uninstall")) != 0 {
		t.Error("something was uninstalled though one of those asked for could not be")
	}
	dry = s.Call(t, "marketplace_uninstall", map[string]any{"repositories": []string{"cards/bubble"}, "dry_run": true})
	if said := changesSaid(t, dry); said != "would have uninstalled cards/bubble, which was at 1.0.0" || len(home.Sent("marketplace/repository/uninstall")) != 0 {
		t.Errorf("a dry run said %q", said)
	}
	if said := changesSaid(t, s.Call(t, "marketplace_uninstall", map[string]any{"repositories": []string{"cards/bubble", "Apex Card", "cards/bubble"}})); said != "uninstalled cards/bubble, which was at 1.0.0; uninstalled graphs/apex-card, which was at 2.0.0" || len(home.Sent("marketplace/repository/uninstall")) != 2 {
		t.Errorf("uninstalling said %q", said)
	}
	if got := offered(t, s.Call(t, "marketplace_list", map[string]any{"installed": true})); got != "lights/hue-extra meters/hydro" {
		t.Errorf("afterwards %q are installed", got)
	}

	// without --enable-delete nothing is uninstalled, and without --enable-write nothing installed
	reader := sessionWith(t, home.Home, Options{Toolsets: []string{"marketplace"}})
	if has := strings.Join(reader.ToolNames(t), " "); strings.Contains(has, "marketplace_install") || strings.Contains(has, "marketplace_uninstall") || !strings.Contains(has, "marketplace_list") {
		t.Errorf("a server that only reads has %s", has)
	}
}

func TestRepositoriesAreAddedToTheMarketplaceAndTakenOff(t *testing.T) {
	t.Parallel()

	home := marketed(t)
	home.accepted = true
	s := session(t, home.Home)

	if there := s.Call(t, "marketplace_repository_add", map[string]any{"repository": "https://github.com/mine/own"}); !acctest.IsBool(there["changed"], false) || objectOf(there["repository"])["repository"] != "mine/own" {
		t.Errorf("adding one that is listed answered %v", there)
	}
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"repository": "a/b", "category": "card"}, "category is one of integration, plugin, template, theme, not card"},
		{map[string]any{"repository": "both/kinds"}, "both/kinds holds more than one kind (plugin, theme): say which with category"},
		{map[string]any{"repository": "ha/core"}, "looking at ha/core: The integrations of Home Assistant itself come with Home Assistant"},
	} {
		if said := s.CallErr(t, "marketplace_repository_add", c.args); !strings.Contains(said, c.want) {
			t.Errorf("marketplace_repository_add %v: %s, want %q", c.args, said, c.want)
		}
	}
	if said := changesSaid(t, s.Call(t, "marketplace_repository_add", map[string]any{"repository": "some/card", "dry_run": true})); said != "would have added some/card to the Marketplace as a plugin" || len(home.Sent("marketplace/repositories/add")) != 0 {
		t.Errorf("a dry run said %q", said)
	}

	added := s.Call(t, "marketplace_repository_add", map[string]any{"repository": "https://github.com/some/card"})
	if said := changesSaid(t, added); said != "added https://github.com/some/card to the Marketplace as a plugin" {
		t.Errorf("adding said %q", said)
	}
	if now := objectOf(added["repository"]); now["repository"] != "some/card" || !acctest.IsBool(now["custom"], true) || !acctest.IsBool(now["new"], true) || now["category"] != "plugin" {
		t.Errorf("the added repository read back as %v", now)
	}
	if sent := sentLast(t, home.Home, "marketplace/repositories/add"); sent["repository"] != "https://github.com/some/card" || sent["category"] != "plugin" {
		t.Errorf("the add was sent as %v", sent)
	}
	if said := changesSaid(t, s.Call(t, "marketplace_repository_add", map[string]any{"repository": "both/kinds", "category": "theme"})); said != "added both/kinds to the Marketplace as a theme" || len(home.Sent("marketplace/repositories/detect")) != 4 {
		t.Errorf("adding with a category said %q after %d looks", said, len(home.Sent("marketplace/repositories/detect")))
	}

	for _, c := range []struct {
		asked string
		want  string
	}{
		{"graphs/apex-card", "graphs/apex-card is on the Marketplace's own list, not added by hand, so it cannot be taken off"},
		{"nobody/nothing", "no Marketplace repository has the id or the name"},
	} {
		if said := s.CallErr(t, "marketplace_repository_remove", map[string]any{"repositories": []string{"mine/own", c.asked}}); !strings.Contains(said, c.want) {
			t.Errorf("marketplace_repository_remove %s: %s, want %q", c.asked, said, c.want)
		}
	}
	s.Call(t, "marketplace_install", map[string]any{"repository": "mine/own"})
	if said := s.CallErr(t, "marketplace_repository_remove", map[string]any{"repositories": []string{"mine/own"}}); !strings.Contains(said, "mine/own is installed: uninstall it first") || len(home.Sent("marketplace/repositories/remove")) != 0 {
		t.Errorf("taking off an installed one said %q", said)
	}
	if said := changesSaid(t, s.Call(t, "marketplace_repository_remove", map[string]any{"repositories": []string{"some/card", "both/kinds"}})); said != "took some/card off the Marketplace's list; took both/kinds off the Marketplace's list" {
		t.Errorf("taking off said %q", said)
	}
	if got := offered(t, s.Call(t, "marketplace_list", map[string]any{"query": "some/card"})); got != "" {
		t.Errorf("afterwards the list still has %q", got)
	}

	// without a GitHub account connected, and without the warning accepted, nothing is added
	bare := marketed(t)
	bare.github = false
	if said := session(t, bare.Home).CallErr(t, "marketplace_repository_add", map[string]any{"repository": "some/card"}); !strings.Contains(said, "no GitHub account is connected to the Marketplace") {
		t.Errorf("adding without GitHub said %q", said)
	}
	if said := session(t, marketed(t).Home).CallErr(t, "marketplace_repository_add", map[string]any{"repository": "some/card"}); !strings.Contains(said, "first-run warning has not been accepted") {
		t.Errorf("adding before the warning said %q", said)
	}
}
