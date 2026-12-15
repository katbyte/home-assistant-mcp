//go:build acceptance

package tools_test

import (
	"fmt"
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

// The pretend Zigbee radio's network is described without its keys, its three devices are listed as heard, the sensor heard weakly by the
// plug it reaches the network through and the remote reaching it through the radio, and the remote, asleep since half a minute after it
// joined, is found gone quiet once ZHA gives up on it. ZHA is asked to look at the network again. Home Assistant OS has no radio beside it,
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
	if network["radio"] != "ziggurat" || !strings.HasPrefix(acctest.Str(network["path"]), "ws://") || network["firmware"] != "pretend 1.0.0" || acctest.Num(t, network["devices"], "devices") != 3 || acctest.Num(t, network["routers"], "routers") != 1 || acctest.Num(t, network["quiet_after_battery"], "quiet_after_battery") != testenv.ZigbeeQuiet || !acctest.IsBool(network["mapped"], true) {
		t.Errorf("the pretend network is described as %v", network)
	}

	plug, sensor := zigbeeDevice(t, testenv.ZigbeePlug), zigbeeDevice(t, testenv.ZigbeeSensor)
	if plug["role"] != "router" || plug["power"] != "mains" || acctest.Num(t, plug["lqi"], "lqi") != 220 || acctest.Num(t, plug["rssi"], "rssi") != -45 || !acctest.IsBool(plug["available"], true) {
		t.Errorf("the pretend plug is listed as %v", plug)
	}
	if sensor["role"] != "end_device" || sensor["power"] != "battery" || acctest.Num(t, sensor["lqi"], "lqi") != 35 || !acctest.IsBool(sensor["available"], true) || sensor["through"] != testenv.ZigbeePlug || acctest.Num(t, sensor["through_lqi"], "through_lqi") != 35 {
		t.Errorf("the pretend sensor is listed as %v", sensor)
	}
	if acctest.Num(t, plug["connected"], "connected") != 1 {
		t.Errorf("the pretend plug is listed as %v, want the sensor reaching the network through it", plug)
	}
	radio := acctest.Rows(t, call(t, "zigbee_list", nil)["devices"], "devices")[0]
	if remote := zigbeeDevice(t, testenv.ZigbeeRemote); radio["role"] != "coordinator" || acctest.Num(t, radio["connected"], "connected") != 1 || remote["through"] != radio["name"] {
		t.Errorf("the radio is listed as %v and the remote as %v, want the remote reaching the network through the radio", radio, remote)
	}

	// the plug hears the sensor, which goes through it, and the radio, which hears it as well as it hears the radio
	links := acctest.Rows(t, call(t, "zigbee_links", map[string]any{"device": testenv.ZigbeePlug})["links"], "links")
	if len(links) != 2 || links[0]["name"] != testenv.ZigbeeSensor || links[0]["link"] != "connected" || acctest.Num(t, links[0]["hears"], "hears") != 35 || links[1]["role"] != "coordinator" || links[1]["link"] != "neighbour" || acctest.Num(t, links[1]["hears"], "hears") != 220 || acctest.Num(t, links[1]["heard"], "heard") != 220 {
		t.Errorf("the pretend plug's links are %v", links)
	}
	scan := call(t, "zigbee_scan", nil)
	if acctest.Num(t, scan["asked"], "asked") != 2 || scan["takes"] != "about 10 seconds" {
		t.Errorf("zigbee_scan answered %v, want the radio and the plug asked", scan)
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

// The pretend sensor's values are read from what ZHA keeps: its make and model, and its battery's voltage. Home Assistant OS has no radio.
func TestThePretendSensorsValuesAreRead(t *testing.T) {
	if testenv.ZigbeeContainer() == "" {
		return
	}

	basic := acctest.Rows(t, call(t, "zigbee_attributes", map[string]any{"device": testenv.ZigbeeSensor, "cluster": "basic"})["clusters"], "clusters")
	if len(basic) != 1 || !slices.ContainsFunc(acctest.Rows(t, basic[0]["attributes"], "attributes"), func(a map[string]any) bool { return a["name"] == "model" && a["value"] == "Pretend Sensor" }) {
		t.Errorf("the pretend sensor's basic cluster is %v", basic)
	}
	power := acctest.Rows(t, call(t, "zigbee_attributes", map[string]any{"device": testenv.ZigbeeSensor, "cluster": "0x0001"})["clusters"], "clusters")
	if len(power) != 1 || power[0]["cluster"] != "power" || !slices.ContainsFunc(acctest.Rows(t, power[0]["attributes"], "attributes"), func(a map[string]any) bool { return a["name"] == "battery_voltage" && acctest.NumOr0(a["value"]) == 29 }) {
		t.Errorf("the pretend sensor's power cluster is %v", power)
	}
}

// Journey: the pretend sensor is removed, which a dry run first leaves alone. The radio alone lets devices join, and the sensor, which hears
// only the plug, does not; through the plug it joins again, and joining stops once ZHA has set it up. Home Assistant OS has no radio.
func TestJourneyAZigbeeSensorIsRemovedAndPairedAgain(t *testing.T) {
	if testenv.ZigbeeContainer() == "" {
		return
	}
	// the sensor back however the journey ended, for the suites after
	t.Cleanup(func() {
		ctx := ktenv.CleanupContext(t)
		listed := func() bool {
			got, err := ha.Zha.Devices(ctx)

			return err == nil && slices.ContainsFunc(got.Answer, func(d homeassistant.ZhaDevicesResultItem) bool { return d.Name == testenv.ZigbeeSensor })
		}
		if listed() {
			return
		}
		_, _ = ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "zha", Service: "permit", ServiceData: map[string]any{"duration": 60}})
		if !acctest.EventuallyWithin(2*time.Minute, listed) {
			t.Error("the pretend sensor never joined again")
		}
	})

	sensor := zigbeeDevice(t, testenv.ZigbeeSensor)
	removing := map[string]any{"devices": []string{testenv.ZigbeeSensor}}
	dry := call(t, "zigbee_remove", map[string]any{"devices": removing["devices"], "dry_run": true})
	if !strings.HasPrefix(changesOf(dry), "would have removed "+testenv.ZigbeeSensor+" ("+acctest.Str(sensor["address"])+") from the Zigbee network, and its ") {
		t.Errorf("a dry run answered %v", dry)
	}
	zigbeeDevice(t, testenv.ZigbeeSensor)
	if removed := call(t, "zigbee_remove", removing); !strings.HasPrefix(changesOf(removed), "removed "+testenv.ZigbeeSensor+" (") {
		t.Errorf("zigbee_remove answered %v", removed)
	}
	if left := acctest.Rows(t, call(t, "zigbee_list", map[string]any{"query": testenv.ZigbeeSensor})["devices"], "devices"); len(left) != 0 {
		t.Fatalf("removed, the pretend sensor is still listed: %v", left)
	}

	radio := acctest.Rows(t, call(t, "zigbee_list", nil)["devices"], "devices")[0]
	alone := call(t, "zigbee_permit", map[string]any{"through": radio["address"], "seconds": 5})
	if len(acctest.Rows(t, alone["joined"], "joined")) != 0 || changesOf(alone) != fmt.Sprintf("let devices join the Zigbee network through %q for 5 seconds", radio["name"]) {
		t.Errorf("through the radio alone, zigbee_permit answered %v", alone)
	}

	back := call(t, "zigbee_permit", map[string]any{"through": testenv.ZigbeePlug, "seconds": 120})
	joined := acctest.Rows(t, back["joined"], "joined")
	if len(joined) != 1 || joined[0]["name"] != testenv.ZigbeeSensor || joined[0]["address"] != sensor["address"] || !acctest.IsBool(joined[0]["ready"], true) || !strings.HasSuffix(changesOf(back), "; stopped letting devices join once one had joined") {
		t.Fatalf("through the plug, zigbee_permit answered %v", back)
	}
	if again := zigbeeDevice(t, testenv.ZigbeeSensor); !acctest.IsBool(again["available"], true) {
		t.Errorf("paired again, the pretend sensor is listed as %v", again)
	}
}

// Journey: the pretend remote is bound to the plug and to a ZHA group of the suite's own, and unbound from both; the plug sends nothing to
// bind, and is refused.
func TestJourneyThePretendRemoteIsBoundAndUnbound(t *testing.T) {
	if testenv.ZigbeeContainer() == "" {
		return
	}
	made, err := ha.ZhaGroup.Add(t.Context(), homeassistant.ZhaGroupAddFields{GroupName: "Tools Suite Lights"})
	if err != nil || made.ZhaGroupAddResult == nil {
		t.Fatalf("making a ZHA group: %v", err)
	}
	t.Cleanup(func() {
		_, _ = ha.ZhaGroup.Remove(ktenv.CleanupContext(t), homeassistant.ZhaGroupRemoveFields{GroupIds: []int{made.GroupId}})
	})

	if said := refused(t, "zigbee_bind", map[string]any{"device": testenv.ZigbeePlug, "to": testenv.ZigbeeSensor}); !strings.Contains(said, "sends nothing that can be bound") {
		t.Errorf("binding the plug: %s", said)
	}
	plug := map[string]any{"device": testenv.ZigbeeRemote, "to": testenv.ZigbeePlug}
	if bound := call(t, "zigbee_bind", plug); changesOf(bound) != fmt.Sprintf("bound %q's on/off to %q", testenv.ZigbeeRemote, testenv.ZigbeePlug) || !strings.Contains(acctest.Str(bound["note"]), "runs on battery") {
		t.Errorf("binding the remote to the plug answered %v", bound)
	}
	group := map[string]any{"device": testenv.ZigbeeRemote, "to": "Tools Suite Lights"}
	if bound := call(t, "zigbee_bind", group); changesOf(bound) != fmt.Sprintf("bound %q's on/off to the ZHA group \"Tools Suite Lights\"", testenv.ZigbeeRemote) {
		t.Errorf("binding the remote to a group answered %v", bound)
	}
	if unbound := call(t, "zigbee_unbind", group); !strings.HasPrefix(changesOf(unbound), "unbound ") {
		t.Errorf("unbinding the remote from a group answered %v", unbound)
	}
	if unbound := call(t, "zigbee_unbind", plug); changesOf(unbound) != fmt.Sprintf("unbound %q's on/off from %q", testenv.ZigbeeRemote, testenv.ZigbeePlug) {
		t.Errorf("unbinding the remote from the plug answered %v", unbound)
	}
}

// Journey: the pretend network is backed up, the plug set up again and the remote, asleep, found not to answer, and how long ZHA waits for a
// device on battery changed and undone.
func TestJourneyThePretendNetworkIsBackedUpSetUpAgainAndChanged(t *testing.T) {
	if testenv.ZigbeeContainer() == "" {
		return
	}

	backed := call(t, "zigbee_backup", nil)
	if acctest.Str(backed["made"]) == "" || acctest.NumOr0(backed["backups"]) < 1 || strings.Contains(fmt.Sprint(backed), "key") {
		t.Errorf("zigbee_backup answered %v", backed)
	}

	again := call(t, "zigbee_reconfigure", map[string]any{"device": testenv.ZigbeePlug})
	if clusters := acctest.Rows(t, again["clusters"], "clusters"); !slices.ContainsFunc(clusters, func(c map[string]any) bool { return c["cluster"] == "On/Off" && acctest.IsBool(c["bound"], true) }) {
		t.Errorf("setting the plug up again answered %v", again)
	}
	if said := refused(t, "zigbee_reconfigure", map[string]any{"device": testenv.ZigbeeRemote}); !strings.Contains(said, "did not answer") {
		t.Errorf("setting the remote, asleep, up again: %s", said)
	}

	longer := call(t, "zigbee_update", map[string]any{"quiet_after_battery": 2 * testenv.ZigbeeQuiet})
	if changesOf(longer) != "set how long a device on battery may go unheard from 1 minute to 2 minutes" || acctest.Num(t, call(t, "zigbee_get", nil)["quiet_after_battery"], "quiet_after_battery") != 2*testenv.ZigbeeQuiet {
		t.Errorf("a longer wait answered %v", longer)
	}
	call(t, "undo", map[string]any{"file": undoOf(t, longer)})
	if network := call(t, "zigbee_get", nil); acctest.Num(t, network["quiet_after_battery"], "quiet_after_battery") != testenv.ZigbeeQuiet || acctest.Num(t, network["quiet_after_mains"], "quiet_after_mains") != testenv.ZigbeeQuiet {
		t.Errorf("undone, the network is %v", network)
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
