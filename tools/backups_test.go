package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// restoring is the stand-in server with a backup Home Assistant OS made, holding apps and folders and kept encrypted in two places, which
// it restores by restarting, as Home Assistant does, once the password is right.
func restoring(t *testing.T) *serving {
	t.Helper()

	s := newServing(t)
	s.set(func() {
		s.backups = append(s.backups, map[string]any{
			"backup_id": "b-full", "name": "Full", "date": "2026-12-10T05:00:00+00:00", "homeassistant_included": true, "homeassistant_version": "2026.12.1", "database_included": true,
			"addons":  []map[string]any{{"slug": "core_mosquitto", "name": "Mosquitto broker", "version": "6.4.0"}, {"slug": "core_configurator", "name": "File editor", "version": "5.8.0"}},
			"folders": []string{"media", "share"}, "with_automatic_settings": true, "failed_agent_ids": []string{},
			"agents": map[string]any{"hassio.local": map[string]any{"size": 4096, "protected": true}, "cloud.offsite": map[string]any{"size": 4096, "protected": true}},
		})
	})
	s.Handle("backup/restore", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		if recordOf(fields)["password"] != "hunter2" {
			return nil, &homeassistanttest.Refusal{Code: "password_incorrect", Message: "The password provided is incorrect."}
		}
		s.set(func() { s.starting = 2 })

		return nil, nil
	})

	return s
}

func TestBackupsAreListedNewestFirstWithWhatTheyHold(t *testing.T) {
	t.Parallel()

	s := session(t, restoring(t).Home)

	rows := acctest.Rows(t, s.Call(t, "backup_list", nil)["backups"], "backups")
	if len(rows) != 2 || rows[0]["backup_id"] != "b-full" || rows[1]["name"] != "Old" {
		t.Fatalf("the backups are listed as %v", rows)
	}
	full := rows[0]
	if full["home_assistant"] != "2026.12.1" || !slices.Equal(acctest.Texts(full["apps"]), []string{"core_mosquitto", "core_configurator"}) || !slices.Equal(acctest.Texts(full["folders"]), []string{"media", "share"}) ||
		!acctest.IsBool(full["automatic"], true) || !acctest.IsBool(full["protected"], true) || !slices.Equal(acctest.Texts(full["places"]), []string{"cloud.offsite", "hassio.local"}) {
		t.Errorf("the full backup is listed as %v", full)
	}
	if old := rows[1]; old["home_assistant"] != nil || old["apps"] != nil {
		t.Errorf("a backup of only the history is listed as %v", old)
	}
	if found := acctest.Rows(t, s.Call(t, "backup_list", map[string]any{"query": "full"})["backups"], "backups"); len(found) != 1 {
		t.Errorf("the backups named full are %v", found)
	}
}

func TestABackupIsRestoredWithWhatIsAskedAndHomeAssistantWaitedFor(t *testing.T) {
	t.Parallel()

	home := restoring(t)
	s := session(t, home.Home)

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"backup": "Nowhere"}, "backup_list lists them"},
		{map[string]any{"backup": "Full"}, `the backup "Full" is encrypted: give its password`},
		{map[string]any{"backup": "Full", "place": "backup.local", "password": "x"}, `the backup "Full" is not kept on backup.local: it is kept on cloud.offsite and hassio.local`},
		{map[string]any{"backup": "Full", "password": "x", "apps": []string{"core_samba"}}, `no app the backup holds has the id or the name "core_samba"`},
		{map[string]any{"backup": "Full", "password": "x", "folders": []string{"ssl"}}, `the backup "Full" holds no folder ssl: it holds media and share`},
		{map[string]any{"backup": "Full", "password": "wrong"}, "The password provided is incorrect"},
	} {
		if said := s.CallErr(t, "backup_restore", c.args); !strings.Contains(said, c.want) {
			t.Errorf("%v: %s, want %q", c.args, said, c.want)
		}
	}

	ask := map[string]any{"backup": "b-full", "password": "hunter2", "without_database": true, "apps": []string{"Mosquitto broker"}, "folders": []string{"share"}}
	dry := s.Call(t, "backup_restore", union(ask, map[string]any{"dry_run": true}))
	if changesSaid(t, dry) != `would have restored Home Assistant's settings, the app Mosquitto broker and the folder share from the backup "Full" made 2026-12-10T05:00:00Z, kept on hassio.local; would have restarted Home Assistant to finish it, losing whatever changed since the backup was made` || dry["note"] != "left as they are: the history, as asked; the app core_configurator, which apps restores; the folder media, which folders restores" || !acctest.IsBool(dry["back"], false) {
		t.Errorf("a dry run answered %v", dry)
	}
	if sent := home.Sent("backup/restore"); len(sent) != 1 {
		t.Fatalf("the dry run sent a restore: %d sent, want only the one with the wrong password", len(sent))
	}

	// the Supervisor is still restarting Home Assistant the first two times it is asked, and turns a restore away until it is done
	var mu sync.Mutex
	asked, askedBeforeRestore := 0, 0
	home.Handle("supervisor/api", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()
		if recordOf(fields)["endpoint"] != "/jobs/info" {
			return nil, &homeassistanttest.Refusal{Code: "unknown_error", Message: "not stood in"}
		}
		asked++

		return map[string]any{"ignore_conditions": []string{}, "jobs": []map[string]any{{"name": "backup_manager_partial_backup", "done": true, "child_jobs": []any{}}, {"name": "home_assistant_core_restart", "done": asked > 2, "child_jobs": []any{}}}}, nil
	})
	home.Handle("backup/restore", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		askedBeforeRestore = asked
		mu.Unlock()
		home.set(func() { home.starting = 2 })

		return nil, nil
	})

	got := s.Call(t, "backup_restore", ask)
	if askedBeforeRestore != 3 {
		t.Errorf("the restore was sent after asking the Supervisor what it was doing %d times, want 3: twice busy, then done", askedBeforeRestore)
	}
	if !acctest.IsBool(got["back"], true) || !acctest.IsBool(got["changed"], true) || acctest.Object(t, got["backup"], "backup")["backup_id"] != "b-full" {
		t.Errorf("restoring answered %v", got)
	}
	sent := sentLast(t, home.Home, "backup/restore")
	if sent["agent_id"] != "hassio.local" || !acctest.IsBool(sent["restore_homeassistant"], true) || !acctest.IsBool(sent["restore_database"], false) || !slices.Equal(acctest.Texts(sent["restore_addons"]), []string{"core_mosquitto"}) || !slices.Equal(acctest.Texts(sent["restore_folders"]), []string{"share"}) {
		t.Errorf("restoring sent %v", sent)
	}
	if raw, _ := json.Marshal(got); strings.Contains(string(raw), "hunter2") {
		t.Errorf("the answer says the password: %s", raw)
	}
}
