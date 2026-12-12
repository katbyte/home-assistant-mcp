package testenv

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/shapes"
)

func TestASuiteWithNoHomeAssistantStartedIsToldHowToStartOne(t *testing.T) {
	t.Setenv(EnvServer, "")
	t.Setenv(EnvToken, "")

	if _, err := FromEnv(); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("with nothing set, FromEnv = %v, want ErrNotStarted", err)
	}

	t.Setenv(EnvServer, "http://127.0.0.1:1")
	t.Setenv(EnvToken, "a-token")

	e, err := FromEnv()
	if err != nil || e.Server != "http://127.0.0.1:1" || e.Token != "a-token" {
		t.Fatalf("FromEnv = %+v, %v, want the server and token set", e, err)
	}
	// nothing was asked to be noted, so saving does nothing and fails at nothing
	if err := e.Save(); err != nil {
		t.Errorf("saving with no file named: %v", err)
	}
}

func TestWhatWasAnsweredIsMergedIntoTheFileAndNeverReplacesIt(t *testing.T) {
	file := filepath.Join(t.TempDir(), "answers.json")
	t.Setenv(EnvServer, "http://127.0.0.1:1")
	t.Setenv(EnvToken, "a-token")
	t.Setenv(EnvAnswers, file)

	// the file starts with one command seen with a name
	if err := (shapes.File{"old.get": {Kinds: []string{shapes.Object}, Fields: map[string]*shapes.Shape{"name": {Kinds: []string{shapes.String}}}}}).Save(file); err != nil {
		t.Fatal(err)
	}

	e, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	e.note("old.get", json.RawMessage(`{"name": null, "size": 2}`))
	e.note("new.list", json.RawMessage(`[{"id": "a"}]`))
	e.note("new.list", json.RawMessage(`[{"id": "b", "on": true}]`))
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}

	kept, err := shapes.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if old := kept["old.get"]; old == nil || old.Fields["name"].Kind() != shapes.String || !old.Fields["name"].Null || old.Fields["size"].Kind() != shapes.Integer {
		t.Errorf("old.get is kept as %+v, want its name still text, now null at times, and a size", old)
	}
	if list := kept["new.list"]; list == nil || list.Items.Fields["id"].Kind() != shapes.String || list.Items.Fields["on"].Kind() != shapes.Boolean {
		t.Errorf("new.list is kept as %+v, want both answers' fields", list)
	}
}

func TestAnAnswerThatCannotBeReadFailsTheSaveAndLeavesTheFileAlone(t *testing.T) {
	file := filepath.Join(t.TempDir(), "answers.json")
	t.Setenv(EnvServer, "http://127.0.0.1:1")
	t.Setenv(EnvToken, "a-token")
	t.Setenv(EnvAnswers, file)

	e, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	e.note("fine.get", json.RawMessage(`{"a": 1}`))
	e.note("cut.off", json.RawMessage(`{"a": `))
	if err := e.Save(); err == nil {
		t.Fatal("saving after an answer that is not JSON succeeded")
	}

	if kept, err := shapes.Load(file); err != nil || len(kept) != 0 {
		t.Errorf("the file holds %v (%v) after a failed save, want nothing written", kept, err)
	}
}
