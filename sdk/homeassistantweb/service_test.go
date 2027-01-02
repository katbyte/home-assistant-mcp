package homeassistantweb

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/pandorest/client"
)

func TestWhatHomeAssistantSaidWentWrongIsReadFromItsAnswer(t *testing.T) {
	t.Parallel()

	for body, want := range map[string][]string{
		`{"message": "Entity not found."}`: {"Entity not found."},
		`{"message": "  "}`:                nil,
		`{"message": `:                     nil,
		// a setup's answers, each one that would not do
		`{"errors": {"state": "required key not provided", "name": "expected str"}}`: {"name: expected str", "state: required key not provided"},
		`{"errors": {}}`:    nil,
		"401: Unauthorized": {"401: Unauthorized"},
		// the web server's own answer for an address nothing has
		"404: Not Found":                  nil,
		"<html><body>login</body>":        nil,
		"":                                nil,
		strings.Repeat("x", maxMessage+1): nil,
	} {
		if got := errorMessages([]byte(body)); !slices.Equal(got, want) {
			t.Errorf("errorMessages(%q) = %q, want %q", body, got, want)
		}
	}
}

func TestAFailureIsExplainedWhereSomethingIsKnownOfIt(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		failure client.Failure
		want    string
	}{
		"a token refused":           {client.Failure{StatusCode: http.StatusUnauthorized, Credentialed: true}, "access token rejected"},
		"no token sent":             {client.Failure{StatusCode: http.StatusUnauthorized}, ""},
		"an address nothing has":    {client.Failure{StatusCode: http.StatusNotFound, Body: []byte("404: Not Found")}, "no such address"},
		"a thing that is not there": {client.Failure{StatusCode: http.StatusNotFound, Body: []byte(`{"message": "Entity not found."}`)}, ""},
		"anything else":             {client.Failure{StatusCode: http.StatusInternalServerError}, ""},
	} {
		if got := note(c.failure); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: note = %q, want it to say %q", name, got, c.want)
		}
	}
}

// A refusal reaches the caller with what Home Assistant said and what is known of it, and never with the token.
func TestARefusalSaysWhatHomeAssistantSaidAndNotTheToken(t *testing.T) {
	t.Parallel()

	const token = "suite-secret-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.UserAgent(), "home-assistant-mcp/") {
			t.Errorf("the request names its sender %q", r.UserAgent())
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message": "Invalid token."}`))
	}))
	t.Cleanup(server.Close)

	c, err := New(server.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	req, err := c.NewRequest(t.Context(), client.RequestOptions{ExpectedStatusCodes: []int{http.StatusOK}, HTTPMethod: http.MethodGet, Path: "/api/config"})
	if err != nil {
		t.Fatal(err)
	}

	_, err = req.Execute(t.Context())
	if err == nil || !IsUnauthorized(err) {
		t.Fatalf("a refused token: %v", err)
	}
	for _, want := range []string{"Invalid token.", "access token rejected"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), token) {
		t.Errorf("the refusal repeats the token: %v", err)
	}

	if _, err := New(server.URL, ""); err == nil || !strings.Contains(err.Error(), "access token is required") {
		t.Errorf("no token given: %v", err)
	}
	if _, err := New("homeassistant.local:8123", token); err == nil || !strings.Contains(err.Error(), "https://homeassistant.local:8123") {
		t.Errorf("an address with no scheme: %v", err)
	}
	if _, err := New("http://homeassistant.local:8123", token); !errors.Is(err, ErrPlainHTTP) || strings.Contains(err.Error(), token) {
		t.Errorf("plain http across the network: %v", err)
	}
	if _, err := New("http://homeassistant.local:8123", token, WithPlainHTTP()); err != nil {
		t.Errorf("plain http allowed: %v", err)
	}
}
