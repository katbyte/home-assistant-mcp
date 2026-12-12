//go:build acceptance

package homeassistant_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
)

// toggled turns the pretend light on if it was off and off if it was on.
func toggled(ctx context.Context, t *testing.T, ha *homeassistantclient.Client) {
	t.Helper()

	if _, err := ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "light", Service: "toggle", Target: new(homeassistant.FieldsTarget{EntityId: sweepLight})}); err != nil {
		t.Fatalf("toggling %s: %v", sweepLight, err)
	}
}

// changes is a channel of the entities whose state a subscription says changed.
func changes() (heard chan homeassistant.EntityID, take func(json.RawMessage)) {
	heard = make(chan homeassistant.EntityID, 100)

	return heard, func(event json.RawMessage) {
		var changed struct {
			Data struct {
				EntityID homeassistant.EntityID `json:"entity_id"`
			} `json:"data"`
		}
		if json.Unmarshal(event, &changed) == nil {
			heard <- changed.Data.EntityID
		}
	}
}

// awaited reports whether an entity is among the ones heard to change before the wait is over.
func awaited(heard chan homeassistant.EntityID, entity homeassistant.EntityID, wait time.Duration) bool {
	timeout := time.After(wait)
	for {
		select {
		case changed := <-heard:
			if changed == entity {
				return true
			}
		case <-timeout:
			return false
		}
	}
}

// A real Home Assistant sends a state's change to a subscription that asked for them, and stops when the subscription is closed.
func TestASubscriptionHearsAStateChangeUntilItIsClosed(t *testing.T) {
	conn, ha := live(t)
	ctx := t.Context()

	heard, take := changes()
	sub, err := conn.Subscribe(ctx, "subscribe_events", map[string]any{"event_type": "state_changed"}, take)
	if err != nil {
		t.Fatal(err)
	}

	toggled(ctx, t, ha)
	// put back as it was, whatever the test makes of the rest
	t.Cleanup(func() { toggled(ktenv.CleanupContext(t), t, ha) })

	if !awaited(heard, sweepLight, 10*time.Second) {
		t.Fatalf("no change of %s was heard after it was toggled", sweepLight)
	}

	if err := sub.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sub.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the subscription did not end when closed")
	}

	// toggled twice more, so the light ends as the cleanup expects, and neither change is heard
	toggled(ctx, t, ha)
	toggled(ctx, t, ha)
	if awaited(heard, sweepLight, time.Second) {
		t.Errorf("a change of %s was heard after the subscription was closed", sweepLight)
	}
}

// A template is worked out at once and sent as the subscription's first event.
func TestASubscriptionToATemplateIsSentWhatItWorksOutTo(t *testing.T) {
	conn, _ := live(t)

	results := make(chan json.RawMessage, 10)
	sub, err := conn.Subscribe(t.Context(), "render_template", map[string]any{"template": "{{ 20 + 22 }}"}, func(event json.RawMessage) { results <- event })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close(ktenv.CleanupContext(t)) })

	select {
	case event := <-results:
		var worked struct {
			Result any `json:"result"`
		}
		if err := json.Unmarshal(event, &worked); err != nil || worked.Result != float64(42) {
			t.Errorf("the template worked out to %s (%v), want 42", event, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("nothing was sent for the template")
	}
}

// A connection kept alive stays up over a real Home Assistant's answers to its pings, and still takes calls.
func TestAConnectionKeptAliveStaysUp(t *testing.T) {
	conn, err := env.Connect(homeassistantws.KeepAlive(100 * time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	sub, err := conn.Subscribe(t.Context(), "render_template", map[string]any{"template": "{{ now() }}"}, func(json.RawMessage) {})
	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-sub.Done():
		t.Fatalf("the subscription ended within a second of pings: %v", sub.Err())
	case <-time.After(time.Second):
	}

	var config map[string]any
	if err := conn.Call(t.Context(), "get_config", nil, &config); err != nil || config["version"] == nil {
		t.Errorf("a call over a connection kept alive answered %v, %v", config["version"], err)
	}
}
