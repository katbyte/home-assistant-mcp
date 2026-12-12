//go:build acceptance

package tools_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// labelNamed reports whether a label goes by the name.
func labelNamed(t *testing.T, name string) bool {
	t.Helper()

	for _, l := range acctest.Rows(t, call(t, "label_list", nil)["labels"], "labels") {
		if l["name"] == name {
			return true
		}
	}

	return false
}

// Journey: a backup is made and listed, a label made after it, and the backup restored, which restarts Home Assistant and takes the label
// away with whatever else changed since. A dry run comes first, and changes nothing. It runs last: a restore restarts Home Assistant.
func TestJourneyABackupIsRestoredAndWhatChangedSinceIsGone(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	name, labelName := "Tools Suite Restore "+run, "Tools Suite Restore Label "+run

	made := acctest.Object(t, call(t, "backup_create", map[string]any{"name": name, "without_database": true})["backup"], "backup")
	t.Cleanup(func() {
		_, _ = ha.Backup.Delete(ktenv.CleanupContext(t), homeassistant.BackupDeleteFields{BackupId: acctest.Str(made["backup_id"])})
	})
	listed := acctest.Rows(t, call(t, "backup_list", map[string]any{"query": name})["backups"], "backups")
	if len(listed) != 1 || listed[0]["backup_id"] != made["backup_id"] || listed[0]["home_assistant"] != homeassistant.DocumentVersion || !acctest.IsBool(listed[0]["database"], false) {
		t.Fatalf("the backup made is listed as %v", listed)
	}
	place := acctest.Texts(listed[0]["places"])[0]

	label := acctest.Object(t, call(t, "label_create", map[string]any{"name": labelName})["label"], "label")
	removing(t, "config/label_registry/delete", "label_id", acctest.Str(label["label_id"]))

	if said := refused(t, "backup_restore", map[string]any{"backup": "Tools Suite Nowhere " + run}); !strings.Contains(said, "backup_list lists them") {
		t.Errorf("a backup there is none of: %s", said)
	}
	dry := call(t, "backup_restore", map[string]any{"backup": name, "dry_run": true})
	want := `would have restored Home Assistant's settings from the backup "` + name + `" made ` + acctest.Str(made["date"]) + ", kept on " + place + "; would have restarted Home Assistant to finish it, losing whatever changed since the backup was made"
	if changesOf(dry) != want || !acctest.IsBool(dry["back"], false) || !labelNamed(t, labelName) {
		t.Errorf("a dry run of the restore said %q, want %q", changesOf(dry), want)
	}

	offline(t, "internet_host", "internet_system")
	restored := call(t, "backup_restore", map[string]any{"backup": made["backup_id"]})
	if !acctest.IsBool(restored["back"], true) {
		t.Fatalf("restoring the backup answered %v", restored)
	}
	if labelNamed(t, labelName) {
		t.Error("the label made after the backup is still there after restoring it")
	}
}
