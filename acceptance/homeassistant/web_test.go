//go:build acceptance

package homeassistant_test

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
	"github.com/katbyte/pandorest/client"
)

// webCalls is every request the suite sent the web API, for the check at the end of a whole run.
var webCalls client.Calls

// web is a client of the Home Assistant's web API.
func web(t *testing.T) *homeassistantwebclient.Client {
	t.Helper()

	api, err := env.Web(client.WithCalls(&webCalls))
	if err != nil {
		t.Fatal(err)
	}

	return api
}

// refusedWith reports whether an error is the web API refusing with a status.
func refusedWith(err error, status int) bool {
	return err != nil && client.StatusCode(err) == status
}

// A state that belongs to nothing is set, changed, read, listed and removed.
func TestAStateIsSetReadAndRemovedOverTheWebAPI(t *testing.T) {
	api := web(t)
	ctx := t.Context()

	const entity = "sensor.suite_web_state"
	_, _ = api.States.DeleteStatesByEntityId(ctx, entity)
	t.Cleanup(func() { _, _ = api.States.DeleteStatesByEntityId(ktenv.CleanupContext(t), entity) })

	// made answers 201, and changed 200
	made, err := api.States.PostStatesByEntityId(ctx, entity, raw(t, map[string]any{"state": "1", "attributes": map[string]any{"unit_of_measurement": "suites"}}))
	if err != nil {
		t.Fatal(err)
	}
	if made.HttpResponse.StatusCode != http.StatusCreated {
		t.Errorf("setting a state nothing had answered %d, want 201", made.HttpResponse.StatusCode)
	}
	changed, err := api.States.PostStatesByEntityId(ctx, entity, raw(t, map[string]any{"state": "2"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, changed.Answer); changed.HttpResponse.StatusCode != http.StatusOK || got["state"] != "2" || got["entity_id"] != entity {
		t.Errorf("changing it answered %d %v, want 200 and the state as 2", changed.HttpResponse.StatusCode, got)
	}

	read, err := api.States.GetStatesByEntityId(ctx, entity)
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, read.Answer); got["state"] != "2" {
		t.Errorf("read back as %v, want the state as 2", got)
	}

	all, err := api.States.GetStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, state := range said[[]map[string]any](t, all.Answer) {
		listed = listed || state["entity_id"] == entity
	}
	if !listed {
		t.Error("the state set is not among all the states")
	}

	if _, err := api.States.DeleteStatesByEntityId(ctx, entity); err != nil {
		t.Fatal(err)
	}
	if _, err := api.States.GetStatesByEntityId(ctx, entity); !refusedWith(err, http.StatusNotFound) {
		t.Errorf("reading the state after it was removed = %v, want a 404", err)
	}
}

// kind is one of the three files of things Home Assistant keeps and has the same three addresses for.
type kind struct {
	name string
	// the field an item's name is in, and what makes one of them beside its name
	named string
	rest  map[string]any
	write func(ctx context.Context, key string, body json.RawMessage) error
	read  func(ctx context.Context, key string) (any, error)
	drop  func(ctx context.Context, key string) error
}

// kinds are the automations, the scripts and the scenes.
func kinds(api *homeassistantwebclient.Client) []kind {
	return []kind{
		{
			"automation", "alias",
			map[string]any{"triggers": []any{map[string]any{"trigger": "event", "event_type": "suite_web_never"}}, "actions": []any{}},
			func(ctx context.Context, key string, body json.RawMessage) error {
				_, err := api.Config.PostConfigAutomationConfigByConfigKey(ctx, key, body)

				return err
			},
			func(ctx context.Context, key string) (any, error) {
				res, err := api.Config.GetConfigAutomationConfigByConfigKey(ctx, key)

				return res.Answer, err
			},
			func(ctx context.Context, key string) error {
				_, err := api.Config.DeleteConfigAutomationConfigByConfigKey(ctx, key)

				return err
			},
		},
		{
			"script", "alias",
			map[string]any{"sequence": []any{}},
			func(ctx context.Context, key string, body json.RawMessage) error {
				_, err := api.Config.PostConfigScriptConfigByConfigKey(ctx, key, body)

				return err
			},
			func(ctx context.Context, key string) (any, error) {
				res, err := api.Config.GetConfigScriptConfigByConfigKey(ctx, key)

				return res.Answer, err
			},
			func(ctx context.Context, key string) error {
				_, err := api.Config.DeleteConfigScriptConfigByConfigKey(ctx, key)

				return err
			},
		},
		{
			"scene", "name",
			map[string]any{"entities": map[string]any{}},
			func(ctx context.Context, key string, body json.RawMessage) error {
				_, err := api.Config.PostConfigSceneConfigByConfigKey(ctx, key, body)

				return err
			},
			func(ctx context.Context, key string) (any, error) {
				res, err := api.Config.GetConfigSceneConfigByConfigKey(ctx, key)

				return res.Answer, err
			},
			func(ctx context.Context, key string) error {
				_, err := api.Config.DeleteConfigSceneConfigByConfigKey(ctx, key)

				return err
			},
		},
	}
}

// An automation, a script and a scene are each written to their file, read back, renamed and removed, and what was written is running.
func TestAnAutomationAScriptAndASceneAreWrittenReadAndRemovedOverTheWebAPI(t *testing.T) {
	api := web(t)
	ctx := t.Context()

	const key = "suite_web_file"
	for _, k := range kinds(api) {
		t.Run(k.name, func(t *testing.T) {
			_ = k.drop(ctx, key)
			t.Cleanup(func() { _ = k.drop(context.WithoutCancel(ctx), key) })

			for _, name := range []string{"Suite Web File", "Suite Web File Renamed"} {
				body := map[string]any{k.named: name}
				maps.Copy(body, k.rest)
				if err := k.write(ctx, key, raw(t, body)); err != nil {
					t.Fatalf("writing the %s: %v", k.name, err)
				}

				read, err := k.read(ctx, key)
				if err != nil {
					t.Fatalf("reading the %s: %v", k.name, err)
				}
				if got := said[map[string]any](t, read); got[k.named] != name {
					t.Errorf("the %s reads back as %v, want it named %s", k.name, got, name)
				}
			}

			// what the file holds is what runs, once it has been read again: the thing is there to be found by the name it was last given
			running := false
			for range 50 {
				all, err := api.States.GetStates(ctx)
				if err != nil {
					t.Fatal(err)
				}
				for _, state := range said[[]map[string]any](t, all.Answer) {
					running = running || strings.HasPrefix(textOf(state["entity_id"]), k.name+".") && said[map[string]any](t, state["attributes"])["friendly_name"] == "Suite Web File Renamed"
				}
				if running {
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			if !running {
				t.Errorf("no %s called Suite Web File Renamed is running ten seconds after it was written", k.name)
			}

			if err := k.drop(ctx, key); err != nil {
				t.Fatalf("removing the %s: %v", k.name, err)
			}
			if _, err := k.read(ctx, key); !refusedWith(err, http.StatusNotFound) {
				t.Errorf("reading the %s after it was removed = %v, want a 404", k.name, err)
			}
		})
	}
}

// A service is called on the pretend light, which answers the states it changed, and one that answers is asked for what it answers.
func TestAServiceIsCalledOverTheWebAPI(t *testing.T) {
	api := web(t)
	ctx := t.Context()

	toggle := func(ctx context.Context) []map[string]any {
		res, err := api.Services.PostServicesByDomainByService(ctx, "light", "toggle", raw(t, map[string]any{"entity_id": sweepLight}))
		if err != nil {
			t.Fatal(err)
		}

		return said[[]map[string]any](t, res.Answer)
	}

	before, err := api.States.GetStatesByEntityId(ctx, string(sweepLight))
	if err != nil {
		t.Fatal(err)
	}
	was := said[map[string]any](t, before.Answer)["state"]

	changed := toggle(ctx)
	t.Cleanup(func() { toggle(ktenv.CleanupContext(t)) })

	found := false
	for _, state := range changed {
		found = found || state["entity_id"] == string(sweepLight) && state["state"] != was
	}
	if !found {
		t.Errorf("toggling the light answered %v, want the light with a state other than %v", changed, was)
	}

	// a service that answers something is only called when asked to answer it
	forecast := raw(t, map[string]any{"entity_id": "weather.demo_weather_south", "type": "daily"})
	if _, err := api.Services.PostServicesByDomainByService(ctx, "weather", "get_forecasts", forecast); !refusedWith(err, http.StatusBadRequest) {
		t.Errorf("a service that answers, called without asking for its answer = %v, want a 400", err)
	}
	res, err := api.Services.PostServicesByDomainByService(ctx, "weather", "get_forecasts", forecast, "1")
	if err != nil {
		t.Fatal(err)
	}
	answer := said[map[string]map[string]any](t, said[map[string]any](t, res.Answer)["service_response"])
	if days := said[[]any](t, answer["weather.demo_weather_south"]["forecast"]); len(days) == 0 {
		t.Errorf("the forecast asked for is %v, want some days", answer)
	}
}

// An event fired over the web API is heard by a subscription on the socket.
func TestAnEventFiredOverTheWebAPIIsHeard(t *testing.T) {
	conn, _ := live(t)
	api := web(t)
	ctx := t.Context()

	heard := make(chan map[string]any, 10)
	sub, err := conn.Subscribe(ctx, "subscribe_events", map[string]any{"event_type": "suite_web_event"}, func(event json.RawMessage) {
		var e struct {
			Data map[string]any `json:"data"`
		}
		if json.Unmarshal(event, &e) == nil {
			heard <- e.Data
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close(ktenv.CleanupContext(t)) })

	fired, err := api.Events.PostEventsByEventType(ctx, "suite_web_event", raw(t, map[string]any{"from": "the suite"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, fired.Answer)["message"]; got != "Event suite_web_event fired." {
		t.Errorf("firing answered %v", got)
	}

	select {
	case data := <-heard:
		if data["from"] != "the suite" {
			t.Errorf("the event heard carries %v, want what was sent", data)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the event fired was not heard in ten seconds")
	}

	// and the list of what is listened for has it
	listened, err := api.Events.GetEvents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range said[[]map[string]any](t, listened.Answer) {
		found = found || e["event"] == "suite_web_event"
	}
	if !found {
		t.Error("the event subscribed to is not among those listened for")
	}
}

// A template is worked out by the server, and one that cannot be is refused.
func TestATemplateIsRenderedOverTheWebAPI(t *testing.T) {
	api := web(t)
	ctx := t.Context()

	res, err := api.Template.PostTemplate(ctx, raw(t, map[string]any{"template": "{{ states('" + string(sweepLight) + "') in ['on', 'off'] }} and {{ word | upper }}", "variables": map[string]any{"word": "suite"}}))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.HttpResponse.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "True and SUITE" {
		t.Errorf("rendered as %q, want True and SUITE", body)
	}

	if _, err := api.Template.PostTemplate(ctx, raw(t, map[string]any{"template": "{{ nothing | no_such_filter }}"})); !refusedWith(err, http.StatusBadRequest) {
		t.Errorf("a template that cannot be worked out = %v, want a 400", err)
	}
}

// The configuration files are checked, and the server says what it is and that it runs.
func TestTheServerSaysWhatItIsOverTheWebAPI(t *testing.T) {
	api := web(t)
	ctx := t.Context()

	running, err := api.Api.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, running.Answer)["message"]; got != "API running." {
		t.Errorf("the API says %v", got)
	}

	config, err := api.Config.GetConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, config.Answer); got["version"] != "2026.12.1" || got["state"] != "RUNNING" {
		t.Errorf("the server says it is version %v and %v, want 2026.12.1 and RUNNING", got["version"], got["state"])
	}

	checked, err := api.Config.PostConfigCoreCheckConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, checked.Answer); got["result"] != "valid" || got["errors"] != nil {
		t.Errorf("the configuration files check as %v, want valid with no errors", got)
	}

	state, err := api.Core.GetCoreState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, state.Answer)["state"]; got != "RUNNING" {
		t.Errorf("the core says it is %v", got)
	}
}
