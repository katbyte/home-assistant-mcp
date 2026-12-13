//go:build acceptance

package tools_test

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
)

// undoOf is the one undo file a change answered.
func undoOf(t *testing.T, got map[string]any) string {
	t.Helper()

	files := acctest.Texts(got["undo"])
	if len(files) != 1 || filepath.Dir(files[0]) != undos {
		t.Fatalf("a change answered the undo files %v, want one in %s", files, undos)
	}

	return files[0]
}

// Journey: a label is made, put on a toggle of the suite's own, renamed and removed, which takes it off the toggle. Each change is undone
// from its file, newest first: the label comes back with its id and on the toggle, then with its old name, and then goes. A change undone
// after a later one is refused, and undoing it again changes nothing.
func TestJourneyChangesAreUndoneFromTheirFiles(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	name := "Tools Suite Undo " + run

	toggle := acctest.Str(acctest.Object(t, call(t, "helper_create", map[string]any{"kind": "toggle", "name": "Tools Suite Undone " + run})["helper"], "helper")["entity_id"])
	t.Cleanup(func() { call(t, "helper_delete", map[string]any{"helpers": []string{toggle}}) })

	making := call(t, "label_create", map[string]any{"name": name, "color": "red"})
	label := acctest.Str(acctest.Object(t, making["label"], "label")["label_id"])
	made := undoOf(t, making)
	if !strings.HasPrefix(filepath.Base(made), "label."+strings.ReplaceAll(strings.ToLower(name), " ", "_")+"-") {
		t.Errorf("the label made was kept in %s", made)
	}
	t.Cleanup(func() {
		_ = planting.Call(ktenv.CleanupContext(t), "config/label_registry/delete", []any{map[string]any{"label_id": label}}, nil)
	})

	call(t, "entity_update", map[string]any{"entities": []string{toggle}, "add_labels": []string{label}})
	renamed := undoOf(t, call(t, "label_update", map[string]any{"label": label, "name": name + " Two", "color": "blue"}))
	removed := undoOf(t, call(t, "label_delete", map[string]any{"labels": []string{label}}))

	if said := refused(t, "undo", map[string]any{"file": renamed}); !strings.Contains(said, "was changed again after label_update changed it") {
		t.Errorf("undoing the rename after the removal: %s", said)
	}

	if said := changesOf(call(t, "undo", map[string]any{"file": filepath.Base(removed)})); !strings.HasPrefix(said, "made label.") || !strings.Contains(said, " again, as it was before label_delete removed it at ") {
		t.Errorf("undoing the removal said %q", said)
	}
	if labels := acctest.Texts(call(t, "entity_get", map[string]any{"entity_id": toggle})["labels"]); !slices.Contains(labels, label) {
		t.Errorf("the label came back, and the toggle has %v", labels)
	}

	call(t, "undo", map[string]any{"file": renamed})
	rows := acctest.Rows(t, call(t, "label_list", nil)["labels"], "labels")
	if i := slices.IndexFunc(rows, func(row map[string]any) bool { return row["label_id"] == label }); i < 0 || rows[i]["name"] != name || rows[i]["color"] != "red" {
		t.Errorf("after undoing the rename, the labels are %v", rows)
	}
	if again := call(t, "undo", map[string]any{"file": renamed}); acctest.IsBool(again["changed"], true) {
		t.Errorf("undoing the rename again answered %v", again)
	}

	call(t, "undo", map[string]any{"file": made})
	if rows := acctest.Rows(t, call(t, "label_list", nil)["labels"], "labels"); slices.ContainsFunc(rows, func(row map[string]any) bool { return row["label_id"] == label }) {
		t.Error("after undoing the label made, it is still there")
	}
}
