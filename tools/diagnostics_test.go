package tools

import (
	"fmt"
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
)

// A setup's diagnostics are read whole or a part at a time, and a device's alone; an integration that gives none, a device of another setup
// and a path that goes nowhere each say why.
func TestDiagnosticsAreReadWholeOrInPart(t *testing.T) {
	t.Parallel()

	home := lived(t)
	home.WebAnswer("GET", "/api/diagnostics/config_entry/e-mqtt", 200, map[string]any{"home_assistant": map[string]any{"version": "2026.12.2"}, "data": map[string]any{
		"info":   map[string]any{"panelLayout": map[string]any{"globalOrientation": map[string]any{"value": 90}}, "host": "**REDACTED**"},
		"scenes": []map[string]any{{"name": "Forest"}, {"name": "Northern Lights", "palette": []map[string]any{{"hue": 180}}}},
	}})
	home.WebAnswer("GET", "/api/diagnostics/config_entry/e-mqtt/device/d-plug", 200, map[string]any{"data": map[string]any{"topic": "kettle/state"}})
	s := session(t, home)

	whole := s.Call(t, "integration_diagnostics", map[string]any{"integration": "Broker"})
	info := acctest.Object(t, acctest.Object(t, whole["data"], "data")["info"], "info")
	if whole["entry_id"] != "e-mqtt" || whole["domain"] != "mqtt" || whole["title"] != "Broker" || info["host"] != "**REDACTED**" {
		t.Errorf("the broker's diagnostics are %v", whole)
	}
	if _, ok := whole["home_assistant"]; ok {
		t.Errorf("the answer carries what Home Assistant says of itself: %v", whole)
	}

	for path, want := range map[string]string{"info.panelLayout.globalOrientation.value": "90", "scenes.1.name": "Northern Lights", "scenes.1.palette.0.hue": "180"} {
		if got := s.Call(t, "integration_diagnostics", map[string]any{"integration": "mqtt", "path": path}); fmt.Sprint(got["data"]) != want || got["path"] != path {
			t.Errorf("%s is %v, want %s", path, got, want)
		}
	}

	plug := s.Call(t, "integration_diagnostics", map[string]any{"device": "Kettle Plug"})
	if plug["entry_id"] != "e-mqtt" || plug["device"] != "Kettle Plug" || acctest.Object(t, plug["data"], "data")["topic"] != "kettle/state" {
		t.Errorf("the plug's diagnostics are %v", plug)
	}

	for want, args := range map[string]map[string]any{
		"name the integration's setup":                                                  {},
		"hue gives no diagnostics":                                                      {"integration": "Bridge"},
		"mqtt gives no diagnostics of a device alone":                                   {"device": "Door Sensor"},
		`"Kettle Plug" is not one of Bridge's devices`:                                  {"integration": "Bridge", "device": "Kettle Plug"},
		`info has no "nope": it has host, panelLayout`:                                  {"integration": "Broker", "path": "info.nope"},
		`scenes is a list of 2, counted from 0, so it has no "2"`:                       {"integration": "Broker", "path": "scenes.2"},
		`info.panelLayout.globalOrientation.value is a single value, with no "x" in it`: {"integration": "Broker", "path": "info.panelLayout.globalOrientation.value.x"},
	} {
		if said := s.CallErr(t, "integration_diagnostics", args); !strings.Contains(said, want) {
			t.Errorf("asking with %v: %s, want %q", args, said, want)
		}
	}
}
