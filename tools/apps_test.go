package tools

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// The app tools against a stand-in Supervisor, which keeps apps as the real one does: Mosquitto installed and started, a file editor
// installed and stopped, and the store offering those two, a web terminal, and an app made for another kind of machine.

// supervised is the stand-in home with a Supervisor behind it, which lists, installs, sets up, runs and removes apps.
func supervised(t *testing.T) *homeassistanttest.Home {
	t.Helper()

	home := lived(t)
	var mu sync.Mutex
	apps := map[string]map[string]any{
		"core_mosquitto": {
			"slug": "core_mosquitto", "name": "Mosquitto broker", "description": "An MQTT broker", "repository": "core", "version": "6.4.0", "version_latest": "6.5.0", "update_available": true,
			"available": true, "state": "started", "boot": "auto", "auto_update": false, "watchdog": true, "options": map[string]any{"logins": []any{}, "require_certificate": false},
			"schema":  []any{map[string]any{"name": "logins", "type": "schema", "multiple": true}, map[string]any{"name": "require_certificate", "type": "boolean", "required": true}},
			"network": map[string]any{"1883/tcp": 1883, "8883/tcp": 8883}, "network_description": map[string]any{"1883/tcp": "Normal MQTT", "8883/tcp": "MQTT over TLS"},
		},
		"core_configurator": {
			"slug": "core_configurator", "name": "File editor", "description": "Edit files in a browser", "repository": "core", "version": "5.8.0", "version_latest": "5.8.0",
			"available": true, "state": "stopped", "boot": "manual", "ingress": true, "options": map[string]any{"dirsfirst": false}, "schema": []any{map[string]any{"name": "dirsfirst", "type": "boolean", "required": true}},
		},
	}
	store := []map[string]any{
		{"slug": "core_mosquitto", "name": "Mosquitto broker", "repository": "core", "installed": true, "available": true, "version": "6.4.0", "version_latest": "6.5.0"},
		{"slug": "core_configurator", "name": "File editor", "repository": "core", "installed": true, "available": true, "version": "5.8.0", "version_latest": "5.8.0"},
		{"slug": "a0d7b954_ssh", "name": "Advanced SSH & Web Terminal", "description": "A web terminal", "repository": "a0d7b954", "installed": false, "available": true, "version_latest": "21.0.0", "options": map[string]any{"zsh": true}},
		{"slug": "local_mainframe", "name": "Mainframe", "repository": "local", "installed": false, "available": false, "version_latest": "1.0.0"},
	}
	refuse := func(message string) *homeassistanttest.Refusal {
		return &homeassistanttest.Refusal{Code: "unknown_error", Message: message}
	}

	home.Handle("supervisor/api", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()
		sent := recordOf(fields)
		method, endpoint := sent["method"], strings.Split(strings.TrimPrefix(text(sent["endpoint"]), "/"), "/")
		data := anyRecord(sent["data"])

		switch {
		case method == "get" && len(endpoint) == 1 && endpoint[0] == "addons":
			rows := make([]map[string]any, 0, len(apps))
			for _, a := range apps {
				rows = append(rows, map[string]any{"slug": a["slug"], "name": a["name"], "repository": a["repository"], "version": a["version"], "version_latest": a["version_latest"], "update_available": a["update_available"], "available": true, "state": a["state"]})
			}

			return map[string]any{"addons": rows}, nil
		case method == "get" && strings.Join(endpoint, "/") == "store/addons":
			return map[string]any{"addons": store}, nil
		case method == "post" && len(endpoint) == 4 && endpoint[0] == "store" && endpoint[3] == "install":
			for _, s := range store {
				if s["slug"] == endpoint[2] {
					s["installed"] = true
					apps[endpoint[2]] = map[string]any{"slug": s["slug"], "name": s["name"], "repository": s["repository"], "version": s["version_latest"], "version_latest": s["version_latest"], "available": true, "state": "stopped", "boot": "manual", "options": s["options"]}
				}
			}

			return map[string]any{}, nil
		case endpoint[0] != "addons" || len(endpoint) < 3:
			return nil, refuse("404: Not Found")
		}

		slug, what := endpoint[1], strings.Join(endpoint[2:], "/")
		a := apps[slug]
		if a == nil {
			for _, s := range store {
				if s["slug"] == slug && what == "info" {
					return union(s, map[string]any{"state": "unknown"}), nil
				}
			}

			return nil, refuse("App " + slug + " does not exist")
		}
		switch what {
		case "info":
			return maps.Clone(a), nil
		case "stats":
			return map[string]any{"cpu_percent": 1.5, "memory_percent": 0.4}, nil
		case "options/validate":
			if _, ok := data["require_certificate"].(bool); slug == "core_mosquitto" && !ok {
				return map[string]any{"valid": false, "message": "expected boolean. Got " + string(fields["data"])}, nil
			}

			return map[string]any{"valid": true, "message": ""}, nil
		case "options":
			maps.Copy(a, data)
		case "start", "restart":
			a["state"] = "started"
		case "stop":
			a["state"] = "stopped"
		case "uninstall":
			delete(apps, slug)
			for _, s := range store {
				if s["slug"] == slug {
					s["installed"], s["version"] = false, nil
				}
			}
		}

		return map[string]any{}, nil
	})
	home.WebAnswer("GET", "/api/hassio/addons/core_mosquitto/logs", 200, "\x1b[32mready\x1b[0m\ntwo\nthree\n")

	return home
}

// supervisorSent is every change asked of the Supervisor so far, as endpoint and what it was sent: "post /addons/core_mosquitto/stop {}". A
// check of an app's options changes nothing, and is left out.
func supervisorSent(t *testing.T, home *homeassistanttest.Home) []string {
	t.Helper()

	var out []string
	for _, fields := range home.Sent("supervisor/api") {
		sent := recordOf(fields)
		if endpoint := text(sent["endpoint"]); sent["method"] == "post" && !strings.HasSuffix(endpoint, "/options/validate") {
			raw, err := json.Marshal(sent["data"])
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, "post "+endpoint+" "+string(raw))
		}
	}

	return out
}

func TestAppsAreListedAndRead(t *testing.T) {
	t.Parallel()

	home := supervised(t)
	s := session(t, home)

	installed := acctest.Rows(t, s.Call(t, "app_list", nil)["apps"], "apps")
	if len(installed) != 2 || installed[0]["name"] != "File editor" || installed[1]["app"] != "core_mosquitto" || !acctest.IsBool(installed[1]["update"], true) || installed[1]["state"] != "started" {
		t.Errorf("the apps installed are listed as %v", installed)
	}
	offered := acctest.Rows(t, s.Call(t, "app_list", map[string]any{"store": true, "query": "terminal"})["apps"], "apps")
	if len(offered) != 1 || offered[0]["app"] != "a0d7b954_ssh" || !acctest.IsBool(offered[0]["installed"], false) || offered[0]["latest"] != "21.0.0" {
		t.Errorf("the store is listed as %v", offered)
	}
	if mainframe := acctest.Rows(t, s.Call(t, "app_list", map[string]any{"store": true, "query": "mainframe"})["apps"], "apps"); len(mainframe) != 1 || !acctest.IsBool(mainframe[0]["unavailable"], true) {
		t.Errorf("an app made for another machine is listed as %v", mainframe)
	}

	got := s.Call(t, "app_get", map[string]any{"app": "Mosquitto broker", "log_lines": 2})
	ports := acctest.Rows(t, got["ports"], "ports")
	if got["boot"] != "auto" || len(ports) != 2 || ports[0]["port"] != "1883/tcp" || acctest.Num(t, ports[0]["on"], "on") != 1883 || ports[0]["about"] != "Normal MQTT" || len(acctest.Rows(t, got["settings"], "settings")) != 2 {
		t.Errorf("Mosquitto reads as %v", got)
	}
	if log := acctest.Strs(t, got["log"], "log"); len(log) != 2 || log[0] != "two" || log[1] != "three" || got["cpu_percent"] != 1.5 || !slices.Equal(acctest.Strs(t, s.Call(t, "app_get", map[string]any{"app": "core_mosquitto"})["log"], "log"), []string{"ready", "two", "three"}) {
		t.Errorf("Mosquitto's log and use read as %v", got)
	}
	if terminal := s.Call(t, "app_get", map[string]any{"app": "a0d7b954_ssh"}); terminal["log"] != nil || terminal["boot"] != nil || !acctest.IsBool(objectOf(terminal["options"])["zsh"], true) {
		t.Errorf("an app in the store reads as %v", terminal)
	}
	if said := s.CallErr(t, "app_get", map[string]any{"app": "Nowhere"}); !strings.Contains(said, "app_list lists them") {
		t.Errorf("an app there is none of: %s", said)
	}

	// a Home Assistant on its own has no Supervisor to ask
	alone := lived(t)
	alone.Refuse("supervisor/api", "unknown_command", "Unknown command.")
	if said := session(t, alone).CallErr(t, "app_list", nil); !strings.Contains(said, "this Home Assistant has no Supervisor, so it runs no apps") {
		t.Errorf("apps listed with no Supervisor: %s", said)
	}
}

func TestAnAppIsInstalledSetUpRunAndRemoved(t *testing.T) {
	t.Parallel()

	home := supervised(t)
	s := session(t, home)

	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"app_install", map[string]any{"app": "Mosquitto broker"}, "is installed already, at 6.4.0: app_update changes its settings, and update_install installs a newer version"},
		{"app_install", map[string]any{"app": "Mainframe"}, "cannot be installed here"},
		{"app_start", map[string]any{"app": "a0d7b954_ssh"}, "is not installed: app_install installs it"},
		{"app_update", map[string]any{"app": "core_mosquitto", "boot": "sometimes"}, "boot is auto or manual"},
		{"app_update", map[string]any{"app": "core_mosquitto", "options": map[string]any{"require_certificate": nil}}, "does not take those options: expected boolean"},
		{"app_update", map[string]any{"app": "core_mosquitto", "ports": map[string]any{"9001/tcp": 9001}}, "has no port 9001/tcp: it has 1883/tcp and 8883/tcp"},
		{"app_update", map[string]any{"app": "core_mosquitto", "ports": map[string]any{"1883/tcp": 70000}}, "a port from 1 to 65535"},
		{"app_restart", map[string]any{"app": "File editor"}, "is stopped, not started: app_start starts it"},
		{"app_uninstall", map[string]any{"apps": []any{"core_mosquitto", "a0d7b954_ssh"}}, "Advanced SSH & Web Terminal (a0d7b954_ssh) is not installed"},
	} {
		if said := s.CallErr(t, c.tool, c.args); !strings.Contains(said, c.want) {
			t.Errorf("%s %v: %s, want %q", c.tool, c.args, said, c.want)
		}
	}
	if sent := supervisorSent(t, home); len(sent) != 0 {
		t.Fatalf("what was refused sent %v", sent)
	}

	// dry runs say what would be, and send nothing
	if dry := s.Call(t, "app_install", map[string]any{"app": "Advanced SSH & Web Terminal", "dry_run": true}); changesSaid(t, dry) != "would have installed Advanced SSH & Web Terminal (a0d7b954_ssh) 21.0.0" {
		t.Errorf("a dry run of installing answered %v", dry)
	}
	setUp := map[string]any{"app": "core_mosquitto", "options": map[string]any{"require_certificate": true}, "ports": map[string]any{"8883/tcp": nil, "1883/tcp": 1884}, "boot": "manual", "auto_update": true, "watchdog": false}
	if dry := s.Call(t, "app_update", union(setUp, map[string]any{"dry_run": true})); changesSaid(t, dry) != "would have changed the option require_certificate of Mosquitto broker (core_mosquitto); "+
		"would have moved the ports of Mosquitto broker (core_mosquitto): 1883/tcp to 1884 and 8883/tcp turned off; would have set Mosquitto broker (core_mosquitto) to start only when asked; "+
		"would have set Mosquitto broker (core_mosquitto) to install new versions by itself; would have set Mosquitto broker (core_mosquitto) not to be started again when it stops by itself" {
		t.Errorf("a dry run of setting Mosquitto up answered %v", dry)
	}
	if sent := supervisorSent(t, home); len(sent) != 0 {
		t.Fatalf("the dry runs sent %v", sent)
	}

	installed := s.Call(t, "app_install", map[string]any{"app": "a0d7b954_ssh"})
	if a := objectOf(installed["app"]); a["state"] != "stopped" || a["version"] != "21.0.0" || !acctest.IsBool(a["installed"], true) {
		t.Errorf("installing answered %v", installed)
	}

	// the options asked for are changed and the rest kept, and a started app is said to need a restart
	set := s.Call(t, "app_update", setUp)
	options := objectOf(objectOf(set["app"])["options"])
	if !acctest.IsBool(set["restart"], true) || !acctest.IsBool(options["require_certificate"], true) || options["logins"] == nil {
		t.Errorf("setting Mosquitto up answered %v", set)
	}
	sent := supervisorSent(t, home)
	if last := sent[len(sent)-1]; last != `post /addons/core_mosquitto/options {"auto_update":true,"boot":"manual","network":{"1883/tcp":1884,"8883/tcp":null},"options":{"logins":[],"require_certificate":true},"watchdog":false}` {
		t.Errorf("setting Mosquitto up sent %s", last)
	}
	if again := s.Call(t, "app_update", setUp); !acctest.IsBool(again["changed"], false) || len(supervisorSent(t, home)) != len(sent) {
		t.Errorf("setting it up again answered %v", again)
	}

	// a start, stop or restart is sent only when it changes something
	for _, c := range []struct{ tool, app, said string }{
		{"app_start", "core_mosquitto", ""},
		{"app_stop", "core_configurator", ""},
		{"app_restart", "core_mosquitto", "restarted Mosquitto broker (core_mosquitto)"},
		{"app_stop", "core_mosquitto", "stopped Mosquitto broker (core_mosquitto)"},
		{"app_start", "File editor", "started File editor (core_configurator)"},
	} {
		if got := s.Call(t, c.tool, map[string]any{"app": c.app}); changesSaid(t, got) != c.said {
			t.Errorf("%s %s answered %v, want %q", c.tool, c.app, got, c.said)
		}
	}

	if dry := s.Call(t, "app_uninstall", map[string]any{"apps": []any{"core_configurator"}, "dry_run": true}); changesSaid(t, dry) != "would have uninstalled File editor (core_configurator)" {
		t.Errorf("a dry run of uninstalling answered %v", dry)
	}
	gone := s.Call(t, "app_uninstall", map[string]any{"apps": []any{"core_configurator", "Mosquitto broker"}, "remove_files": true})
	if changesSaid(t, gone) != "uninstalled File editor (core_configurator) and removed its files; uninstalled Mosquitto broker (core_mosquitto) and removed its files" {
		t.Errorf("uninstalling two answered %v", gone)
	}
	if sent := supervisorSent(t, home); sent[len(sent)-1] != `post /addons/core_mosquitto/uninstall {"remove_config":true}` {
		t.Errorf("uninstalling sent %v", sent)
	}
	if left := acctest.Rows(t, s.Call(t, "app_list", nil)["apps"], "apps"); len(left) != 1 || left[0]["app"] != "a0d7b954_ssh" {
		t.Errorf("after uninstalling two, the apps installed are %v", left)
	}
}
