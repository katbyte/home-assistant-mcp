package tools

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// flashed is the stand-in server with three ESPHome devices: a desk plug that is encrypted and has newer firmware waiting, with a part it
// reports as a device of its own; a porch light built from a project that cannot be reached and is not encrypted; and a shed whose setup
// keeps retrying, which Home Assistant would not say the encryption of; and a gate the ESPHome app has no configuration for. Like a real one, each has a status sensor that stays available.
func flashed(t *testing.T) *homeassistanttest.Home {
	t.Helper()

	home := lived(t)
	home.Answer("config_entries/get", []map[string]any{
		{"entry_id": "e-mqtt", "domain": "mqtt", "title": "Broker", "state": "loaded", "source": "user"},
		{"entry_id": "e-desk", "domain": "esphome", "title": "Desk Plug", "state": "loaded", "source": "zeroconf"},
		{"entry_id": "e-porch", "domain": "esphome", "title": "Porch Light", "state": "loaded", "source": "zeroconf"},
		{"entry_id": "e-shed", "domain": "esphome", "title": "Shed", "state": "setup_retry", "source": "zeroconf", "reason": "Can't connect"},
		{"entry_id": "e-gate", "domain": "esphome", "title": "Gate", "state": "loaded", "source": "zeroconf"},
	})
	home.Answer("config/device_registry/list", []map[string]any{
		{"id": "d-plug", "name": "Kettle Plug", "manufacturer": "Acme", "primary_config_entry": "e-mqtt", "config_entries": []string{"e-mqtt"}},
		{"id": "d-desk", "name": "Desk Plug", "model": "esp8285", "area_id": "kitchen", "sw_version": "2025.11.2 (Dec  1 2025, 10:00:00)", "primary_config_entry": "e-desk", "config_entries": []string{"e-desk"}},
		{"id": "d-desk-usb", "name": "Desk Plug USB", "via_device_id": "d-desk", "primary_config_entry": "e-desk", "config_entries": []string{"e-desk"}},
		{"id": "d-porch", "name": "Porch Light", "model": "Bulb", "sw_version": "1.4.0 (ESPHome 2025.10.1)", "primary_config_entry": "e-porch", "config_entries": []string{"e-porch"}},
		{"id": "d-shed", "name": "Shed", "sw_version": "2025.11.2", "primary_config_entry": "e-shed", "config_entries": []string{"e-shed"}},
		{"id": "d-gate", "name": "Gate", "sw_version": "2025.7.3 (Jul 26 2025, 21:34:58)", "primary_config_entry": "e-gate", "config_entries": []string{"e-gate"}},
	})
	home.Answer("config/entity_registry/list", []map[string]any{
		{"entity_id": "switch.desk_plug", "device_id": "d-desk", "platform": "esphome", "config_entry_id": "e-desk", "unique_id": "u1"},
		{"entity_id": "binary_sensor.desk_plug_status", "device_id": "d-desk", "platform": "esphome", "config_entry_id": "e-desk", "unique_id": "u7"},
		{"entity_id": "update.desk_plug_ota", "device_id": "d-desk", "platform": "esphome", "config_entry_id": "e-desk", "unique_id": "u2"},
		{"entity_id": "update.desk_plug_firmware", "device_id": "d-desk", "platform": "esphome", "config_entry_id": "e-desk", "unique_id": "u3"},
		{"entity_id": "light.porch_light", "device_id": "d-porch", "platform": "esphome", "config_entry_id": "e-porch", "unique_id": "u4"},
		{"entity_id": "binary_sensor.porch_light_status", "device_id": "d-porch", "platform": "esphome", "config_entry_id": "e-porch", "unique_id": "u8"},
		{"entity_id": "update.porch_light_firmware", "device_id": "d-porch", "platform": "esphome", "config_entry_id": "e-porch", "unique_id": "u5"},
		{"entity_id": "sensor.shed_temperature", "device_id": "d-shed", "platform": "esphome", "config_entry_id": "e-shed", "unique_id": "u6"},
		{"entity_id": "switch.gate", "device_id": "d-gate", "platform": "esphome", "config_entry_id": "e-gate", "unique_id": "u9"},
		{"entity_id": "update.gate_firmware", "device_id": "d-gate", "platform": "esphome", "config_entry_id": "e-gate", "unique_id": "u10"},
	})
	home.Answer("get_states", []map[string]any{
		{"entity_id": "switch.desk_plug", "state": "on", "attributes": map[string]any{}},
		{"entity_id": "binary_sensor.desk_plug_status", "state": "on", "attributes": map[string]any{"device_class": "connectivity"}},
		{"entity_id": "update.desk_plug_ota", "state": "off", "attributes": map[string]any{"title": "Desk Plug Firmware", "installed_version": "1", "latest_version": "1"}},
		{"entity_id": "update.desk_plug_firmware", "state": "on", "attributes": map[string]any{"title": "ESPHome", "installed_version": "2025.11.2", "latest_version": "2025.12.0"}},
		{"entity_id": "light.porch_light", "state": "unavailable", "attributes": map[string]any{}},
		// ESPHome's status sensor stays available, and says the light is not connected
		{"entity_id": "binary_sensor.porch_light_status", "state": "off", "attributes": map[string]any{"device_class": "connectivity"}},
		{"entity_id": "update.porch_light_firmware", "state": "unavailable", "attributes": map[string]any{"title": "ESPHome"}},
		{"entity_id": "sensor.shed_temperature", "state": "unavailable", "attributes": map[string]any{}},
		// the app had a configuration for the gate once, and has none now, so its update is only remembered
		{"entity_id": "switch.gate", "state": "off", "attributes": map[string]any{}},
		{"entity_id": "update.gate_firmware", "state": "unavailable", "attributes": map[string]any{"restored": true}},
	})
	home.Handle("esphome/get_encryption_key", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		switch string(fields["entry_id"]) {
		case `"e-desk"`:
			return map[string]any{"encryption_key": "c2VjcmV0LWtleS1kby1ub3Qtc2hvdw=="}, nil
		case `"e-porch"`:
			return map[string]any{"encryption_key": nil}, nil
		}

		return nil, &homeassistanttest.Refusal{Code: "unauthorized", Message: "Unauthorized"}
	})

	return home
}

func TestTheESPHomeDevicesAreListed(t *testing.T) {
	t.Parallel()

	got := session(t, flashed(t)).Call(t, "esphome_list", nil)
	if said := fmt.Sprint(got); strings.Contains(said, "c2VjcmV0") {
		t.Fatalf("the encryption key was answered: %s", said)
	}

	rows := acctest.Rows(t, got["devices"], "devices")
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, acctest.Str(row["name"]))
	}
	if !slices.Equal(names, []string{"Desk Plug", "Gate", "Porch Light", "Shed"}) {
		t.Fatalf("listed %v, want the four ESPHome devices and not the desk plug's part or the MQTT plug", names)
	}

	desk, gate, porch, shed := rows[0], rows[1], rows[2], rows[3]
	if !acctest.IsBool(desk["online"], true) || desk["firmware"] != "2025.11.2" || desk["built"] != "Dec  1 2025, 10:00:00" || desk["area"] != "Kitchen" || desk["update_entity"] != "update.desk_plug_firmware" || desk["latest_version"] != "2025.12.0" || !acctest.IsBool(desk["update_waiting"], true) || !acctest.IsBool(desk["encrypted"], true) || !acctest.IsBool(desk["in_app"], true) {
		t.Errorf("the desk plug was listed as %v", desk)
	}
	if !acctest.IsBool(gate["online"], true) || !acctest.IsBool(gate["in_app"], false) || gate["latest_version"] != nil || !acctest.IsBool(gate["update_waiting"], false) {
		t.Errorf("the gate was listed as %v", gate)
	}
	if !acctest.IsBool(porch["online"], false) || porch["in_app"] != nil || porch["firmware"] != "2025.10.1" || porch["project_version"] != "1.4.0" || porch["built"] != nil || !acctest.IsBool(porch["update_waiting"], false) || !acctest.IsBool(porch["encrypted"], false) {
		t.Errorf("the porch light was listed as %v", porch)
	}
	if !acctest.IsBool(shed["online"], false) || shed["encrypted"] != nil || shed["update_entity"] != nil {
		t.Errorf("the shed was listed as %v", shed)
	}
}

func TestWhatIsWrongWithTheESPHomeDevicesIsAudited(t *testing.T) {
	t.Parallel()

	s := session(t, flashed(t))

	got := s.Call(t, "audit_esphome", nil)
	found := acctest.Rows(t, got["findings"], "findings")
	said := make([]string, 0, len(found))
	for _, f := range found {
		said = append(said, acctest.Str(f["severity"])+" "+acctest.Str(f["check"])+" "+acctest.Str(f["id"]))
	}
	want := []string{"warning offline d-porch", "warning offline d-shed", "warning unencrypted d-porch", "notice firmware_behind d-desk", "notice not_in_app d-gate"}
	if !slices.Equal(said, want) {
		t.Errorf("found %v, want %v", said, want)
	}
	if len(found) == 5 && found[3]["detail"] != `the ESPHome device "Desk Plug" runs ESPHome 2025.11.2 and the ESPHome app builds 2025.12.0: update_install with update.desk_plug_firmware builds and installs it` {
		t.Errorf("the firmware waiting was said as %q", found[3]["detail"])
	}
	if len(found) == 5 && found[4]["detail"] != `the ESPHome app has no configuration for the ESPHome device "Gate", so its firmware cannot be built or installed from Home Assistant: it runs ESPHome 2025.7.3 and the app builds 2025.12.0. It was flashed from somewhere else, or its configuration goes by another name` {
		t.Errorf("the gate the app does not have was said as %q", found[4]["detail"])
	}
	if checked := acctest.Num(t, got["checked"], "checked"); checked != 4 {
		t.Errorf("checked %d, want 4", checked)
	}

	// audit_devices and audit_integrations already say what cannot be reached, and audit_updates what is waiting; nothing else says what the
	// app does not have
	all := s.Call(t, "audit_all", nil)
	var esphome []string
	for _, f := range acctest.Rows(t, all["findings"], "findings") {
		if f["audit"] == "audit_esphome" {
			esphome = append(esphome, acctest.Str(f["check"])+" "+acctest.Str(f["id"]))
		}
	}
	if !slices.Equal(esphome, []string{"unencrypted d-porch", "not_in_app d-gate"}) {
		t.Errorf("audit_all gave audit_esphome's %v, want the porch light unencrypted and the gate the app does not have", esphome)
	}
}

func TestFirmwareIsReadFromWhatADeviceSaysItRuns(t *testing.T) {
	t.Parallel()

	for said, want := range map[string][3]string{
		"2025.11.2 (Dec  1 2025, 10:00:00)": {"2025.11.2", "", "Dec  1 2025, 10:00:00"},
		"1.4.0 (ESPHome 2025.10.1)":         {"2025.10.1", "1.4.0", ""},
		"2025.11.2":                         {"2025.11.2", "", ""},
		"":                                  {"", "", ""},
	} {
		if esphome, project, built := firmwareOf(said); [3]string{esphome, project, built} != want {
			t.Errorf("%q was read as %q, %q, %q, want %q", said, esphome, project, built, want)
		}
	}
}
