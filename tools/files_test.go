package tools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// The file tools against a stand-in Supervisor running a pretend File editor, which keeps its files in memory and answers as the real one
// does: a folder listed as JSON, a file as its text, and a save or a removal with whether it worked.

// configuration is a configuration.yaml with credentials in it, each kind the file tools hide, and some they show.
const configuration = `homeassistant:
  name: Home
http:
  use_x_forwarded_for: true
  trusted_proxies:
    - 10.0.0.2
mqtt_statestream:
  password: hunter22
  api_key: "abc123"
wifi:
  password: !secret wifi_password
notify:
  - platform: smtp
    password: smtppass1   # the mail one
cert:
  private_key: |
    -----BEGIN KEY-----
    AAAAKEY
  after: shown
country_code: CA
`

// secrets are the credentials in configuration, which no answer may hold.
var secrets = []string{"hunter22", "abc123", "smtppass1", "BEGIN KEY", "AAAAKEY"}

// pretendEditor is a pretend File editor app.
type pretendEditor struct {
	mu    sync.Mutex
	files map[string]string
	state string
	// signed is the Authorization header each request to its page came with
	signed []string
}

// editorAt is the stand-in home with a Supervisor running a pretend File editor holding some files, by their path from the configuration
// folder. Its configuration is invalid while configuration.yaml says broken, and its check then quotes the line with a credential on it; it
// warns of each part named unknown_ something, by its line.
func editorAt(t *testing.T, files map[string]string) (*homeassistanttest.Home, *pretendEditor) {
	t.Helper()

	home, e := lived(t), &pretendEditor{files: files, state: "started"}
	home.Handle("supervisor/api", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		sent := recordOf(fields)
		if sent["method"] != "get" || sent["endpoint"] != "/addons" {
			return nil, &homeassistanttest.Refusal{Code: "unknown_error", Message: fmt.Sprintf("not asked of the stand-in: %v", sent)}
		}
		e.mu.Lock()
		defer e.mu.Unlock()

		return map[string]any{"addons": []map[string]any{
			{"slug": "core_mosquitto", "name": "Mosquitto broker", "state": "started", "version": "6.4.0"},
			{"slug": "core_configurator", "name": "File editor", "state": e.state, "version": "6.3.1"},
		}}, nil
	})
	home.Answer("supervisor/ingress/info", map[string]any{"ingress_url": "/api/hassio_ingress/page-token/"})
	home.Answer("supervisor/ingress/session", map[string]any{"session": "page-session"})
	home.Page("page-token", "page-session", e)
	home.WebHandle(http.MethodPost, "/api/config/core/check_config", func(json.RawMessage) (int, any) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if strings.Contains(e.files["configuration.yaml"], "broken:") {
			return http.StatusOK, map[string]any{"result": "invalid", "errors": "Invalid config for 'broken' at configuration.yaml, line 7: the password hunter22 is not taken", "warnings": nil}
		}

		var warnings []string
		for n, line := range strings.Split(e.files["configuration.yaml"], "\n") {
			if name, _, ok := strings.Cut(line, ":"); ok && strings.HasPrefix(name, "unknown_") {
				warnings = append(warnings, fmt.Sprintf("Invalid config for '%s' at configuration.yaml, line %d: no integration is called that.", name, n+1))
			}
		}
		if len(warnings) == 0 {
			return http.StatusOK, map[string]any{"result": "valid", "errors": nil, "warnings": nil}
		}

		return http.StatusOK, map[string]any{"result": "valid", "errors": nil, "warnings": strings.Join(warnings, "\n")}
	})

	return home, e
}

// ServeHTTP answers the File editor's page as hass-configurator 0.7.0 does, its configuration folder at /homeassistant.
func (e *pretendEditor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.signed = append(e.signed, r.Header.Get("Authorization"))

	inside := func(full string) (string, bool) {
		rel, ok := strings.CutPrefix(path.Clean(full), "/homeassistant")

		return strings.TrimPrefix(rel, "/"), ok
	}
	answer := func(v any) {
		w.Header().Set("Content-Type", "text/json")
		_ = json.NewEncoder(w).Encode(v)
	}

	switch r.Method + " " + r.URL.Path {
	case "GET /api/listdir":
		folder, ok := inside(r.URL.Query().Get("path"))
		if !ok {
			answer(map[string]any{"error": "Access denied."})

			return
		}
		entries, found := []map[string]any{}, folder == ""
		seen := map[string]bool{}
		for _, name := range slices.Sorted(func(yield func(string) bool) {
			for name := range e.files {
				if !yield(name) {
					return
				}
			}
		}) {
			rest, ok := strings.CutPrefix(name, folder+"/")
			if folder == "" {
				rest, ok = name, true
			}
			if !ok {
				continue
			}
			found = true
			if first, _, deeper := strings.Cut(rest, "/"); deeper {
				if !seen[first] {
					seen[first] = true
					entries = append(entries, map[string]any{"name": first, "type": "dir", "size": 64, "modified": 1765600000.5})
				}

				continue
			}
			entries = append(entries, map[string]any{"name": rest, "type": "file", "size": len(e.files[name]), "modified": 1765600000.5, "fullpath": "/homeassistant/" + name})
		}
		// a folder that is not there is answered with nothing
		if !found {
			return
		}
		answer(map[string]any{"content": entries, "abspath": "/homeassistant/" + folder, "branches": []string{}, "activebranch": nil, "dirty": false, "error": nil})
	case "GET /api/file":
		w.Header().Set("Content-Type", "text/text")
		file, _ := inside(r.URL.Query().Get("filename"))
		text, ok := e.files[file]
		if !ok {
			text = "File not found"
		}
		_, _ = w.Write([]byte(text))
	case "POST /api/save":
		_ = r.ParseForm()
		file, ok := inside(r.PostForm.Get("filename"))
		if !ok {
			answer(map[string]any{"error": true, "message": "Permission denied"})

			return
		}
		if folder := path.Dir(file); folder != "." && !slices.ContainsFunc(slices.Collect(func(yield func(string) bool) {
			for name := range e.files {
				if !yield(name) {
					return
				}
			}
		}), func(name string) bool { return strings.HasPrefix(name, folder+"/") }) {
			answer(map[string]any{"error": true, "message": "[Errno 2] No such file or directory: '/homeassistant/" + file + "'"})

			return
		}
		e.files[file] = r.PostForm.Get("text")
		answer(map[string]any{"error": false, "message": "File saved successfully", "file": r.PostForm.Get("filename")})
	case "POST /api/delete":
		_ = r.ParseForm()
		file, _ := inside(r.PostForm.Get("path"))
		if _, ok := e.files[file]; !ok {
			answer(map[string]any{"error": true, "message": "No such file or directory"})

			return
		}
		delete(e.files, file)
		answer(map[string]any{"error": false, "message": "Deletion successful"})
	default:
		http.NotFound(w, r)
	}
}

// file is what the pretend File editor holds of a file now.
func (e *pretendEditor) file(name string) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	text, ok := e.files[name]

	return text, ok
}

// startingFiles is the files the pretend File editor starts with.
func startingFiles() map[string]string {
	return map[string]string{"configuration.yaml": configuration, "automations.yaml": "[]\n", "secrets.yaml": "wifi_password: letmein\n", "packages/lights.yaml": "light: []\n", "notes.txt": "hello\n"}
}

// changesOf is what a change said it did, joined.
func changesOf(got map[string]any) string { return strings.Join(acctest.Texts(got["changes"]), "; ") }

// holdsNoSecret fails the test when an answer holds one of the credentials in configuration.
func holdsNoSecret(t *testing.T, what string, answer any) {
	t.Helper()

	raw, _ := json.Marshal(answer)
	for _, s := range secrets {
		if strings.Contains(string(raw), s) {
			t.Errorf("%s holds the credential %q: %s", what, s, raw)
		}
	}
}

func TestAFileIsReadWithItsCredentialsHidden(t *testing.T) {
	t.Parallel()

	stand, editor := editorAt(t, startingFiles())
	s := session(t, stand)

	got := s.Call(t, "file_get", map[string]any{"file": "configuration.yaml"})
	holdsNoSecret(t, "file_get", got)
	text := acctest.Str(got["text"])
	for _, want := range []string{"  password: <hidden>\n  api_key: <hidden>\n", "password: !secret wifi_password", "    password: <hidden>\n", "  private_key: |\n    <hidden>\n    <hidden>\n  after: shown\n", "country_code: CA", "trusted_proxies:\n    - 10.0.0.2"} {
		if !strings.Contains(text, want) {
			t.Errorf("file_get shows\n%s\nwithout %q", text, want)
		}
	}
	if acctest.Num(t, got["hidden"], "hidden") != 5 || acctest.Num(t, got["lines"], "lines") != 20 || got["file"] != "configuration.yaml" || got["modified"] != "2025-12-13T04:26:40Z" {
		t.Errorf("file_get answered %v", got)
	}

	if got := s.Call(t, "file_get", map[string]any{"file": "packages/lights.yaml"}); got["text"] != "light: []\n" || got["hidden"] != nil {
		t.Errorf("a file in a folder reads %v", got)
	}

	// the page is sent its session and never the token
	editor.mu.Lock()
	defer editor.mu.Unlock()
	for _, header := range editor.signed {
		if header != "" {
			t.Errorf("the File editor's page was sent %q", header)
		}
	}
}

func TestOnlyYAMLFilesOfTheConfigurationAreRead(t *testing.T) {
	t.Parallel()

	stand, _ := editorAt(t, startingFiles())
	s := session(t, stand)
	//nolint:gosec // G101: file names the tools refuse, which hold no credential
	for asked, want := range map[string]string{
		"":                             "name a file in the configuration folder",
		"secrets.yaml":                 "holds passwords and keys, which the file tools never read or change",
		"esphome/secrets.yaml":         "holds passwords and keys",
		".storage/core.config_entries": "is in a hidden folder",
		"/etc/passwd.yaml":             "is not in the configuration folder: name it from there",
		"../outside.yaml":              "is not in the configuration folder",
		"packages/../../up.yaml":       "is not in the configuration folder",
		"notes.txt":                    "is not a YAML file",
		"packages.yaml":                "there is no packages.yaml in the configuration folder; the configuration folder holds automations.yaml and configuration.yaml",
		"packages/heat.yaml":           "there is no packages/heat.yaml in the configuration folder; packages holds lights.yaml",
		"nowhere/x.yaml":               "there is no folder nowhere in the configuration folder",
	} {
		if said := s.CallErr(t, "file_get", map[string]any{"file": asked}); !strings.Contains(said, want) {
			t.Errorf("file_get %q: %s, want %q", asked, said, want)
		}
	}
}

func TestTheFileToolsNeedTheFileEditorStarted(t *testing.T) {
	t.Parallel()

	stopped, editor := editorAt(t, startingFiles())
	editor.mu.Lock()
	editor.state = "stopped"
	editor.mu.Unlock()
	if said := session(t, stopped).CallErr(t, "file_get", map[string]any{"file": "configuration.yaml"}); !strings.Contains(said, "the File editor app (core_configurator) is stopped, and the file tools read and change files through it: app_start core_configurator starts it") {
		t.Errorf("with the File editor stopped: %s", said)
	}

	none := lived(t)
	none.Answer("supervisor/api", map[string]any{"addons": []map[string]any{{"slug": "core_mosquitto", "name": "Mosquitto broker", "state": "started"}}})
	if said := session(t, none).CallErr(t, "file_update", map[string]any{"file": "configuration.yaml", "text": "x: 1\n"}); !strings.Contains(said, "the File editor app is not installed, and the file tools read and change files through it: app_install core_configurator installs it") {
		t.Errorf("with no File editor: %s", said)
	}

	container := lived(t)
	container.Refuse("supervisor/api", "unknown_command", "Unknown command.")
	if said := session(t, container).CallErr(t, "file_get", map[string]any{"file": "configuration.yaml"}); !strings.Contains(said, "this Home Assistant has no Supervisor, so it runs no File editor app") {
		t.Errorf("with no Supervisor: %s", said)
	}
}

func TestAFileIsChangedCheckedAndUndone(t *testing.T) {
	t.Parallel()

	stand, editor := editorAt(t, startingFiles())
	s, _ := undoSession(t, stand)
	webServer := "http:\n  use_x_forwarded_for: true\n  trusted_proxies:\n    - 10.0.0.2\n"

	dry := s.Call(t, "file_update", map[string]any{"file": "configuration.yaml", "old": webServer, "new": "", "dry_run": true})
	if changesOf(dry) != "would have changed configuration.yaml: 4 lines taken out, 0 lines put in" || dry["check"] != nil || dry["undo"] != nil {
		t.Errorf("a dry run answered %v", dry)
	}
	if got, want := strings.Join(acctest.Texts(dry["diff"]), "\n"), "@@ line 1 @@\n homeassistant:\n   name: Home\n-http:\n-  use_x_forwarded_for: true\n-  trusted_proxies:\n-    - 10.0.0.2\n mqtt_statestream:\n   password: <hidden>"; got != want {
		t.Errorf("a dry run's diff is\n%s\nwant\n%s", got, want)
	}
	if now, _ := editor.file("configuration.yaml"); now != configuration {
		t.Fatal("a dry run changed the file")
	}

	done := s.Call(t, "file_update", map[string]any{"file": "configuration.yaml", "old": webServer, "new": ""})
	holdsNoSecret(t, "file_update", done)
	check := acctest.Object(t, done["check"], "check")
	if changesOf(done) != "changed configuration.yaml: 4 lines taken out, 0 lines put in" || !acctest.IsBool(check["valid"], true) || !acctest.IsBool(done["reload"], true) || !slices.Equal(acctest.Texts(done["diff"]), acctest.Texts(dry["diff"])) {
		t.Errorf("the change answered %v", done)
	}
	if now, _ := editor.file("configuration.yaml"); now != strings.Replace(configuration, webServer, "", 1) {
		t.Errorf("the file holds\n%s", now)
	}

	undone := s.Call(t, "undo", map[string]any{"file": undoFileOf(t, done)})
	if !strings.HasPrefix(changesOf(undone), "undid the change file_update made to configuration.yaml at ") {
		t.Errorf("undo answered %v", undone)
	}
	if now, _ := editor.file("configuration.yaml"); now != configuration {
		t.Errorf("undone, the file holds\n%s", now)
	}
}

func TestACredentialKeepsItsValueThroughAnEdit(t *testing.T) {
	t.Parallel()

	stand, editor := editorAt(t, startingFiles())
	s := session(t, stand)
	statestream := "mqtt_statestream:\n  password: <hidden>\n  api_key: <hidden>\n"

	// kept, in order, while a line is added
	s.Call(t, "file_update", map[string]any{"file": "configuration.yaml", "old": statestream, "new": statestream + "  base_topic: home\n"})
	if now, _ := editor.file("configuration.yaml"); !strings.Contains(now, "mqtt_statestream:\n  password: hunter22\n  api_key: \"abc123\"\n  base_topic: home\n") || !strings.Contains(now, "    password: smtppass1   # the mail one\n") {
		t.Errorf("the file holds\n%s", now)
	}

	for _, c := range []struct {
		old, new, want string
	}{
		{statestream, "mqtt_statestream:\n  password: <hidden>\n", "the new text keeps 1 of the 2 hidden values it replaces: keep all of them, in their order, or none"},
		{"api_key: <hid", "api_key: x", "old starts or stops inside <hidden>: give all of it or none"},
		{"password: <hidden>", "password: x", "old is in configuration.yaml 2 times: give more of the text around it"},
		{"password: hunter22", "password: x", "old is not in configuration.yaml: give it as file_get shows it"},
		{"  after: shown\n", "  after: [\n", "the new configuration.yaml is not YAML, so it was not saved"},
	} {
		if said := s.CallErr(t, "file_update", map[string]any{"file": "configuration.yaml", "old": c.old, "new": c.new}); !strings.Contains(said, c.want) {
			t.Errorf("replacing %q with %q: %s, want %q", c.old, c.new, said, c.want)
		}
	}

	// dropped, all of them
	s.Call(t, "file_update", map[string]any{"file": "configuration.yaml", "old": "  password: <hidden>\n  api_key: <hidden>\n", "new": "  password: !secret statestream\n"})
	if now, _ := editor.file("configuration.yaml"); strings.Contains(now, "hunter22") || strings.Contains(now, "abc123") || !strings.Contains(now, "  password: !secret statestream\n  base_topic: home\n") || !strings.Contains(now, "smtppass1") {
		t.Errorf("the file holds\n%s", now)
	}
}

func TestAChangeThatBreaksTheConfigurationIsPutBack(t *testing.T) {
	t.Parallel()

	stand, editor := editorAt(t, startingFiles())
	s, undos := undoSession(t, stand)

	said := s.CallErr(t, "file_update", map[string]any{"file": "configuration.yaml", "old": "country_code: CA\n", "new": "country_code: CA\nbroken: yes\n"})
	if !strings.Contains(said, "the change made the configuration invalid, so configuration.yaml was put back as it was: Invalid config for 'broken' at configuration.yaml, line 7: the password <hidden> is not taken") {
		t.Errorf("a change that breaks the configuration: %s", said)
	}
	holdsNoSecret(t, "the refusal", said)
	if now, _ := editor.file("configuration.yaml"); now != configuration {
		t.Errorf("put back, the file holds\n%s", now)
	}
	if kept, _ := os.ReadDir(undos); len(kept) != 0 {
		t.Errorf("a change put back left undo files %v", kept)
	}
}

func TestAChangeThatBringsAWarningIsPutBackUnlessForced(t *testing.T) {
	t.Parallel()

	stand, editor := editorAt(t, startingFiles())
	s, undos := undoSession(t, stand)

	thing := map[string]any{"file": "configuration.yaml", "old": "country_code: CA\n", "new": "country_code: CA\nunknown_thing: yes\n"}
	said := s.CallErr(t, "file_update", thing)
	if !strings.Contains(said, "Home Assistant warns of the change and would not set up what the warning names, so configuration.yaml was put back as it was: Invalid config for 'unknown_thing' at configuration.yaml, line 21: no integration is called that. force keeps the change anyway") {
		t.Errorf("a change that brings a warning: %s", said)
	}
	if now, _ := editor.file("configuration.yaml"); now != configuration {
		t.Errorf("put back, the file holds\n%s", now)
	}
	if kept, _ := os.ReadDir(undos); len(kept) != 0 {
		t.Errorf("a change put back left undo files %v", kept)
	}

	thing["force"] = true
	forced := s.Call(t, "file_update", thing)
	if check := acctest.Object(t, forced["check"], "check"); check["warnings"] != "Invalid config for 'unknown_thing' at configuration.yaml, line 21: no integration is called that." || changesOf(forced) == "" {
		t.Errorf("forced, a change that brings a warning answered %v", forced)
	}
	if kept, _ := os.ReadDir(undos); len(kept) != 1 {
		t.Errorf("forced, a change kept the undo files %v", kept)
	}

	// the warning it had moves a line down, and is not new
	if got := s.Call(t, "file_update", map[string]any{"file": "configuration.yaml", "old": "  name: Home\n", "new": "  name: Home\n  time_zone: UTC\n"}); !acctest.IsBool(got["changed"], true) {
		t.Errorf("a change above a part warned of answered %v", got)
	}

	// only the warning the change brings is said
	said = s.CallErr(t, "file_update", map[string]any{"file": "configuration.yaml", "old": "unknown_thing: yes\n", "new": "unknown_thing: yes\nunknown_other: yes\n"})
	if !strings.Contains(said, "was put back as it was: Invalid config for 'unknown_other' at configuration.yaml, line 23: no integration is called that. force") || strings.Contains(said, "'unknown_thing'") {
		t.Errorf("a second warning: %s", said)
	}
}

func TestAWholeFileIsWrittenAndANewOneMade(t *testing.T) {
	t.Parallel()

	stand, editor := editorAt(t, startingFiles())
	s, _ := undoSession(t, stand)

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"file": "packages/heat.yaml", "old": "a", "new": "b"}, "there is no packages/heat.yaml in the configuration folder"},
		{map[string]any{"file": "packages/heat.yaml", "text": "climate:\n  password: <hidden>\n"}, "the new text has <hidden> in it, and packages/heat.yaml has no hidden value to keep"},
		{map[string]any{"file": "packages/heat.yaml", "text": "x: 1\n", "old": "a"}, "give text for the whole file, or old and new, not both"},
		{map[string]any{"file": "packages/heat.yaml"}, "give old and new, new empty to take old out, or text for the whole file"},
		{map[string]any{"file": "nowhere/heat.yaml", "text": "x: 1\n"}, "saving nowhere/heat.yaml"},
	} {
		if said := s.CallErr(t, "file_update", c.args); !strings.Contains(said, c.want) {
			t.Errorf("file_update %v: %s, want %q", c.args, said, c.want)
		}
	}

	made := s.Call(t, "file_update", map[string]any{"file": "packages/heat.yaml", "text": "climate: []\n"})
	if changesOf(made) != "made packages/heat.yaml, 1 line" || !slices.Equal(acctest.Texts(made["diff"]), []string{"@@ line 1 @@", "+climate: []"}) {
		t.Errorf("making a file answered %v", made)
	}
	if again := s.Call(t, "file_update", map[string]any{"file": "packages/heat.yaml", "text": "climate: []\n"}); acctest.IsBool(again["changed"], true) {
		t.Errorf("writing the same again answered %v", again)
	}
	s.Call(t, "undo", map[string]any{"file": undoFileOf(t, made)})
	if _, there := editor.file("packages/heat.yaml"); there {
		t.Error("undone, the file made is still there")
	}

	// a whole file keeps its credentials when they are kept in order
	whole := strings.Replace(strings.Replace(strings.Replace(configuration, "hunter22", "<hidden>", 1), `"abc123"`, "<hidden>", 1), "smtppass1   # the mail one", "<hidden>", 1)
	whole = strings.Replace(strings.Replace(whole, "-----BEGIN KEY-----", "<hidden>", 1), "AAAAKEY", "<hidden>", 1)
	s.Call(t, "file_update", map[string]any{"file": "configuration.yaml", "text": strings.Replace(whole, "name: Home", "name: Van", 1)})
	if now, _ := editor.file("configuration.yaml"); now != strings.Replace(configuration, "name: Home", "name: Van", 1) {
		t.Errorf("the whole file written holds\n%s", now)
	}
}
