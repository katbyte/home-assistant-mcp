//go:build acceptance

package homeassistant_test

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// pages is where Home Assistant serves an app's page, and the cookie a session for it is sent in.
const (
	pages       = "/api/hassio_ingress/"
	pageSession = "ingress_session"
)

// An app's page is opened through Home Assistant as its sidebar opens one: Home Assistant gives the page's address and a session, and the
// page is asked for with the session as a cookie, each way it can be asked. Without the session it is refused. Only Home Assistant OS runs
// apps, so the container skips it.
func TestAnAppsPageIsOpenedThroughHomeAssistant(t *testing.T) {
	app := testenv.App()
	if app == "" {
		t.Skip("only Home Assistant OS runs apps, and this Home Assistant runs in a container")
	}
	_, ha := live(t)
	ctx, after := t.Context(), ktenv.CleanupContext(t)

	supervisor := func(endpoint string, data map[string]any) {
		t.Helper()
		if _, err := ha.Supervisor.Api(ctx, homeassistant.SupervisorApiFields{Endpoint: endpoint, Method: "post", Data: data, Timeout: client.NullableOf(600.0)}); err != nil {
			t.Fatalf("%s: %v", endpoint, err)
		}
	}

	// the machine reaches no internet, which the Supervisor otherwise checks before it installs anything
	supervisor("/jobs/options", map[string]any{"ignore_conditions": []string{"internet_host"}})
	t.Cleanup(func() {
		_, _ = ha.Supervisor.Api(after, homeassistant.SupervisorApiFields{Endpoint: "/jobs/options", Method: "post", Data: map[string]any{"ignore_conditions": []string{}}})
	})
	supervisor("/store/addons/"+app+"/install", nil)
	t.Cleanup(func() {
		_, _ = ha.Supervisor.Api(after, homeassistant.SupervisorApiFields{Endpoint: "/addons/" + app + "/uninstall", Method: "post", Data: map[string]any{"remove_config": true}})
	})
	supervisor("/addons/"+app+"/start", nil)

	info, err := ha.SupervisorIngress.Info(ctx, homeassistant.SupervisorIngressInfoFields{Slug: app})
	if err != nil {
		t.Fatal(err)
	}
	page := info.IngressUrl
	token, _, _ := strings.Cut(strings.TrimPrefix(page, pages), "/")
	if !strings.HasPrefix(page, pages) || token == "" {
		t.Fatalf("the pretend app's page is at %q, not under %s", page, pages)
	}

	got, err := ha.SupervisorIngress.Session(ctx, homeassistant.SupervisorIngressSessionFields{Slug: app})
	if err != nil {
		t.Fatal(err)
	}
	session := got.Session
	if session == "" {
		t.Fatal("Home Assistant gave no session for the pretend app's page")
	}
	if _, err := ha.SupervisorIngress.ValidateSession(ctx, homeassistant.SupervisorIngressValidateSessionFields{Session: session}); err != nil {
		t.Errorf("the session Home Assistant gave was not good: %v", err)
	}

	// the session is a cookie for the pages alone, as the sidebar sets it
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	server, err := url.Parse(env.Server + pages)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(server, []*http.Cookie{{Name: pageSession, Value: session, Path: pages, HttpOnly: true, SameSite: http.SameSiteStrictMode}}) //nolint:gosec // G124: the test server is plain http, which a cookie marked secure is never sent over
	signedIn, err := env.Web(client.WithCalls(&webCalls), client.WithCookies(jar))
	if err != nil {
		t.Fatal(err)
	}

	// the app's own web server takes a moment to start after the app does
	var text string
	if !acctest.EventuallyWithin(time.Minute, func() bool {
		opened, err := signedIn.HassioIngress.GetHassioIngressByTokenByPath(ctx, token, "")
		text = body(t, opened.Reader, err)

		return text == "tools suite app page"
	}) {
		t.Fatalf("the pretend app's page read %q", text)
	}

	asked := map[string]func(io.Reader) (func() (io.ReadCloser, string), error){
		http.MethodPost: func(in io.Reader) (func() (io.ReadCloser, string), error) {
			r, err := signedIn.HassioIngress.PostHassioIngressByTokenByPath(ctx, token, "cgi-bin/echo", in, "text/plain")
			return r.Reader, err
		},
		http.MethodPut: func(in io.Reader) (func() (io.ReadCloser, string), error) {
			r, err := signedIn.HassioIngress.PutHassioIngressByTokenByPath(ctx, token, "cgi-bin/echo", in, "text/plain")
			return r.Reader, err
		},
		http.MethodPatch: func(in io.Reader) (func() (io.ReadCloser, string), error) {
			r, err := signedIn.HassioIngress.PatchHassioIngressByTokenByPath(ctx, token, "cgi-bin/echo", in, "text/plain")
			return r.Reader, err
		},
		http.MethodDelete: func(in io.Reader) (func() (io.ReadCloser, string), error) {
			r, err := signedIn.HassioIngress.DeleteHassioIngressByTokenByPath(ctx, token, "cgi-bin/echo", in, "text/plain")
			return r.Reader, err
		},
	}
	for method, ask := range asked {
		reader, err := ask(strings.NewReader("hello"))
		if got, want := body(t, reader, err), "tools suite app page answered "+method; got != want {
			t.Errorf("asking the pretend app's page by %s answered %q, want %q", method, got, want)
		}
	}

	// with no session, the page is refused
	if _, err := web(t).HassioIngress.GetHassioIngressByTokenByPath(ctx, token, ""); err == nil {
		t.Error("the pretend app's page opened with no session")
	} else if client.StatusCode(err) != http.StatusUnauthorized {
		t.Errorf("the pretend app's page with no session answered %v, want it refused as unauthorised", err)
	}
}

// body is the text a page answered, trimmed, or what went wrong.
func body(t *testing.T, reader func() (io.ReadCloser, string), err error) string {
	t.Helper()

	if err != nil {
		return err.Error()
	}
	r, _ := reader()
	defer func() { _ = r.Close() }()
	text, err := io.ReadAll(r)
	if err != nil {
		return err.Error()
	}

	return strings.TrimSpace(string(text))
}
