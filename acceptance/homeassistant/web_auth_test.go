//go:build acceptance

package homeassistant_test

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
	"github.com/katbyte/pandorest/client"
)

// asForm is fields as the form the token address takes, and the form's content type.
func asForm(fields ...string) (body *strings.Reader, contentType string) {
	form := url.Values{}
	for i := 0; i+1 < len(fields); i += 2 {
		form.Set(fields[i], fields[i+1])
	}

	return strings.NewReader(form.Encode()), "application/x-www-form-urlencoded"
}

// Someone logs in with a name and a password, and the token that gets them is used, renewed and taken back.
func TestALoginIsWalkedThroughAndItsTokenUsedRenewedAndRevoked(t *testing.T) {
	api := web(t)
	ctx := t.Context()

	name, password := os.Getenv("HOME_ASSISTANT_TEST_USERNAME"), os.Getenv("HOME_ASSISTANT_TEST_PASSWORD")
	if name == "" || password == "" {
		t.Fatal("HOME_ASSISTANT_TEST_USERNAME and HOME_ASSISTANT_TEST_PASSWORD are not set: .scripts/testenv.sh prints them")
	}
	// who is logging in: an app, named by the address it would send whoever logged in back to
	app := env.Server + "/"

	providers, err := api.Auth.GetAuthProviders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ways := said[struct {
		Providers []map[string]any `json:"providers"`
	}](t, providers.Answer).Providers
	if len(ways) == 0 || ways[0]["type"] != "homeassistant" {
		t.Fatalf("the ways to log in are %v, want Home Assistant's own first", ways)
	}

	flow := startLogin(ctx, t, api)

	// the wrong password is asked for again, with what was wrong
	wrong, err := api.Auth.PostAuthLoginFlowByFlowId(ctx, flow, raw(t, map[string]any{"client_id": app, "username": name, "password": "not-the-password"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, wrong.Answer); got["type"] != "form" || said[map[string]string](t, got["errors"])["base"] != "invalid_auth" {
		t.Errorf("the wrong password ended in %v, want the question again saying it was wrong", got)
	}

	right, err := api.Auth.PostAuthLoginFlowByFlowId(ctx, flow, raw(t, map[string]any{"client_id": app, "username": name, "password": password}))
	if err != nil {
		t.Fatal(err)
	}
	done := said[map[string]any](t, right.Answer)
	code := textOf(done["result"])
	if done["type"] != "create_entry" || code == "" {
		t.Fatalf("the right password ended in a %v, want a code to get a token with", done["type"])
	}

	// the code gets a token that lasts a while, and one to get the next with
	body, kind := asForm("grant_type", "authorization_code", "code", code, "client_id", app)
	got, err := api.Auth.PostAuthToken(ctx, body, kind)
	if err != nil {
		t.Fatal(err)
	}
	tokens := said[map[string]any](t, got.Answer)
	access, refresh := textOf(tokens["access_token"]), textOf(tokens["refresh_token"])
	if access == "" || refresh == "" || tokens["token_type"] != "Bearer" {
		t.Fatal("the code got no token and one to renew it with")
	}

	as, err := homeassistantwebclient.New(env.Server, access, client.WithSecrets(refresh))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := as.Api.Get(ctx); err != nil {
		t.Fatalf("asking as whoever logged in: %v", err)
	}

	// a code is good once
	body, kind = asForm("grant_type", "authorization_code", "code", code, "client_id", app)
	if _, err := api.Auth.PostAuthToken(ctx, body, kind); !refusedWith(err, http.StatusBadRequest) {
		t.Errorf("the code used a second time = %v, want a 400", err)
	}

	body, kind = asForm("grant_type", "refresh_token", "refresh_token", refresh, "client_id", app)
	renewed, err := api.Auth.PostAuthToken(ctx, body, kind)
	if err != nil {
		t.Fatal(err)
	}
	// the next token is the same text when it is made in the same second as the last, so only that there is one is checked
	if textOf(said[map[string]any](t, renewed.Answer)["access_token"]) == "" {
		t.Error("renewing got no token")
	}

	// taken back, it renews nothing, and the token it got stops working
	body, kind = asForm("token", refresh)
	if _, err := api.Auth.PostAuthRevoke(ctx, body, kind); err != nil {
		t.Fatal(err)
	}
	body, kind = asForm("grant_type", "refresh_token", "refresh_token", refresh, "client_id", app)
	if _, err := api.Auth.PostAuthToken(ctx, body, kind); !refusedWith(err, http.StatusBadRequest) {
		t.Errorf("renewing with what was taken back = %v, want a 400", err)
	}
	if _, err := as.Api.Get(ctx); !refusedWith(err, http.StatusUnauthorized) {
		t.Errorf("asking with a token whose login was taken back = %v, want a 401", err)
	}
}

// A login that was started is given up, and then is no login to go on with.
func TestALoginIsGivenUp(t *testing.T) {
	api := web(t)
	ctx := t.Context()

	flow := startLogin(ctx, t, api)
	if _, err := api.Auth.DeleteAuthLoginFlowByFlowId(ctx, flow); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Auth.PostAuthLoginFlowByFlowId(ctx, flow, raw(t, map[string]any{"client_id": env.Server + "/", "username": "nobody", "password": "nothing"})); !refusedWith(err, http.StatusNotFound) {
		t.Errorf("going on with a login that was given up = %v, want a 404", err)
	}
}

// A home that has an owner is not set up a second time: every step of setting one up is refused.
func TestSettingUpAHomeThatHasAnOwnerIsRefused(t *testing.T) {
	api := web(t)
	ctx := t.Context()

	steps, err := api.Onboarding.GetOnboarding(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range said[[]map[string]any](t, steps.Answer) {
		if !said[bool](t, step["done"]) {
			t.Errorf("the step %v of setting the home up is not done", step["step"])
		}
	}

	// the steps anyone may take while there is no owner say the home has one, and the rest that they were taken
	form, kind := upload(t, "suite-web.tar", "application/x-tar", []byte("no backup"))
	for step, refused := range map[string]struct {
		err    error
		status int
	}{
		"making the owner":       {second(api.Onboarding.PostOnboardingUsers(ctx, homeassistantweb.PostOnboardingUsersRequest{Name: "Suite Second Owner", Username: "suite-second-owner", Password: "suite-second-owner", ClientId: env.Server + "/", Language: "en"})), http.StatusForbidden},
		"the home's settings":    {second(api.Onboarding.PostOnboardingCoreConfig(ctx)), http.StatusForbidden},
		"the analytics question": {second(api.Onboarding.PostOnboardingAnalytics(ctx)), http.StatusForbidden},
		"the integrations":       {second(api.Onboarding.PostOnboardingIntegration(ctx, homeassistantweb.PostOnboardingIntegrationRequest{ClientId: env.Server + "/", RedirectUri: env.Server + "/"})), http.StatusForbidden},
		"restoring a backup":     {second(api.Onboarding.PostOnboardingBackupRestore(ctx, homeassistantweb.PostOnboardingBackupRestoreRequest{AgentId: "backup.local", BackupId: "suite-none"})), http.StatusUnauthorized},
		"sending a backup":       {second(api.Onboarding.PostOnboardingBackupUpload(ctx, form, kind)), http.StatusUnauthorized},
	} {
		if !refusedWith(refused.err, refused.status) {
			t.Errorf("%s, on a home that has an owner = %v, want a %d", step, refused.err, refused.status)
		}
	}

	// waiting for an integration to load is no step of its own, and is answered whenever it is asked
	waited, err := api.Onboarding.PostOnboardingIntegrationWait(ctx, homeassistantweb.PostOnboardingIntegrationWaitRequest{Domain: "sun"})
	if err != nil {
		t.Fatal(err)
	}
	if !said[bool](t, said[map[string]any](t, waited.Answer)["integration_loaded"]) {
		t.Errorf("waiting for the sun to load answered %v, want it loaded", waited.Answer)
	}
}

// second is the error of a call that answers something and an error.
func second[T any](_ T, err error) error {
	return err
}
