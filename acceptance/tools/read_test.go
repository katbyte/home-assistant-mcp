//go:build acceptance

package tools_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

func TestServerInfoSaysWhichHomeAssistantThisIs(t *testing.T) {
	got := call(t, "server_info", nil)

	for field, want := range map[string]any{"version": homeassistant.DocumentVersion, "client_release": homeassistant.DocumentVersion, "state": "RUNNING", "name": "home-assistant-mcp test", "time_zone": "UTC", "user": "Suite Owner", "admin": true, "owner": true, "safe_mode": false, "config_dir": "/config"} {
		if got[field] != want {
			t.Errorf("%s is %v, want %v", field, got[field], want)
		}
	}
	if acctest.Num(t, got["components"], "components") < 50 {
		t.Errorf("only %v components are loaded", got["components"])
	}
	if note := acctest.Str(got["note"]); note != "" {
		t.Errorf("a Home Assistant with nothing wrong was given the note %q", note)
	}
}

func TestIntegrationListCountsWhatEachBrought(t *testing.T) {
	all := everyRow(t, "integration_list", "integrations", nil)

	entries, err := ha.ConfigEntries.Get(t.Context(), homeassistant.ConfigEntriesGetFields{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != len(entries.Answer) {
		t.Errorf("%d integrations listed, and Home Assistant has %d", len(all), len(entries.Answer))
	}

	sink := everyRow(t, "integration_list", "integrations", map[string]any{"domain": "kitchen_sink"})
	if len(sink) != 1 || sink[0]["state"] != "loaded" || sink[0]["source"] != "import" || acctest.NumOr0(sink[0]["devices"]) == 0 || acctest.NumOr0(sink[0]["entities"]) == 0 {
		t.Errorf("the kitchen_sink integration is listed as %v", sink)
	}

	if none := everyRow(t, "integration_list", "integrations", map[string]any{"state": "setup_error"}); len(none) != 0 {
		t.Errorf("integrations listed as failed on a Home Assistant where none has: %v", none)
	}
}

// suiteRoom is the area the tests put a device in.
const suiteRoom = "Tools Suite Room"

// roomDevice is the pretend device they put in it, one of the demo integration's.
const roomDevice = "Bed Light"

// room makes an area with one device in it, removed when the test ends, and answers the area's id and the device's.
func room(t *testing.T) (area, device string) {
	t.Helper()
	after := ktenv.CleanupContext(t)

	var made struct {
		AreaID string `json:"area_id"`
	}
	if err := planting.Call(t.Context(), "config/area_registry/create", []any{map[string]any{"name": suiteRoom}}, &made); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = planting.Call(after, "config/area_registry/delete", []any{map[string]any{"area_id": made.AreaID}}, nil)
	})

	devices, err := ha.ConfigDeviceRegistry.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devices.Answer {
		if d.Name == roomDevice {
			device = string(d.Id)
		}
	}
	if device == "" {
		t.Fatalf("the Home Assistant has no device named %q: was it started by .scripts/testenv.sh?", roomDevice)
	}

	if err := planting.Call(t.Context(), "config/device_registry/update", []any{map[string]any{"device_id": device, "area_id": made.AreaID}}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = planting.Call(after, "config/device_registry/update", []any{map[string]any{"device_id": device, "area_id": nil}}, nil)
	})

	return made.AreaID, device
}

func TestDevicesAreListedFilteredAndDescribed(t *testing.T) {
	area, device := room(t)

	all := everyRow(t, "device_list", "devices", nil)
	devices, err := ha.ConfigDeviceRegistry.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != len(devices.Answer) {
		t.Fatalf("%d devices listed, and Home Assistant has %d", len(all), len(devices.Answer))
	}
	for i := 1; i < len(all); i++ {
		if strings.ToLower(acctest.Str(all[i-1]["name"])) > strings.ToLower(acctest.Str(all[i]["name"])) {
			t.Fatalf("the devices are not sorted by name: %v before %v", all[i-1]["name"], all[i]["name"])
		}
	}

	for filter, args := range map[string]map[string]any{"area by name": {"area": "tools suite room"}, "area by id": {"area": area}, "query": {"query": "bed lig"}} {
		got := everyRow(t, "device_list", "devices", args)
		if len(got) != 1 || got[0]["id"] != device || got[0]["area"] != "Tools Suite Room" || got[0]["integration"] != "demo" {
			t.Errorf("filtered by %s: %v", filter, got)
		}
	}
	if got := everyRow(t, "device_list", "devices", map[string]any{"area": "none"}); len(got) != len(all)-1 {
		t.Errorf("%d devices in no area, want every one but the one put in a room (%d)", len(got), len(all)-1)
	}
	if got := everyRow(t, "device_list", "devices", map[string]any{"integration": "kitchen_sink"}); len(got) == 0 || len(got) == len(all) {
		t.Errorf("%d of %d devices listed for kitchen_sink", len(got), len(all))
	}

	for _, asked := range []string{device, "bed light"} {
		one := call(t, "device_get", map[string]any{"device": asked})
		rows := acctest.Rows(t, one["entity_rows"], "entity_rows")
		if one["id"] != device || one["name"] != "Bed Light" || len(rows) == 0 || acctest.Num(t, one["entities"], "entities") != len(rows) || acctest.Str(one["created"]) == "" {
			t.Fatalf("device_get %q: %v", asked, one)
		}
		if rows[0]["entity_id"] != "light.bed_light" || rows[0]["area"] != "Tools Suite Room" || rows[0]["device"] != "Bed Light" {
			t.Errorf("the device's entity is %v", rows[0])
		}
	}

	if said := refused(t, "device_get", map[string]any{"device": "No Such Device"}); !strings.Contains(said, "no device has the id or the name") {
		t.Errorf("a device that is not there: %s", said)
	}
	// the pretend devices include two of one name
	if said := refused(t, "device_get", map[string]any{"device": "MyBox"}); !strings.Contains(said, "2 devices are named") {
		t.Errorf("a name two devices have: %s", said)
	}
}

func TestEntitiesAreListedFilteredAndDescribed(t *testing.T) {
	room(t)

	all := everyRow(t, "entity_list", "entities", nil)
	states, err := ha.Core.GetStates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) < len(states.Answer) {
		t.Fatalf("%d entities listed, fewer than the %d that have a state", len(all), len(states.Answer))
	}

	lights := everyRow(t, "entity_list", "entities", map[string]any{"domain": "light"})
	if len(lights) == 0 {
		t.Fatal("no lights listed")
	}
	for _, l := range lights {
		if !strings.HasPrefix(acctest.Str(l["entity_id"]), "light.") {
			t.Errorf("a %v among the lights", l["entity_id"])
		}
	}

	for filter, args := range map[string]map[string]any{"area": {"area": "Tools Suite Room"}, "query": {"query": "BED_LIGHT"}} {
		got := everyRow(t, "entity_list", "entities", args)
		if len(got) != 1 || got[0]["entity_id"] != "light.bed_light" || got[0]["integration"] != "demo" || got[0]["device"] != "Bed Light" {
			t.Errorf("filtered by %s: %v", filter, got)
		}
	}

	unavailable := everyRow(t, "entity_list", "entities", map[string]any{"state": "unavailable"})
	want := 0
	for _, s := range states.Answer {
		if s.State == "unavailable" {
			want++
		}
	}
	if len(unavailable) != want {
		t.Errorf("%d unavailable entities listed, and Home Assistant has %d", len(unavailable), want)
	}

	enabled, disabled := everyRow(t, "entity_list", "entities", map[string]any{"disabled": false}), everyRow(t, "entity_list", "entities", map[string]any{"disabled": true})
	if len(enabled)+len(disabled) != len(all) {
		t.Errorf("%d enabled and %d disabled entities do not make the %d there are", len(enabled), len(disabled), len(all))
	}

	one := call(t, "entity_get", map[string]any{"entity_id": "light.bed_light"})
	attributes := acctest.Object(t, one["attributes"], "attributes")
	if !acctest.IsBool(one["registered"], true) || one["name"] != "Bed Light" || one["area"] != "Tools Suite Room" || acctest.Str(one["unique_id"]) == "" || attributes["friendly_name"] != "Bed Light" || attributes["supported_color_modes"] == nil {
		t.Errorf("entity_get light.bed_light: %v", one)
	}

	// an alias with no text is the entity's own name, which a voice assistant knows it by beside the others
	var record struct {
		Aliases []any `json:"aliases"`
	}
	if err := planting.Call(t.Context(), "config/entity_registry/get", []any{map[string]any{"entity_id": "light.bed_light"}}, &record); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = planting.Call(ktenv.CleanupContext(t), "config/entity_registry/update", []any{map[string]any{"entity_id": "light.bed_light", "aliases": record.Aliases}}, nil)
	})
	if err := planting.Call(t.Context(), "config/entity_registry/update", []any{map[string]any{"entity_id": "light.bed_light", "aliases": []any{nil, "suite reading light"}}}, nil); err != nil {
		t.Fatal(err)
	}
	if aliases := call(t, "entity_get", map[string]any{"entity_id": "light.bed_light"})["aliases"]; fmt.Sprint(aliases) != "[Bed Light suite reading light]" {
		t.Errorf("entity_get gives the aliases of light.bed_light as %v", aliases)
	}

	// an entity with a state and no record: the sun
	if sun := call(t, "entity_get", map[string]any{"entity_id": "sun.sun"}); acctest.Str(sun["state"]) == "" {
		t.Errorf("entity_get sun.sun: %v", sun)
	}
	if said := refused(t, "entity_get", map[string]any{"entity_id": "light.no_such_light"}); !strings.Contains(said, "there is no entity") {
		t.Errorf("an entity that is not there: %s", said)
	}
}

func TestAreasAreListedWithWhatIsInThem(t *testing.T) {
	room(t)

	var floor struct {
		FloorID string `json:"floor_id"`
	}
	if err := planting.Call(t.Context(), "config/floor_registry/create", []any{map[string]any{"name": "Tools Suite Floor", "level": 1}}, &floor); err != nil {
		t.Fatal(err)
	}
	after := ktenv.CleanupContext(t)
	t.Cleanup(func() {
		_ = planting.Call(after, "config/floor_registry/delete", []any{map[string]any{"floor_id": floor.FloorID}}, nil)
	})

	areas := everyRow(t, "area_list", "areas", nil)
	var found map[string]any
	for _, a := range areas {
		if a["name"] == "Tools Suite Room" {
			found = a
		}
	}
	if found == nil || acctest.NumOr0(found["devices"]) != 1 || acctest.NumOr0(found["entities"]) != 1 || found["floor"] != nil {
		t.Fatalf("the room is listed as %v among %d areas", found, len(areas))
	}

	if err := planting.Call(t.Context(), "config/area_registry/update", []any{map[string]any{"area_id": found["area_id"], "floor_id": floor.FloorID}}, nil); err != nil {
		t.Fatal(err)
	}
	for _, a := range everyRow(t, "area_list", "areas", nil) {
		if a["name"] == "Tools Suite Room" && (a["floor"] != "Tools Suite Floor" || acctest.NumOr0(a["level"]) != 1) {
			t.Errorf("the room on a floor is listed as %v", a)
		}
	}
}

func TestRepairsAndTheLogAreListed(t *testing.T) {
	repairs := everyRow(t, "repair_list", "repairs", map[string]any{"domain": "kitchen_sink"})
	byID := map[string]map[string]any{}
	for _, r := range repairs {
		byID[acctest.Str(r["issue_id"])] = r
	}
	if fluid := byID["out_of_blinker_fluid"]; fluid == nil || fluid["severity"] != "critical" || !acctest.IsBool(fluid["fixable"], true) || repairs[0]["severity"] != "critical" {
		t.Errorf("the kitchen_sink repairs are listed as %v", repairs)
	}
	if tea := byID["cold_tea"]; tea == nil || tea["severity"] != "warning" {
		t.Errorf("the cold_tea repair is listed as %v", tea)
	}

	// whatever the log holds, every line of it says where it came from and when
	for _, line := range everyRow(t, "log_list", "lines", nil) {
		if acctest.Str(line["name"]) == "" || acctest.Str(line["level"]) == "" || acctest.Str(line["last"]) == "" || acctest.NumOr0(line["count"]) < 1 {
			t.Errorf("a log line with no name, level, time or count: %v", line)
		}
	}
	if none := everyRow(t, "log_list", "lines", map[string]any{"query": "no log line says this at all"}); len(none) != 0 {
		t.Errorf("lines matching nothing: %v", none)
	}
}

// The web server's settings are read: which it runs on, and the port Home Assistant answers on with nothing set, 8123 on its own and 80 under
// the Supervisor.
func TestTheWebServersSettingsAreRead(t *testing.T) {
	got := call(t, "server_http", nil)
	if acctest.Str(got["active"]) == "" {
		t.Errorf("the web server runs on %v", got["active"])
	}
	port := 8123
	if testenv.App() != "" {
		port = 80
	}
	settings, ok := got["default"].(map[string]any)
	if !ok || acctest.Num(t, settings["port"], "port") != port {
		t.Errorf("with nothing set the web server is said to be %v", got["default"])
	}
}
