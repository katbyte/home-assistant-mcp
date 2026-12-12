package homeassistantweb

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/katbyte/pandorest/client"
)

// This file is written by hand and lives beside the generated ones.

// ErrOnlyReads is a request that changes something, refused unsent by a client made with ReadsOnly.
var ErrOnlyReads = errors.New("this client only reads, and the request changes something")

// postReads are the addresses a POST goes to that change nothing: a template worked out, and the configuration files checked.
var postReads = []string{"/api/template", "/api/config/core/check_config"}

// IsRead reports whether a request changes nothing: a GET or a HEAD, or a POST to one of the addresses that only work something out. The path
// may sit under a prefix, for a Home Assistant behind a proxy.
func IsRead(method, path string) bool {
	switch method {
	case http.MethodGet, http.MethodHead:
		return true
	case http.MethodPost:
		for _, read := range postReads {
			if strings.HasSuffix(path, read) {
				return true
			}
		}
	}

	return false
}

// ReadsOnly has the client refuse, unsent, every request IsRead does not say changes nothing, and send the rest through base
// (http.DefaultTransport when nil). It is a second lock for a caller that means to change nothing, as homeassistantws.ReadsOnly is for the socket.
func ReadsOnly(base http.RoundTripper) Option {
	if base == nil {
		base = http.DefaultTransport
	}

	return client.WithTransport(readsOnly{base: base})
}

type readsOnly struct {
	base http.RoundTripper
}

func (r readsOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	if !IsRead(req.Method, req.URL.Path) {
		if req.Body != nil {
			_ = req.Body.Close()
		}

		return nil, fmt.Errorf("%s %s: %w", req.Method, req.URL.Path, ErrOnlyReads)
	}

	return r.base.RoundTrip(req)
}
