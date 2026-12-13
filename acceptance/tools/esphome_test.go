//go:build acceptance

package tools_test

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
)

// The pretend ESPHome plug is listed online and encrypted, and is found offline while its container is stopped. Home Assistant OS has no
// plug beside it, so there both tools answer that there is none.
func TestTheESPHomeToolsFindThePretendPlug(t *testing.T) {
	container := testenv.ESPHomeContainer()
	if container == "" {
		if got := call(t, "esphome_list", nil); acctest.Num(t, got["total"], "total") != 0 {
			t.Errorf("esphome_list answered %v", got)
		}
		if got := call(t, "audit_esphome", nil); acctest.Num(t, got["checked"], "checked") != 0 {
			t.Errorf("audit_esphome answered %v", got)
		}

		return
	}

	plug := esphomePlug(t)
	if !acctest.IsBool(plug["online"], true) || !acctest.IsBool(plug["encrypted"], true) || plug["firmware"] == nil || plug["model"] != "host" || !acctest.IsBool(plug["in_app"], false) {
		t.Errorf("the pretend plug is listed as %v", plug)
	}
	if got := call(t, "audit_esphome", nil); len(acctest.Rows(t, got["findings"], "findings")) != 0 {
		t.Errorf("audit_esphome found %v in a plug with nothing wrong", got["findings"])
	}

	// stopped, it is offline at once, though its status sensor stays available; started, Home Assistant reaches it again
	docker(t, "stop", "-t", "1", container)
	t.Cleanup(func() { _ = exec.CommandContext(context.Background(), "docker", "start", container).Run() }) //nolint:gosec // G204: the container .scripts/testenv.sh started
	if !acctest.Eventually(func() bool { return acctest.IsBool(esphomePlug(t)["online"], false) }) {
		t.Fatalf("the pretend plug stopped is still listed as %v", esphomePlug(t))
	}
	findings := acctest.Rows(t, call(t, "audit_esphome", nil)["findings"], "findings")
	if len(findings) != 1 || findings[0]["check"] != "offline" || findings[0]["name"] != testenv.ESPHomePlug {
		t.Errorf("with the pretend plug stopped, audit_esphome found %v", findings)
	}

	docker(t, "start", container)
	if !acctest.EventuallyWithin(2*time.Minute, func() bool { return acctest.IsBool(esphomePlug(t)["online"], true) }) {
		t.Errorf("the pretend plug started again is still listed as %v", esphomePlug(t))
	}
}

// esphomePlug is the pretend ESPHome plug as esphome_list lists it.
func esphomePlug(t *testing.T) map[string]any {
	t.Helper()

	devices := acctest.Rows(t, call(t, "esphome_list", map[string]any{"query": testenv.ESPHomePlug})["devices"], "devices")
	if len(devices) != 1 {
		t.Fatalf("esphome_list found %d devices called %s, want one", len(devices), testenv.ESPHomePlug)
	}

	return devices[0]
}

// docker runs a docker command on the pretend ESPHome plug's container.
func docker(t *testing.T, args ...string) {
	t.Helper()

	if out, err := exec.CommandContext(t.Context(), "docker", args...).CombinedOutput(); err != nil { //nolint:gosec // G204: docker, with the arguments the test wrote
		t.Fatalf("docker %v: %v: %s", args, err, out)
	}
}
