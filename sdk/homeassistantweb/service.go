package homeassistantweb

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/katbyte/go-kt/version"
	"github.com/katbyte/pandorest/client"
)

// service is what is Home Assistant's own about being talked to over the web, which the base client every generated method sends through is
// made from (see New): what it is called, how its refusals read, and what is known of them. This file is written by hand and lives beside the
// generated ones.
var service = client.Service{
	Name:           "Home Assistant",
	UserAgent:      "home-assistant-mcp/" + version.Version,
	Example:        "homeassistant.local:8123",
	RedirectAdvice: "set the server url to the address Home Assistant itself answers on, as a browser takes it",
	WebPageAdvice:  "check the server url: it must be Home Assistant's own address, not a proxy's login page",
	Messages:       errorMessages,
	Note:           note,
	// what a login and a token's renewal carry, hidden from a trace beside what is hidden unasked
	SecretNames: []string{"code", "refresh_token", "access_token", "client_secret", "password"},
}

// note says what is known of a failure on a Home Assistant.
func note(f client.Failure) string {
	switch {
	case f.StatusCode == http.StatusUnauthorized && f.Credentialed:
		return "access token rejected, or its user is not an administrator: make a long-lived access token under your profile, Security"
	case f.StatusCode == http.StatusNotFound && len(errorMessages(f.Body)) == 0:
		return "this Home Assistant has no such address: the integration it belongs to may not be set up"
	}

	return ""
}

// maxMessage is the longest plain-text body read as what the server said, rather than as a page or a dump.
const maxMessage = 500

// errorMessages reads what Home Assistant said went wrong out of an error body: its own refusals are JSON with a message, or with what was
// wrong with each answer to a setup's question, and the web server under it answers a line of plain text, "404: Not Found". A web page, or
// anything else, is none of these.
func errorMessages(body []byte) []string {
	text := strings.TrimSpace(string(body))
	if text == "" {
		return nil
	}

	if strings.HasPrefix(text, "{") {
		var e struct {
			Message string         `json:"message"`
			Errors  map[string]any `json:"errors"`
		}
		if err := json.Unmarshal(body, &e); err != nil {
			return nil
		}
		if message := strings.TrimSpace(e.Message); message != "" {
			return []string{message}
		}

		said := make([]string, 0, len(e.Errors))
		for _, field := range slices.Sorted(maps.Keys(e.Errors)) {
			said = append(said, fmt.Sprintf("%s: %v", field, e.Errors[field]))
		}
		if len(said) == 0 {
			return nil
		}

		return said
	}

	// the web server's own answer to an address nothing has says nothing of Home Assistant's
	if len(text) > maxMessage || !utf8.ValidString(text) || strings.HasPrefix(text, "<") || strings.HasPrefix(text, "404:") {
		return nil
	}

	return []string{text}
}
