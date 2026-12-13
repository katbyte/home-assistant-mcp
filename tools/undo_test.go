package tools

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// undoSession is a session that keeps every change in a folder of the test's own, which it answers.
func undoSession(t *testing.T, home *homeassistanttest.Home) (s *acctest.Suite, dir string) {
	t.Helper()

	opts := everything
	opts.Undo, opts.UndoDir = true, t.TempDir()

	return sessionWith(t, home, opts), opts.UndoDir
}

// undoFileOf is the one undo file a change answered.
func undoFileOf(t *testing.T, answer map[string]any) string {
	t.Helper()

	files := acctest.Strs(t, answer["undo"], "undo")
	if len(files) != 1 {
		t.Fatalf("a change answered the undo files %v, want one", files)
	}

	return files[0]
}

func TestUndoNeedsWriting(t *testing.T) {
	t.Parallel()

	if err := (&Options{Undo: true}).check(); err == nil || !strings.Contains(err.Error(), "--undo needs --enable-write") {
		t.Errorf("--undo alone: %v", err)
	}
	if made := session(t, keeping(t).Home).Call(t, "automation_save", map[string]any{"config": porchConfig("Porch")}); made["undo"] != nil {
		t.Errorf("without --undo, a change answered %v", made["undo"])
	}
}

// porchConfig is an automation that turns the porch light on at seven.
func porchConfig(alias string) map[string]any {
	return map[string]any{"alias": alias, "triggers": []any{map[string]any{"trigger": "time", "at": "07:00:00"}}, "actions": []any{map[string]any{"action": "light.turn_on", "target": map[string]any{"entity_id": "light.porch"}}}}
}

func TestAnAutomationIsUndoneFromItsFile(t *testing.T) {
	t.Parallel()

	s, dir := undoSession(t, keeping(t).Home)

	making := undoFileOf(t, s.Call(t, "automation_save", map[string]any{"config": porchConfig("Porch")}))
	if filepath.Dir(making) != dir || !strings.HasPrefix(filepath.Base(making), "automation.porch-") {
		t.Errorf("the automation made was kept in %s", making)
	}
	renaming := undoFileOf(t, s.Call(t, "automation_update", map[string]any{"automation": "automation.porch", "alias": "Porch two"}))

	elsewhere := filepath.Join(dir, "elsewhere.json")
	if err := os.WriteFile(elsewhere, []byte(`{"server":"http://elsewhere:8123","tool":"automation_update","kind":"automation","id":"1","name":"automation.porch"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		file, want string
	}{
		{"../elsewhere.json", "is not an undo file: they are kept in"},
		{"/etc/hosts", "is not an undo file"},
		{elsewhere, "that change was made to the Home Assistant at http://elsewhere:8123, not this one"},
		{making, "automation.porch was changed again after automation_save changed it at"},
	} {
		if said := s.CallErr(t, "undo", map[string]any{"file": c.file}); !strings.Contains(said, c.want) {
			t.Errorf("undoing %s: %s, want %q", c.file, said, c.want)
		}
	}

	dry := s.Call(t, "undo", map[string]any{"file": filepath.Base(renaming), "dry_run": true})
	if said := changesSaid(t, dry); !strings.HasPrefix(said, "would have undone the change automation_update made to automation.porch at ") || dry["undo"] != nil {
		t.Errorf("a dry run answered %v", dry)
	}
	undone := s.Call(t, "undo", map[string]any{"file": filepath.Base(renaming)})
	redo := undoFileOf(t, undone)
	if got := s.Call(t, "automation_get", map[string]any{"automation": "automation.porch"}); objectOf(got["config"])["alias"] != "Porch" {
		t.Errorf("after undoing the rename, read %v", got)
	}
	if again := s.Call(t, "undo", map[string]any{"file": renaming}); acctest.IsBool(again["changed"], true) {
		t.Errorf("undoing it again answered %v", again)
	}

	var kept undoFile
	if raw, err := os.ReadFile(filepath.Clean(redo)); err != nil || json.Unmarshal(raw, &kept) != nil || kept.Tool != "undo" || kept.Kind != "automation" {
		t.Errorf("the undo was kept as %+v (%v)", kept, err)
	}

	// changed again, the automation made is put back only by force, which undoes the later change too
	s.Call(t, "automation_update", map[string]any{"automation": "automation.porch", "alias": "Porch three"})
	if said := s.CallErr(t, "undo", map[string]any{"file": making}); !strings.Contains(said, "which force does") {
		t.Errorf("undoing the automation made after a later change: %s", said)
	}
	if said := changesSaid(t, s.Call(t, "undo", map[string]any{"file": making, "force": true})); !strings.HasPrefix(said, "removed automation.porch, which automation_save made at ") {
		t.Errorf("undoing the automation made said %q", said)
	}
	if said := s.CallErr(t, "automation_get", map[string]any{"automation": "automation.porch"}); !strings.Contains(said, "no automation is automation.porch") {
		t.Errorf("after undoing the automation made, read %s", said)
	}
}

func TestAToDoListAndAnEventAreUndone(t *testing.T) {
	t.Parallel()

	home := planned(t)
	s, _ := undoSession(t, home.Home)

	cleared := undoFileOf(t, s.Call(t, "todo_item_remove", map[string]any{"list": "Shopping list", "items": []string{"Milk"}, "done": true}))
	back := s.Call(t, "undo", map[string]any{"file": cleared})
	if got := summaries(t, s.Call(t, "todo_get", map[string]any{"list": "Shopping list"})); got != "Milk, Bread done" {
		t.Errorf("after undoing, the list is %q: %v", got, back)
	}
	// they came back with new uids, and the list as it was before is matched to them by their summaries
	if again := s.Call(t, "undo", map[string]any{"file": cleared}); acctest.IsBool(again["changed"], true) {
		t.Errorf("undoing the list again answered %v", again)
	}

	moved := undoFileOf(t, s.Call(t, "calendar_event_update", map[string]any{"calendar": "Family", "event": "e1", "summary": "Dentist again", "location": "High St"}))
	s.Call(t, "undo", map[string]any{"file": moved})
	if sent := objectOf(sentLast(t, home.Home, "calendar/event/update")["event"]); sent["summary"] != "Dentist" || sent["location"] != "Main St" {
		t.Errorf("the dentist was put back as %v", sent)
	}

	removed := undoFileOf(t, s.Call(t, "calendar_event_delete", map[string]any{"calendar": "Family", "event": "e1"}))
	again := s.Call(t, "undo", map[string]any{"file": removed})
	if said := changesSaid(t, again); !strings.HasPrefix(said, "made calendar.family-dentist again, as it was before calendar_event_delete removed it at ") {
		t.Errorf("undoing the removal said %q", said)
	}
	if sent := objectOf(sentLast(t, home.Home, "calendar/event/create")["event"]); sent["summary"] != "Dentist" || sent["location"] != "Main St" || sent["dtstart"] != "2026-12-15T09:00:00Z" {
		t.Errorf("the dentist was made again as %v", sent)
	}
	// made again with a new uid, the event is kept by it, so undoing that removes the new one
	if redo := undoFileOf(t, again); !strings.Contains(readFile(t, redo), `"id": "calendar.family|new1|"`) {
		t.Errorf("the dentist made again was kept as %s", readFile(t, redo))
	}

	// one time of a repeating event removed cannot be put back, so nothing is kept of it
	if once := s.Call(t, "calendar_event_delete", map[string]any{"calendar": "Family", "event": "e2", "recurrence_id": "20261216T070000"}); once["undo"] != nil {
		t.Errorf("removing one time of the gym answered %v", once["undo"])
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}

	return string(raw)
}

func TestASetupsSettingsAreUndone(t *testing.T) {
	t.Parallel()

	// the broker's setup as Home Assistant keeps it, changed by what is sent
	home := lived(t)
	var mu sync.Mutex
	broker := map[string]any{"entry_id": "e-mqtt", "domain": "mqtt", "title": "Broker", "state": "loaded", "source": "user", "disabled_by": nil, "pref_disable_polling": false, "pref_disable_new_entities": false}
	read := func() map[string]any {
		mu.Lock()
		defer mu.Unlock()

		return maps.Clone(broker)
	}
	home.Handle("config_entries/get", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) { return []any{read()}, nil })
	home.Handle("config_entries/get_single", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		return map[string]any{"config_entry": read()}, nil
	})
	home.Handle("config_entries/update", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		for k, v := range recordOf(fields) {
			if k != "entry_id" {
				broker[k] = v
			}
		}
		mu.Unlock()

		return map[string]any{"config_entry": read(), "require_restart": false}, nil
	})
	home.Handle("config_entries/disable", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		broker["disabled_by"] = recordOf(fields)["disabled_by"]
		mu.Unlock()

		return map[string]any{"require_restart": false}, nil
	})
	s, _ := undoSession(t, home)

	file := undoFileOf(t, s.Call(t, "integration_update", map[string]any{"integration": "Broker", "title": "Home Broker", "polling": false, "enabled": false}))
	if !strings.HasPrefix(filepath.Base(file), "integration.broker-") {
		t.Errorf("the setup was kept in %s", file)
	}
	if got := read(); got["title"] != "Home Broker" || got["disabled_by"] != "user" {
		t.Fatalf("the change left %v", got)
	}

	s.Call(t, "undo", map[string]any{"file": file})
	if got := read(); got["title"] != "Broker" || !acctest.IsBool(got["pref_disable_polling"], false) || got["disabled_by"] != nil {
		t.Errorf("undoing the change left %v", got)
	}
}
