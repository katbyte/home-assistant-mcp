package homeassistantws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/katbyte/pandorest/client"
)

// What a connection does when it is told nothing else.
const (
	// DefaultDialWait is how long a Home Assistant has to take the connection and the login.
	DefaultDialWait = 20 * time.Second
	// DefaultCallWait is how long a call may take when its context sets no deadline.
	DefaultCallWait = 2 * time.Minute
	// DefaultMaxAnswer is the longest answer held: every state of a large home runs to megabytes.
	DefaultMaxAnswer = 64 << 20
)

// ErrLost is a call whose connection went away before it was answered. The next call dials again.
var ErrLost = errors.New("the connection to Home Assistant went away before the call was answered")

// ErrOnlyReads is a command that changes something, refused unsent by a connection made ReadsOnly.
var ErrOnlyReads = errors.New("this connection only reads, and the command changes something")

// ErrPlainHTTP is why New refuses a plain http address on another machine: the token would cross the network where anything on the way can
// read it. It is the web client's own, so errors.Is finds either. WithPlainHTTP allows such an address, and WithPlainHTTPFor only those it names.
var ErrPlainHTTP = client.ErrPlainHTTP

// Conn is a connection to one Home Assistant. It is safe to call from many goroutines at once.
type Conn struct {
	server  string
	address string
	token   string

	heard     func(method string, answer json.RawMessage)
	isRead    func(method string) bool
	keepAlive time.Duration
	plainHTTP bool
	plainFor  []string

	mu   sync.Mutex
	link *link
}

// Option changes how a connection behaves.
type Option func(*Conn)

// WithAnswers has every answer to a call that was not refused handed to heard as Home Assistant sent it, before it is read. The live suites
// use it to note what each command answers. It is called from whichever goroutine made the call.
func WithAnswers(heard func(method string, answer json.RawMessage)) Option {
	return func(c *Conn) { c.heard = heard }
}

// ReadsOnly has the connection refuse, unsent, every command isRead does not say changes nothing: homeassistant.IsRead is the generated
// client's word on each. A get from the Supervisor through supervisor/api, and finding and opening an app's page, are let through as the
// reads they are. It is a second lock for a caller that means to change nothing, whatever code is written over the connection.
func ReadsOnly(isRead func(method string) bool) Option {
	return func(c *Conn) { c.isRead = isRead }
}

// WithPlainHTTP lets the connection reach a Home Assistant over plain http, for one that offers nothing else on a network its user trusts.
// Without it only one on this machine may be plain http.
func WithPlainHTTP() Option {
	return func(c *Conn) { c.plainHTTP = true }
}

// WithPlainHTTPFor lets the connection reach the Home Assistants at these addresses over plain http, and no other: each a server url or a host
// and port, matched by host and port as the web client matches them. One that is not a plain http address fails New.
func WithPlainHTTPFor(addresses ...string) Option {
	return func(c *Conn) { c.plainFor = append(c.plainFor, addresses...) }
}

// KeepAlive has the connection ping Home Assistant every so often while it is up, and close it when a ping goes unanswered for as long again.
// A connection that has gone quiet is then found within two of these, where without it the next call waits out its own deadline. Every call
// and subscription waiting on a connection closed this way is told it was lost.
func KeepAlive(every time.Duration) Option {
	return func(c *Conn) { c.keepAlive = every }
}

// link is one websocket, logged in, with the calls waiting on it and the subscriptions listening on it.
type link struct {
	socket  *websocket.Conn
	version string

	mu      sync.Mutex
	next    int
	waiting map[int]chan answer
	subs    map[int]*Subscription
	lost    error
	done    chan struct{}
}

// answer is what Home Assistant says of one call.
type answer struct {
	Success bool `json:"success"`
	// Result is the frame's result cut out of it, not copied: a big answer is most of its frame
	Result json.RawMessage `json:"-"`
	Error  struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// New makes a connection to the Home Assistant at server, an address as a browser takes it (https://homeassistant.local:8123), logged in with
// a long-lived access token. Nothing is dialled until the first call. A plain http address is refused with ErrPlainHTTP unless it is this
// machine, WithPlainHTTP is given, or WithPlainHTTPFor names it.
func New(server, token string, opts ...Option) (*Conn, error) {
	if token == "" {
		return nil, errors.New("a Home Assistant is logged into with a long-lived access token, and none was given")
	}

	address, err := socketAddress(server)
	if err != nil {
		return nil, err
	}

	c := &Conn{server: strings.TrimSuffix(strings.TrimSuffix(address, "/api/websocket"), "/"), address: address, token: token}
	for _, opt := range opts {
		opt(c)
	}

	for _, listed := range c.plainFor {
		if err := plainAddress(listed); err != nil {
			return nil, err
		}
	}
	if u, err := url.Parse(address); err == nil && client.OverNetwork(u) && !c.plainHTTP && !client.PlainHTTPFor(u, c.plainFor...) {
		return nil, fmt.Errorf("%s: %w", c.server, ErrPlainHTTP)
	}

	return c, nil
}

// Address is where the Home Assistant is asked, as its socket's address without the path: ws://homeassistant.local:8123.
func (c *Conn) Address() string { return c.server }

// socketAddress is where a Home Assistant's socket is, from its address as a browser takes it.
func socketAddress(server string) (string, error) {
	if !strings.Contains(server, "://") {
		server = "http://" + server
	}

	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%q is not the address of a Home Assistant: want one like https://homeassistant.local:8123", server)
	}

	switch u.Scheme {
	case "http", "ws":
		u.Scheme = "ws"
	case "https", "wss":
		u.Scheme = "wss"
	default:
		return "", fmt.Errorf("%q is not the address of a Home Assistant: it is reached over http or https", server)
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/api/websocket"

	return u.String(), nil
}

// plainAddress refuses an address plain http is allowed for that is not a plain http one: the same test the web client puts it to.
func plainAddress(listed string) error {
	written := listed
	if !strings.Contains(written, "://") {
		written = "http://" + written
	}

	u, err := url.Parse(written)
	if err != nil {
		return errors.New("plain http is allowed for an address that cannot be read: give a server url that starts http://, or a host and port")
	}
	if !client.PlainHTTPFor(u, listed) {
		return fmt.Errorf("plain http is allowed for %q, which is not a plain http address: give a server url that starts http://, or a host and port", u.Redacted())
	}

	return nil
}

// Connect dials and logs in now, where a call would do it when first made.
func (c *Conn) Connect(ctx context.Context) error {
	_, err := c.connected(ctx)

	return err
}

// Version is the release the Home Assistant said it is when it was logged into.
func (c *Conn) Version(ctx context.Context) (string, error) {
	l, err := c.connected(ctx)
	if err != nil {
		return "", err
	}

	return l.version, nil
}

// Close ends the connection. A call made after it dials again.
func (c *Conn) Close() error {
	c.mu.Lock()
	l := c.link
	c.link = nil
	c.mu.Unlock()

	if l == nil {
		return nil
	}

	return l.socket.Close(websocket.StatusNormalClosure, "")
}

// connected is the link calls go over, dialled and logged in if there is none or the last one went away.
func (c *Conn) connected(ctx context.Context) (*link, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.link != nil {
		select {
		case <-c.link.done:
		default:
			return c.link, nil
		}
	}

	ctx, cancel := context.WithTimeout(ctx, DefaultDialWait)
	defer cancel()

	l, err := dial(ctx, c.address, c.token)
	if err != nil {
		return nil, err
	}
	c.link = l

	if c.keepAlive > 0 {
		go l.beat(c.keepAlive) //nolint:gosec,contextcheck // G118: the pings last as long as the connection, not the call that dialled it
	}

	return l, nil
}

// beat pings Home Assistant every so often until the link goes away, and closes the link itself when a ping is not answered in that time.
func (l *link) beat(every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()

	for {
		select {
		case <-l.done:
			return
		case <-tick.C:
		}

		ctx, cancel := context.WithTimeout(context.Background(), every)
		_, err := l.ask(ctx, "ping", map[string]json.RawMessage{}, nil)
		cancel()

		if err != nil {
			// whatever is at the other end has stopped answering: closing the socket ends the listener, which tells everyone waiting
			_ = l.socket.CloseNow()

			return
		}
	}
}

// dial opens a websocket and logs in: Home Assistant asks for the token, is sent it, and says whether it took it.
func dial(ctx context.Context, address, token string) (*link, error) {
	socket, _, err := websocket.Dial(ctx, address, nil)
	if err != nil {
		return nil, fmt.Errorf("reaching Home Assistant at %s: %w", address, err)
	}
	socket.SetReadLimit(DefaultMaxAnswer)

	var hello struct {
		Type    string `json:"type"`
		Version string `json:"ha_version"`
		Message string `json:"message"`
	}
	fail := func(err error) (*link, error) {
		// not a goodbye that waits to be answered: whatever is at the other end is not a Home Assistant that took the login
		_ = socket.CloseNow()

		return nil, err
	}

	if err := read(ctx, socket, &hello); err != nil {
		return fail(fmt.Errorf("logging into Home Assistant at %s: %w", address, err))
	}
	if hello.Type != "auth_required" {
		return fail(fmt.Errorf("%s did not ask for a login as a Home Assistant does: it said %q", address, hello.Type))
	}

	if err := write(ctx, socket, map[string]string{"type": "auth", "access_token": token}); err != nil {
		return fail(fmt.Errorf("logging into Home Assistant at %s: %w", address, err))
	}
	if err := read(ctx, socket, &hello); err != nil {
		return fail(fmt.Errorf("logging into Home Assistant at %s: %w", address, err))
	}
	if hello.Type != "auth_ok" {
		return fail(fmt.Errorf("the Home Assistant at %s refused the token: %s", address, cmpOr(hello.Message, hello.Type)))
	}

	l := &link{socket: socket, version: hello.Version, waiting: map[int]chan answer{}, subs: map[int]*Subscription{}, done: make(chan struct{})}
	go l.listen() //nolint:gosec,contextcheck // G118: the listener lives as long as the connection, not the call that dialled it

	return l, nil
}

// cmpOr is the first text that is not empty.
func cmpOr(texts ...string) string {
	for _, text := range texts {
		if text != "" {
			return text
		}
	}

	return ""
}

// read reads one message.
func read(ctx context.Context, socket *websocket.Conn, into any) error {
	_, data, err := socket.Read(ctx)
	if err != nil {
		return err
	}

	return json.Unmarshal(data, into)
}

// write sends one message.
func write(ctx context.Context, socket *websocket.Conn, message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}

	return socket.Write(ctx, websocket.MessageText, data)
}

// listen hands each answer to the call waiting for it and each event to its subscription, until the connection goes away, and then tells every
// call still waiting and ends every subscription.
func (l *link) listen() {
	for {
		_, data, err := l.socket.Read(context.Background())
		if err != nil {
			l.mu.Lock()
			l.lost = fmt.Errorf("%w: %w", ErrLost, err)
			// marked gone before anyone waiting is told, so that a caller told its call was lost dials again with its very next call
			close(l.done)
			for id, wait := range l.waiting {
				close(wait)
				delete(l.waiting, id)
			}
			for id, sub := range l.subs {
				sub.end(l.lost)
				delete(l.subs, id)
			}
			l.mu.Unlock()

			return
		}

		var message struct {
			ID   int    `json:"id"`
			Type string `json:"type"`
			answer
		}
		if json.Unmarshal(data, &message) != nil {
			continue
		}

		// a ping is answered with a pong and nothing else, where every other command is answered with a result
		switch message.Type {
		case "result":
			message.Result = client.Member(data, "result")
		case "pong":
			message.answer = answer{Success: true, Result: json.RawMessage("null")}
		case "event":
			l.mu.Lock()
			sub := l.subs[message.ID]
			l.mu.Unlock()

			if sub != nil {
				sub.push(client.Member(data, "event"))
			}

			continue
		default:
			continue
		}

		l.mu.Lock()
		wait := l.waiting[message.ID]
		delete(l.waiting, message.ID)
		l.mu.Unlock()

		if wait != nil {
			wait <- message.answer
		}
	}
}

// Call sends a command and reads its answer into what into points at, or leaves the answer alone for nil. method is the command as the generated
// client names it, and params is nothing or the one record of the command's fields, which are sent by name beside the command's own. A command
// Home Assistant refuses is a *client.CallError, whose ErrName is the code it gave (not_found, unauthorized, invalid_format).
func (c *Conn) Call(ctx context.Context, method string, params []any, into any) error {
	message, err := record(method, params)
	if err != nil {
		return err
	}
	if c.isRead != nil && !c.isRead(method) && !supervisorRead(method, message) {
		return fmt.Errorf("%s: %w", method, ErrOnlyReads)
	}

	l, err := c.connected(ctx)
	if err != nil {
		return err
	}

	ctx, cancel := withDeadline(ctx)
	defer cancel()

	got, err := l.ask(ctx, method, message, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if !got.Success {
		return &client.CallError{Method: method, Message: got.Error.Message, ErrName: got.Error.Code, Reason: got.Error.Message}
	}

	if c.heard != nil && len(got.Result) > 0 {
		c.heard(method, got.Result)
	}
	if into == nil || len(got.Result) == 0 {
		return nil
	}
	if err := client.ReadAnswer(got.Result, into); err != nil {
		return fmt.Errorf("%s: reading the answer: %w", method, err)
	}

	return nil
}

// record is a command's fields as they are sent: by name, beside the command's own name and number.
func record(method string, params []any) (map[string]json.RawMessage, error) {
	message := map[string]json.RawMessage{}

	switch len(params) {
	case 0:
	case 1:
		fields, err := json.Marshal(params[0])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", method, err)
		}
		if err := json.Unmarshal(fields, &message); err != nil {
			return nil, fmt.Errorf("%s: a command's fields are one record, sent by name: %w", method, err)
		}
	default:
		return nil, fmt.Errorf("%s: a command takes its fields as one record, and was given %d values", method, len(params))
	}

	return message, nil
}

// supervisorRead reports whether a command only asks the Supervisor for something: supervisor/api reads with the method get and changes with
// any other, so its name alone cannot say. Finding an app's page and opening it, as reading a file through the File editor does, change
// nothing in the home.
func supervisorRead(method string, message map[string]json.RawMessage) bool {
	if method == "supervisor/ingress/info" || method == "supervisor/ingress/session" {
		return true
	}

	var asked string

	return method == "supervisor/api" && json.Unmarshal(message["method"], &asked) == nil && strings.EqualFold(asked, "get")
}

// withDeadline is the context a command waits under: its own when it sets a deadline, and DefaultCallWait when it sets none.
func withDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}

	return context.WithTimeout(ctx, DefaultCallWait)
}

// ask sends one command over the link under the next number and waits for its answer. A subscription given is listening under that number
// from before the command is sent, so no event is missed, and is forgotten again when the command is not taken.
func (l *link) ask(ctx context.Context, command string, message map[string]json.RawMessage, sub *Subscription) (answer, error) {
	// a message's number has to be higher than the last one sent, so it is given and the message sent under one lock
	wait := make(chan answer, 1)
	l.mu.Lock()
	if l.lost != nil {
		l.mu.Unlock()

		return answer{}, l.lost
	}
	l.next++
	id := l.next
	l.waiting[id] = wait
	if sub != nil {
		sub.id, l.subs[id] = id, sub
	}
	message["id"], _ = json.Marshal(id)
	message["type"], _ = json.Marshal(command)
	err := write(ctx, l.socket, message)
	l.mu.Unlock()

	if err != nil {
		l.forget(id)

		return answer{}, err
	}

	select {
	case <-ctx.Done():
		l.forget(id)

		return answer{}, ctx.Err()

	case got, ok := <-wait:
		if !ok {
			return answer{}, l.lost
		}
		if !got.Success {
			l.forget(id)
		}

		return got, nil
	}
}

// forget stops waiting for a call's answer, and listening for events under its number.
func (l *link) forget(id int) {
	l.mu.Lock()
	delete(l.waiting, id)
	delete(l.subs, id)
	l.mu.Unlock()
}
