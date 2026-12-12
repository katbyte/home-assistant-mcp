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
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// The server's own tools run last of the suite: one restarts Home Assistant, and one makes a backup the backups audit would take for the
// newest.

// stateNow is one entity's state, failing the test when it has none.
func stateNow(t *testing.T, entity homeassistant.EntityID) homeassistant.State {
	t.Helper()

	states, err := ha.Core.GetStates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range states.Answer {
		if s.EntityId == entity {
			return s
		}
	}
	t.Fatalf("%s has no state", entity)

	return homeassistant.State{}
}

// Journey: an update only its maker installs is refused, one that waits is installed, another is skipped and offered again, and a repair is
// ignored and listed again.
func TestJourneyAnUpdateIsInstalledAnotherSkippedAndARepairIgnored(t *testing.T) {
	if said := refused(t, "update_install", map[string]any{"update": "update.demo_update_no_install"}); !strings.Contains(said, "cannot be installed from Home Assistant") {
		t.Errorf("an update its maker installs: %s", said)
	}
	if said := refused(t, "update_install", map[string]any{"update": "update.demo_no_update"}); !strings.Contains(said, "is up to date at 1.0.0") {
		t.Errorf("an update that is up to date: %s", said)
	}

	// a run cut short may have installed one already, and a restart puts it back
	waiting := homeassistant.EntityID("")
	for _, id := range []homeassistant.EntityID{"update.demo_add_on", "update.demo_update_with_progress"} {
		if stateNow(t, id).State == "on" {
			waiting = id

			break
		}
	}
	if waiting == "" {
		t.Fatal("no pretend update that installs is waiting: restart the test server")
	}
	if dry := call(t, "update_install", map[string]any{"update": waiting, "backup": true, "dry_run": true}); !strings.HasPrefix(changesOf(dry), "would have installed 1.") || !acctest.IsBool(acctest.Object(t, dry["update"], "update")["waiting"], true) {
		t.Errorf("a dry run of installing %s answered %v", waiting, dry)
	}
	installed := acctest.Object(t, call(t, "update_install", map[string]any{"update": waiting})["update"], "update")
	if installed["installed"] != installed["latest"] || !acctest.IsBool(installed["waiting"], false) || stateNow(t, waiting).State != "off" {
		t.Errorf("%s reads back as %v after it was installed", waiting, installed)
	}

	bulb := "update.demo_living_room_bulb_update"
	t.Cleanup(func() {
		_, _ = ha.Core.CallService(ktenv.CleanupContext(t), homeassistant.CallServiceFields{Domain: "update", Service: "clear_skipped", Target: &homeassistant.FieldsTarget{EntityId: bulb}})
	})
	call(t, "update_skip", map[string]any{"update": bulb, "clear": true})
	skipped := call(t, "update_skip", map[string]any{"update": bulb})
	if u := acctest.Object(t, skipped["update"], "update"); changesOf(skipped) != "skipped 1.94.2 of Philips Lamps Firmware ("+bulb+")" || u["skipped"] != "1.94.2" || !acctest.IsBool(u["waiting"], false) {
		t.Errorf("skipping the bulb's firmware answered %v", skipped)
	}
	if again := call(t, "update_skip", map[string]any{"update": bulb}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("skipping it again answered %v", again)
	}
	if offered := acctest.Object(t, call(t, "update_skip", map[string]any{"update": bulb, "clear": true})["update"], "update"); offered["skipped"] != nil || !acctest.IsBool(offered["waiting"], true) {
		t.Errorf("the firmware offered again reads back as %v", offered)
	}

	// the pretend home raises a repair about cold tea
	t.Cleanup(func() {
		_, _ = ha.Repairs.IgnoreIssue(ktenv.CleanupContext(t), homeassistant.RepairsIgnoreIssueFields{Domain: "kitchen_sink", IssueId: "cold_tea", Ignore: false})
	})
	if said := refused(t, "repair_ignore", map[string]any{"repair": "no_such_repair"}); !strings.Contains(said, "repair_list lists them") {
		t.Errorf("a repair there is none of: %s", said)
	}
	listed := func(ignored bool) map[string]any {
		for _, row := range acctest.Rows(t, call(t, "repair_list", map[string]any{"ignored": ignored})["repairs"], "repairs") {
			if row["issue_id"] == "cold_tea" {
				return row
			}
		}

		return nil
	}
	ignored := call(t, "repair_ignore", map[string]any{"repair": "cold_tea", "domain": "kitchen_sink"})
	if changesOf(ignored) != "ignored the repair cold_tea that kitchen_sink raised" || listed(false) != nil || !acctest.IsBool(listed(true)["ignored"], true) {
		t.Errorf("ignoring the repair answered %v", ignored)
	}
	if back := call(t, "repair_ignore", map[string]any{"repair": "cold_tea", "undo": true}); !acctest.IsBool(acctest.Object(t, back["repair"], "repair")["ignored"], false) || listed(false) == nil {
		t.Errorf("listing the repair again answered %v", back)
	}
}

// Journey: the configuration is checked and reloaded, the home renamed and put back, an integration's logging raised and put back, a backup
// made, and Home Assistant restarted and waited for, last of all.
func TestJourneyTheHomeIsReloadedRenamedBackedUpAndRestarted(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)

	if checked := call(t, "server_check", nil); !acctest.IsBool(checked["valid"], true) {
		t.Fatalf("the test server's configuration is checked as %v", checked)
	}
	if said := refused(t, "server_reload", map[string]any{"parts": []string{"nope"}}); !strings.Contains(said, "nope cannot be reloaded: it is one of") || !strings.Contains(said, "automation") {
		t.Errorf("a part there is none of: %s", said)
	}
	if dry := call(t, "server_reload", map[string]any{"parts": []string{"automation", "core"}, "dry_run": true}); changesOf(dry) != "would have reloaded automation and core" {
		t.Errorf("a dry run of a reload answered %v", dry)
	}
	if some := call(t, "server_reload", map[string]any{"parts": []string{"automation", "script"}}); changesOf(some) != "reloaded automation and script" {
		t.Errorf("reloading automations and scripts answered %v", some)
	}
	if all := call(t, "server_reload", nil); changesOf(all) != "reloaded all of configuration.yaml" {
		t.Errorf("reloading everything answered %v", all)
	}

	// renamed with another currency, then put back; the home is moved only in a dry run, and where to is never said
	config, err := ha.Core.GetConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	name, currency := config.Answer.LocationName, config.Answer.Currency
	t.Cleanup(func() {
		_, _ = ha.ConfigCore.Update(ktenv.CleanupContext(t), homeassistant.ConfigCoreUpdateFields{LocationName: name, Currency: currency})
	})
	renamed := "Tools Suite Home " + run
	changed := call(t, "server_update", map[string]any{"name": renamed, "currency": "NOK"})
	if settings := acctest.Object(t, changed["settings"], "settings"); changesOf(changed) != `renamed the home "`+renamed+`", set its currency to NOK` || settings["name"] != renamed || settings["currency"] != "NOK" {
		t.Errorf("renaming the home answered %v", changed)
	}
	if again := call(t, "server_update", map[string]any{"name": renamed, "currency": "NOK"}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("the same settings again answered %v", again)
	}
	moved := call(t, "server_update", map[string]any{"latitude": config.Answer.Latitude + 0.5, "longitude": config.Answer.Longitude, "dry_run": true})
	if raw, _ := json.Marshal(moved); changesOf(moved) != "would have moved the home" || strings.Contains(string(raw), "latitude") || strings.Contains(string(raw), strconv.FormatFloat(config.Answer.Latitude+0.5, 'f', -1, 64)) {
		t.Errorf("a dry run of moving the home answered %s", raw)
	}
	if back := call(t, "server_update", map[string]any{"name": name, "currency": currency}); acctest.Object(t, back["settings"], "settings")["name"] != name {
		t.Errorf("putting the name back answered %v", back)
	}

	// the demo's logging, raised and put back
	t.Cleanup(func() {
		_, _ = ha.Logger.IntegrationLogLevel(ktenv.CleanupContext(t), homeassistant.LoggerIntegrationLogLevelFields{Integration: "demo", Level: "NOTSET", Persistence: "none"})
	})
	before := call(t, "log_level", map[string]any{"integration": "demo", "level": "debug", "dry_run": true})["level"]
	if raised := call(t, "log_level", map[string]any{"integration": "demo", "level": "debug"}); raised["level"] != "debug" || changesOf(raised) != "set demo to log at debug, until Home Assistant restarts" {
		t.Errorf("raising the demo's logging answered %v", raised)
	}
	if again := call(t, "log_level", map[string]any{"integration": "demo", "level": "debug"}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("the same level again answered %v", again)
	}
	if back := call(t, "log_level", map[string]any{"integration": "demo", "level": "default"}); back["level"] != before || changesOf(back) != "put demo back to logging at the default" {
		t.Errorf("putting the demo's logging back answered %v", back)
	}

	// a backup without the history, kept on the server's own disk
	if said := refused(t, "backup_create", map[string]any{"places": []string{"nowhere.at_all"}}); !strings.Contains(said, "nowhere.at_all is not a place Home Assistant keeps backups") {
		t.Errorf("a place there is none of: %s", said)
	}
	backupName := "Tools Suite Backup " + run
	if dry := call(t, "backup_create", map[string]any{"name": backupName, "without_database": true, "dry_run": true}); !strings.HasPrefix(changesOf(dry), `would have made the backup "`+backupName+`", kept on `) || dry["backup"] != nil {
		t.Errorf("a dry run of a backup answered %v", dry)
	}
	made := acctest.Object(t, call(t, "backup_create", map[string]any{"name": backupName, "without_database": true})["backup"], "backup")
	t.Cleanup(func() {
		_, _ = ha.Backup.Delete(ktenv.CleanupContext(t), homeassistant.BackupDeleteFields{BackupId: acctest.Str(made["backup_id"])})
	})
	if places := acctest.Texts(made["places"]); made["name"] != backupName || !acctest.IsBool(made["database"], false) || len(places) != 1 || !strings.HasSuffix(places[0], ".local") || acctest.Num(t, made["size"], "size") == 0 {
		t.Errorf("the backup made reads back as %v", made)
	}

	// last of all, a restart, waited for
	if dry := call(t, "server_restart", map[string]any{"dry_run": true}); changesOf(dry) != "would have restarted Home Assistant" || !acctest.IsBool(dry["back"], false) {
		t.Errorf("a dry run of a restart answered %v", dry)
	}
	restarted := call(t, "server_restart", nil)
	if changesOf(restarted) != "restarted Home Assistant" || !acctest.IsBool(restarted["back"], true) || acctest.Str(restarted["away"]) == "" {
		t.Fatalf("a restart answered %v", restarted)
	}
	if info := call(t, "server_info", nil); info["state"] != "RUNNING" {
		t.Errorf("after the restart Home Assistant is %v", info["state"])
	}
	if s := stateNow(t, "update.demo_add_on"); s.State != "on" {
		t.Errorf("after the restart the pretend add-on's update is %q, want waiting again", s.State)
	}
}
