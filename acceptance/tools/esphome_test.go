//go:build acceptance

package tools_test

import (
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
)

// The test server has no ESPHome device, so both tools answer that there is none; the stand-in tests cover devices.
func TestTheESPHomeToolsAnswerAHomeWithNone(t *testing.T) {
	if got := call(t, "esphome_list", nil); len(acctest.Rows(t, got["devices"], "devices")) != 0 || acctest.Num(t, got["total"], "total") != 0 {
		t.Errorf("esphome_list answered %v", got)
	}

	if got := call(t, "audit_esphome", nil); len(acctest.Rows(t, got["findings"], "findings")) != 0 || acctest.Num(t, got["checked"], "checked") != 0 {
		t.Errorf("audit_esphome answered %v", got)
	}
}
