package homeassistantws_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/pandorest/client"
)

// What the tests below say more than twice.
const (
	someToken = "a-token"
	deviceID  = "abc"
)

// connected is a connection to a stand-in, closed when the test ends.
func connected(t *testing.T, home *homeassistanttest.Home, opts ...homeassistantws.Option) *homeassistantws.Conn {
	t.Helper()

	conn, err := homeassistantws.New(home.Address(), homeassistanttest.Token, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return conn
}

func TestAnAddressIsTakenAsABrowserTakesIt(t *testing.T) {
	t.Parallel()

	for server, want := range map[string]string{
		"http://homeassistant.local:8123":   "ws://homeassistant.local:8123",
		"https://ha.example.net/":           "wss://ha.example.net",
		"homeassistant.local:8123":          "ws://homeassistant.local:8123",
		"https://example.net/homeassistant": "wss://example.net/homeassistant",
	} {
		conn, err := homeassistantws.New(server, someToken)
		if err != nil || conn.Address() != want {
			t.Errorf("%s is asked at %v (%v), want %s", server, conn, err, want)
		}
	}

	for name, c := range map[string]struct{ server, token, want string }{
		"no token":           {"http://homeassistant.local:8123", "", "long-lived access token"},
		"not http":           {"ftp://homeassistant.local", someToken, "reached over http or https"},
		"no address":         {"http://", someToken, "is not the address of a Home Assistant"},
		"nothing an address": {"http://[::1", someToken, "is not the address of a Home Assistant"},
	} {
		if _, err := homeassistantws.New(c.server, c.token); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want a refusal saying %q", name, err, c.want)
		}
	}
}

func TestACommandIsSentUnderItsOwnNameWithItsFieldsBesideIt(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Answer("config/device_registry/update", map[string]string{"id": deviceID})
	home.Answer("get_states", []string{})
	conn := connected(t, home)

	var answer struct {
		ID string `json:"id"`
	}
	if err := conn.Call(t.Context(), "config/device_registry/update", []any{map[string]any{"device_id": deviceID, "area_id": nil}}, &answer); err != nil || answer.ID != deviceID {
		t.Fatalf("answered %v, %v", answer, err)
	}

	sent := home.Sent("config/device_registry/update")
	if len(sent) != 1 || string(sent[0]["device_id"]) != strconv.Quote(deviceID) || string(sent[0]["area_id"]) != "null" {
		t.Errorf("the command was sent with %v", sent)
	}

	if err := conn.Call(t.Context(), "get_states", nil, nil); err != nil {
		t.Error(err)
	}
	if err := conn.Call(t.Context(), "get_states", []any{1, 2}, nil); err == nil || !strings.Contains(err.Error(), "one record") {
		t.Errorf("two values where a command takes one record: %v", err)
	}
	if err := conn.Call(t.Context(), "get_states", []any{"not a record"}, nil); err == nil || !strings.Contains(err.Error(), "sent by name") {
		t.Errorf("a value that is not a record: %v", err)
	}
}

func TestTheReleaseIsTheOneSaidAtLogin(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Release = "2027.1.0"
	conn := connected(t, home)

	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if release, err := conn.Version(t.Context()); err != nil || release != "2027.1.0" {
		t.Errorf("the release is %q, %v", release, err)
	}
	if home.Logins() != 1 {
		t.Errorf("logged in %d times for one connection", home.Logins())
	}
}

func TestAWrongTokenIsRefusedInWordsThatSaySo(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	conn, err := homeassistantws.New(home.Address(), "not-the-token")
	if err != nil {
		t.Fatal(err)
	}

	err = conn.Call(t.Context(), "get_states", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "refused the token") || strings.Contains(err.Error(), "not-the-token") {
		t.Errorf("a wrong token: %v", err)
	}
}

func TestAnAddressNothingAnswersAtIsAnErrorThatNamesIt(t *testing.T) {
	t.Parallel()

	conn, err := homeassistantws.New("http://127.0.0.1:1", someToken)
	if err != nil {
		t.Fatal(err)
	}

	if err := conn.Call(t.Context(), "get_states", nil, nil); err == nil || !strings.Contains(err.Error(), "reaching Home Assistant at ws://127.0.0.1:1") {
		t.Errorf("nothing at the address: %v", err)
	}
}

func TestARefusedCommandIsACallErrorWithItsCode(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Refuse("config/area_registry/delete", "not_found", "Area ID doesn't exist")
	conn := connected(t, home)

	for method, want := range map[string]string{"config/area_registry/delete": "not_found", "no.such.command": "unknown_command"} {
		err := conn.Call(t.Context(), method, nil, nil)
		refused, ok := errors.AsType[*client.CallError](err)
		if !ok || refused.ErrName != want || refused.Method != method || refused.Message == "" {
			t.Errorf("%s: %v, want a refusal with the code %s", method, err, want)
		}
	}
}

func TestAPingIsAnsweredThoughItsAnswerIsNoResult(t *testing.T) {
	t.Parallel()

	conn := connected(t, homeassistanttest.New(t))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := conn.Call(ctx, "ping", nil, nil); err != nil {
		t.Error(err)
	}
}

func TestManyCallsAtOnceEachGetTheirOwnAnswer(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Handle("echo", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) { return fields["n"], nil })
	conn := connected(t, home)

	var wg sync.WaitGroup
	for n := range 50 {
		wg.Go(func() {
			var got int
			if err := conn.Call(t.Context(), "echo", []any{map[string]int{"n": n}}, &got); err != nil || got != n {
				t.Errorf("call %d was answered %d, %v", n, got, err)
			}
		})
	}
	wg.Wait()

	if home.Logins() != 1 {
		t.Errorf("fifty calls logged in %d times, want once", home.Logins())
	}
}

func TestAConnectionThatWentAwayIsDialledAgainByTheNextCall(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	gate := make(chan struct{})
	home.Handle("slow", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		<-gate

		return "late", nil
	})
	home.Answer("get_states", []string{})
	conn := connected(t, home)

	failed := make(chan error, 1)
	go func() { failed <- conn.Call(t.Context(), "slow", nil, nil) }()
	for len(home.Sent("slow")) == 0 {
		time.Sleep(5 * time.Millisecond)
	}

	home.Drop()
	if err := <-failed; !errors.Is(err, homeassistantws.ErrLost) {
		t.Errorf("a call cut off mid-answer failed with %v, want ErrLost", err)
	}
	close(gate)

	if err := conn.Call(t.Context(), "get_states", nil, nil); err != nil {
		t.Errorf("the call after the connection went away: %v", err)
	}
	if home.Logins() != 2 {
		t.Errorf("logged in %d times, want once more after the connection went away", home.Logins())
	}
}

func TestACallGivesUpWhenItsContextEnds(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	gate := make(chan struct{})
	home.Handle("slow", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		<-gate

		return nil, nil
	})
	conn := connected(t, home)
	// let go before the connection is closed, which waits for the stand-in to say goodbye
	t.Cleanup(func() { close(gate) })

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := conn.Call(ctx, "slow", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a call past its deadline: %v", err)
	}
}

func TestEveryAnswerIsHandedToWhoeverAskedToHearThem(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Answer("get_states", []string{"a"})
	home.Refuse("refused", "no", "no")

	heard := map[string]string{}
	conn := connected(t, home, homeassistantws.WithAnswers(func(method string, answer json.RawMessage) { heard[method] = string(answer) }))

	_ = conn.Call(t.Context(), "get_states", nil, nil)
	_ = conn.Call(t.Context(), "refused", nil, nil)

	if len(heard) != 1 || heard["get_states"] != `["a"]` {
		t.Errorf("heard %v, want the one answer that was not a refusal", heard)
	}
}

func TestAnAnswerOfTheWrongShapeIsAnErrorThatNamesTheCommand(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Answer("get_states", "text where a list was expected")
	conn := connected(t, home)

	var states []string
	if err := conn.Call(t.Context(), "get_states", nil, &states); err == nil || !strings.Contains(err.Error(), "get_states: reading the answer") {
		t.Errorf("an answer of the wrong shape: %v", err)
	}
}

func TestAClosedConnectionDialsAgainWhenCalledOn(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Answer("get_states", []string{})
	conn := connected(t, home)

	if err := conn.Close(); err != nil {
		t.Errorf("closing a connection never dialled: %v", err)
	}
	for range 2 {
		if err := conn.Call(t.Context(), "get_states", nil, nil); err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
	}
	if home.Logins() != 2 {
		t.Errorf("logged in %d times across two closes", home.Logins())
	}
}

func TestAConnectionThatOnlyReadsRefusesAChangeWithoutSendingIt(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Answer("config/device_registry/list", []any{})
	conn := connected(t, home, homeassistantws.ReadsOnly(func(method string) bool { return method == "config/device_registry/list" }))

	if err := conn.Call(t.Context(), "config/device_registry/list", nil, nil); err != nil {
		t.Fatalf("a read on a connection that only reads: %v", err)
	}

	err := conn.Call(t.Context(), "config/device_registry/update", []any{map[string]any{"device_id": deviceID}}, nil)
	if !errors.Is(err, homeassistantws.ErrOnlyReads) || !strings.Contains(err.Error(), "config/device_registry/update") {
		t.Fatalf("a change on a connection that only reads = %v, want it refused naming the command", err)
	}

	if sent := home.Sent("config/device_registry/update"); len(sent) != 0 {
		t.Fatal("the change was sent to the Home Assistant before it was refused")
	}

	// the Supervisor is read and changed by the one command, and only a get reads
	home.Answer("supervisor/api", map[string]any{"addons": []any{}})
	if err := conn.Call(t.Context(), "supervisor/api", []any{map[string]any{"endpoint": "/addons", "method": "get"}}, nil); err != nil {
		t.Fatalf("a get from the Supervisor on a connection that only reads: %v", err)
	}
	if err := conn.Call(t.Context(), "supervisor/api", []any{map[string]any{"endpoint": "/addons/x/restart", "method": "post"}}, nil); !errors.Is(err, homeassistantws.ErrOnlyReads) {
		t.Fatalf("a post to the Supervisor on a connection that only reads = %v, want it refused", err)
	}
	if sent := home.Sent("supervisor/api"); len(sent) != 1 {
		t.Fatalf("the Supervisor was sent %d commands, want only the get", len(sent))
	}

	// an app's page is found and opened to read it, as the File editor's is
	for _, method := range []string{"supervisor/ingress/info", "supervisor/ingress/session"} {
		home.Answer(method, map[string]any{})
		if err := conn.Call(t.Context(), method, []any{map[string]any{"addon": "core_configurator"}}, nil); err != nil {
			t.Errorf("%s on a connection that only reads: %v", method, err)
		}
	}
}
