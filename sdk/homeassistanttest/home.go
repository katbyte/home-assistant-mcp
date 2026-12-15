// Package homeassistanttest is a stand-in Home Assistant for unit tests: a socket that takes the login a real one takes, answers each
// command with what a test told it to, and keeps what it was sent, and beside it the web addresses and apps' pages a test tells it to answer. It is for the tests that need no real Home Assistant, such as what a
// connection does when it is dropped; what a real one answers is the live suites' to prove.
package homeassistanttest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

// Token is the long-lived access token the stand-in takes. No real Home Assistant made it.
const Token = "stand-in-token-that-no-home-assistant-made"

// Release is the release the stand-in says it runs unless told another.
const Release = "2026.12.1"

// codeField is the name Home Assistant gives a refusal's code under.
const codeField = "code"

// typeField is the name every message says what it is under.
const typeField = "type"

// resultType is what Home Assistant marks the answer to a command as.
const resultType = "result"

// messageField is the name it gives the words that go with one.
const messageField = "message"

// Refusal is a command refused, with the code and the message Home Assistant gives.
type Refusal struct {
	Code    string
	Message string
}

// Handler answers one command from the fields it was sent with: a result, or a refusal.
type Handler func(fields map[string]json.RawMessage) (result any, refused *Refusal)

// WebHandler answers one request to a web address from the body it was sent with: the status, and what to answer, which is sent as JSON
// unless it is text.
type WebHandler func(body json.RawMessage) (status int, answer any)

// Home is the stand-in.
type Home struct {
	// Release is the release it says it runs when logged into.
	Release string

	server *httptest.Server

	mu       sync.Mutex
	handlers map[string]Handler
	sent     map[string][]map[string]json.RawMessage
	web      map[string]WebHandler
	webUnder map[string]func(rest string, body json.RawMessage) (int, any)
	webSent  map[string][]json.RawMessage
	pages    map[string]appPage
	sockets  []*websocket.Conn
	logins   int
	streams  map[string]bool
	silent   map[string]bool
	subs     []subscription
	pings    int
	deaf     bool
}

// subscription is one command that subscribed and has not been unsubscribed: the connection it came over and the number it was sent as.
type subscription struct {
	command string
	socket  *websocket.Conn
	id      int
}

// appPage is an app's page the stand-in serves: the session it takes, and what answers it.
type appPage struct {
	session string
	handler http.Handler
}

// pagesPath is where Home Assistant serves the apps' pages, and pageCookie the cookie a session for one is sent in.
const (
	pagesPath  = "/api/hassio_ingress/"
	pageCookie = "ingress_session"
)

// New starts a stand-in, stopped when the test ends.
func New(tb testing.TB) *Home {
	tb.Helper()

	h := &Home{Release: Release, handlers: map[string]Handler{}, sent: map[string][]map[string]json.RawMessage{}, streams: map[string]bool{}, silent: map[string]bool{}, web: map[string]WebHandler{}, webUnder: map[string]func(string, json.RawMessage) (int, any){}, webSent: map[string][]json.RawMessage{}, pages: map[string]appPage{}}
	h.server = httptest.NewServer(http.HandlerFunc(h.serve))
	tb.Cleanup(h.server.Close)

	return h
}

// Address is where the stand-in is, as a browser would take it.
func (h *Home) Address() string { return h.server.URL }

// Answer has a command answered with a result, whatever it is sent with.
func (h *Home) Answer(command string, result any) {
	h.Handle(command, func(map[string]json.RawMessage) (any, *Refusal) { return result, nil })
}

// Refuse has a command refused.
func (h *Home) Refuse(command, code, message string) {
	h.Handle(command, func(map[string]json.RawMessage) (any, *Refusal) { return nil, &Refusal{Code: code, Message: message} })
}

// Handle has a command answered by a function of what it was sent with.
func (h *Home) Handle(command string, handler Handler) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.handlers[command] = handler
}

// WebAnswer has a web address answered, whatever it is sent: the method and the path as the request has them, POST /api/template.
func (h *Home) WebAnswer(method, path string, status int, answer any) {
	h.WebHandle(method, path, func(json.RawMessage) (int, any) { return status, answer })
}

// WebHandle has a web address answered by a function of what it is sent.
func (h *Home) WebHandle(method, path string, handler WebHandler) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.web[method+" "+path] = handler
}

// WebHandleUnder has every web address under a path answered by a function of the rest of the address and what it is sent, for addresses
// that end in a key a test cannot know ahead: POST /api/config/automation/config/ and the id a new automation is saved under. An address a
// test named whole is answered by its own handler first.
func (h *Home) WebHandleUnder(method, path string, handler func(rest string, body json.RawMessage) (status int, answer any)) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.webUnder[method+" "+path] = handler
}

// Page has an app's page served under /api/hassio_ingress/token/ as Home Assistant serves one: to a request with the session in its
// ingress_session cookie, token or not, and to none without it. The handler sees the address below the token, as the app does.
func (h *Home) Page(token, session string, handler http.Handler) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.pages[token] = appPage{session: session, handler: http.StripPrefix(pagesPath+token, handler)}
}

// WebSent is the body of every request to a web address so far, in order.
func (h *Home) WebSent(method, path string) []json.RawMessage {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([]json.RawMessage(nil), h.webSent[method+" "+path]...)
}

// Stream has a command taken as one that subscribes: it is answered with nothing, and every Event of it after is sent to whoever sent it.
func (h *Home) Stream(command string) {
	h.Answer(command, nil)

	h.mu.Lock()
	defer h.mu.Unlock()

	h.streams[command] = true
}

// Silent has a command taken and never answered, as Home Assistant takes zha/topology/update: it starts ZHA's scan and says nothing.
func (h *Home) Silent(command string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.silent[command] = true
}

// Event sends an event to everyone subscribed by a command, and says how many that was.
func (h *Home) Event(command string, event any) int {
	h.mu.Lock()
	var to []subscription
	for _, sub := range h.subs {
		if sub.command == command {
			to = append(to, sub)
		}
	}
	h.mu.Unlock()

	for _, sub := range to {
		write(context.Background(), sub.socket, map[string]any{"id": sub.id, typeField: "event", "event": event})
	}

	return len(to)
}

// IgnorePings has every ping from now on go unanswered, as a Home Assistant that has hung does.
func (h *Home) IgnorePings() {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.deaf = true
}

// Pings is how many pings the stand-in has been sent.
func (h *Home) Pings() int {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.pings
}

// Sent is the fields of every call of a command so far, in order.
func (h *Home) Sent(command string) []map[string]json.RawMessage {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([]map[string]json.RawMessage(nil), h.sent[command]...)
}

// Logins is how many times the stand-in has been logged into.
func (h *Home) Logins() int {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.logins
}

// Drop cuts every connection off, as a Home Assistant that restarts does.
func (h *Home) Drop() {
	h.mu.Lock()
	sockets := h.sockets
	h.sockets = nil
	h.mu.Unlock()

	for _, socket := range sockets {
		_ = socket.CloseNow()
	}
}

// serve takes one connection: the login, then commands until it ends.
func (h *Home) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/websocket" {
		h.serveWeb(w, r)

		return
	}

	socket, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = socket.CloseNow() }()
	socket.SetReadLimit(-1)

	ctx := r.Context()
	if !h.login(ctx, socket) {
		return
	}

	last := 0
	for {
		var message map[string]json.RawMessage
		if !read(ctx, socket, &message) {
			return
		}

		var id int
		var command string
		_ = json.Unmarshal(message["id"], &id)
		_ = json.Unmarshal(message[typeField], &command)
		delete(message, "id")
		delete(message, typeField)

		// a real Home Assistant refuses a message whose number is not higher than the last
		if id <= last {
			write(ctx, socket, map[string]any{"id": id, typeField: resultType, "success": false, "error": map[string]string{codeField: "id_reuse", messageField: "Identifier values have to increase."}})

			continue
		}
		last = id

		if command == "ping" {
			h.mu.Lock()
			h.pings++
			deaf := h.deaf
			h.mu.Unlock()

			if !deaf {
				write(ctx, socket, map[string]any{"id": id, typeField: "pong"})
			}

			continue
		}

		h.mu.Lock()
		handler, silent := h.handlers[command], h.silent[command]
		h.sent[command] = append(h.sent[command], message)
		if h.streams[command] {
			h.subs = append(h.subs, subscription{command: command, socket: socket, id: id})
		}
		// what a real Home Assistant ends any subscription with, by the number it was sent as
		if command == "unsubscribe_events" {
			var ended int
			_ = json.Unmarshal(message["subscription"], &ended)
			h.subs = slices.DeleteFunc(h.subs, func(sub subscription) bool { return sub.socket == socket && sub.id == ended })
			handler = func(map[string]json.RawMessage) (any, *Refusal) { return nil, nil }
		}
		h.mu.Unlock()
		if silent {
			continue
		}

		answer := map[string]any{"id": id, typeField: resultType, "success": true, "result": nil}
		switch handler {
		case nil:
			answer["success"], answer["error"] = false, map[string]string{codeField: "unknown_command", messageField: "Unknown command."}
		default:
			result, refused := handler(message)
			if refused != nil {
				answer["success"], answer["error"] = false, map[string]string{codeField: refused.Code, messageField: refused.Message}
			}
			answer["result"] = result
		}
		write(ctx, socket, answer)
	}
}

// serveWeb answers a request to a web address as a test told it to, once it carries the token. An address no test named is answered as a
// real Home Assistant's web server answers one nothing has.
func (h *Home) serveWeb(w http.ResponseWriter, r *http.Request) {
	if rest, ok := strings.CutPrefix(r.URL.Path, pagesPath); ok {
		h.servePage(w, r, rest)

		return
	}

	if r.Header.Get("Authorization") != "Bearer "+Token {
		http.Error(w, "401: Unauthorized", http.StatusUnauthorized)

		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}

	key := r.Method + " " + r.URL.Path
	h.mu.Lock()
	handler := h.web[key]
	if handler == nil {
		for under, answer := range h.webUnder {
			if rest, ok := strings.CutPrefix(key, under); ok {
				handler = func(body json.RawMessage) (int, any) { return answer(rest, body) }
			}
		}
	}
	h.webSent[key] = append(h.webSent[key], body)
	h.mu.Unlock()

	if handler == nil {
		http.Error(w, "404: Not Found", http.StatusNotFound)

		return
	}

	status, answer := handler(body)
	if text, ok := answer.(string); ok {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, text)

		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(answer)
}

// servePage answers a request to an app's page with the session the page takes, and refuses one without it, as the Supervisor does.
func (h *Home) servePage(w http.ResponseWriter, r *http.Request, rest string) {
	token, _, _ := strings.Cut(rest, "/")
	h.mu.Lock()
	page, ok := h.pages[token]
	h.mu.Unlock()

	if !ok {
		http.Error(w, "404: Not Found", http.StatusNotFound)

		return
	}

	if cookie, err := r.Cookie(pageCookie); err != nil || cookie.Value != page.session {
		http.Error(w, "401: Unauthorized", http.StatusUnauthorized)

		return
	}

	page.handler.ServeHTTP(w, r)
}

// login asks for the token as a real Home Assistant does, and reports whether the right one was given.
func (h *Home) login(ctx context.Context, socket *websocket.Conn) bool {
	write(ctx, socket, map[string]string{typeField: "auth_required", "ha_version": h.Release})

	var auth struct {
		Type  string `json:"type"`
		Token string `json:"access_token"`
	}
	if !read(ctx, socket, &auth) {
		return false
	}
	if auth.Type != "auth" || auth.Token != Token {
		write(ctx, socket, map[string]string{typeField: "auth_invalid", messageField: "Invalid access token or password"})

		return false
	}
	// counted before it is told, so that whoever was just logged in finds itself counted
	h.mu.Lock()
	h.sockets = append(h.sockets, socket)
	h.logins++
	h.mu.Unlock()

	write(ctx, socket, map[string]string{typeField: "auth_ok", "ha_version": h.Release})

	return true
}

func read(ctx context.Context, socket *websocket.Conn, into any) bool {
	_, data, err := socket.Read(ctx)

	return err == nil && json.Unmarshal(data, into) == nil
}

func write(ctx context.Context, socket *websocket.Conn, message any) {
	data, err := json.Marshal(message)
	if err != nil {
		return
	}
	_ = socket.Write(ctx, websocket.MessageText, data)
}
