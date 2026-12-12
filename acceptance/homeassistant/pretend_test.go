//go:build acceptance

package homeassistant_test

import (
	"context"
	"strings"
	"testing"
	"time"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
)

// remote is a pretend device of this test's own, announced and taken back within it.
var remote = testenv.Device{Slug: "suite_remote", Name: "Suite Remote", Model: "Remote 4", Parts: []testenv.Part{
	{Kind: "sensor", Slug: "battery", Name: "Battery", Class: "battery", Unit: "%", Says: "55"},
	{Kind: "binary_sensor", Slug: "button", Name: "Button", Says: "OFF"},
}}

// registered is the device of a name in Home Assistant's registry, and whether there is one.
func registered(ctx context.Context, t *testing.T, ha *homeassistantclient.Client, name string) (homeassistant.Device, bool) {
	t.Helper()

	devices, err := ha.ConfigDeviceRegistry.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devices.Answer {
		if d.Name == name {
			return d, true
		}
	}

	return homeassistant.Device{}, false
}

// stateOf is the state Home Assistant shows for an entity, "" when it shows none.
func stateOf(ctx context.Context, t *testing.T, ha *homeassistantclient.Client, entity homeassistant.EntityID) string {
	t.Helper()

	states, err := ha.Core.GetStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range states.Answer {
		if s.EntityId == entity {
			return s.State
		}
	}

	return ""
}

// The devices the suite keeps standing are as each test expects to find them: two that report and one that cannot be reached.
func TestThePretendDevicesStandAsAnnounced(t *testing.T) {
	_, ha := live(t)
	ctx := t.Context()

	for entity, want := range map[homeassistant.EntityID]string{
		testenv.Door.Entity("contact"):            "off",
		testenv.Door.Entity("battery"):            "7",
		testenv.Thermometer.Entity("temperature"): "21.5",
		testenv.Thermometer.Entity("battery"):     "88",
		testenv.Plug.Entity("relay"):              "unavailable",
		testenv.Plug.Entity("power"):              "unavailable",
	} {
		if got := stateOf(ctx, t, ha, entity); got != want {
			t.Errorf("%s is %q, want %q", entity, got, want)
		}
	}

	for _, d := range []testenv.Device{testenv.Door, testenv.Plug, testenv.Thermometer} {
		if got, there := registered(ctx, t, ha, d.Name); !there || got.Manufacturer != testenv.Maker || got.Model != d.Model {
			t.Errorf("the device %s is registered as %+v, want it made by %s as a %s", d.Name, got, testenv.Maker, d.Model)
		}
	}
}

// A device announced over MQTT is set up like any real one: it is in the registry with its entities, what it says is heard as it says
// it, it goes unavailable when it cannot be reached, and taken back it is gone.
func TestAPretendDeviceIsAnnouncedHeardAndForgotten(t *testing.T) {
	conn, ha := live(t)
	ctx := t.Context()
	devices := testenv.Pretending(ha)

	t.Cleanup(func() { _ = devices.Forget(ktenv.CleanupContext(t), remote) })
	if err := devices.Announce(ctx, remote); err != nil {
		t.Fatal(err)
	}

	device, there := registered(ctx, t, ha, remote.Name)
	if !there || device.Manufacturer != testenv.Maker || device.Model != remote.Model || device.PrimaryConfigEntry == "" {
		t.Fatalf("the device announced is registered as %+v", device)
	}

	entities, err := ha.ConfigEntityRegistry.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	its := map[homeassistant.EntityID]bool{}
	for _, e := range entities.Answer {
		if e.DeviceId == device.Id {
			its[e.EntityId] = e.Platform == "mqtt"
		}
	}
	if len(its) != 2 || !its[remote.Entity("battery")] || !its[remote.Entity("button")] {
		t.Errorf("the device's entities are %v, want its battery and its button, both MQTT's", its)
	}

	// what it says next is heard by whoever listens for changes
	heard, take := changes()
	sub, err := conn.Subscribe(ctx, "subscribe_events", map[string]any{"event_type": "state_changed"}, take)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close(ktenv.CleanupContext(t)) })

	if err := devices.Say(ctx, remote, "battery", "54"); err != nil {
		t.Fatal(err)
	}
	if !awaited(heard, remote.Entity("battery"), 10*time.Second) {
		t.Errorf("no change of %s was heard after it said something new", remote.Entity("battery"))
	}
	if err := devices.Say(ctx, remote, "button", "ON"); err != nil {
		t.Fatal(err)
	}

	// out of reach, every part of it is unavailable, and back in reach each is what it last said
	if err := devices.Reach(ctx, remote, false); err != nil {
		t.Fatal(err)
	}
	if battery, button := stateOf(ctx, t, ha, remote.Entity("battery")), stateOf(ctx, t, ha, remote.Entity("button")); battery != "unavailable" || button != "unavailable" {
		t.Errorf("out of reach, the battery is %q and the button %q", battery, button)
	}
	if err := devices.Reach(ctx, remote, true); err != nil {
		t.Fatal(err)
	}
	if battery, button := stateOf(ctx, t, ha, remote.Entity("battery")), stateOf(ctx, t, ha, remote.Entity("button")); battery != "54" || button != "on" {
		t.Errorf("back in reach, the battery is %q and the button %q, want what each last said", battery, button)
	}

	// MQTT's own account of the device names the topics it listens on
	debug, err := ha.MqttDevice.DebugInfo(ctx, homeassistant.MqttDeviceDebugInfoFields{DeviceId: device.Id})
	if err != nil {
		t.Fatal(err)
	}
	if said := string(raw(t, debug.Answer)); !strings.Contains(said, "suite/suite_remote/battery") || !strings.Contains(said, "homeassistant/sensor/suite_remote/battery/config") {
		t.Errorf("MQTT's account of the device does not name its topics: %.400s", said)
	}

	if err := devices.Say(ctx, remote, "volume", "1"); err == nil {
		t.Error("a part the device does not have was told to say something")
	}

	if err := devices.Forget(ctx, remote); err != nil {
		t.Fatal(err)
	}
	// the device goes once the last of its entities has
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, there := registered(ctx, t, ha, remote.Name); !there {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the device is still registered after it was taken back")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
