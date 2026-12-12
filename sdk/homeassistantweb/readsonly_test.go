package homeassistantweb

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// A client that only reads refuses a change unsent, and sends what only reads, a template worked out among it.
func TestAClientThatOnlyReadsRefusesAChangeUnsent(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var heard []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		heard = append(heard, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"ok"}`))
	}))
	t.Cleanup(server.Close)

	api, err := New(server.URL, "suite-token", ReadsOnly(nil))
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		method, path string
		refused      bool
	}{
		{http.MethodGet, "/api/config/automation/config/kitchen", false},
		{http.MethodPost, "/api/template", false},
		{http.MethodPost, "/api/config/core/check_config", false},
		{http.MethodPost, "/api/config/automation/config/kitchen", true},
		{http.MethodDelete, "/api/config/automation/config/kitchen", true},
	} {
		req, err := api.NewRequest(t.Context(), RequestOptions{HTTPMethod: c.method, Path: c.path, ExpectedStatusCodes: []int{http.StatusOK}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = req.Execute(t.Context())
		if refused := errors.Is(err, ErrOnlyReads); refused != c.refused || (!c.refused && err != nil) {
			t.Errorf("%s %s = %v, want refused %v", c.method, c.path, err, c.refused)
		}
		if c.refused && !strings.Contains(err.Error(), c.path) {
			t.Errorf("the refusal %q does not name the address", err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	for _, h := range heard {
		if strings.HasPrefix(h, http.MethodDelete) || h == "POST /api/config/automation/config/kitchen" {
			t.Errorf("the Home Assistant was sent %s", h)
		}
	}
	if len(heard) != 3 {
		t.Errorf("the Home Assistant was sent %v, want the three reads", heard)
	}
}
