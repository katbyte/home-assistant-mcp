//go:build acceptance

package tools_test

import (
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/tools"
)

// appLog is the log of the pretend app as app_get answers it, a line at a time.
func appLog(t *testing.T, app string) string {
	t.Helper()

	return strings.Join(acctest.Texts(call(t, "app_get", map[string]any{"app": app, "log_lines": 100})["log"]), "\n")
}

// Journey: the pretend app .scripts/haosenv.sh offers is found in the store, installed, given new options and ports, started and read with
// its log, changed while it runs and restarted, stopped and uninstalled. A dry run comes first each time, and changes nothing. A Home
// Assistant with no Supervisor, as in a container, refuses.
func TestJourneyAnAppIsInstalledSetUpRunAndRemoved(t *testing.T) {
	app := testenv.App()
	if app == "" {
		alone, err := served(t.Context(), planting, tools.Options{Allow: []string{"app_list"}})
		if err != nil {
			t.Fatal(err)
		}
		if said := alone.CallErr(t, "app_list", nil); !strings.Contains(said, "this Home Assistant has no Supervisor, so it runs no apps") {
			t.Errorf("listing apps with no Supervisor: %s", said)
		}

		return
	}

	offline(t, "internet_host")
	t.Cleanup(func() {
		_, _ = ha.Supervisor.Api(ktenv.CleanupContext(t), homeassistant.SupervisorApiFields{Endpoint: "/addons/" + app + "/uninstall", Method: "post", Data: map[string]any{"remove_config": true}})
	})
	named := "Tools Suite App (" + app + ")"

	if rows := acctest.Rows(t, call(t, "app_list", map[string]any{"query": "tools suite"})["apps"], "apps"); len(rows) != 0 {
		t.Fatalf("the pretend app is installed before the test: %v", rows)
	}
	offered := acctest.Rows(t, call(t, "app_list", map[string]any{"store": true, "query": "tools suite"})["apps"], "apps")
	if len(offered) != 1 || offered[0]["app"] != app || offered[0]["latest"] != "1.0.0" || !acctest.IsBool(offered[0]["installed"], false) || offered[0]["repository"] != "local" {
		t.Fatalf("the store offers %v", offered)
	}
	if got := call(t, "app_get", map[string]any{"app": "Tools Suite App"}); acctest.Object(t, got["options"], "options")["greeting"] != "hello" || got["log"] != nil {
		t.Errorf("the app in the store reads as %v", got)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"app_get", map[string]any{"app": "Tools Suite Nowhere"}, "app_list lists them"},
		{"app_start", map[string]any{"app": app}, "is not installed: app_install installs it"},
		{"app_uninstall", map[string]any{"apps": []any{app}}, "is not installed"},
	} {
		if said := refused(t, c.tool, c.args); !strings.Contains(said, c.want) {
			t.Errorf("%s %v: %s, want %q", c.tool, c.args, said, c.want)
		}
	}

	if dry := call(t, "app_install", map[string]any{"app": app, "dry_run": true}); changesOf(dry) != "would have installed "+named+" 1.0.0" || !acctest.IsBool(acctest.Object(t, dry["app"], "app")["installed"], false) {
		t.Fatalf("a dry run of installing the app answered %v", dry)
	}
	installed := acctest.Object(t, call(t, "app_install", map[string]any{"app": "Tools Suite App"})["app"], "app")
	if installed["state"] != "stopped" || installed["version"] != "1.0.0" || installed["boot"] != "manual" || len(acctest.Rows(t, installed["settings"], "settings")) != 3 || !acctest.IsBool(installed["page"], true) {
		t.Errorf("the app installed reads back as %v", installed)
	}
	if said := refused(t, "app_install", map[string]any{"app": app}); !strings.Contains(said, "is installed already, at 1.0.0") {
		t.Errorf("installing it again: %s", said)
	}

	// set up while it is stopped, with the app itself checking the options
	if said := refused(t, "app_update", map[string]any{"app": app, "options": map[string]any{"loud": "very"}}); !strings.Contains(said, "does not take those options") {
		t.Errorf("an option of the wrong kind: %s", said)
	}
	setUp := map[string]any{"app": app, "options": map[string]any{"greeting": "hi there", "name": "kitchen"}, "ports": map[string]any{"8080/tcp": 8081}, "boot": "auto", "watchdog": true}
	want := "would have changed the options greeting and name of " + named + "; would have moved the ports of " + named + ": 8080/tcp to 8081; would have set " + named + " to start when the machine starts; would have set " + named + " to be started again when it stops by itself"
	dry := call(t, "app_update", union(setUp, map[string]any{"dry_run": true}))
	if changesOf(dry) != want {
		t.Errorf("a dry run of setting it up said %q, want %q", changesOf(dry), want)
	}
	if acctest.Object(t, acctest.Object(t, dry["app"], "app")["options"], "options")["greeting"] != "hello" {
		t.Errorf("a dry run of setting it up changed it: %v", dry)
	}
	set := call(t, "app_update", setUp)
	if a := acctest.Object(t, set["app"], "app"); acctest.Object(t, a["options"], "options")["name"] != "kitchen" || a["boot"] != "auto" || !acctest.IsBool(a["watchdog"], true) || acctest.Num(t, acctest.Rows(t, a["ports"], "ports")[0]["on"], "on") != 8081 || set["restart"] != nil {
		t.Errorf("setting it up answered %v", set)
	}

	// started, and read with its log, which prints the options it started with
	if started := call(t, "app_start", map[string]any{"app": app}); acctest.Object(t, started["app"], "app")["state"] != "started" {
		t.Fatalf("starting the app answered %v", started)
	}
	if again := call(t, "app_start", map[string]any{"app": app}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("starting it again answered %v", again)
	}
	if !acctest.Eventually(func() bool { return strings.Contains(appLog(t, app), `"name": "kitchen"`) }) {
		t.Errorf("the app's log reads %q", appLog(t, app))
	}
	if got := call(t, "app_get", map[string]any{"app": app}); got["cpu_percent"] == nil || got["memory_percent"] == nil {
		t.Errorf("the started app reads as %v", got)
	}

	// changed while it runs, which it takes up when restarted
	changed := call(t, "app_update", map[string]any{"app": app, "options": map[string]any{"name": nil}, "ports": map[string]any{"8080/tcp": nil}})
	if a := acctest.Object(t, changed["app"], "app"); !acctest.IsBool(changed["restart"], true) || acctest.Object(t, a["options"], "options")["name"] != nil || acctest.Rows(t, a["ports"], "ports")[0]["on"] != nil {
		t.Errorf("changing it while it runs answered %v", changed)
	}
	starts := strings.Count(appLog(t, app), "tools suite app started")
	if restarted := call(t, "app_restart", map[string]any{"app": app}); changesOf(restarted) != "restarted "+named {
		t.Errorf("restarting it answered %v", restarted)
	}
	if !acctest.Eventually(func() bool { return strings.Count(appLog(t, app), "tools suite app started") > starts }) {
		t.Errorf("after a restart the app's log reads %q", appLog(t, app))
	}

	if dry := call(t, "app_stop", map[string]any{"app": app, "dry_run": true}); changesOf(dry) != "would have stopped "+named || acctest.Object(t, dry["app"], "app")["state"] != "started" {
		t.Errorf("a dry run of stopping it answered %v", dry)
	}
	if stopped := call(t, "app_stop", map[string]any{"app": app}); acctest.Object(t, stopped["app"], "app")["state"] != "stopped" {
		t.Errorf("stopping it answered %v", stopped)
	}
	if said := refused(t, "app_restart", map[string]any{"app": app}); !strings.Contains(said, "is stopped, not started: app_start starts it") {
		t.Errorf("restarting it stopped: %s", said)
	}

	if dry := call(t, "app_uninstall", map[string]any{"apps": []any{app}, "remove_files": true, "dry_run": true}); changesOf(dry) != "would have uninstalled "+named+" and removed its files" {
		t.Errorf("a dry run of uninstalling it answered %v", dry)
	}
	if gone := call(t, "app_uninstall", map[string]any{"apps": []any{"Tools Suite App"}, "remove_files": true}); !acctest.IsBool(gone["changed"], true) {
		t.Errorf("uninstalling it answered %v", gone)
	}
	if rows := acctest.Rows(t, call(t, "app_list", map[string]any{"query": "tools suite"})["apps"], "apps"); len(rows) != 0 {
		t.Errorf("after uninstalling it, the apps installed are %v", rows)
	}
}
