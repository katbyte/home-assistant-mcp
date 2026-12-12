package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// tree writes a pretend checkout of Home Assistant: each file by its path under the checkout.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()

	root := t.TempDir()
	for name, src := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

// named is the command of a name among those a scan found.
func named(t *testing.T, s *scan, name string) command {
	t.Helper()

	for _, c := range s.commands {
		if c.Name == name {
			return c
		}
	}

	var have []string
	for _, c := range s.commands {
		have = append(have, c.Name)
	}
	t.Fatalf("no command %s among %s", name, strings.Join(have, ", "))

	return command{}
}

// needed is the names of a command's fields, each with a star when it must be sent.
func needed(c command) []string {
	var out []string
	for _, f := range c.Fields {
		if f.Required {
			out = append(out, f.Name+"*")
		} else {
			out = append(out, f.Name)
		}
	}
	slices.Sort(out)

	return out
}

func TestACommandIsReadFromTheFunctionItIsDeclaredOn(t *testing.T) {
	t.Parallel()

	s, err := readCommands(tree(t, map[string]string{
		"homeassistant/components/light/const.py": `DOMAIN = "light"`,
		"homeassistant/components/light/websocket_api.py": `
from .const import DOMAIN

@websocket_api.websocket_command(
    {
        vol.Required("type"): f"{DOMAIN}/profile/get",
        vol.Required("entity_id"): str,
        vol.Optional("brightness"): int,
        "name": str,
    }
)
@websocket_api.require_admin
def get_profile(home, connection, msg):
    pass

@websocket_api.websocket_command({"type": "get_lights"})
def get_lights(home, connection, msg):
    pass
`,
	}))
	if err != nil {
		t.Fatal(err)
	}

	profile := named(t, s, "light/profile/get")
	// a field under a bare name is one the handler reads without asking, so it is needed
	if got := needed(profile); !slices.Equal(got, []string{"brightness", "entity_id*", "name*"}) || !profile.Admin {
		t.Errorf("light/profile/get takes %v (admin %t), want brightness, entity_id* and name* for an administrator", got, profile.Admin)
	}
	if !strings.HasPrefix(profile.Source, "homeassistant/components/light/websocket_api.py:") {
		t.Errorf("declared at %s, want the file and line", profile.Source)
	}

	if lights := named(t, s, "get_lights"); len(lights.Fields) != 0 || lights.Admin {
		t.Errorf("get_lights = %+v, want no fields and anyone allowed", lights)
	}
}

func TestAListOfThingsKeptIsFiveCommandsAndWhatItsKindAdds(t *testing.T) {
	t.Parallel()

	s, err := readCommands(tree(t, map[string]string{
		// the file that says what a list gets sets none up itself
		"homeassistant/helpers/collection.py": `
class DictStorageCollectionWebsocket:
    pass
x = DictStorageCollectionWebsocket(a, "never", "never", {}, {})
`,
		"homeassistant/components/toggle/__init__.py": `
DOMAIN = "toggle"
BASE = {vol.Required("name"): str}
MORE = {vol.Optional("icon"): str, vol.Required(vol.Secret("pin")): str}
CHANGE = MORE

async def async_setup(home, config):
    collection.DictStorageCollectionWebsocket(
        storage_collection, DOMAIN, "toggle", BASE | MORE, CHANGE, admin_only=True
    ).async_setup(home)
`,
		"homeassistant/components/voice/__init__.py": `
class PipelineStorageCollectionWebsocket(StorageCollectionWebsocket):
    def async_setup(self, home):
        pass

async def async_setup(home, config):
    PipelineStorageCollectionWebsocket(store, f"{DOMAIN}/pipeline", "pipeline", FIELDS, FIELDS).async_setup(home)

DOMAIN = "voice"
FIELDS = {vol.Required("language"): str}
`,
	}))
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, 0, len(s.commands))
	for _, c := range s.commands {
		names = append(names, c.Name)
	}
	want := []string{
		"toggle/create", "toggle/delete", "toggle/list", "toggle/subscribe", "toggle/update",
		"voice/pipeline/create", "voice/pipeline/delete", "voice/pipeline/get", "voice/pipeline/list", "voice/pipeline/set_preferred", "voice/pipeline/subscribe", "voice/pipeline/update",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("found %v, want %v", names, want)
	}

	for name, fields := range map[string][]string{
		"toggle/create":                {"icon", "name*", "pin*"},
		"toggle/update":                {"icon", "pin*", "toggle_id*"},
		"toggle/delete":                {"toggle_id*"},
		"toggle/list":                  nil,
		"voice/pipeline/get":           {"pipeline_id"},
		"voice/pipeline/set_preferred": {"pipeline_id*"},
	} {
		if got := needed(named(t, s, name)); !slices.Equal(got, fields) {
			t.Errorf("%s takes %v, want %v", name, got, fields)
		}
	}

	// a list only administrators may see says so of its list, and every list of its changes
	for name, admin := range map[string]bool{"toggle/list": true, "toggle/create": true, "voice/pipeline/list": false, "voice/pipeline/delete": true, "voice/pipeline/get": false} {
		if got := named(t, s, name).Admin; got != admin {
			t.Errorf("%s for administrators only = %t, want %t", name, got, admin)
		}
	}
}

func TestAKindOfListWithCommandsOfItsOwnThatAreNotKnownStopsTheScan(t *testing.T) {
	t.Parallel()

	_, err := readCommands(tree(t, map[string]string{
		"homeassistant/components/odd/__init__.py": `
class OddCollectionWebsocket(StorageCollectionWebsocket):
    def async_setup(self, home):
        pass

async def async_setup(home, config):
    OddCollectionWebsocket(store, "odd", "odd", {}, {}).async_setup(home)
`,
	}))
	if err == nil || !strings.Contains(err.Error(), "OddCollectionWebsocket sets up commands of its own") {
		t.Fatalf("the scan = %v, want it stopped naming the kind of list", err)
	}
}

func TestASourceThatIsNotHomeAssistantIsRefused(t *testing.T) {
	t.Parallel()

	if _, err := readCommands(t.TempDir()); err == nil || !strings.Contains(err.Error(), "not a checkout of Home Assistant") {
		t.Fatalf("an empty folder read as %v, want it refused as no checkout", err)
	}
}
