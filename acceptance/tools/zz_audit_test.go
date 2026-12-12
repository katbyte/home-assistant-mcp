//go:build acceptance

package tools_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/tools"
	"github.com/katbyte/pandorest/client"
)

// findings is every finding of an audit, by its check.
func findings(t *testing.T, audit string, args map[string]any) map[string][]map[string]any {
	t.Helper()

	by := map[string][]map[string]any{}
	for _, f := range everyRow(t, audit, "findings", args) {
		by[acctest.Str(f["check"])] = append(by[acctest.Str(f["check"])], f)
	}

	return by
}

func TestAuditRepairsRatesWhatHomeAssistantRaised(t *testing.T) {
	found := findings(t, "audit_repairs", nil)["repair"]
	rated := map[string]string{}
	for _, f := range found {
		rated[acctest.Str(f["id"])] = acctest.Str(f["severity"])
	}

	for issue, want := range map[string]string{"out_of_blinker_fluid": "critical", "bad_psu": "critical", "cold_tea": "notice", "transmogrifier_deprecated": "notice"} {
		if rated[issue] != want {
			t.Errorf("the repair %s is rated %q, want %q", issue, rated[issue], want)
		}
	}
	if len(found) == 0 || found[0]["severity"] != "critical" || !strings.Contains(acctest.Str(found[0]["detail"]), "kitchen_sink raised the repair") {
		t.Errorf("the gravest repair is not first: %v", found)
	}
}

func TestAuditEntitiesFindsWhatIsNotReporting(t *testing.T) {
	got := call(t, "audit_entities", map[string]any{"limit": 1000})

	states, err := ha.Core.GetStates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{}
	for _, s := range states.Answer {
		if s.State == "unavailable" || s.State == "unknown" {
			want[s.State]++
		}
	}

	// a finding that stands for several entities counts them all
	stood := map[string]int{}
	for _, f := range acctest.Rows(t, got["findings"], "findings") {
		stood[acctest.Str(f["check"])] += max(acctest.NumOr0(f["count"]), 1)
	}
	if stood["unavailable"] != want["unavailable"] || stood["unknown"] != want["unknown"] {
		t.Errorf("found %v, and Home Assistant has %v", stood, want)
	}
	if acctest.Num(t, got["checked"], "checked") < len(states.Answer) {
		t.Errorf("checked %v entities of at least %d", got["checked"], len(states.Answer))
	}
}

func TestAuditDevicesFindsWhatIsInNoArea(t *testing.T) {
	_, device := room(t)

	found := findings(t, "audit_devices", nil)
	if len(found["no_area"]) == 0 {
		t.Fatal("no device found in no area, on a Home Assistant whose pretend devices are in none")
	}
	for _, f := range found["no_area"] {
		if f["id"] == device {
			t.Errorf("the device put in a room is reported as in no area: %v", f)
		}
		if f["severity"] != "notice" || f["kind"] != "device" {
			t.Errorf("a device in no area is reported as %v", f)
		}
	}
}

func TestAuditBatteriesTakesItsThreshold(t *testing.T) {
	states, err := ha.Core.GetStates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	levels := map[string]float64{}
	for _, s := range states.Answer {
		if level, err := strconv.ParseFloat(s.State, 64); err == nil && s.Attributes["device_class"] == "battery" && s.Attributes["unit_of_measurement"] == "%" {
			levels[string(s.EntityId)] = level
		}
	}
	if len(levels) == 0 {
		t.Fatal("the Home Assistant has no battery measured in percent: was it started by .scripts/testenv.sh?")
	}

	// under 101 percent is every battery there is
	every := findings(t, "audit_batteries", map[string]any{"battery_below": 101})["low"]
	seen := map[string]bool{}
	for _, f := range every {
		seen[acctest.Str(f["id"])] = true
	}
	for id := range levels {
		if !seen[id] {
			t.Errorf("the battery %s at %v%% is not found under 101%%", id, levels[id])
		}
	}

	// and by default only the ones under 20
	for _, f := range findings(t, "audit_batteries", nil)["low"] {
		if level, measured := levels[acctest.Str(f["id"])]; measured && level >= 20 {
			t.Errorf("a battery at %v%% is reported low: %v", level, f)
		}
	}
}

func TestAuditIntegrationsLooksAtEveryOne(t *testing.T) {
	got := call(t, "audit_integrations", nil)
	if acctest.Num(t, got["checked"], "checked") < 5 {
		t.Errorf("checked %v integrations", got["checked"])
	}
	for _, f := range acctest.Rows(t, got["findings"], "findings") {
		if f["check"] == "failed" {
			t.Errorf("an integration reported as failed on a Home Assistant where none has: %v", f)
		}
	}
}

func TestAuditAllRunsEveryAudit(t *testing.T) {
	got := call(t, "audit_all", map[string]any{"limit": 1000})
	by := acctest.Object(t, got["by_audit"], "by_audit")

	for _, name := range tools.Toolsets["audit"] {
		if name == "audit_all" {
			continue
		}
		if _, ran := by[name]; !ran {
			t.Errorf("audit_all did not run %s: %v", name, by)
		}
	}

	rows := acctest.Rows(t, got["findings"], "findings")
	total := 0
	for _, n := range by {
		total += acctest.NumOr0(n)
	}
	if len(rows) != total || total == 0 || rows[0]["severity"] != "critical" || acctest.Str(rows[0]["audit"]) == "" {
		t.Errorf("%d findings listed of %d counted, the first %v", len(rows), total, rows[0])
	}
}

// named is the finding of a check about something of a name or an id, nil when there is none.
func named(found []map[string]any, key, is string) map[string]any {
	for _, f := range found {
		if f[key] == is {
			return f
		}
	}

	return nil
}

func TestAuditDevicesFindsThePlugThatCannotBeReachedUntilItCan(t *testing.T) {
	ctx := t.Context()
	devices := testenv.Pretending(ha)

	found := findings(t, "audit_devices", nil)["unreachable"]
	plug := named(found, "name", testenv.Plug.Name)
	if plug == nil || plug["severity"] != "warning" || plug["kind"] != "device" || !strings.Contains(acctest.Str(plug["detail"]), "every one of the 2 enabled entities") {
		t.Fatalf("the plug that cannot be reached is reported as %v, among %v", plug, found)
	}
	for _, reachable := range []testenv.Device{testenv.Door, testenv.Thermometer} {
		if f := named(found, "name", reachable.Name); f != nil {
			t.Errorf("a device that reports is found unreachable: %v", f)
		}
	}

	// the entities' own audit gives them as one finding about the plug, which audit_all leaves to the devices' audit
	entities := findings(t, "audit_entities", map[string]any{"limit": 1000})["unavailable"]
	if f := named(entities, "id", acctest.Str(plug["id"])); f == nil || f["kind"] != "device" || acctest.NumOr0(f["count"]) != 2 || named(entities, "id", string(testenv.Plug.Entity("relay"))) != nil {
		t.Errorf("the plug's entities are reported as %v, want one finding for both", f)
	}
	for _, f := range everyRow(t, "audit_all", "findings", nil) {
		if f["id"] == plug["id"] && f["check"] != "unreachable" && f["check"] != "no_area" {
			t.Errorf("audit_all reports the plug again: %v", f)
		}
	}

	// back in reach, it is no finding
	t.Cleanup(func() {
		if err := devices.Reach(ktenv.CleanupContext(t), testenv.Plug, false); err != nil {
			t.Errorf("putting the plug back out of reach: %v", err)
		}
	})
	if err := devices.Reach(ctx, testenv.Plug, true); err != nil {
		t.Fatal(err)
	}
	if f := named(findings(t, "audit_devices", nil)["unreachable"], "name", testenv.Plug.Name); f != nil {
		t.Errorf("the plug is still found unreachable once it can be reached: %v", f)
	}
}

func TestAuditNamesFindsStraySpaces(t *testing.T) {
	ctx, after := t.Context(), ktenv.CleanupContext(t)
	_, device := room(t)

	var shed struct {
		AreaID string `json:"area_id"`
	}
	if err := planting.Call(ctx, "config/area_registry/create", []any{map[string]any{"name": "Tools Suite Shed "}}, &shed); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = planting.Call(after, "config/area_registry/delete", []any{map[string]any{"area_id": shed.AreaID}}, nil)
	})

	if err := planting.Call(ctx, "config/device_registry/update", []any{map[string]any{"device_id": device, "name_by_user": " Suite  Lamp"}}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = planting.Call(after, "config/device_registry/update", []any{map[string]any{"device_id": device, "name_by_user": nil}}, nil)
	})

	found := findings(t, "audit_names", nil)["spaces"]
	if f := named(found, "id", shed.AreaID); f == nil || f["kind"] != "area" || !strings.Contains(acctest.Str(f["detail"]), "ends with a space") {
		t.Errorf("the area named with a space at the end is reported as %v, among %v", f, found)
	}
	if f := named(found, "id", device); f == nil || f["kind"] != "device" || !strings.Contains(acctest.Str(f["detail"]), "starts with a space; rename it") {
		t.Errorf("the device renamed with a space at the start is reported as %v, among %v", f, found)
	}
}

func TestAuditBatteriesRatesABatteryByHowLowItIs(t *testing.T) {
	ctx := t.Context()
	devices := testenv.Pretending(ha)
	door, thermometer := string(testenv.Door.Entity("battery")), string(testenv.Thermometer.Entity("battery"))

	low := findings(t, "audit_batteries", nil)["low"]
	if f := named(low, "id", door); f == nil || f["severity"] != "warning" || !strings.Contains(acctest.Str(f["detail"]), "is at 7%, under 20%") {
		t.Errorf("the door sensor's battery at 7%% is reported as %v", f)
	}
	if f := named(low, "id", thermometer); f != nil {
		t.Errorf("the thermometer's battery at 88%% is reported low: %v", f)
	}

	// under 5 is critical
	t.Cleanup(func() {
		if err := devices.Say(ktenv.CleanupContext(t), testenv.Door, "battery", "7"); err != nil {
			t.Errorf("putting the door sensor's battery back: %v", err)
		}
	})
	if err := devices.Say(ctx, testenv.Door, "battery", "3"); err != nil {
		t.Fatal(err)
	}
	if f := named(findings(t, "audit_batteries", nil)["low"], "id", door); f == nil || f["severity"] != "critical" {
		t.Errorf("the door sensor's battery at 3%% is reported as %v, want critical", f)
	}

	// and a higher threshold finds the one that was fine
	if f := named(findings(t, "audit_batteries", map[string]any{"battery_below": 90})["low"], "id", thermometer); f == nil || f["severity"] != "warning" {
		t.Errorf("under 90%%, the thermometer's battery at 88%% is reported as %v", f)
	}
}

func TestThePretendDevicesAreListedAsMQTTs(t *testing.T) {
	got := everyRow(t, "device_list", "devices", map[string]any{"integration": "mqtt"})
	if len(got) != 3 {
		t.Fatalf("%d devices listed for mqtt, want the three the suite announces: %v", len(got), got)
	}
	for _, want := range []testenv.Device{testenv.Door, testenv.Plug, testenv.Thermometer} {
		if d := named(got, "name", want.Name); d == nil || d["manufacturer"] != testenv.Maker || d["model"] != want.Model || acctest.NumOr0(d["entities"]) != len(want.Parts) {
			t.Errorf("%s is listed as %v", want.Name, d)
		}
	}

	one := call(t, "device_get", map[string]any{"device": testenv.Door.Name})
	battery := named(acctest.Rows(t, one["entity_rows"], "entity_rows"), "entity_id", string(testenv.Door.Entity("battery")))
	if one["integration"] != "mqtt" || battery == nil || battery["state"] != "7" {
		t.Errorf("the door sensor is described as %v, its battery as %v", one, battery)
	}
}

func TestAuditUpdatesFindsEveryUpdateThatIsWaiting(t *testing.T) {
	states, err := ha.Core.GetStates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	waiting, all := map[string]string{}, 0
	for _, s := range states.Answer {
		if strings.HasPrefix(string(s.EntityId), "update.") {
			all++
			if s.State == "on" {
				waiting[string(s.EntityId)] = acctest.Str(s.Attributes["installed_version"]) + " is installed and " + acctest.Str(s.Attributes["latest_version"]) + " is out"
			}
		}
	}
	if len(waiting) == 0 || len(waiting) == all {
		t.Fatalf("%d of the pretend home's %d updates are waiting, want some and not all", len(waiting), all)
	}

	got := call(t, "audit_updates", map[string]any{"limit": 1000})
	found := acctest.Rows(t, got["findings"], "findings")
	if len(found) != len(waiting) || acctest.Num(t, got["checked"], "checked") != all {
		t.Errorf("%d updates found waiting of %v checked, and Home Assistant has %d of %d", len(found), got["checked"], len(waiting), all)
	}
	for _, f := range found {
		if versions, is := waiting[acctest.Str(f["id"])]; !is || f["severity"] != "notice" || f["check"] != "waiting" || !strings.Contains(acctest.Str(f["detail"]), versions) {
			t.Errorf("an update reported as %v, want one that is waiting with its versions (%s)", f, versions)
		}
	}
}

func TestAuditAutomationsFindsOneThatNeverRanAndOneTurnedOff(t *testing.T) {
	ctx := t.Context()
	after := ktenv.CleanupContext(t)

	// named anew each run: Home Assistant remembers when an automation of a name last ran, after it is removed too
	key := "suite_tools_never_" + strconv.FormatInt(time.Now().Unix(), 10)
	name, entity := "Suite Tools Never "+strings.TrimPrefix(key, "suite_tools_never_"), "automation."+key
	api, err := env.Web()
	if err != nil {
		t.Fatal(err)
	}

	// an automation waiting for something that never happens, written as the automation editor writes one
	body, err := json.Marshal(map[string]any{"alias": name, "triggers": []any{map[string]any{"trigger": "event", "event_type": "suite_tools_never"}}, "actions": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.Config.PostConfigAutomationConfigByConfigKey(ctx, key, body); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := api.Config.DeleteConfigAutomationConfigByConfigKey(after, key); err != nil {
			t.Errorf("removing the suite's automation: %v", err)
		}
	})

	// found is the finding about the suite's automation once it is the check waited for, as Home Assistant takes a moment to load one
	found := func(check string) map[string]any {
		var last map[string]any
		for range 100 {
			for _, of := range findings(t, "audit_automations", map[string]any{"limit": 1000}) {
				if f := named(of, "id", entity); f != nil {
					last = f
				}
			}
			if last != nil && last["check"] == check {
				return last
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("the suite's automation is found as %v, want %s", last, check)

		return nil
	}

	if f := found("never_ran"); f["severity"] != "notice" || f["name"] != name || !strings.Contains(acctest.Str(f["detail"]), "has never been triggered") {
		t.Errorf("an automation that never ran is reported as %v", f)
	}

	if _, err := ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "automation", Service: "turn_off", Target: new(homeassistant.FieldsTarget{EntityId: entity})}); err != nil {
		t.Fatal(err)
	}
	if f := found("off"); f["severity"] != "notice" || !strings.Contains(acctest.Str(f["detail"]), "is turned off") {
		t.Errorf("an automation turned off is reported as %v", f)
	}

	// on again and run by hand, it is no finding
	for _, service := range []string{"turn_on", "trigger"} {
		if _, err := ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "automation", Service: service, Target: new(homeassistant.FieldsTarget{EntityId: entity})}); err != nil {
			t.Fatal(err)
		}
	}
	for range 100 {
		if named(findings(t, "audit_automations", map[string]any{"limit": 1000})["never_ran"], "id", entity) == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("the automation is still found never to have run after it was run")
}

func TestAuditBackupsFindsTheNewestIsOldUntilOneIsMade(t *testing.T) {
	ctx := t.Context()

	info, err := ha.Backup.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// the pretend home comes with one backup, of long ago, that its pretend backup location says it holds
	var newest *homeassistant.BackupInfoResultBackupsItem
	made := false
	for i := range info.Answer.Backups {
		b := &info.Answer.Backups[i]
		if newest == nil || b.Date.After(newest.Date.Time) {
			newest = b
		}
		made = made || b.Name == "Suite Tools Backup"
	}
	if newest == nil {
		t.Fatal("the pretend home has no backup, where its pretend location says it holds one: was it started by .scripts/testenv.sh?")
	}

	found := findings(t, "audit_backups", nil)
	if old := time.Since(newest.Date.Time) > 7*24*time.Hour; old != (len(found["old"]) == 1) || len(found["none"]) != 0 {
		t.Errorf("with the newest backup from %s, found %v", newest.Date, found)
	}
	if !made {
		if f := named(found["old"], "id", newest.BackupId); f == nil || f["severity"] != "warning" || f["kind"] != "backup" || f["name"] != newest.Name {
			t.Errorf("the newest backup, of long ago, is reported as %v", found["old"])
		}
	}
	// the throwaway home schedules no backup of its own
	if f := found["not_scheduled"]; info.Answer.NextAutomaticBackup != nil || len(f) != 1 || f[0]["severity"] != "notice" || f[0]["id"] != "backups" {
		t.Errorf("with the next automatic backup at %v, not_scheduled is found as %v", info.Answer.NextAutomaticBackup, f)
	}

	if !made {
		local, err := testenv.LocalBackups(ctx, ha)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ha.Backup.Generate(ctx, homeassistant.BackupGenerateFields{AgentIds: []string{local}, Name: client.NullableOf("Suite Tools Backup"), IncludeHomeassistant: new(true), IncludeDatabase: new(false)}); err != nil {
			t.Fatal(err)
		}
	}
	for range 120 {
		got := call(t, "audit_backups", nil)
		if by := acctest.Object(t, got["by_check"], "by_check"); acctest.NumOr0(by["old"]) == 0 {
			if acctest.NumOr0(got["checked"]) != len(info.Answer.Backups)+1 && !made || acctest.NumOr0(by["incomplete"]) != 0 || acctest.NumOr0(by["none"]) != 0 {
				t.Errorf("with a backup made a moment ago: %v", got)
			}

			return
		}
		time.Sleep(time.Second)
	}
	t.Error("the newest backup is still found old two minutes after one was asked for")
}
