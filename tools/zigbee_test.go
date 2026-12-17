package tools

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// meshed is the stand-in server running ZHA with a coordinator and four devices: a hall plug heard well, a bath sensor heard weakly, a door
// remote on battery gone quiet, and a porch bulb on mains gone quiet with its light unavailable. The network's keys are in what ZHA answers.
// The routers have said who they hear: the bath sensor reaches the network through the hall plug, which hears it weakly and hears a device ZHA
// does not know, and the door remote through the porch bulb, which last said the bath sensor went through it before.
func meshed(t *testing.T) *homeassistanttest.Home {
	t.Helper()

	return meshedWith(t, true)
}

// meshedWith is meshed, with the routers having said who they hear or, before ZHA has asked them, not.
func meshedWith(t *testing.T, linked bool) *homeassistanttest.Home {
	t.Helper()

	home := lived(t)
	home.Answer("config_entries/get", []map[string]any{
		{"entry_id": "e-mqtt", "domain": "mqtt", "title": "Broker", "state": "loaded", "source": "user"},
		{"entry_id": "e-old-zha", "domain": "zha", "title": "", "state": "not_loaded", "source": "ignore"},
		{"entry_id": "e-zha", "domain": "zha", "title": "", "state": "loaded", "source": "user"},
	})
	home.Answer("config/device_registry/list", []map[string]any{
		{"id": "d-coord", "name": " SLZB-06M", "primary_config_entry": "e-zha", "config_entries": []string{"e-zha"}},
		{"id": "d-hall", "name": "Plug", "name_by_user": "Hall Plug", "area_id": "kitchen", "primary_config_entry": "e-zha", "config_entries": []string{"e-zha"}},
		{"id": "d-bath", "name": "Bath Sensor", "primary_config_entry": "e-zha", "config_entries": []string{"e-zha"}},
		{"id": "d-door", "name": "Door Remote", "primary_config_entry": "e-zha", "config_entries": []string{"e-zha"}},
		{"id": "d-porch", "name": "Porch Bulb", "primary_config_entry": "e-zha", "config_entries": []string{"e-zha"}},
	})
	home.Answer("config/entity_registry/list", []map[string]any{
		{"entity_id": "switch.hall_plug", "device_id": "d-hall", "platform": "zha", "config_entry_id": "e-zha", "unique_id": "z1"},
		{"entity_id": "sensor.bath_temperature", "device_id": "d-bath", "platform": "zha", "config_entry_id": "e-zha", "unique_id": "z2"},
		{"entity_id": "sensor.door_remote_battery", "device_id": "d-door", "platform": "zha", "config_entry_id": "e-zha", "unique_id": "z3"},
		{"entity_id": "light.porch_bulb", "device_id": "d-porch", "platform": "zha", "config_entry_id": "e-zha", "unique_id": "z4"},
	})
	home.Answer("get_states", []map[string]any{
		{"entity_id": "switch.hall_plug", "state": "on", "attributes": map[string]any{}},
		{"entity_id": "sensor.bath_temperature", "state": "21.5", "attributes": map[string]any{}},
		// ZHA keeps a sleeping device's battery as it was last heard
		{"entity_id": "sensor.door_remote_battery", "state": "80", "attributes": map[string]any{}},
		{"entity_id": "light.porch_bulb", "state": "unavailable", "attributes": map[string]any{}},
	})

	device := func(reg, ieee, name, kind, power string, lqi, rssi any, available bool) map[string]any {
		return map[string]any{"ieee": ieee, "nwk": 1, "manufacturer": "Acme", "model": name, "name": "Acme " + name, "quirk_applied": false, "quirk_class": "zigpy.device.Device", "power_source": power, "lqi": lqi, "rssi": rssi, "last_seen": "2026-12-13T03:15:34", "available": available, "device_type": kind, "device_reg_id": reg, "area_id": nil, "user_given_name": nil, "active_coordinator": kind == "Coordinator"}
	}
	sensor := device("d-bath", "00:0b:00:00:00:00:00:02", "Bath Sensor", "EndDevice", "Battery", 35, -89, true)
	sensor["quirk_applied"], sensor["quirk_class"] = true, "zhaquirks.acme.BathSensor"
	porch := device("d-porch", "00:0b:00:00:00:00:00:04", "Porch Bulb", "Router", "Mains", 200, -60, false)
	hall := device("d-hall", "00:0b:00:00:00:00:00:01", "Hall Plug", "Router", "Mains", 220, -45, true)
	coordinator := device("d-coord", "00:0b:00:00:00:00:00:00", "SLZB-06M", "Coordinator", "Mains", nil, nil, true)

	// as ZHA writes a neighbour: every field in text
	neighbour := func(ieee, kind, relationship, lqi string) map[string]any {
		return map[string]any{"device_type": kind, "rx_on_when_idle": "On", "relationship": relationship, "extended_pan_id": "aa:bb:cc:dd:ee:ff:00:11", "ieee": ieee, "nwk": "0x1234", "permit_joining": "NotAccepting", "depth": "1", "lqi": lqi}
	}
	if linked {
		coordinator["neighbors"] = []map[string]any{neighbour("00:0b:00:00:00:00:00:01", "Router", "Child", "200")}
		hall["neighbors"] = []map[string]any{
			neighbour("00:0b:00:00:00:00:00:00", "Coordinator", "Parent", "210"),
			neighbour("00:0b:00:00:00:00:00:02", "EndDevice", "Child", "35"),
			neighbour("00:0b:00:00:00:00:00:04", "Router", "Sibling", "90"),
			neighbour("00:0b:00:00:00:00:00:09", "Router", "NoneOfTheAbove", "60"),
		}
		porch["neighbors"] = []map[string]any{
			neighbour("00:0b:00:00:00:00:00:01", "Router", "Sibling", "95"),
			neighbour("00:0b:00:00:00:00:00:03", "EndDevice", "Child", "120"),
			neighbour("00:0b:00:00:00:00:00:02", "EndDevice", "PreviousChild", "40"),
		}
	}
	// ZHA forgets a device it is told to remove
	devices := []map[string]any{porch, hall, coordinator, sensor, device("d-door", "00:0b:00:00:00:00:00:03", "Door Remote", "EndDevice", "Battery or Unknown", 150, -70, false)}
	var mu sync.Mutex
	home.Handle("zha/devices", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()

		return devices, nil
	})
	home.Handle("call_service", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		call := recordOf(sent)
		if data, ok := call["service_data"].(map[string]any); ok && call["domain"] == "zha" && call["service"] == "remove" {
			mu.Lock()
			devices = slices.DeleteFunc(slices.Clone(devices), func(d map[string]any) bool { return d["ieee"] == data["ieee"] })
			mu.Unlock()
		}

		return map[string]any{"context": map[string]any{"id": "c-zha"}}, nil
	})
	key := map[string]any{"key": "6b:65:79:2d:64:6f:2d:6e:6f:74:2d:73:68:6f:77:21", "tx_counter": 1, "rx_counter": 0, "seq": 0, "partner_ieee": "ff:ff:ff:ff:ff:ff:ff:ff"}
	settings := map[string]any{
		"version":      1,
		"backup_time":  "2026-12-12T01:00:00+00:00",
		"network_info": map[string]any{"extended_pan_id": "aa:bb:cc:dd:ee:ff:00:11", "pan_id": "C458", "channel": 25, "nwk_update_id": 0, "network_key": key, "tc_link_key": key, "key_table": []any{}},
		"node_info":    map[string]any{"nwk": "0x0000", "ieee": "00:0b:00:00:00:00:00:00", "logical_type": "coordinator", "model": "EFR32MG21", "manufacturer": "Silicon Labs", "version": "7.4.4.0 build 0"},
	}
	home.Answer("zha/network/settings", map[string]any{"radio_type": "ezsp", "device": map[string]any{"path": "socket://10.0.5.10:6638", "baudrate": 115200, "flow_control": nil}, "settings": settings})
	older := map[string]any{"version": 1, "backup_time": "2026-12-10T01:00:00+00:00", "network_info": settings["network_info"], "node_info": settings["node_info"]}
	home.Answer("zha/network/backups/list", []map[string]any{older, settings})
	home.Answer("zha/configuration", map[string]any{"schemas": map[string]any{}, "data": map[string]any{"zha_options": map[string]any{"consider_unavailable_mains": 7200, "consider_unavailable_battery": 21600}}})

	return home
}

func TestTheZigbeeNetworkIsDescribed(t *testing.T) {
	t.Parallel()

	got := session(t, meshed(t)).Call(t, "zigbee_get", nil)
	if said := fmt.Sprint(got); strings.Contains(said, "6b:65:79") {
		t.Fatalf("the network's key was answered: %s", said)
	}

	want := map[string]any{"entry_id": "e-zha", "radio": "ezsp", "path": "socket://10.0.5.10:6638", "coordinator": "00:0b:00:00:00:00:00:00", "model": "EFR32MG21", "manufacturer": "Silicon Labs", "firmware": "7.4.4.0 build 0", "pan_id": "C458", "extended_pan_id": "aa:bb:cc:dd:ee:ff:00:11", "newest_backup": "2026-12-12T01:00:00Z"}
	for field, value := range want {
		if got[field] != value {
			t.Errorf("%s = %v, want %v", field, got[field], value)
		}
	}
	for field, value := range map[string]int{"channel": 25, "devices": 4, "unavailable": 2, "routers": 2, "quiet_after_mains": 7200, "quiet_after_battery": 21600, "backups": 2} {
		if n := acctest.Num(t, got[field], field); n != value {
			t.Errorf("%s = %d, want %d", field, n, value)
		}
	}
	if !acctest.IsBool(got["mapped"], true) {
		t.Errorf("mapped = %v, want true once the routers have said who they hear", got["mapped"])
	}
}

func TestTheZigbeeDevicesAreListed(t *testing.T) {
	t.Parallel()

	got := session(t, meshed(t)).Call(t, "zigbee_list", nil)
	rows := acctest.Rows(t, got["devices"], "devices")
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, acctest.Str(row["name"]))
	}
	if !slices.Equal(names, []string{"SLZB-06M", "Bath Sensor", "Door Remote", "Hall Plug", "Porch Bulb"}) {
		t.Fatalf("listed %v, want the coordinator first and the rest by the names they are shown as", names)
	}

	coordinator, bath, door, hall, porch := rows[0], rows[1], rows[2], rows[3], rows[4]
	if coordinator["role"] != "coordinator" || coordinator["lqi"] != nil || coordinator["rssi"] != nil || coordinator["connected"] != nil {
		t.Errorf("the coordinator was listed as %v", coordinator)
	}
	if bath["role"] != "end_device" || bath["power"] != "battery" || acctest.Num(t, bath["lqi"], "lqi") != 35 || acctest.Num(t, bath["rssi"], "rssi") != -89 || bath["quirk"] != "zhaquirks.acme.BathSensor" || bath["through"] != "Hall Plug" || acctest.Num(t, bath["through_lqi"], "through_lqi") != 35 {
		t.Errorf("the bath sensor was listed as %v", bath)
	}
	if !acctest.IsBool(door["available"], false) || door["last_seen"] != "2026-12-13T03:15:34Z" || door["through"] != "Porch Bulb" || acctest.Num(t, door["through_lqi"], "through_lqi") != 120 {
		t.Errorf("the door remote was listed as %v", door)
	}
	if hall["id"] != "d-hall" || hall["area"] != "Kitchen" || hall["role"] != "router" || hall["power"] != "mains" || hall["quirk"] != nil || !acctest.IsBool(hall["available"], true) || hall["through"] != nil || acctest.Num(t, hall["connected"], "connected") != 1 {
		t.Errorf("the hall plug was listed as %v", hall)
	}
	if acctest.Num(t, porch["connected"], "connected") != 1 {
		t.Errorf("the porch bulb was listed as %v", porch)
	}

	kitchen := acctest.Rows(t, session(t, meshed(t)).Call(t, "zigbee_list", map[string]any{"area": "kitchen"})["devices"], "devices")
	if len(kitchen) != 1 || kitchen[0]["name"] != "Hall Plug" {
		t.Errorf("the kitchen's Zigbee devices were %v, want the hall plug", kitchen)
	}
}

func TestWhatIsWrongWithTheZigbeeDevicesIsAudited(t *testing.T) {
	t.Parallel()

	s := session(t, meshed(t))

	got := s.Call(t, "audit_zigbee", nil)
	found := acctest.Rows(t, got["findings"], "findings")
	said := make([]string, 0, len(found))
	for _, f := range found {
		said = append(said, acctest.Str(f["severity"])+" "+acctest.Str(f["check"])+" "+acctest.Str(f["id"]))
	}
	if want := []string{"warning quiet d-door", "warning quiet d-porch", "notice weak_signal d-bath"}; !slices.Equal(said, want) {
		t.Fatalf("found %v, want %v", said, want)
	}
	if found[0]["detail"] != `the Zigbee device "Door Remote" has not been heard from since 2026-12-13T03:15:34Z, longer than the 6 hours ZHA waits for a device on battery: its battery may be flat, or it is out of reach of the network. It reached the network through "Porch Bulb", which is gone too: bring that back first` {
		t.Errorf("the quiet remote was said as %q", found[0]["detail"])
	}
	if detail := acctest.Str(found[1]["detail"]); !strings.HasSuffix(detail, "it is off, unplugged, or out of reach of the network. 1 device reached the network through it") {
		t.Errorf("the quiet bulb was said as %q", detail)
	}
	if found[2]["detail"] != `the Zigbee device "Bath Sensor" was last heard weakly (link quality 35 of 255, by "Hall Plug", which it reaches the network through), so its messages may be lost: a router nearer to it, such as any Zigbee plug or bulb on mains, gives it a better path` {
		t.Errorf("the weak sensor was said as %q", found[2]["detail"])
	}
	if checked := acctest.Num(t, got["checked"], "checked"); checked != 4 {
		t.Errorf("checked %d, want the four devices and not the coordinator", checked)
	}

	// audit_devices already says the porch bulb cannot be reached, as its light is unavailable; the remote's battery is still shown, so only
	// this audit says it went quiet
	all := s.Call(t, "audit_all", nil)
	var zigbee []string
	for _, f := range acctest.Rows(t, all["findings"], "findings") {
		if f["audit"] == "audit_zigbee" {
			zigbee = append(zigbee, acctest.Str(f["check"])+" "+acctest.Str(f["id"]))
		}
	}
	if !slices.Equal(zigbee, []string{"quiet d-door", "weak_signal d-bath"}) {
		t.Errorf("audit_all gave audit_zigbee's %v, want the door remote quiet and the bath sensor weak", zigbee)
	}
}

// Before ZHA has asked the routers who they hear, no device says what it reaches the network through, and a weak device is judged by how the
// radio last heard it.
func TestBeforeZHAHasLookedNoDeviceSaysWhatItGoesThrough(t *testing.T) {
	t.Parallel()

	s := session(t, meshedWith(t, false))

	if got := s.Call(t, "zigbee_get", nil); !acctest.IsBool(got["mapped"], false) {
		t.Errorf("mapped = %v before ZHA has looked", got["mapped"])
	}
	for _, row := range acctest.Rows(t, s.Call(t, "zigbee_list", nil)["devices"], "devices") {
		if row["through"] != nil || row["connected"] != nil {
			t.Errorf("before ZHA has looked, %v", row)
		}
	}
	if links := s.Call(t, "zigbee_links", map[string]any{"device": "Bath Sensor"}); len(acctest.Rows(t, links["links"], "links")) != 0 {
		t.Errorf("before ZHA has looked, the bath sensor's links are %v", links)
	}

	for _, f := range acctest.Rows(t, s.Call(t, "audit_zigbee", nil)["findings"], "findings") {
		if f["check"] == "weak_signal" && f["detail"] != `the Zigbee device "Bath Sensor" was last heard weakly (link quality 35 of 255, signal -89 dBm), so its messages may be lost: a router nearer to it, such as any Zigbee plug or bulb on mains, gives it a better path` {
			t.Errorf("the weak sensor was said as %q", f["detail"])
		}
	}
}

func TestAZigbeeDevicesLinksAreShown(t *testing.T) {
	t.Parallel()

	s := session(t, meshed(t))
	said := func(links map[string]any) []string {
		rows := acctest.Rows(t, links["links"], "links")
		out := make([]string, 0, len(rows))
		for _, l := range rows {
			line := []string{acctest.Str(l["link"]), cmp.Or(acctest.Str(l["name"]), acctest.Str(l["address"])), acctest.Str(l["role"])}
			for _, way := range []string{"hears", "heard"} {
				if l[way] != nil {
					line = append(line, way, strconv.Itoa(acctest.Num(t, l[way], way)))
				}
			}
			out = append(out, strings.Join(line, " "))
		}

		return out
	}

	hall := s.Call(t, "zigbee_links", map[string]any{"device": "hall plug"})
	if want := []string{"connected Bath Sensor end_device hears 35", "neighbour SLZB-06M coordinator hears 210 heard 200", "neighbour Porch Bulb router hears 90 heard 95", "neighbour 00:0b:00:00:00:00:00:09 router hears 60"}; !slices.Equal(said(hall), want) {
		t.Errorf("the hall plug's links are %v, want %v", said(hall), want)
	}
	if device := acctest.Object(t, hall["device"], "device"); device["id"] != "d-hall" || !acctest.IsBool(hall["mapped"], true) {
		t.Errorf("zigbee_links answered %v", hall)
	}
	unknown := acctest.Rows(t, hall["links"], "links")[3]
	if unknown["name"] != nil || unknown["available"] != nil {
		t.Errorf("a device ZHA does not know is linked as %v", unknown)
	}

	// the porch bulb's table still says the bath sensor went through it, which the hall plug's now says of itself
	bath := s.Call(t, "zigbee_links", map[string]any{"device": "d-bath"})
	if want := []string{"through Hall Plug router heard 35", "was_through Porch Bulb router heard 40"}; !slices.Equal(said(bath), want) {
		t.Errorf("the bath sensor's links are %v, want %v", said(bath), want)
	}
	door := s.Call(t, "zigbee_links", map[string]any{"device": "00:0B:00:00:00:00:00:03"})
	if links := acctest.Rows(t, door["links"], "links"); len(links) != 1 || links[0]["name"] != "Porch Bulb" || links[0]["link"] != "through" || !acctest.IsBool(links[0]["available"], false) {
		t.Errorf("the door remote's links are %v", links)
	}

	if err := s.CallErr(t, "zigbee_links", map[string]any{"device": "attic plug"}); !strings.Contains(err, `no Zigbee device is called "attic plug": zigbee_list lists them`) {
		t.Errorf("an unknown device: %s", err)
	}
}

func TestZHAIsAskedToLookAtTheNetworkNow(t *testing.T) {
	t.Parallel()

	home := meshed(t)
	home.Silent("zha/topology/update")
	got := session(t, home).Call(t, "zigbee_scan", nil)
	if acctest.Num(t, got["asked"], "asked") != 3 || got["takes"] != "about 10 seconds" {
		t.Errorf("zigbee_scan answered %v, want the coordinator and the two routers asked", got)
	}
	if sent := home.Sent("zha/topology/update"); len(sent) != 1 {
		t.Errorf("ZHA was asked to look %d times", len(sent))
	}

	refusing := meshed(t)
	refusing.Refuse("zha/topology/update", "unauthorized", "Unauthorized")
	if err := session(t, refusing).CallErr(t, "zigbee_scan", nil); !strings.Contains(err, "asking ZHA to look at the network: ") {
		t.Errorf("a refused scan: %s", err)
	}
}

func TestAHomeWithoutZHAHasNoZigbee(t *testing.T) {
	t.Parallel()

	s := session(t, lived(t))
	if err := s.CallErr(t, "zigbee_list", nil); !strings.Contains(err, "does not run ZHA") {
		t.Errorf("zigbee_list on a home without ZHA said %q", err)
	}

	got := s.Call(t, "audit_zigbee", nil)
	if found := acctest.Rows(t, got["findings"], "findings"); len(found) != 0 {
		t.Errorf("found %v in a home without ZHA", found)
	}
}

// A device joins through the plug it was asked to join through: ZHA says it joined, what it is, and that it is set up, and joining stops then.
// A sensor, a gone bulb and a time ZHA does not allow are refused, and a dry run lets nothing join.
func TestADeviceJoinsThroughTheRouterAskedFor(t *testing.T) {
	t.Parallel()

	home := meshed(t)
	home.Stream("zha/devices/permit")
	s := session(t, home)
	for _, c := range []struct {
		in   map[string]any
		want string
	}{
		{map[string]any{"through": "Bath Sensor"}, `"Bath Sensor" does not pass messages on, so no device can join through it`},
		{map[string]any{"through": "Porch Bulb"}, `"Porch Bulb" has not been heard from lately`},
		{map[string]any{"through": "Garage"}, `no Zigbee device is called "Garage"`},
		{map[string]any{"seconds": 300}, "seconds is 300: ZHA lets devices join for 1 to 254"},
	} {
		if said := s.CallErr(t, "zigbee_permit", c.in); !strings.Contains(said, c.want) {
			t.Errorf("zigbee_permit %v: %s", c.in, said)
		}
	}
	dry := s.Call(t, "zigbee_permit", map[string]any{"through": "Hall Plug", "dry_run": true})
	if changesSaid(t, dry) != `would have let devices join the Zigbee network through "Hall Plug" for 60 seconds` || len(home.Sent("zha/devices/permit")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}

	answered := make(chan map[string]any, 1)
	in := map[string]any{"through": "00:0B:00:00:00:00:00:01", "seconds": 30}
	go func() { answered <- s.Call(t, "zigbee_permit", in) }()
	leak := map[string]any{"ieee": "00:0b:00:00:00:00:00:07", "nwk": "0x2001", "pairing_status": "PAIRED"}
	for home.Event("zha/devices/permit", map[string]any{"type": "device_joined", "device_info": leak}) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	for _, e := range []map[string]any{
		{"type": "log_output", "log_entry": map[string]any{"message": "a line of ZHA's log"}},
		// set up again without joining, so not one that joined
		{"type": "device_fully_initialized", "device_info": map[string]any{"ieee": "00:0b:00:00:00:00:00:01", "name": "Acme Hall Plug", "device_reg_id": "d-hall"}},
		{"type": "raw_device_initialized", "device_info": map[string]any{"ieee": "00:0b:00:00:00:00:00:07", "manufacturer": "Acme", "model": "Leak Sensor"}},
		{"type": "device_fully_initialized", "device_info": map[string]any{"ieee": "00:0b:00:00:00:00:00:07", "name": "Acme Leak Sensor", "manufacturer": "Acme", "model": "Leak Sensor", "device_reg_id": "d-leak"}},
	} {
		home.Event("zha/devices/permit", e)
	}

	got := <-answered
	if sent := sentLast(t, home, "zha/devices/permit"); fmt.Sprint(sent) != "map[duration:30 ieee:00:0b:00:00:00:00:00:01]" {
		t.Errorf("ZHA was asked to let devices join with %v", sent)
	}
	if changesSaid(t, got) != `let devices join the Zigbee network through "Hall Plug" for 30 seconds; stopped letting devices join once one had joined` {
		t.Errorf("zigbee_permit answered %v", got)
	}
	joined := acctest.Rows(t, got["joined"], "joined")
	if len(joined) != 1 || joined[0]["name"] != "Acme Leak Sensor" || joined[0]["id"] != "d-leak" || joined[0]["model"] != "Leak Sensor" || !acctest.IsBool(joined[0]["ready"], true) {
		t.Errorf("zigbee_permit says %v joined", joined)
	}
	if stop := sentLast(t, home, "call_service"); fmt.Sprint(stop["service_data"]) != "map[duration:0 ieee:00:0b:00:00:00:00:00:01]" || stop["service"] != "permit" {
		t.Errorf("joining was stopped with %v", stop)
	}
}

// With no device joining, zigbee_permit answers once the time is up, and leaves ZHA to stop on its own.
func TestNoDeviceJoinsInTime(t *testing.T) {
	t.Parallel()

	home := meshed(t)
	home.Stream("zha/devices/permit")
	got := session(t, home).Call(t, "zigbee_permit", map[string]any{"seconds": 1})
	if changesSaid(t, got) != "let devices join the Zigbee network through any router for 1 second" || len(acctest.Rows(t, got["joined"], "joined")) != 0 || len(home.Sent("call_service")) != 0 {
		t.Errorf("zigbee_permit answered %v", got)
	}
	if sent := sentLast(t, home, "zha/devices/permit"); fmt.Sprint(sent) != "map[duration:1]" {
		t.Errorf("ZHA was asked to let devices join with %v", sent)
	}
}

// Zigbee devices are removed through ZHA, each once however it is named, and only once all are found; the radio is never removed, and
// device_delete points at zigbee_remove.
func TestZigbeeDevicesAreRemoved(t *testing.T) {
	t.Parallel()

	home := meshed(t)
	s := session(t, home)
	for _, c := range []struct {
		in   map[string]any
		want string
	}{
		{map[string]any{"devices": []string{}}, "name the Zigbee devices to remove"},
		{map[string]any{"devices": []string{"SLZB-06M"}}, `"SLZB-06M" is the coordinator, the radio itself, which is never removed`},
		{map[string]any{"devices": []string{"Door Remote", "Garage"}}, `no Zigbee device is called "Garage"`},
	} {
		if said := s.CallErr(t, "zigbee_remove", c.in); !strings.Contains(said, c.want) {
			t.Errorf("zigbee_remove %v: %s", c.in, said)
		}
	}
	if said := s.CallErr(t, "device_delete", map[string]any{"devices": []string{"d-door"}}); !strings.Contains(said, "zigbee_remove takes a Zigbee device off the network") {
		t.Errorf("device_delete of a Zigbee device: %s", said)
	}
	dry := s.Call(t, "zigbee_remove", map[string]any{"devices": []string{"Door Remote"}, "dry_run": true})
	if changesSaid(t, dry) != "would have removed Door Remote (00:0b:00:00:00:00:00:03) from the Zigbee network, and its 1 entity" || len(home.Sent("call_service")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}

	removed := s.Call(t, "zigbee_remove", map[string]any{"devices": []string{"Door Remote", "00:0b:00:00:00:00:00:03"}})
	if changesSaid(t, removed) != "removed Door Remote (00:0b:00:00:00:00:00:03) from the Zigbee network, and its 1 entity" {
		t.Errorf("zigbee_remove answered %v", removed)
	}
	if sent := home.Sent("call_service"); len(sent) != 1 || fmt.Sprint(recordOf(sent[0])["service_data"]) != "map[ieee:00:0b:00:00:00:00:00:03]" {
		t.Errorf("ZHA was asked to remove %v", sent)
	}
	if rows := acctest.Rows(t, s.Call(t, "zigbee_list", nil)["devices"], "devices"); slices.ContainsFunc(rows, func(d map[string]any) bool { return d["name"] == "Door Remote" }) {
		t.Errorf("the door remote is still listed: %v", rows)
	}
}

// ZHA keeps the radio it ran on before when it moves to a new one: that one is listed as old, the audit finds it left behind, and it can be
// removed, while the radio ZHA runs on still cannot.
func TestAnOldRadioIsLeftBehind(t *testing.T) {
	t.Parallel()

	home := meshed(t)
	devices := []map[string]any{
		{"ieee": "00:0b:00:00:00:00:00:00", "nwk": 0, "name": " SLZB-06M", "model": "SLZB-06M", "power_source": "Mains", "available": true, "device_type": "Coordinator", "device_reg_id": "d-coord", "active_coordinator": true, "last_seen": "2026-12-13T03:15:34"},
		{"ieee": "00:0b:00:00:00:00:00:0f", "nwk": 0, "name": "unk_manufacturer unk_model", "manufacturer": "unk_manufacturer", "model": "unk_model", "power_source": "Mains", "available": false, "device_type": "Coordinator", "device_reg_id": "d-old", "active_coordinator": false, "last_seen": "2023-10-28T18:27:52"},
	}
	var mu sync.Mutex
	home.Handle("zha/devices", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()

		return devices, nil
	})
	home.Handle("call_service", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		if data, ok := recordOf(sent)["service_data"].(map[string]any); ok {
			mu.Lock()
			devices = slices.DeleteFunc(slices.Clone(devices), func(d map[string]any) bool { return d["ieee"] == data["ieee"] })
			mu.Unlock()
		}

		return map[string]any{"context": map[string]any{"id": "c-zha"}}, nil
	})
	s := session(t, home)

	rows := acctest.Rows(t, s.Call(t, "zigbee_list", nil)["devices"], "devices")
	if len(rows) != 2 || rows[0]["role"] != "coordinator" || rows[1]["role"] != "old_coordinator" {
		t.Errorf("the radios were listed as %v", rows)
	}

	found := acctest.Rows(t, s.Call(t, "audit_zigbee", nil)["findings"], "findings")
	if len(found) != 1 || found[0]["check"] != "old_radio" || found[0]["id"] != "d-old" || found[0]["detail"] != `the Zigbee device "unk_manufacturer unk_model" is a radio ZHA ran on before, last heard 2023-10-28T18:27:52Z: it is left behind, and zigbee_remove takes it off` {
		t.Errorf("the audit found %v", found)
	}

	if said := s.CallErr(t, "zigbee_remove", map[string]any{"devices": []string{"SLZB-06M"}}); !strings.Contains(said, "is the coordinator, the radio itself") {
		t.Errorf("removing the radio ZHA runs on: %s", said)
	}
	if said := changesSaid(t, s.Call(t, "zigbee_remove", map[string]any{"devices": []string{"unk_manufacturer unk_model"}})); !strings.HasPrefix(said, "removed unk_manufacturer unk_model (00:0b:00:00:00:00:00:0f) from the Zigbee network") {
		t.Errorf("zigbee_remove answered %v", said)
	}
}

// A device's values are read from what ZHA keeps of it, cluster by cluster, leaving out those it never heard; one cluster can be asked for by
// name or number.
func TestAZigbeeDevicesValuesAreRead(t *testing.T) {
	t.Parallel()

	home := meshed(t)
	attribute := func(id, name string, value any) map[string]any {
		return map[string]any{"id": id, "name": name, "zcl_type": "uint8", "value": value}
	}
	home.WebAnswer("GET", "/api/diagnostics/config_entry/e-zha/device/d-bath", 200, map[string]any{"home_assistant": map[string]any{}, "data": map[string]any{
		"ieee":      "**REDACTED**",
		"last_seen": "2026-12-13T03:15:34",
		"endpoints": map[string]any{"1": map[string]any{
			"in_clusters": []map[string]any{
				{"cluster_id": "0x0001", "endpoint_attribute": "power", "attributes": []map[string]any{attribute("0x0020", "battery_voltage", 29), attribute("0x0021", "battery_percentage_remaining", 140), {"id": "0x0033", "name": "battery_alarm_mask", "zcl_type": "map8", "unsupported": true}}},
				{"cluster_id": "0x0402", "endpoint_attribute": "temperature", "attributes": []map[string]any{attribute("0x0000", "measured_value", 2150)}},
				{"cluster_id": "0x0003", "endpoint_attribute": "identify", "attributes": []map[string]any{}},
			},
			"out_clusters": []map[string]any{{"cluster_id": "0x0019", "endpoint_attribute": "ota", "attributes": []map[string]any{attribute("0x0002", "current_file_version", 3)}}},
		}},
	}})
	s := session(t, home)

	said := func(got map[string]any) string {
		clusters := acctest.Rows(t, got["clusters"], "clusters")
		out := make([]string, 0, len(clusters))
		for _, c := range clusters {
			var values []string
			for _, a := range acctest.Rows(t, c["attributes"], "attributes") {
				values = append(values, fmt.Sprintf("%s=%v", a["name"], a["value"]))
			}
			out = append(out, fmt.Sprintf("%v %v %v %s", c["endpoint"], c["direction"], c["cluster"], strings.Join(values, ",")))
		}

		return strings.Join(out, "; ")
	}
	all := s.Call(t, "zigbee_attributes", map[string]any{"device": "Bath Sensor"})
	if got := said(all); got != "1 in power battery_voltage=29,battery_percentage_remaining=140; 1 in temperature measured_value=2150; 1 out ota current_file_version=3" || all["last_seen"] != "2026-12-13T03:15:34Z" {
		t.Errorf("the bath sensor's values are %v", all)
	}
	for _, asked := range []string{"power", "0x0001", "1"} {
		if got := said(s.Call(t, "zigbee_attributes", map[string]any{"device": "Bath Sensor", "cluster": asked})); got != "1 in power battery_voltage=29,battery_percentage_remaining=140" {
			t.Errorf("the bath sensor's %s cluster is %s", asked, got)
		}
	}
	if got := said(s.Call(t, "zigbee_attributes", map[string]any{"device": "Bath Sensor", "cluster": "identify"})); got != "1 in identify " {
		t.Errorf("the bath sensor's identify cluster is %s", got)
	}
	if err := s.CallErr(t, "zigbee_attributes", map[string]any{"device": "Bath Sensor", "cluster": "occupancy"}); !strings.Contains(err, `"Bath Sensor" has no cluster "occupancy"`) {
		t.Errorf("a cluster the sensor does not have: %s", err)
	}
}

// A device is set up again, and says cluster by cluster what it took; one that does not answer is an error, and the radio is refused.
func TestAZigbeeDeviceIsSetUpAgain(t *testing.T) {
	t.Parallel()

	home := meshed(t)
	home.Stream("zha/devices/reconfigure")
	s := session(t, home)
	if err := s.CallErr(t, "zigbee_reconfigure", map[string]any{"device": "SLZB-06M"}); !strings.Contains(err, "is the coordinator, the radio itself") {
		t.Errorf("setting the radio up again: %s", err)
	}
	if dry := s.Call(t, "zigbee_reconfigure", map[string]any{"device": "Hall Plug", "dry_run": true}); changesSaid(t, dry) != `would have set "Hall Plug" up again` || len(home.Sent("zha/devices/reconfigure")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}

	answered := make(chan map[string]any, 1)
	in := map[string]any{"device": "Hall Plug"}
	go func() { answered <- s.Call(t, "zigbee_reconfigure", in) }()
	on := map[string]any{"type": "zha_channel_bind", "zha_channel_msg_data": map[string]any{"cluster_name": "On/Off", "cluster_id": 6, "success": true}}
	for home.Event("zha/devices/reconfigure", on) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	report := map[string]any{"id": 0, "name": "on_off", "min": 0, "max": 900, "change": 1, "status": "SUCCESS"}
	home.Event("zha/devices/reconfigure", map[string]any{"type": "zha_channel_configure_reporting", "zha_channel_msg_data": map[string]any{"cluster_name": "On/Off", "cluster_id": 6, "attributes": map[string]any{"on_off": report}}})
	home.Event("zha/devices/reconfigure", map[string]any{"type": "zha_channel_bind", "zha_channel_msg_data": map[string]any{"cluster_name": "Electrical Measurement", "cluster_id": 2820, "success": false}})
	home.Event("zha/devices/reconfigure", map[string]any{"type": "zha_channel_cfg_done"})

	got := <-answered
	if fmt.Sprint(got["clusters"]) != "[map[bound:true cluster:On/Off reporting:[on_off: SUCCESS]] map[bound:false cluster:Electrical Measurement]]" || changesSaid(t, got) != `set "Hall Plug" up again` {
		t.Errorf("zigbee_reconfigure answered %v", got)
	}
	if sent := sentLast(t, home, "zha/devices/reconfigure"); sent["ieee"] != "00:0b:00:00:00:00:00:01" {
		t.Errorf("ZHA was asked to set up %v", sent)
	}

	asleep := make(chan string, 1)
	sleepy := map[string]any{"device": "Bath Sensor"}
	go func() { asleep <- s.CallErr(t, "zigbee_reconfigure", sleepy) }()
	for home.Event("zha/devices/reconfigure", map[string]any{"type": "zha_channel_cfg_done"}) < 1 || len(home.Sent("zha/devices/reconfigure")) < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if err := <-asleep; !strings.Contains(err, `"Bath Sensor" did not answer`) {
		t.Errorf("a sensor asleep: %s", err)
	}
}

// The network is backed up, and the answer holds no key.
func TestTheZigbeeNetworkIsBackedUp(t *testing.T) {
	t.Parallel()

	home := meshed(t)
	key := map[string]any{"key": "6b:65:79:2d:64:6f:2d:6e:6f:74:2d:73:68:6f:77:21", "tx_counter": 1}
	home.Answer("zha/network/backups/create", map[string]any{"backup": map[string]any{"version": 1, "backup_time": "2026-12-13T04:00:00+00:00", "network_info": map[string]any{"network_key": key}}, "is_complete": true})
	got := session(t, home).Call(t, "zigbee_backup", nil)
	if got["made"] != "2026-12-13T04:00:00Z" || !acctest.IsBool(got["complete"], true) || acctest.Num(t, got["backups"], "backups") != 2 || changesSaid(t, got) != "backed up the Zigbee network" {
		t.Errorf("zigbee_backup answered %v", got)
	}
	if said := fmt.Sprint(got); strings.Contains(said, "6b:65") {
		t.Errorf("zigbee_backup answered the network's key: %s", said)
	}
}

// How long ZHA waits for a device is changed, every other setting sent back as it was, and undone.
func TestHowLongZHAWaitsIsChangedAndUndone(t *testing.T) {
	t.Parallel()

	home := meshed(t)
	var mu sync.Mutex
	data := map[string]any{
		"zha_options":       map[string]any{"consider_unavailable_mains": 7200, "consider_unavailable_battery": 21600, "default_light_transition": 0, "enable_identify_on_join": true},
		"zha_alarm_options": map[string]any{"alarm_master_code": "1234", "alarm_failed_tries": 3, "alarm_arm_requires_code": false},
	}
	home.Handle("zha/configuration", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()

		return map[string]any{"schemas": map[string]any{}, "data": data}, nil
	})
	home.Handle("zha/configuration/update", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()
		if got, ok := recordOf(sent)["data"].(map[string]any); ok {
			data = got
		}

		return true, nil
	})
	s, _ := undoSession(t, home)

	if err := s.CallErr(t, "zigbee_update", map[string]any{"quiet_after_battery": 30}); !strings.Contains(err, "30 seconds is too short") {
		t.Errorf("half a minute: %s", err)
	}
	dry := s.Call(t, "zigbee_update", map[string]any{"quiet_after_battery": 43200, "dry_run": true})
	if changesSaid(t, dry) != "would have set how long a device on battery may go unheard from 6 hours to 12 hours" || len(home.Sent("zha/configuration/update")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}
	if same := s.Call(t, "zigbee_update", map[string]any{"quiet_after_mains": 7200}); !acctest.IsBool(same["changed"], false) {
		t.Errorf("setting what is set answered %v", same)
	}

	changed := s.Call(t, "zigbee_update", map[string]any{"quiet_after_battery": 43200})
	sent := sentLast(t, home, "zha/configuration/update")
	if fmt.Sprint(sent["data"]) != "map[zha_alarm_options:map[alarm_arm_requires_code:false alarm_failed_tries:3 alarm_master_code:1234] zha_options:map[consider_unavailable_battery:43200 consider_unavailable_mains:7200 default_light_transition:0 enable_identify_on_join:true]]" {
		t.Errorf("ZHA was sent %v", sent)
	}
	s.Call(t, "undo", map[string]any{"file": undoFileOf(t, changed)})
	if sent := sentLast(t, home, "zha/configuration/update"); fmt.Sprint(acctest.Object(t, acctest.Object(t, sent["data"], "data")["zha_options"], "zha_options")["consider_unavailable_battery"]) != "21600" {
		t.Errorf("undone, ZHA was sent %v", sent)
	}
}

// A remote is bound to a plug on what one sends and the other takes, and to a group, and unbound; a sensor that sends nothing, and a plug
// that takes nothing the remote sends, are refused.
func TestAZigbeeRemoteIsBound(t *testing.T) {
	t.Parallel()

	home := meshed(t)
	cluster := func(kind string, id int, name string) map[string]any {
		return map[string]any{"type": kind, "id": id, "name": name, "endpoint_id": 1}
	}
	clusters := map[string][]map[string]any{
		"00:0b:00:00:00:00:00:03": {cluster("in", 0, "Basic"), cluster("in", 1, "PowerConfiguration"), cluster("out", 6, "OnOff"), cluster("out", 8, "LevelControl"), cluster("out", 0x19, "Ota")},
		"00:0b:00:00:00:00:00:01": {cluster("in", 0, "Basic"), cluster("in", 6, "OnOff"), cluster("out", 0x19, "Ota")},
		"00:0b:00:00:00:00:00:02": {cluster("in", 1, "PowerConfiguration"), cluster("in", 0x402, "TemperatureMeasurement"), cluster("out", 0x19, "Ota")},
	}
	home.Handle("zha/devices/clusters", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		return clusters[acctest.Str(recordOf(sent)["ieee"])], nil
	})
	home.Answer("zha/groups", []map[string]any{{"group_id": 3, "name": "Kitchen Lights", "members": []any{}}})
	for _, command := range []string{"zha/devices/bind", "zha/devices/unbind", "zha/groups/bind", "zha/groups/unbind"} {
		home.Answer(command, nil)
	}
	s := session(t, home)

	for _, c := range []struct {
		in   map[string]any
		want string
	}{
		{map[string]any{"device": "Bath Sensor", "to": "Hall Plug"}, `"Bath Sensor" sends nothing that can be bound`},
		{map[string]any{"device": "Door Remote", "to": "Bath Sensor"}, `"Bath Sensor" takes nothing "Door Remote" sends`},
		{map[string]any{"device": "Door Remote", "to": "Door Remote"}, "cannot be bound to itself"},
		{map[string]any{"device": "Door Remote", "to": "Garage"}, `no Zigbee device or ZHA group is called "Garage"`},
		{map[string]any{"device": "SLZB-06M", "to": "Hall Plug"}, "sends nothing to bind"},
	} {
		if said := s.CallErr(t, "zigbee_bind", c.in); !strings.Contains(said, c.want) {
			t.Errorf("zigbee_bind %v: %s", c.in, said)
		}
	}

	plug := s.Call(t, "zigbee_bind", map[string]any{"device": "Door Remote", "to": "Hall Plug"})
	if changesSaid(t, plug) != `bound "Door Remote"'s on/off to "Hall Plug"` || !strings.Contains(acctest.Str(plug["note"]), "runs on battery") {
		t.Errorf("binding the remote to the plug answered %v", plug)
	}
	if sent := sentLast(t, home, "zha/devices/bind"); fmt.Sprint(sent) != "map[source_ieee:00:0b:00:00:00:00:00:03 target_ieee:00:0b:00:00:00:00:00:01]" {
		t.Errorf("ZHA was asked to bind %v", sent)
	}
	group := s.Call(t, "zigbee_bind", map[string]any{"device": "Door Remote", "to": "kitchen lights"})
	if changesSaid(t, group) != `bound "Door Remote"'s on/off, brightness to the ZHA group "Kitchen Lights"` {
		t.Errorf("binding the remote to a group answered %v", group)
	}
	if sent := sentLast(t, home, "zha/groups/bind"); fmt.Sprint(sent) != "map[bindings:[map[endpoint_id:1 id:6 name:OnOff type:out] map[endpoint_id:1 id:8 name:LevelControl type:out]] group_id:3 source_ieee:00:0b:00:00:00:00:00:03]" {
		t.Errorf("ZHA was asked to bind to a group with %v", sent)
	}

	unbound := s.Call(t, "zigbee_unbind", map[string]any{"device": "Door Remote", "to": "Hall Plug"})
	if changesSaid(t, unbound) != `unbound "Door Remote"'s on/off from "Hall Plug"` || len(home.Sent("zha/devices/unbind")) != 1 {
		t.Errorf("unbinding answered %v", unbound)
	}
	s.Call(t, "zigbee_unbind", map[string]any{"device": "Door Remote", "to": "3"})
	if sent := home.Sent("zha/groups/unbind"); len(sent) != 1 {
		t.Errorf("ZHA was asked to unbind from a group %d times", len(sent))
	}
	if dry := s.Call(t, "zigbee_bind", map[string]any{"device": "Door Remote", "to": "Hall Plug", "dry_run": true}); changesSaid(t, dry) != `would have bound "Door Remote"'s on/off to "Hall Plug"` || len(home.Sent("zha/devices/bind")) != 1 {
		t.Errorf("a dry run answered %v", dry)
	}
}
