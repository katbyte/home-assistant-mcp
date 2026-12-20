//go:build acceptance

package tools_test

import (
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
)

// The broker's setup gives its diagnostics, the door sensor its own, and a path picks one part out of them.
func TestDiagnosticsAreReadForASetupAndADevice(t *testing.T) {
	whole := call(t, "integration_diagnostics", map[string]any{"integration": "mqtt"})
	if connected, ok := acctest.Object(t, whole["data"], "data")["connected"].(bool); whole["domain"] != "mqtt" || !ok || !connected {
		t.Errorf("the broker's diagnostics are %v", whole)
	}
	part := call(t, "integration_diagnostics", map[string]any{"integration": "mqtt", "path": "connected"})
	if connected, ok := part["data"].(bool); !ok || !connected {
		t.Errorf("the broker's connected part is %v", part)
	}

	door := call(t, "integration_diagnostics", map[string]any{"device": testenv.Door.Name, "path": "device.name"})
	if door["device"] != testenv.Door.Name || door["data"] != testenv.Door.Name {
		t.Errorf("the door sensor's diagnostics name it %v", door)
	}

	if said := refused(t, "integration_diagnostics", map[string]any{"integration": "mqtt", "path": "nowhere"}); !strings.Contains(said, `the answer has no "nowhere"`) {
		t.Errorf("a path that goes nowhere: %s", said)
	}
}
