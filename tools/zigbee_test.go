package tools

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// meshed is the stand-in server running ZHA with a coordinator and four devices: a hall plug heard well, a bath sensor heard weakly, a door
// remote on battery gone quiet, and a porch bulb on mains gone quiet with its light unavailable. The network's keys are in what ZHA answers.
func meshed(t *testing.T) *homeassistanttest.Home {
	t.Helper()

	home := lived(t)
	home.Answer("config_entries/get", []map[string]any{
		{"entry_id": "e-mqtt", "domain": "mqtt", "title": "Broker", "state": "loaded", "source": "user"},
		{"entry_id": "e-old-zha", "domain": "zha", "title": "", "state": "not_loaded", "source": "ignore"},
		{"entry_id": "e-zha", "domain": "zha", "title": "", "state": "loaded", "source": "user"},
	})
	home.Answer("config/device_registry/list", []map[string]any{
		{"id": "d-coord", "name": "SLZB-06M", "primary_config_entry": "e-zha", "config_entries": []string{"e-zha"}},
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
		return map[string]any{"ieee": ieee, "nwk": 1, "manufacturer": "Acme", "model": name, "name": "Acme " + name, "quirk_applied": false, "quirk_class": "zigpy.device.Device", "power_source": power, "lqi": lqi, "rssi": rssi, "last_seen": "2026-12-13T03:15:34", "available": available, "device_type": kind, "device_reg_id": reg, "area_id": nil, "user_given_name": nil}
	}
	sensor := device("d-bath", "00:0b:00:00:00:00:00:02", "Bath Sensor", "EndDevice", "Battery", 35, -89, true)
	sensor["quirk_applied"], sensor["quirk_class"] = true, "zhaquirks.acme.BathSensor"
	home.Answer("zha/devices", []map[string]any{
		device("d-porch", "00:0b:00:00:00:00:00:04", "Porch Bulb", "Router", "Mains", 200, -60, false),
		device("d-hall", "00:0b:00:00:00:00:00:01", "Hall Plug", "Router", "Mains", 220, -45, true),
		device("d-coord", "00:0b:00:00:00:00:00:00", "SLZB-06M", "Coordinator", "Mains", nil, nil, true),
		sensor,
		device("d-door", "00:0b:00:00:00:00:00:03", "Door Remote", "EndDevice", "Battery or Unknown", 150, -70, false),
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

	coordinator, bath, door, hall := rows[0], rows[1], rows[2], rows[3]
	if coordinator["role"] != "coordinator" || coordinator["lqi"] != nil || coordinator["rssi"] != nil {
		t.Errorf("the coordinator was listed as %v", coordinator)
	}
	if bath["role"] != "end_device" || bath["power"] != "battery" || acctest.Num(t, bath["lqi"], "lqi") != 35 || acctest.Num(t, bath["rssi"], "rssi") != -89 || bath["quirk"] != "zhaquirks.acme.BathSensor" {
		t.Errorf("the bath sensor was listed as %v", bath)
	}
	if !acctest.IsBool(door["available"], false) || door["last_seen"] != "2026-12-13T03:15:34" {
		t.Errorf("the door remote was listed as %v", door)
	}
	if hall["id"] != "d-hall" || hall["area"] != "Kitchen" || hall["role"] != "router" || hall["power"] != "mains" || hall["quirk"] != nil || !acctest.IsBool(hall["available"], true) {
		t.Errorf("the hall plug was listed as %v", hall)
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
	if found[0]["detail"] != `the Zigbee device "Door Remote" has not been heard from since 2026-12-13T03:15:34, longer than the 6 hours ZHA waits for a device on battery: its battery may be flat, or it is out of reach of the network` {
		t.Errorf("the quiet remote was said as %q", found[0]["detail"])
	}
	if found[2]["detail"] != `the Zigbee device "Bath Sensor" was last heard weakly (link quality 35 of 255, signal -89 dBm), so its messages may be lost: a router nearer to it, such as any Zigbee plug or bulb on mains, gives it a better path` {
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
