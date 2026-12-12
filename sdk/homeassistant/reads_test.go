package homeassistant_test

import (
	"testing"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

func TestAReadIsACommandThatChangesNothing(t *testing.T) {
	t.Parallel()

	for method, want := range map[string]bool{
		"config/device_registry/list":   true,
		"get_states":                    true,
		"config/device_registry/update": false,
		"call_service":                  false,
		// a subscription is left open, and is not a call that reads
		"subscribe_events": false,
		// reads or writes by what it is asked
		"supervisor/api": false,
		// a command this release does not have
		"not/a_command": false,
	} {
		if got := homeassistant.IsRead(method); got != want {
			t.Errorf("IsRead(%s) = %t, want %t", method, got, want)
		}
	}
}
