//go:build acceptance

package tools_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/tools"
)

// The pretend Zigbee radio's network is described without its keys, its three devices are listed as heard, the sensor heard weakly, and the
// remote, asleep since half a minute after it joined, is found gone quiet once ZHA gives up on it. Home Assistant OS has no radio beside it,
// so there ZHA does not run.
func TestTheZigbeeToolsFindThePretendNetwork(t *testing.T) {
	if testenv.ZigbeeContainer() == "" {
		alone, err := served(t.Context(), planting, tools.Options{Allow: []string{"zigbee_list"}})
		if err != nil {
			t.Fatal(err)
		}
		if said := alone.CallErr(t, "zigbee_list", nil); !strings.Contains(said, "does not run ZHA") {
			t.Errorf("zigbee_list without ZHA said %q", said)
		}
		if got := call(t, "audit_zigbee", nil); acctest.Num(t, got["checked"], "checked") != 0 {
			t.Errorf("audit_zigbee answered %v", got)
		}

		return
	}

	network := call(t, "zigbee_get", nil)
	if said := fmt.Sprint(network); strings.Contains(said, "key") {
		t.Errorf("zigbee_get answered something of the network's keys: %s", said)
	}
	if network["radio"] != "ziggurat" || !strings.HasPrefix(acctest.Str(network["path"]), "ws://") || network["firmware"] != "pretend 1.0.0" || acctest.Num(t, network["devices"], "devices") != 3 || acctest.Num(t, network["routers"], "routers") != 1 || acctest.Num(t, network["quiet_after_battery"], "quiet_after_battery") != testenv.ZigbeeQuiet {
		t.Errorf("the pretend network is described as %v", network)
	}

	plug, sensor := zigbeeDevice(t, testenv.ZigbeePlug), zigbeeDevice(t, testenv.ZigbeeSensor)
	if plug["role"] != "router" || plug["power"] != "mains" || acctest.Num(t, plug["lqi"], "lqi") != 220 || acctest.Num(t, plug["rssi"], "rssi") != -45 || !acctest.IsBool(plug["available"], true) {
		t.Errorf("the pretend plug is listed as %v", plug)
	}
	if sensor["role"] != "end_device" || sensor["power"] != "battery" || acctest.Num(t, sensor["lqi"], "lqi") != 35 || !acctest.IsBool(sensor["available"], true) {
		t.Errorf("the pretend sensor is listed as %v", sensor)
	}

	// ZHA looks every half a minute or so, and tries the remote twice more before it gives up on it
	if !acctest.EventuallyWithin(5*time.Minute, func() bool { return acctest.IsBool(zigbeeDevice(t, testenv.ZigbeeRemote)["available"], false) }) {
		t.Fatalf("the pretend remote, asleep, is still listed as %v", zigbeeDevice(t, testenv.ZigbeeRemote))
	}
	found := findings(t, "audit_zigbee", nil)
	if quiet := found["quiet"]; len(quiet) != 1 || quiet[0]["name"] != testenv.ZigbeeRemote {
		t.Errorf("audit_zigbee found %v gone quiet, want the pretend remote", quiet)
	}
	if weak := found["weak_signal"]; len(weak) != 1 || weak[0]["name"] != testenv.ZigbeeSensor {
		t.Errorf("audit_zigbee found %v heard weakly, want the pretend sensor", weak)
	}
}

// zigbeeDevice is one of the pretend Zigbee devices as zigbee_list lists it.
func zigbeeDevice(t *testing.T, name string) map[string]any {
	t.Helper()

	devices := acctest.Rows(t, call(t, "zigbee_list", map[string]any{"query": name})["devices"], "devices")
	if len(devices) != 1 {
		t.Fatalf("zigbee_list found %d devices called %s, want one", len(devices), name)
	}

	return devices[0]
}
