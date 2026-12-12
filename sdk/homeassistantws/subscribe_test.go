package homeassistantws_test

import (
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/pandorest/client"
)

// What the subscription tests subscribe with, as the client names it and as Home Assistant takes it.
const (
	subscribeMethod  = "subscribe_events"
	subscribeCommand = "subscribe_events"
)

// heard collects the events a subscription hands over.
type heard struct {
	mu     sync.Mutex
	events []string
	more   chan struct{}
}

func newHeard() *heard { return &heard{more: make(chan struct{}, 100)} }

// take is what a subscription hands its events to.
func (h *heard) take(event json.RawMessage) {
	h.mu.Lock()
	h.events = append(h.events, string(event))
	h.mu.Unlock()

	h.more <- struct{}{}
}

// wait is the events heard once there are n of them, or the test fails.
func (h *heard) wait(t *testing.T, n int) []string {
	t.Helper()

	for {
		h.mu.Lock()
		got := append([]string(nil), h.events...)
		h.mu.Unlock()

		if len(got) >= n {
			return got
		}

		select {
		case <-h.more:
		case <-time.After(5 * time.Second):
			t.Fatalf("heard %d events %v, want %d", len(got), got, n)
		}
	}
}

// ended waits for a subscription to end, or the test fails.
func ended(t *testing.T, sub *homeassistantws.Subscription) {
	t.Helper()

	select {
	case <-sub.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the subscription did not end")
	}
}

func TestASubscriptionHearsItsEventsInOrderUntilItIsClosed(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Stream(subscribeCommand)
	conn := connected(t, home)

	events := newHeard()
	sub, err := conn.Subscribe(t.Context(), subscribeMethod, map[string]any{"event_type": "state_changed"}, events.take)
	if err != nil {
		t.Fatal(err)
	}
	if sent := home.Sent(subscribeCommand); len(sent) != 1 || string(sent[0]["event_type"]) != `"state_changed"` {
		t.Errorf("subscribed with %v, want the event type sent by name", sent)
	}

	for i := range 3 {
		if to := home.Event(subscribeCommand, map[string]int{"n": i}); to != 1 {
			t.Fatalf("the event went to %d subscriptions, want 1", to)
		}
	}
	if got := events.wait(t, 3); got[0] != `{"n":0}` || got[1] != `{"n":1}` || got[2] != `{"n":2}` {
		t.Errorf("heard %v, want the three events in the order sent", got)
	}

	if err := sub.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	ended(t, sub)
	if sub.Err() != nil {
		t.Errorf("a subscription closed on purpose ended with %v, want nothing", sub.Err())
	}

	// Home Assistant was told which subscription to end, by the number it was sent as, and sends it nothing more
	if told := home.Sent("unsubscribe_events"); len(told) != 1 || string(told[0]["subscription"]) != strconv.Itoa(1) {
		t.Errorf("ended with %v, want subscription 1 named", told)
	}
	if to := home.Event(subscribeCommand, "late"); to != 0 {
		t.Errorf("an event after closing went to %d subscriptions, want none", to)
	}
	if err := sub.Close(t.Context()); err != nil {
		t.Errorf("closing twice: %v", err)
	}
}

func TestTwoSubscriptionsEachHearOnlyTheirOwnEvents(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Stream(subscribeCommand)
	home.Stream("render_template")
	conn := connected(t, home)

	states, templates := newHeard(), newHeard()
	if _, err := conn.Subscribe(t.Context(), subscribeMethod, nil, states.take); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Subscribe(t.Context(), "render_template", map[string]string{"template": "{{ 1 + 1 }}"}, templates.take); err != nil {
		t.Fatal(err)
	}

	home.Event("render_template", map[string]int{"result": 2})
	home.Event(subscribeCommand, "a state")

	if got := templates.wait(t, 1); len(got) != 1 || got[0] != `{"result":2}` {
		t.Errorf("the template's subscription heard %v", got)
	}
	if got := states.wait(t, 1); len(got) != 1 || got[0] != `"a state"` {
		t.Errorf("the states' subscription heard %v", got)
	}
}

func TestASubscriptionHomeAssistantRefusesIsACallError(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Refuse(subscribeCommand, "unauthorized", "Unauthorized")
	conn := connected(t, home)

	_, err := conn.Subscribe(t.Context(), subscribeMethod, nil, func(json.RawMessage) {})
	if refused, ok := errors.AsType[*client.CallError](err); !ok || refused.ErrName != "unauthorized" {
		t.Fatalf("a refused subscription = %v, want a call error with Home Assistant's code", err)
	}

	if _, err := conn.Subscribe(t.Context(), subscribeMethod, nil, nil); err == nil {
		t.Error("a subscription with nothing to hand its events to was taken")
	}
}

func TestASubscriptionEndsWhenItsConnectionGoesAway(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Stream(subscribeCommand)
	conn := connected(t, home)

	events := newHeard()
	sub, err := conn.Subscribe(t.Context(), subscribeMethod, nil, events.take)
	if err != nil {
		t.Fatal(err)
	}
	home.Event(subscribeCommand, "before")
	events.wait(t, 1)

	home.Drop()
	ended(t, sub)
	if !errors.Is(sub.Err(), homeassistantws.ErrLost) {
		t.Errorf("ended with %v, want ErrLost", sub.Err())
	}
	// nothing is left to end at Home Assistant, which forgot the subscription with the connection
	if err := sub.Close(t.Context()); err != nil {
		t.Errorf("closing a subscription that was lost: %v", err)
	}
}

func TestASlowListenerHoldsUpNoCallAndNoOtherSubscription(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Stream(subscribeCommand)
	home.Stream("render_template")
	home.Answer("get_states", []string{})
	conn := connected(t, home)

	stuck, release := make(chan struct{}, 10), make(chan struct{})
	if _, err := conn.Subscribe(t.Context(), subscribeMethod, nil, func(json.RawMessage) {
		stuck <- struct{}{}
		<-release
	}); err != nil {
		t.Fatal(err)
	}
	defer close(release)

	quick := newHeard()
	if _, err := conn.Subscribe(t.Context(), "render_template", nil, quick.take); err != nil {
		t.Fatal(err)
	}

	home.Event(subscribeCommand, 1)
	home.Event(subscribeCommand, 2)
	<-stuck

	if err := conn.Call(t.Context(), "get_states", nil, nil); err != nil {
		t.Fatalf("a call while a listener is stuck: %v", err)
	}
	home.Event("render_template", "still heard")
	quick.wait(t, 1)
}

func TestAConnectionThatOnlyReadsRefusesASubscriptionItIsNotToldOnlyReads(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Stream(subscribeCommand)
	conn := connected(t, home, homeassistantws.ReadsOnly(func(method string) bool { return method == "render_template" }))

	if _, err := conn.Subscribe(t.Context(), subscribeMethod, nil, func(json.RawMessage) {}); !errors.Is(err, homeassistantws.ErrOnlyReads) {
		t.Fatalf("a subscription not named a read = %v, want ErrOnlyReads", err)
	}
	if len(home.Sent(subscribeCommand)) != 0 || home.Logins() != 0 {
		t.Error("the refused subscription reached the Home Assistant")
	}
}

func TestAConnectionKeptAlivePingsAndIsClosedWhenAPingGoesUnanswered(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Stream(subscribeCommand)
	conn := connected(t, home, homeassistantws.KeepAlive(20*time.Millisecond))

	sub, err := conn.Subscribe(t.Context(), subscribeMethod, nil, func(json.RawMessage) {})
	if err != nil {
		t.Fatal(err)
	}

	// answered pings keep it up
	for deadline := time.Now().Add(5 * time.Second); home.Pings() < 3; {
		if time.Now().After(deadline) {
			t.Fatalf("%d pings were sent, want them to keep coming", home.Pings())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if home.Logins() != 1 || sub.Err() != nil {
		t.Fatalf("a connection whose pings are answered was dialled %d times and its subscription ended with %v", home.Logins(), sub.Err())
	}

	// a Home Assistant that has hung is found out, and what was waiting on it is told
	home.IgnorePings()
	ended(t, sub)
	if !errors.Is(sub.Err(), homeassistantws.ErrLost) {
		t.Errorf("ended with %v, want ErrLost", sub.Err())
	}
}
