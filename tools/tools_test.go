package tools

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
)

// Every tool belongs to exactly one toolset, every toolset names only real tools and has its place in the order a listing shows them.
// TestCheckSchemas builds every tool whole, as its first call does, so a schema that only building faults fails here and not on a caller.
func TestCheckSchemas(t *testing.T) {
	t.Parallel()

	if err := described(Options{}).CheckSchemas(); err != nil {
		t.Fatal(err)
	}
}

func TestEveryToolIsInExactlyOneToolset(t *testing.T) {
	t.Parallel()

	all := register(t, everything)
	seen := map[string]string{}
	for set, members := range Toolsets {
		if !slices.Contains(ToolsetOrder, set) {
			t.Errorf("toolset %s has no place in ToolsetOrder, so a listing leaves its tools out", set)
		}
		for _, m := range members {
			if !slices.Contains(all, m) {
				t.Errorf("toolset %s names %s, which is not a tool", set, m)
			}
			if prev, dup := seen[m]; dup {
				t.Errorf("%s is in both %s and %s", m, prev, set)
			}
			seen[m] = set
		}
	}
	for _, name := range all {
		if seen[name] == "" {
			t.Errorf("%s belongs to no toolset", name)
		}
	}
	for _, name := range EssentialTools {
		if !slices.Contains(all, name) {
			t.Errorf("the essential preset names %s, which is not a tool", name)
		}
	}

	// a set asked for on its own brings core with it, and a family is every tool with that prefix
	got := register(t, Options{Toolsets: []string{"audit"}})
	if !slices.Contains(got, "server_info") || !slices.Contains(got, "audit_all") {
		t.Errorf("the audit set registers %v, want its tools and core's", got)
	}
	if got = register(t, Options{Toolsets: []string{"device"}}); !slices.Contains(got, "device_get") || slices.Contains(got, "audit_all") {
		t.Errorf("the device family registers %v, want its tools and core's", got)
	}
	if got = register(t, Options{Toolsets: []string{"audit"}, Deny: []string{"audit_b*"}}); slices.Contains(got, "audit_batteries") || !slices.Contains(got, "audit_all") {
		t.Errorf("audit without audit_b* registers %v", got)
	}
	if got = register(t, Options{Allow: []string{"essential"}}); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(EssentialTools))) {
		t.Errorf("the essential preset on its own registers %v", got)
	}

	// running actions and restoring backups come only when asked for by name: the set, the family, or the tool itself
	for tool, named := range askedByName {
		for _, opts := range []Options{{}, {Toolsets: []string{mcpregistry.All}}, {Allow: []string{"service_list", "backup_list"}}} {
			opts.EnableWrite, opts.EnableDelete = true, true
			if got = register(t, opts); slices.Contains(got, tool) {
				t.Errorf("%+v registers %s", opts, tool)
			}
		}
		for _, opts := range []Options{{Toolsets: []string{"all," + named[0]}}, {Toolsets: []string{named[1]}}, {Allow: []string{tool}}, {Toolsets: []string{"core"}, Allow: []string{"*_" + strings.SplitN(tool, "_", 2)[1]}}} {
			opts.EnableWrite, opts.EnableDelete = true, true
			if got = register(t, opts); !slices.Contains(got, tool) {
				t.Errorf("%+v leaves out %s", opts, tool)
			}
		}
	}
	if got = register(t, Options{Toolsets: []string{mcpregistry.All}}); !slices.Contains(got, "service_list") || !slices.Contains(got, "backup_list") {
		t.Error("all leaves out service_list or backup_list, which only read")
	}
	if got = register(t, Options{Toolsets: []string{actionsSet}}); slices.Contains(got, "service_call") {
		t.Error("the actions set registers service_call without writes")
	}
	if got = register(t, Options{Toolsets: []string{backupsSet}, EnableWrite: true}); slices.Contains(got, "backup_restore") || !slices.Contains(got, "backup_create") {
		t.Errorf("the backups set with writes and no deletes registers %v", got)
	}

	if _, err := Describe(Options{Toolsets: []string{"nope"}}); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("a toolset that is not there: %v", err)
	}
}

// A session gets only tools that read until it is told it may do more, and a delete is refused without the change it is.
func TestASessionReadsUntilItIsToldItMayChange(t *testing.T) {
	t.Parallel()

	described, err := Describe(Options{Toolsets: []string{mcpregistry.All}})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range described {
		if d.Kind != "read" {
			t.Errorf("%s is a %s tool, registered with nothing enabled", d.Name, d.Kind)
		}
	}

	if _, err := Describe(Options{EnableDelete: true}); err == nil || !strings.Contains(err.Error(), "--enable-delete needs --enable-write") {
		t.Errorf("deletes enabled without writes: %v", err)
	}

	// every tool that changes something says how in its hints, and no hint is for a tool that is not there or only reads
	all, err := Describe(everything)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, d := range all {
		kinds[d.Name] = d.Kind
		if _, hinted := toolHints[d.Name]; d.Kind == "write" && !hinted {
			t.Errorf("the write tool %s has no hints", d.Name)
		}
	}
	for name := range toolHints {
		if kinds[name] != "write" && kinds[name] != "delete" {
			t.Errorf("there are hints for %s, which is no write or delete tool", name)
		}
	}
}

// named matches a tool's name where a description points at one.
var named = regexp.MustCompile(`\b[a-z]+(?:_[a-z]+)+\b`)

// A description says enough to choose the tool by, and names only tools that load with it: its own set's, or core's.
func TestEveryDescriptionStandsOnItsOwn(t *testing.T) {
	t.Parallel()

	all, err := Describe(Options{Toolsets: []string{mcpregistry.All}, EnableWrite: true, EnableDelete: true})
	if err != nil {
		t.Fatal(err)
	}
	set := map[string]string{}
	for _, d := range all {
		set[d.Name] = d.Toolset
	}

	for _, d := range all {
		if len(d.Description) < 60 || !strings.HasSuffix(d.Description, ".") {
			t.Errorf("%s is described in too few words, or does not end its sentence: %q", d.Name, d.Description)
		}
		for _, other := range named.FindAllString(d.Description, -1) {
			if at, isTool := set[other]; isTool && other != d.Name && at != d.Toolset && at != mcpregistry.Core {
				t.Errorf("%s (in %s) points at %s, which is in %s and may not be loaded with it", d.Name, d.Toolset, other, at)
			}
		}
	}
}

// Every name the answers' cleaning is told of is one some tool answers with, so a renamed field cannot leave a stale one behind.
func TestEveryAnswerNameTheCleaningIsToldOfIsOneAToolAnswers(t *testing.T) {
	t.Parallel()

	r := described(everything)
	if unused := r.LeaveAsIsUnused(); len(unused) > 0 {
		t.Errorf("handles names fields no tool answers with: %v", unused)
	}
	if unused := r.BlankAddressesUnused(); len(unused) > 0 {
		t.Errorf("serverSaid names fields no tool answers with: %v", unused)
	}
}

func TestServerInfoNotesAUserWhoIsRefusedMostThings(t *testing.T) {
	t.Parallel()

	home := lived(t)
	got := session(t, home).Call(t, "server_info", nil)
	if got["user"] != "Reader" || !acctest.IsBool(got["admin"], false) || !strings.Contains(acctest.Str(got["note"]), "not an administrator") || acctest.NumOr0(got["components"]) != 2 {
		t.Errorf("server_info: %v", got)
	}

	// nothing of where the home is reaches an answer, whatever Home Assistant says of it
	home.Answer("get_config", map[string]any{"version": "2099.1.0", "state": "STARTING", "latitude": 49.25, "longitude": -123.1})
	got = session(t, home).Call(t, "server_info", nil)
	if said, _ := json.Marshal(got); strings.Contains(string(said), "49.25") || strings.Contains(string(said), "123.1") {
		t.Errorf("server_info says where the home is: %s", said)
	}
	if !strings.Contains(acctest.Str(got["note"]), "STARTING") {
		t.Errorf("a Home Assistant still starting is noted as %v", got["note"])
	}

	home.Refuse("get_config", "unauthorized", "Unauthorized")
	if said := session(t, home).CallErr(t, "server_info", nil); !strings.Contains(said, "would not describe itself") {
		t.Errorf("a refused server_info: %s", said)
	}
}

func TestTheListsJoinWhatHomeAssistantKeepsApart(t *testing.T) {
	t.Parallel()

	s := session(t, lived(t))

	integrations := acctest.Rows(t, s.Call(t, "integration_list", nil)["integrations"], "integrations")
	if len(integrations) != 4 || integrations[0]["domain"] != "hue" || integrations[2]["domain"] != "mqtt" || acctest.NumOr0(integrations[2]["devices"]) != 3 || acctest.NumOr0(integrations[2]["entities"]) != 6 || integrations[0]["reason"] != "bridge unreachable" {
		t.Errorf("integration_list: %v", integrations)
	}

	devices := acctest.Rows(t, s.Call(t, "device_list", map[string]any{"area": "kitchen"})["devices"], "devices")
	if len(devices) != 1 || devices[0]["name"] != "Kettle Plug" || devices[0]["integration"] != "mqtt" || devices[0]["area"] != "Kitchen" || acctest.NumOr0(devices[0]["entities"]) != 1 {
		t.Errorf("device_list in the kitchen: %v", devices)
	}
	if nowhere := acctest.Rows(t, s.Call(t, "device_list", map[string]any{"area": "none", "manufacturer": "acme"})["devices"], "devices"); len(nowhere) != 1 || nowhere[0]["id"] != "d-door" {
		t.Errorf("Acme's devices in no area: %v", nowhere)
	}

	page := s.Call(t, "device_list", map[string]any{"limit": 3, "offset": 0})
	if acctest.NumOr0(page["total"]) != 4 || acctest.NumOr0(page["next_offset"]) != 3 || len(acctest.Rows(t, page["devices"], "devices")) != 3 {
		t.Errorf("the first page of three devices of four: %v", page)
	}

	door := s.Call(t, "device_get", map[string]any{"device": "door sensor"})
	if rows := acctest.Rows(t, door["entity_rows"], "entity_rows"); len(rows) != 3 || rows[0]["entity_id"] != "binary_sensor.door" || rows[0]["state"] != "unavailable" {
		t.Errorf("device_get door sensor: %v", door)
	}

	entities := acctest.Rows(t, s.Call(t, "entity_list", map[string]any{"area": "Kitchen"})["entities"], "entities")
	if len(entities) != 1 || entities[0]["entity_id"] != "switch.kettle" || entities[0]["name"] != "Kettle Plug Kettle" || entities[0]["device"] != "Kettle Plug" {
		t.Errorf("entity_list in the kitchen: %v", entities)
	}
	if disabled := acctest.Rows(t, s.Call(t, "entity_list", map[string]any{"disabled": true})["entities"], "entities"); len(disabled) != 1 || disabled[0]["entity_id"] != "sensor.spare_power" || disabled[0]["state"] != nil {
		t.Errorf("the disabled entities: %v", disabled)
	}
	if all := s.Call(t, "entity_list", nil); acctest.NumOr0(all["total"]) != 8 {
		t.Errorf("entities with a record or a state: %v of 8", all["total"])
	}

	kettle := s.Call(t, "entity_get", map[string]any{"entity_id": "switch.kettle"})
	if !acctest.IsBool(kettle["registered"], true) || kettle["unique_id"] != "u1" || len(acctest.Strs(t, kettle["aliases"], "aliases")) != 1 || kettle["area"] != "Kitchen" {
		t.Errorf("entity_get switch.kettle: %v", kettle)
	}
	// a date is said to the second in UTC, and left out when there is none
	if kettle["changed"] != "2026-12-01T10:00:00Z" {
		t.Errorf("the kettle last changed at %v, want 2026-12-01T10:00:00Z", kettle["changed"])
	}
	if sun := s.Call(t, "entity_get", map[string]any{"entity_id": "sun.sun"}); !acctest.IsBool(sun["registered"], false) || sun["state"] != "above_horizon" || sun["changed"] != nil {
		t.Errorf("entity_get sun.sun: %v", sun)
	}

	areas := acctest.Rows(t, s.Call(t, "area_list", nil)["areas"], "areas")
	// a floor with no level says none, where the ground floor says 0
	if len(areas) != 2 || areas[0]["name"] != "Attic" || areas[0]["floor"] != "Loft" || areas[0]["level"] != nil || areas[1]["floor"] != "Ground" || areas[1]["level"] != float64(0) || acctest.NumOr0(areas[1]["devices"]) != 1 || acctest.NumOr0(areas[1]["entities"]) != 1 {
		t.Errorf("area_list: %v", areas)
	}
}

func TestRepairsAndTheLogAreListedTheGravestAndLatestFirst(t *testing.T) {
	t.Parallel()

	s := session(t, lived(t))

	repairs := acctest.Rows(t, s.Call(t, "repair_list", nil)["repairs"], "repairs")
	if len(repairs) != 2 || repairs[0]["issue_id"] != "no_disk" || repairs[0]["about"] != "recorder" || repairs[1]["breaks_in"] != "2027.6.0" {
		t.Errorf("repair_list: %v", repairs)
	}
	if names := acctest.Object(t, repairs[1]["names"], "names"); len(names) != 2 || names["platform"] != "sensor" || names["line"] != "12" {
		t.Errorf("a repair names %v, want its platform and line", names)
	}
	if _, named := repairs[0]["names"]; named {
		t.Errorf("a repair that names nothing was given names: %v", repairs[0])
	}
	if with := acctest.Rows(t, s.Call(t, "repair_list", map[string]any{"ignored": true})["repairs"], "repairs"); len(with) != 3 {
		t.Errorf("repair_list with the ignored ones: %v", with)
	}

	lines := acctest.Rows(t, s.Call(t, "log_list", nil)["lines"], "lines")
	if len(lines) != 2 || lines[0]["level"] != "ERROR" || lines[0]["source"] != "components/hue/bridge.py:91" || lines[0]["first"] != "2026-12-09T00:00:00Z" {
		t.Errorf("log_list: %v", lines)
	}
	// a line that quotes an address loses the sign-in and the key on it
	if message := acctest.Str(lines[0]["message"]); strings.Contains(message, "secret") || strings.Contains(message, "abc") || !strings.Contains(message, "10.0.0.5") {
		t.Errorf("a logged address is given as %q", message)
	}
	if only := acctest.Rows(t, s.Call(t, "log_list", map[string]any{"level": "warning", "query": "MQTT"})["lines"], "lines"); len(only) != 1 {
		t.Errorf("log_list filtered: %v", only)
	}
}

// found is an audit's findings as check and id, in the order given.
func found(t *testing.T, s *acctest.Suite, audit string, args map[string]any) []string {
	t.Helper()

	rows := acctest.Rows(t, s.Call(t, audit, args)["findings"], "findings")
	out := make([]string, 0, len(rows))
	for _, f := range rows {
		out = append(out, acctest.Str(f["severity"])+" "+acctest.Str(f["check"])+" "+acctest.Str(f["id"]))
	}

	return out
}

// A service, as a hub or a bridge, has no entities of its own, so one of an integration that is there is not called left behind, working
// or not; a device that is not a service still is.
func TestAServiceWithNoEntitiesIsNotLeftBehind(t *testing.T) {
	t.Parallel()

	home := lived(t)
	home.Answer("config/device_registry/list", []map[string]any{
		{"id": "d-broker", "name": "Broker", "entry_type": "service", "area_id": "kitchen", "primary_config_entry": "e-mqtt", "config_entries": []string{"e-mqtt"}},
		{"id": "d-bridge", "name": "Bridge", "entry_type": "service", "area_id": "kitchen", "primary_config_entry": "e-hue", "config_entries": []string{"e-hue"}},
		{"id": "d-gone", "name": "Old Bulb", "area_id": "kitchen", "primary_config_entry": "e-mqtt", "config_entries": []string{"e-mqtt"}},
	})
	if got := found(t, session(t, home), "audit_devices", nil); !slices.Equal(got, []string{"notice no_entities d-gone"}) {
		t.Errorf("audit_devices found %v, want only the old bulb", got)
	}
}

func TestTheAuditsFindWhatIsWrongAndOnlyThat(t *testing.T) {
	t.Parallel()

	s := session(t, lived(t))

	for audit, want := range map[string][]string{
		"audit_integrations": {"critical failed e-bad", "warning retrying e-hue", "notice disabled e-old"},
		"audit_repairs":      {"critical repair no_disk", "notice repair old_yaml"},
		"audit_entities":     {"warning unavailable binary_sensor.door", "notice no_state sensor.left_behind", "notice unknown button.identify"},
		"audit_devices":      {"notice disabled d-off", "notice no_area d-door", "notice no_area d-gone", "notice no_entities d-gone"},
		"audit_batteries":    {"critical low sensor.door_battery", "warning low binary_sensor.door_battery_low"},
	} {
		if got := found(t, s, audit, nil); !slices.Equal(got, want) {
			t.Errorf("%s found\n  %v\nwant\n  %v", audit, got, want)
		}
	}

	// a repair's finding says what the repair is about, so one of several the same can be told apart
	for _, finding := range acctest.Rows(t, s.Call(t, "audit_repairs", nil)["findings"], "findings") {
		if detail := acctest.Str(finding["detail"]); finding["id"] == "old_yaml" && !strings.Contains(detail, `, about line "12", platform "sensor"`) {
			t.Errorf("the finding for a repair does not say what it is about: %q", detail)
		}
	}

	// a battery at 4 percent is not under 3
	if got := found(t, s, "audit_batteries", map[string]any{"battery_below": 3}); !slices.Equal(got, []string{"warning low binary_sensor.door_battery_low"}) {
		t.Errorf("audit_batteries under 3%%: %v", got)
	}

	all := s.Call(t, "audit_all", nil)
	by := acctest.Object(t, all["by_audit"], "by_audit")
	if acctest.NumOr0(all["total"]) != 14 || acctest.NumOr0(by["audit_devices"]) != 4 || acctest.NumOr0(acctest.Object(t, all["by_check"], "by_check")["low"]) != 2 {
		t.Errorf("audit_all: total %v, by audit %v", all["total"], by)
	}
	first := acctest.Rows(t, all["findings"], "findings")[0]
	if first["severity"] != "critical" || acctest.Str(first["audit"]) == "" {
		t.Errorf("audit_all's first finding: %v", first)
	}
}

func TestTheAuditsGiveWhatHasOneCauseAsOneFinding(t *testing.T) {
	t.Parallel()

	s := session(t, troubled(t))

	for audit, want := range map[string][]string{
		"audit_integrations": {"critical failed e-bad", "warning retrying e-zw", "notice disabled e-old"},
		"audit_devices":      {"warning unreachable e-bad", "warning unreachable d-lamp", "notice disabled e-old", "notice no_area d-blank", "notice no_area d-cloud", "notice no_area d-lamp"},
		"audit_entities":     {"warning unavailable e-bad", "warning unavailable d-lamp"},
		"audit_names":        {"notice no_name d-blank", "notice no_name e-blank", "notice spaces d-cloud", "notice spaces garage", "notice spaces sensor.spacey"},
	} {
		if got := found(t, s, audit, nil); !slices.Equal(got, want) {
			t.Errorf("%s found\n  %v\nwant\n  %v", audit, got, want)
		}
	}

	// a finding for many says how many, and where to look
	entities := acctest.Rows(t, s.Call(t, "audit_entities", nil)["findings"], "findings")
	if f := entities[0]; acctest.NumOr0(f["count"]) != 2 || f["kind"] != "integration" || !strings.Contains(acctest.Str(f["detail"]), "2 entities from the tuya integration \"Cloud\" are unavailable because it failed to set up") {
		t.Errorf("the entities of the integration that failed are found as %v", f)
	}
	if f := entities[1]; acctest.NumOr0(f["count"]) != 2 || f["kind"] != "device" || !strings.Contains(acctest.Str(f["detail"]), "every one of the 2 enabled entities of the device \"Lamp\"") {
		t.Errorf("the entities of the lamp that cannot be reached are found as %v", f)
	}

	// the integration's own finding says what does not work because of it, and a reason of None is no reason
	for _, f := range acctest.Rows(t, s.Call(t, "audit_integrations", nil)["findings"], "findings") {
		detail := acctest.Str(f["detail"])
		switch f["id"] {
		case "e-bad":
			if !strings.Contains(detail, ": token expired;") || !strings.Contains(detail, "until then, its 1 device and 2 entities are unavailable") {
				t.Errorf("the integration that failed is found as %q", detail)
			}
		case "e-zw":
			if strings.Contains(detail, "None") || !strings.Contains(detail, "keeps trying; what it talks to") {
				t.Errorf("the integration with no reason is found as %q", detail)
			}
		case "e-old":
			if !strings.Contains(detail, "so its 1 device and 1 entity are not there") {
				t.Errorf("the disabled integration is found as %q", detail)
			}
		}
	}
	for _, row := range acctest.Rows(t, s.Call(t, "integration_list", map[string]any{"domain": "zwave_js"})["integrations"], "integrations") {
		if _, said := row["reason"]; said {
			t.Errorf("integration_list gives a reason of None as %v", row["reason"])
		}
	}

	// audit_all gives each cause once: the integration and the lamp, and not again for what they stand for
	all := s.Call(t, "audit_all", nil)
	by := acctest.Object(t, all["by_audit"], "by_audit")
	if acctest.NumOr0(by["audit_integrations"]) != 3 || acctest.NumOr0(by["audit_devices"]) != 4 || acctest.NumOr0(by["audit_entities"]) != 0 || acctest.NumOr0(by["audit_names"]) != 5 {
		t.Errorf("audit_all counts %v", by)
	}
	for _, f := range acctest.Rows(t, all["findings"], "findings") {
		if _, grouped := f["count"]; grouped {
			t.Errorf("audit_all gives what another of its findings says the cause of: %v", f)
		}
	}

	// the names say what is wrong with them, and who gave them
	for _, f := range acctest.Rows(t, s.Call(t, "audit_names", nil)["findings"], "findings") {
		detail := acctest.Str(f["detail"])
		if want := map[string]string{"d-blank": "a device from mqtt (mac aa:bb:cc:dd:ee:ff) has no name", "d-cloud": `" Cloud Hub" of a device starts with a space; it came that way from tuya`, "garage": `"Garage " of an area ends with a space`, "sensor.spacey": `"Signal  Strength" of sensor.spacey has two spaces together`}[acctest.Str(f["id"])]; !strings.Contains(detail, want) {
			t.Errorf("%s is found as %q, want it to say %q", f["id"], detail, want)
		}
	}

	if aliases := s.Call(t, "entity_get", map[string]any{"entity_id": "light.lamp"})["aliases"]; fmt.Sprint(aliases) != "[Lamp reading light]" {
		t.Errorf("entity_get gives the aliases as %v, want the entity's own name for the one with no text", aliases)
	}
}

func TestAHomeAssistantThatRefusesIsAnErrorThatSaysWhatWasBeingRead(t *testing.T) {
	t.Parallel()

	for command, want := range map[string]string{"config_entries/get": "reading the integrations", "config/device_registry/list": "reading the devices", "config/entity_registry/list": "reading the entities", "config/area_registry/list": "reading the areas", "config/floor_registry/list": "reading the floors", "get_states": "reading the states"} {
		home := lived(t)
		home.Refuse(command, "unauthorized", "Unauthorized")

		if said := session(t, home).CallErr(t, "audit_all", nil); !strings.Contains(said, want) || !strings.Contains(said, "Unauthorized") {
			t.Errorf("%s refused: %s", command, said)
		}
	}

	home := lived(t)
	home.Refuse("repairs/list_issues", "unauthorized", "Unauthorized")
	home.Refuse("system_log/list", "unauthorized", "Unauthorized")
	s := session(t, home)
	for tool, want := range map[string]string{"repair_list": "reading the repairs", "audit_repairs": "reading the repairs", "audit_all": "audit_repairs", "log_list": "reading the log"} {
		if said := s.CallErr(t, tool, nil); !strings.Contains(said, want) {
			t.Errorf("%s with its command refused: %s", tool, said)
		}
	}

	for tool, args := range map[string]map[string]any{"device_get": {"device": "nothing"}, "entity_get": {"entity_id": "light.nothing"}} {
		if said := session(t, lived(t)).CallErr(t, tool, args); !strings.Contains(said, "_list finds one") {
			t.Errorf("%s for what is not there: %s", tool, said)
		}
	}
}

func TestUpdatesWaitingAndAutomationsThatDoNotRunAreFound(t *testing.T) {
	t.Parallel()

	home := lived(t)
	home.Answer("get_states", []map[string]any{
		{"entity_id": "update.kettle_firmware", "state": "on", "attributes": map[string]any{"title": "Kettle Firmware", "installed_version": "1.0", "latest_version": "1.2", "in_progress": false, "release_url": "https://example.com/notes?key=abc"}},
		{"entity_id": "update.door_firmware", "state": "on", "attributes": map[string]any{"installed_version": "3", "latest_version": "4", "in_progress": true}},
		{"entity_id": "update.hub_firmware", "state": "off", "attributes": map[string]any{"installed_version": "9", "latest_version": "9"}},
		{"entity_id": "automation.morning", "state": "on", "attributes": map[string]any{"friendly_name": "Morning", "last_triggered": "2026-12-01T07:00:00+00:00"}},
		{"entity_id": "automation.never", "state": "on", "attributes": map[string]any{"friendly_name": "Never", "last_triggered": nil}},
		{"entity_id": "automation.paused", "state": "off", "attributes": map[string]any{"friendly_name": "Paused", "last_triggered": "2026-12-01T07:00:00+00:00"}},
		{"entity_id": "automation.typo", "state": "unavailable", "attributes": map[string]any{"friendly_name": "Typo"}},
		{"entity_id": "script.morning", "state": "off", "attributes": map[string]any{}},
	})
	s := session(t, home)

	for audit, want := range map[string][]string{
		"audit_updates":     {"notice waiting update.door_firmware", "notice waiting update.kettle_firmware"},
		"audit_automations": {"warning broken automation.typo", "notice never_ran automation.never", "notice off automation.paused"},
	} {
		if got := found(t, s, audit, nil); !slices.Equal(got, want) {
			t.Errorf("%s found\n  %v\nwant\n  %v", audit, got, want)
		}
	}

	updates := s.Call(t, "audit_updates", nil)
	rows := acctest.Rows(t, updates["findings"], "findings")
	if acctest.NumOr0(updates["checked"]) != 3 || !strings.Contains(acctest.Str(rows[0]["detail"]), "3 is installed and 4 is out; it is being installed now") || !strings.Contains(acctest.Str(rows[1]["detail"]), "an update of Kettle Firmware is waiting: 1.0 is installed and 1.2 is out") {
		t.Errorf("audit_updates checked %v and said %v", updates["checked"], rows)
	}
	// the address of the release notes is entity_get's to give, as an audit's sentence has every address blanked
	if strings.Contains(acctest.Str(rows[1]["detail"]), "example.com") {
		t.Errorf("an update's finding quotes an address: %v", rows[1]["detail"])
	}

	if got := s.Call(t, "audit_automations", nil); acctest.NumOr0(got["checked"]) != 4 {
		t.Errorf("audit_automations checked %v, want the four automations and no script", got["checked"])
	}
}

func TestBackupsThatAreMissingOldOrFailingAreFound(t *testing.T) {
	t.Parallel()

	backup := func(id string, age time.Duration, failed ...string) map[string]any {
		return map[string]any{"backup_id": id, "name": "Backup " + id, "date": time.Now().Add(-age).Format(time.RFC3339), "failed_agent_ids": failed, "failed_addons": []string{}, "failed_folders": []string{}}
	}
	day := 24 * time.Hour

	for name, c := range map[string]struct {
		info map[string]any
		args map[string]any
		want []string
	}{
		"none, and nothing scheduled": {
			info: map[string]any{"backups": []any{}, "agent_errors": map[string]any{}, "next_automatic_backup": nil},
			want: []string{"warning none backups", "notice not_scheduled backups"},
		},
		"the newest is ten days old": {
			info: map[string]any{"backups": []any{backup("b-older", 30*day), backup("b-old", 10*day)}, "next_automatic_backup": "2026-12-09T05:00:00+00:00"},
			want: []string{"warning old b-old"},
		},
		"ten days old is new enough when asked for a fortnight": {
			info: map[string]any{"backups": []any{backup("b-old", 10*day)}, "next_automatic_backup": "2026-12-09T05:00:00+00:00"},
			args: map[string]any{"backup_older_than": 14},
		},
		"one that did not reach everywhere, and a place that could not be read": {
			info: map[string]any{"backups": []any{backup("b-part", time.Hour, "cloud.cloud")}, "agent_errors": map[string]any{"cloud.cloud": "not logged in"}, "next_automatic_backup": "2026-12-09T05:00:00+00:00"},
			want: []string{"warning incomplete b-part", "warning location_failed cloud.cloud"},
		},
		"the last automatic one did not complete": {
			info: map[string]any{"backups": []any{backup("b-new", time.Hour)}, "next_automatic_backup": "2026-12-09T05:00:00+00:00", "last_attempted_automatic_backup": "2026-12-08T05:00:00.000000+00:00", "last_completed_automatic_backup": "2026-12-07T05:00:09.000000+00:00"},
			want: []string{"warning last_failed backups"},
		},
		"no automatic one ever completed": {
			info: map[string]any{"backups": []any{backup("b-new", time.Hour)}, "next_automatic_backup": "2026-12-09T05:00:00+00:00", "last_attempted_automatic_backup": "2026-12-08T05:00:00.000000+00:00", "last_completed_automatic_backup": nil},
			want: []string{"warning last_failed backups"},
		},
	} {
		home := lived(t)
		home.Answer("backup/info", c.info)

		if got := found(t, session(t, home), "audit_backups", c.args); !slices.Equal(got, c.want) {
			t.Errorf("%s: found\n  %v\nwant\n  %v", name, got, c.want)
		}
	}

	// a Home Assistant that runs no backup integration is one finding, and no error to stop audit_all on
	home := lived(t)
	home.Refuse("backup/info", "unknown_command", "Unknown command.")
	s := session(t, home)
	if got := found(t, s, "audit_backups", nil); !slices.Equal(got, []string{"notice not_set_up backups"}) {
		t.Errorf("with no backup integration: %v", got)
	}
	if by := acctest.Object(t, s.Call(t, "audit_all", nil)["by_audit"], "by_audit"); acctest.NumOr0(by["audit_backups"]) != 1 {
		t.Errorf("audit_all with no backup integration counts %v", by)
	}

	// any other refusal is an error that says what was being read
	home = lived(t)
	home.Refuse("backup/info", "unauthorized", "Unauthorized")
	if said := session(t, home).CallErr(t, "audit_backups", nil); !strings.Contains(said, "reading the backups") {
		t.Errorf("with the backups refused: %s", said)
	}
}

func TestOneMomentIsBeforeAnotherOnlyWhenBothCanBeRead(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"2026-12-08T05:00:00.000000+00:00", "2026-12-08T05:00:09.000000+00:00", true},
		{"2026-12-08T05:00:09+00:00", "2026-12-08T05:00:00+00:00", false},
		// the same moment said in two zones
		{"2026-12-08T05:00:00+00:00", "2026-12-08T06:00:00+01:00", false},
		{"2026-12-08T05:00:00+00:00", "", false},
		{"yesterday", "2026-12-08T05:00:00+00:00", false},
	} {
		if got := before(c.a, c.b); got != c.want {
			t.Errorf("before(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
