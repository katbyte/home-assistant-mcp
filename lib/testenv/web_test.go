package testenv

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/katbyte/pandorest/shapes"
)

func TestAPathIsFiledUnderTheAddressThatFitsItBest(t *testing.T) {
	t.Parallel()

	declared := []string{"/api/", "/api/states", "/api/states/{entity_id}", "/api/config/{domain}/config/{config_key}", "/api/config/config_entries/flow", "/api/config/config_entries/flow/{flow_id}", "/api/hassio/{path}", "/api/history/period", "/api/history/period/{datetime}", "/api/map_tiles/raster/{z}/{x}/{y}.png", "/api/hls/{token}/segment/{sequence}.m4s", "/api/hls/{token}/segment/{sequence}.{part_num}.m4s", "/api/hassio_ingress/{token}/{path}"}

	for path, want := range map[string]string{
		"/api/":                     "/api/",
		"/api/states":               "/api/states",
		"/api/states/light.kitchen": "/api/states/{entity_id}",
		"/api/config/automation/config/1700000001": "/api/config/{domain}/config/{config_key}",
		"/api/config/config_entries/flow":          "/api/config/config_entries/flow",
		"/api/config/config_entries/flow/abc":      "/api/config/config_entries/flow/{flow_id}",
		// the last part of an address takes the rest of a path
		"/api/hassio/addons/core_ssh/info": "/api/hassio/{path}",
		"/api/hassio_ingress/abc/a/b.js":   "/api/hassio_ingress/{token}/{path}",
		// or none of it, after a slash
		"/api/hassio_ingress/abc/":             "/api/hassio_ingress/{token}/{path}",
		"/api/hassio_ingress/abc":              "",
		"/api/history/period":                  "/api/history/period",
		"/api/history/period/2026-12-01T00:00": "/api/history/period/{datetime}",
		// a part that is a name and more
		"/api/map_tiles/raster/0/0/0.png": "/api/map_tiles/raster/{z}/{x}/{y}.png",
		"/api/map_tiles/raster/0/0/0.jpg": "",
		"/api/hls/abc/segment/3.m4s":      "/api/hls/{token}/segment/{sequence}.m4s",
		"/api/nothing":                    "",
		"/somewhere/else":                 "",
	} {
		if got := Address(declared, path); got != want {
			t.Errorf("%s is filed under %q, want %q", path, got, want)
		}
	}
}

// pretendWeb is a server answering a few addresses as Home Assistant does, and the environment of a suite run against it with its answers
// to be noted in a folder holding the document that declares them.
func pretendWeb(t *testing.T, paths string) (e *Env, file string) {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer a-long-token":
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/api/states":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"entity_id": "light.kitchen", "state": "on"}]`))
		case strings.HasPrefix(r.URL.Path, "/api/states/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"entity_id": "light.kitchen", "state": "on", "attributes": {}}`))
		case r.URL.Path == "/api/error_log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("nothing went wrong"))
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message": "not found"}`))
		}
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "homeassistantweb-openapi-1.json"), []byte(`{"paths": {`+paths+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(dir, "homeassistantweb-answers-1.json")

	t.Setenv(EnvServer, server.URL)
	t.Setenv(EnvToken, "a-long-token")
	t.Setenv(EnvWebAnswers, file)

	e, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}

	return e, file
}

//nolint:paralleltest // pretendWeb sets the environment
func TestWhatTheWebAPIAnswersIsNotedUnderItsDeclaredAddress(t *testing.T) {
	e, file := pretendWeb(t, `"/api/states": {}, "/api/states/{entity_id}": {}, "/api/error_log": {}`)
	ctx := t.Context()

	web, err := e.Web()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := web.States.GetStates(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := web.States.GetStatesByEntityId(ctx, "light.kitchen"); err != nil {
		t.Fatal(err)
	}
	// a file of text is noted as a file, and a refusal is not noted
	if _, err := web.ErrorLog.GetErrorLog(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := web.Services.GetServices(ctx); err == nil {
		t.Fatal("an address the pretend server does not answer went well")
	}
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}

	kept, err := shapes.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 3 || kept["GET /api/states"].Kind() != shapes.Array || kept["GET /api/states/{entity_id}"].Fields["state"].Kind() != shapes.String || kept["GET /api/error_log"].Kind() != shapes.NotJSON {
		t.Errorf("noted %v, want the list of states, the one state and the log as a file", kept)
	}
}

//nolint:paralleltest // pretendWeb sets the environment
func TestAnAnswerAtAnAddressTheDocumentDoesNotDeclareFailsTheSave(t *testing.T) {
	e, file := pretendWeb(t, `"/api/error_log": {}`)

	web, err := e.Web()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := web.States.GetStates(t.Context()); err != nil {
		t.Fatal(err)
	}

	if err := e.Save(); err == nil || !strings.Contains(err.Error(), "GET /api/states was answered, and is no address the web API's document declares") {
		t.Fatalf("saving = %v, want it refused over the address no document declares", err)
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("the file of answers was written all the same")
	}
}

func TestNotingTheWebAPINeedsItsDocument(t *testing.T) {
	t.Setenv(EnvServer, "http://127.0.0.1:1")
	t.Setenv(EnvToken, "a-long-token")
	t.Setenv(EnvWebAnswers, filepath.Join(t.TempDir(), "homeassistantweb-answers-1.json"))

	e, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Web(); err == nil || !strings.Contains(err.Error(), "make spec") {
		t.Fatalf("a client with no document to file answers by = %v, want it refused saying what writes one", err)
	}
}
