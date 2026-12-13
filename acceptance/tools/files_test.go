//go:build acceptance

package tools_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/tools"
)

// Journey: the File editor .scripts/haosenv.sh offers, Home Assistant's own built from its source, is found missing, installed, found stopped
// and started. configuration.yaml is read and given a line, which a dry run first leaves alone, and the change is undone from its file; a
// change that makes the configuration invalid is put back, and so is one it warns of, until force keeps it. A file of the suite's own is made with a password in it, which is shown hidden
// and kept through a change, and removed by undoing its making. A Home Assistant with no Supervisor, as in a container, refuses.
func TestJourneyAFileIsReadChangedAndPutBack(t *testing.T) {
	editor := testenv.FileEditor()
	if editor == "" {
		alone, err := served(t.Context(), planting, tools.Options{Allow: []string{"file_get"}})
		if err != nil {
			t.Fatal(err)
		}
		if said := alone.CallErr(t, "file_get", map[string]any{"file": "configuration.yaml"}); !strings.Contains(said, "this Home Assistant has no Supervisor, so it runs no File editor app") {
			t.Errorf("reading a file with no Supervisor: %s", said)
		}

		return
	}

	offline(t, "internet_host")
	t.Cleanup(func() {
		_, _ = ha.Supervisor.Api(ktenv.CleanupContext(t), homeassistant.SupervisorApiFields{Endpoint: "/addons/" + editor + "/uninstall", Method: "post", Data: map[string]any{"remove_config": true}})
	})
	configuration := map[string]any{"file": "configuration.yaml"}

	if said := refused(t, "file_get", configuration); !strings.Contains(said, "the File editor app is not installed, and the file tools read and change files through it") {
		t.Errorf("with no File editor: %s", said)
	}
	call(t, "app_install", map[string]any{"app": editor})
	if said := refused(t, "file_get", configuration); !strings.Contains(said, "is stopped, and the file tools read and change files through it: app_start "+editor+" starts it") {
		t.Errorf("with the File editor stopped: %s", said)
	}
	call(t, "app_start", map[string]any{"app": editor})

	// the editor's own web server takes a moment to start after the app does
	var read map[string]any
	if !acctest.EventuallyWithin(time.Minute, func() bool {
		got, err := suite.Invoke("file_get", configuration)
		read = got

		return err == nil
	}) {
		t.Fatalf("configuration.yaml was never read: %s", refused(t, "file_get", configuration))
	}
	was := acctest.Str(read["text"])
	// the pretend speech engine's key is hidden
	if !strings.Contains(was, "# written by home-assistant-mcp's .scripts/testenv.sh") || !strings.Contains(was, "\ndefault_config:\n") || !strings.Contains(was, "\n    api_key: <hidden>\n") || strings.Contains(was, "suite-not-a-real-key") || acctest.NumOr0(read["hidden"]) != 1 {
		t.Fatalf("configuration.yaml reads %v", read)
	}
	if said := refused(t, "file_get", map[string]any{"file": "secrets.yaml"}); !strings.Contains(said, "holds passwords and keys, which the file tools never read or change") {
		t.Errorf("reading secrets.yaml: %s", said)
	}

	// a line added, after a dry run, and undone
	line := map[string]any{"file": "configuration.yaml", "old": "\ndefault_config:\n", "new": "\ndefault_config:\n# the tools suite was here\n"}
	dry := call(t, "file_update", map[string]any{"file": line["file"], "old": line["old"], "new": line["new"], "dry_run": true})
	if changesOf(dry) != "would have changed configuration.yaml: 0 lines taken out, 1 line put in" || dry["check"] != nil {
		t.Errorf("a dry run answered %v", dry)
	}
	if now := acctest.Str(call(t, "file_get", configuration)["text"]); now != was {
		t.Fatalf("a dry run changed configuration.yaml to\n%s", now)
	}
	added := call(t, "file_update", line)
	if changesOf(added) != "changed configuration.yaml: 0 lines taken out, 1 line put in" || !acctest.IsBool(acctest.Object(t, added["check"], "check")["valid"], true) || !slices.Contains(acctest.Texts(added["diff"]), "+# the tools suite was here") {
		t.Errorf("adding a line answered %v", added)
	}
	if now := acctest.Str(call(t, "file_get", configuration)["text"]); now != strings.Replace(was, "\ndefault_config:\n", "\ndefault_config:\n# the tools suite was here\n", 1) {
		t.Errorf("with a line added, configuration.yaml reads\n%s", now)
	}
	call(t, "undo", map[string]any{"file": undoOf(t, added)})
	if now := acctest.Str(call(t, "file_get", configuration)["text"]); now != was {
		t.Fatalf("undone, configuration.yaml reads\n%s", now)
	}

	// a unit system there is none of makes the configuration invalid, and the change is put back
	said := refused(t, "file_update", map[string]any{"file": "configuration.yaml", "old": "  unit_system: metric\n", "new": "  unit_system: furlongs\n"})
	if !strings.Contains(said, "the change made the configuration invalid, so configuration.yaml was put back as it was") || !strings.Contains(said, "unit_system") {
		t.Errorf("a change that breaks the configuration: %s", said)
	}
	if now := acctest.Str(call(t, "file_get", configuration)["text"]); now != was {
		t.Fatalf("put back, configuration.yaml reads\n%s", now)
	}

	// an integration there is none of only warns, and the change is put back until force keeps it
	nothing := map[string]any{"file": "configuration.yaml", "old": "\ndemo:\n", "new": "\ndemo:\ntools_suite_nothing:\n"}
	said = refused(t, "file_update", nothing)
	if !strings.Contains(said, "Home Assistant warns of the change and would not set up what the warning names, so configuration.yaml was put back as it was") || !strings.Contains(said, "tools_suite_nothing") || !strings.Contains(said, "force keeps the change anyway") {
		t.Errorf("a change Home Assistant warns of: %s", said)
	}
	if now := acctest.Str(call(t, "file_get", configuration)["text"]); now != was {
		t.Fatalf("put back, configuration.yaml reads\n%s", now)
	}
	nothing["force"] = true
	forced := call(t, "file_update", nothing)
	if !strings.Contains(acctest.Str(acctest.Object(t, forced["check"], "check")["warnings"]), "tools_suite_nothing") {
		t.Errorf("forced, a change Home Assistant warns of answered %v", forced)
	}
	call(t, "undo", map[string]any{"file": undoOf(t, forced)})
	if now := acctest.Str(call(t, "file_get", configuration)["text"]); now != was {
		t.Fatalf("undone, configuration.yaml reads\n%s", now)
	}

	// a file of the suite's own, which nothing includes, with a password in it
	password := suite.Secret("tools-suite-" + strings.ReplaceAll(time.Now().Format("150405.000"), ".", ""))
	own := map[string]any{"file": "tools_suite.yaml"}
	made := call(t, "file_update", map[string]any{"file": "tools_suite.yaml", "text": "tools_suite:\n  password: " + password + "\n"})
	if changesOf(made) != "made tools_suite.yaml, 2 lines" {
		t.Errorf("making a file answered %v", made)
	}
	shown := call(t, "file_get", own)
	if shown["text"] != "tools_suite:\n  password: <hidden>\n" || acctest.Num(t, shown["hidden"], "hidden") != 1 {
		t.Errorf("the suite's file reads %v", shown)
	}
	call(t, "file_update", map[string]any{"file": "tools_suite.yaml", "old": "  password: <hidden>\n", "new": "  password: <hidden>\n  name: kept\n"})
	if shown := call(t, "file_get", own); shown["text"] != "tools_suite:\n  password: <hidden>\n  name: kept\n" || acctest.Num(t, shown["hidden"], "hidden") != 1 {
		t.Errorf("changed, the suite's file reads %v", shown)
	}
	if said := refused(t, "undo", map[string]any{"file": undoOf(t, made)}); !strings.Contains(said, "was changed again after file_update changed it") {
		t.Errorf("undoing the making after a change: %s", said)
	}
	call(t, "undo", map[string]any{"file": undoOf(t, made), "force": true})
	if said := refused(t, "file_get", own); !strings.Contains(said, "there is no tools_suite.yaml in the configuration folder") {
		t.Errorf("undone, the suite's file: %s", said)
	}
}
