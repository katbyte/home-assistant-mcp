//go:build acceptance

package tools_test

import (
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/tools"
)

// The machine's tools run last of the suite, as one restarts the machine Home Assistant OS runs on.

// primaryOf is the interface the machine reaches other networks through, as machine_get gives it.
func primaryOf(t *testing.T, machine map[string]any) map[string]any {
	t.Helper()

	for _, i := range acctest.Rows(t, machine["interfaces"], "interfaces") {
		if acctest.IsBool(i["primary"], true) {
			return i
		}
	}
	t.Fatalf("the machine has no primary interface: %v", machine["interfaces"])

	return nil
}

// Journey: the Home Assistant OS machine is described and found off the internet, renamed, given by hand the address the router gave it,
// each change undone from its file, and restarted. A Home Assistant with no Supervisor, as in a container, has no machine.
func TestJourneyTheMachineIsRenamedReaddressedAndRestarted(t *testing.T) {
	if testenv.App() == "" {
		alone, err := served(t.Context(), planting, tools.Options{Allow: []string{"machine_get"}})
		if err != nil {
			t.Fatal(err)
		}
		if said := alone.CallErr(t, "machine_get", nil); !strings.Contains(said, "no Supervisor") {
			t.Errorf("machine_get with no Supervisor said %q", said)
		}
		if got := call(t, "audit_machine", nil); acctest.Num(t, got["checked"], "checked") != 0 {
			t.Errorf("audit_machine with no Supervisor answered %v", got)
		}

		return
	}

	machine := call(t, "machine_get", nil)
	if !strings.HasPrefix(acctest.Str(machine["system"]), "Home Assistant OS") || acctest.Decimal(t, machine["disk_gb"], "disk_gb") == 0 || !acctest.IsBool(machine["internet"], false) {
		t.Errorf("the machine is described as %v", machine)
	}
	if core := acctest.Object(t, machine["core"], "core"); acctest.Decimal(t, machine["memory_gb"], "memory_gb") == 0 || acctest.Decimal(t, core["memory_mb"], "memory_mb") == 0 || machine["supervisor"] == nil {
		t.Errorf("the machine's memory is %v, with Home Assistant using %v and the Supervisor %v", machine["memory_gb"], core, machine["supervisor"])
	}
	if found := findings(t, "audit_machine", nil); len(found["no_internet"]) != 1 {
		t.Errorf("audit_machine found %v on a machine that reaches only the broker", found)
	}

	hostname := acctest.Str(machine["hostname"])
	renamed := call(t, "machine_update", map[string]any{"hostname": "suite-machine"})
	if got := call(t, "machine_get", nil); got["hostname"] != "suite-machine" {
		t.Errorf("renamed, the machine is called %v", got["hostname"])
	}
	call(t, "undo", map[string]any{"file": undoOf(t, renamed)})
	if got := call(t, "machine_get", nil); got["hostname"] != hostname {
		t.Errorf("undone, the machine is called %v, want %s", got["hostname"], hostname)
	}

	// the address the router gave it, set by hand, is the one it is reached at still; the pretend network gives it no gateway
	wired := primaryOf(t, machine)
	ipv4 := acctest.Object(t, wired["ipv4"], "ipv4")
	if ipv4["method"] != "auto" {
		t.Fatalf("the machine's %s takes %v, not its address from the router", wired["name"], ipv4)
	}
	static := map[string]any{"method": "static", "addresses": ipv4["addresses"], "nameservers": []any{"10.0.2.3"}}
	readdressed := call(t, "machine_update", map[string]any{"interface": wired["name"], "ipv4": static})
	if got := acctest.Object(t, primaryOf(t, call(t, "machine_get", nil))["ipv4"], "ipv4"); got["method"] != "static" {
		t.Errorf("set by hand, the machine's address is %v", got)
	}
	call(t, "undo", map[string]any{"file": undoOf(t, readdressed)})
	if got := acctest.Object(t, primaryOf(t, call(t, "machine_get", nil))["ipv4"], "ipv4"); got["method"] != "auto" {
		t.Errorf("undone, the machine's address is %v, want it from the router again", got)
	}

	if dry := call(t, "machine_restart", map[string]any{"dry_run": true}); changesOf(dry) != "would have restarted the machine "+hostname {
		t.Errorf("a dry run said %v", dry["changes"])
	}
	// the pretend machine never finishes starting, as it waits for the internet, so it does not say when it started
	restarted := call(t, "machine_restart", nil)
	if !acctest.IsBool(restarted["back"], true) || acctest.Str(restarted["away"]) == "0s" {
		t.Fatalf("the machine restarted and Home Assistant is not back: %v", restarted)
	}
	if again := call(t, "machine_get", nil); again["hostname"] != hostname {
		t.Errorf("restarted, the machine is %v", again)
	}
}
