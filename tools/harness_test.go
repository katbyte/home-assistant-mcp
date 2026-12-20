package tools

import (
	"context"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/go-kt/mcp/server"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The tools end to end against the stand-in Home Assistant: the calls a handler makes and the answer it makes of them, with no real one. The
// live suite under acceptance/tools holds the same tools to a real one.

// everything is the options that register every tool: the ones that change something, the ones that delete, and service_call and
// backup_restore, which all leaves out.
var everything = Options{EnableWrite: true, EnableDelete: true, Toolsets: []string{mcpregistry.All, actionsSet, backupsSet}}

// connected is a connection to the stand-in, closed when the test ends.
func connected(t *testing.T, home *homeassistanttest.Home) *homeassistantws.Conn {
	t.Helper()

	conn, err := homeassistantws.New(home.Address(), homeassistanttest.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return conn
}

// session connects an in-memory MCP client to a server registering every tool against the stand-in.
func session(t *testing.T, home *homeassistanttest.Home) *acctest.Suite {
	t.Helper()

	return sessionWith(t, home, everything)
}

// sessionWith is a session with every tool of some options.
func sessionWith(t *testing.T, home *homeassistanttest.Home, opts Options) *acctest.Suite {
	t.Helper()

	srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, &mcp.ServerOptions{Capabilities: server.FixedTools()})
	web, err := homeassistantwebclient.New(home.Address(), homeassistanttest.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RegisterAll(srv, connected(t, home), web, opts); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	suite, err := acctest.Connect(ctx, srv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = suite.Session.Close() })

	return suite
}

// register is the names the options register, with no Home Assistant behind them.
func register(t *testing.T, opts Options) []string {
	t.Helper()

	described, err := Describe(opts)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(described))
	for _, d := range described {
		names = append(names, d.Name)
	}

	return names
}

// lived is a stand-in with a small home in it: two integrations, one of them failed, three devices, their entities and one area.
func lived(t *testing.T) *homeassistanttest.Home {
	t.Helper()

	home := homeassistanttest.New(t)
	home.Answer("get_config", map[string]any{"version": homeassistanttest.Release, "location_name": "Stand-in", "state": "RUNNING", "time_zone": "UTC", "config_dir": "/config", "components": []string{"mqtt", "zha"}})
	home.Answer("auth/current_user", map[string]any{"name": "Reader", "is_admin": false, "is_owner": false})
	home.Answer("config_entries/get", []map[string]any{
		{"entry_id": "e-mqtt", "domain": "mqtt", "title": "Broker", "state": "loaded", "source": "user"},
		{"entry_id": "e-hue", "domain": "hue", "title": "Bridge", "state": "setup_retry", "source": "zeroconf", "reason": "bridge unreachable"},
		{"entry_id": "e-old", "domain": "met", "title": "Weather", "state": "not_loaded", "source": "user", "disabled_by": "user"},
		{"entry_id": "e-bad", "domain": "tuya", "title": "Cloud", "state": "setup_error", "source": "user"},
	})
	home.Answer("config/device_registry/list", []map[string]any{
		{"id": "d-plug", "name": "Plug", "name_by_user": "Kettle Plug", "manufacturer": "Acme", "model": "P1", "area_id": "kitchen", "primary_config_entry": "e-mqtt", "config_entries": []string{"e-mqtt"}},
		{"id": "d-door", "name": "Door Sensor", "manufacturer": "Acme", "model": "D2", "primary_config_entry": "e-mqtt", "config_entries": []string{"e-mqtt"}},
		{"id": "d-gone", "name": "Old Bulb", "primary_config_entry": "e-hue", "config_entries": []string{"e-hue"}},
		{"id": "d-off", "name": "Spare", "disabled_by": "user", "primary_config_entry": "e-mqtt", "config_entries": []string{"e-mqtt"}},
	})
	home.Answer("config/entity_registry/list", []map[string]any{
		{"entity_id": "switch.kettle", "device_id": "d-plug", "platform": "mqtt", "config_entry_id": "e-mqtt", "original_name": "Kettle", "unique_id": "u1"},
		{"entity_id": "sensor.door_battery", "device_id": "d-door", "platform": "mqtt", "config_entry_id": "e-mqtt", "original_name": "Battery", "unique_id": "u2"},
		{"entity_id": "binary_sensor.door", "device_id": "d-door", "platform": "mqtt", "config_entry_id": "e-mqtt", "original_name": "Door", "unique_id": "u3"},
		{"entity_id": "binary_sensor.door_battery_low", "device_id": "d-door", "platform": "mqtt", "config_entry_id": "e-mqtt", "unique_id": "u4"},
		{"entity_id": "sensor.spare_power", "device_id": "d-off", "platform": "mqtt", "config_entry_id": "e-mqtt", "disabled_by": "device", "unique_id": "u5"},
		{"entity_id": "sensor.left_behind", "platform": "mqtt", "config_entry_id": "e-mqtt", "unique_id": "u6"},
	})
	home.Answer("config/area_registry/list", []map[string]any{{"area_id": "kitchen", "name": "Kitchen", "floor_id": "ground"}, {"area_id": "attic", "name": "Attic", "floor_id": "loft"}})
	home.Answer("config/floor_registry/list", []map[string]any{{"floor_id": "ground", "name": "Ground", "level": 0}, {"floor_id": "loft", "name": "Loft", "level": nil}})
	home.Answer("get_states", []map[string]any{
		{"entity_id": "switch.kettle", "state": "on", "attributes": map[string]any{"friendly_name": "Kettle Plug Kettle"}, "last_changed": "2026-12-01T10:00:00+00:00"},
		{"entity_id": "sensor.door_battery", "state": "4", "attributes": map[string]any{"device_class": "battery", "unit_of_measurement": "%"}},
		{"entity_id": "binary_sensor.door", "state": "unavailable", "attributes": map[string]any{"device_class": "door"}},
		{"entity_id": "binary_sensor.door_battery_low", "state": "on", "attributes": map[string]any{"device_class": "battery"}},
		{"entity_id": "sun.sun", "state": "above_horizon", "attributes": map[string]any{}},
		{"entity_id": "button.identify", "state": "unknown", "attributes": map[string]any{}},
	})
	home.Answer("config/entity_registry/get", map[string]any{"entity_id": "switch.kettle", "aliases": []string{"the kettle"}})
	home.Answer("config/category_registry/list", []any{})
	home.Answer("manifest/list", []map[string]any{{"domain": "mqtt", "integration_type": "hub"}})
	// one backup an hour old that is whole, and the next one scheduled: nothing to find
	home.Answer("backup/info", map[string]any{
		"backups":                         []map[string]any{{"backup_id": "b-new", "name": "Automatic backup", "date": time.Now().Add(-time.Hour).Format(time.RFC3339), "failed_agent_ids": []string{}, "failed_addons": []string{}, "failed_folders": []string{}, "agents": map[string]any{"backup.local": map[string]any{"size": 10, "protected": false}}}},
		"agent_errors":                    map[string]any{},
		"last_attempted_automatic_backup": "2026-12-08T05:00:00.000000+00:00",
		"last_completed_automatic_backup": "2026-12-08T05:00:09.000000+00:00",
		"next_automatic_backup":           "2026-12-09T05:00:00+00:00",
		"state":                           "idle",
	})
	home.Answer("repairs/list_issues", map[string]any{"issues": []map[string]any{
		{"issue_id": "old_yaml", "domain": "mqtt", "severity": "warning", "translation_key": "deprecated_yaml", "breaks_in_ha_version": "2027.6.0", "is_fixable": false, "ignored": false, "translation_placeholders": map[string]any{"platform": "sensor", "line": 12, "left_empty": nil}},
		{"issue_id": "ignored_one", "domain": "hue", "severity": "error", "translation_key": "old_bridge", "is_fixable": true, "ignored": true},
		{"issue_id": "no_disk", "domain": "homeassistant", "issue_domain": "recorder", "severity": "critical", "translation_key": "disk_full", "is_fixable": true, "ignored": false},
	}})
	home.Answer("system_log/list", []map[string]any{
		{"level": "ERROR", "name": "homeassistant.components.hue", "message": []string{"bridge at http://user:secret@10.0.0.5/api?key=abc unreachable"}, "count": 3, "first_occurred": 1796774400.5, "timestamp": 1796778000.0, "source": []any{"components/hue/bridge.py", 91}, "exception": ""},
		{"level": "WARNING", "name": "homeassistant.components.mqtt", "message": []string{"slow"}, "count": 1, "first_occurred": 1796770000.0, "timestamp": 1796770000.0, "source": []any{"components/mqtt/client.py", 12}},
	})

	return home
}

// troubled is the stand-in's home with things wrong for one cause: an integration that failed with a device under it, one retrying that gives
// its reason as the word None, one disabled with its device, a lamp that cannot be reached, and names with no text or stray spaces.
func troubled(t *testing.T) *homeassistanttest.Home {
	t.Helper()

	home := lived(t)
	home.Answer("config_entries/get", []map[string]any{
		{"entry_id": "e-mqtt", "domain": "mqtt", "title": "Broker", "state": "loaded", "source": "user"},
		{"entry_id": "e-zw", "domain": "zwave_js", "title": "Z-Wave JS", "state": "setup_retry", "source": "user", "reason": "None"},
		{"entry_id": "e-bad", "domain": "tuya", "title": "Cloud", "state": "setup_error", "source": "user", "reason": "token expired"},
		{"entry_id": "e-old", "domain": "met", "title": "Weather", "state": "not_loaded", "source": "user", "disabled_by": "user"},
		{"entry_id": "e-blank", "domain": "marketplace", "title": "", "state": "loaded", "source": "user"},
	})
	home.Answer("config/device_registry/list", []map[string]any{
		{"id": "d-lamp", "name": "Lamp", "primary_config_entry": "e-mqtt", "config_entries": []string{"e-mqtt"}},
		{"id": "d-cloud", "name": " Cloud Hub", "primary_config_entry": "e-bad", "config_entries": []string{"e-bad"}},
		{"id": "d-weather", "name": "Weather Station", "disabled_by": "config_entry", "primary_config_entry": "e-old", "config_entries": []string{"e-old"}},
		{"id": "d-blank", "name": "", "primary_config_entry": "e-mqtt", "config_entries": []string{"e-mqtt"}, "connections": [][]string{{"mac", "aa:bb:cc:dd:ee:ff"}}},
	})
	home.Answer("config/entity_registry/list", []map[string]any{
		{"entity_id": "light.lamp", "device_id": "d-lamp", "platform": "mqtt", "config_entry_id": "e-mqtt", "original_name": "Lamp", "unique_id": "u1"},
		{"entity_id": "sensor.lamp_power", "device_id": "d-lamp", "platform": "mqtt", "config_entry_id": "e-mqtt", "original_name": "Power", "unique_id": "u2"},
		{"entity_id": "switch.cloud_a", "device_id": "d-cloud", "platform": "tuya", "config_entry_id": "e-bad", "unique_id": "u3"},
		{"entity_id": "switch.cloud_b", "device_id": "d-cloud", "platform": "tuya", "config_entry_id": "e-bad", "unique_id": "u4"},
		{"entity_id": "sensor.weather", "device_id": "d-weather", "platform": "met", "config_entry_id": "e-old", "disabled_by": "config_entry", "unique_id": "u5"},
		{"entity_id": "sensor.spacey", "device_id": "d-blank", "platform": "mqtt", "config_entry_id": "e-mqtt", "original_name": "Signal  Strength", "unique_id": "u6"},
	})
	home.Answer("config/area_registry/list", []map[string]any{{"area_id": "garage", "name": "Garage ", "floor_id": "ground"}})
	home.Answer("config/floor_registry/list", []map[string]any{{"floor_id": "ground", "name": "Ground", "level": 0}})
	home.Answer("get_states", []map[string]any{
		{"entity_id": "light.lamp", "state": "unavailable", "attributes": map[string]any{"friendly_name": "Lamp"}},
		{"entity_id": "sensor.lamp_power", "state": "unavailable", "attributes": map[string]any{}},
		{"entity_id": "switch.cloud_a", "state": "unavailable", "attributes": map[string]any{}},
		{"entity_id": "switch.cloud_b", "state": "unavailable", "attributes": map[string]any{}},
		{"entity_id": "sensor.spacey", "state": "-60", "attributes": map[string]any{}},
	})
	// an alias with no text stands for the entity's own name
	home.Answer("config/entity_registry/get", map[string]any{"entity_id": "light.lamp", "aliases": []any{nil, "reading light"}})

	return home
}
