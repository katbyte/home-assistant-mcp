// Package testenv is what the live test suites share: the throwaway Home Assistant .scripts/testenv.sh started, read from the environment it
// printed, and the note taken of what each command and each address of the web API answers.
package testenv

import (
	"encoding/json"
	"errors"
	"os"
	"sync"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/shapes"
)

// The settings .scripts/testenv.sh prints, and the one that asks for answers to be noted.
const (
	EnvServer = "HOME_ASSISTANT_SERVER"
	EnvToken  = "HOME_ASSISTANT_TOKEN"
	// EnvAnswers names the file the shape of every answer heard is merged into, api-defs/homeassistant-answers-<release>.json: make answers
	// sets it. Unset, nothing is noted.
	EnvAnswers = "HOME_ASSISTANT_TEST_ANSWERS"
	// EnvOffline says why the Home Assistant cannot reach the internet, when it cannot: .scripts/haosenv.sh closes its machine's network.
	EnvOffline = "HOME_ASSISTANT_TEST_OFFLINE"
	// EnvInside is where the Home Assistant reaches its own web server, which differs from where the suites reach it: 8123 in a container,
	// 80 under the Supervisor.
	EnvInside = "HOME_ASSISTANT_TEST_INSIDE"
	// EnvApp is the pretend app .scripts/haosenv.sh offers in its Supervisor's store, by slug, for a suite to install, run and remove.
	EnvApp = "HOME_ASSISTANT_TEST_APP"
)

// App is the slug of the pretend app the Supervisor offers, or nothing for a Home Assistant with no Supervisor, as in a container.
func App() string { return os.Getenv(EnvApp) }

// Local is the address the Home Assistant serves a file of its config/www folder at, as it reaches itself: for it to fetch one as it would
// from the web. A Home Assistant started by hand, which says nothing of it, is taken to listen on 8123.
func Local(file string) string {
	inside := os.Getenv(EnvInside)
	if inside == "" {
		inside = "http://127.0.0.1:8123"
	}

	return inside + "/local/" + file
}

// Offline is why the Home Assistant cannot reach the internet, or nothing when it can, for a test of a read that fetches from there to skip.
func Offline() string { return os.Getenv(EnvOffline) }

// ErrNotStarted is a suite run with no throwaway Home Assistant to run against.
var ErrNotStarted = errors.New(EnvServer + " and " + EnvToken + ` are not set: start a throwaway Home Assistant with eval "$(make testenv-up)", or run make testacc`)

// Env is the throwaway Home Assistant a suite runs against.
type Env struct {
	Server string
	Token  string

	// broker is where the Home Assistant reaches the MQTT broker beside it, as host:port
	broker     string
	answers    string
	webAnswers string
	mu         sync.Mutex
	seen       shapes.File
	webSeen    shapes.File
	failed     error
}

// FromEnv reads the throwaway Home Assistant from the environment, ErrNotStarted when there is none.
func FromEnv() (*Env, error) {
	e := &Env{Server: os.Getenv(EnvServer), Token: os.Getenv(EnvToken), broker: os.Getenv(EnvBroker), answers: os.Getenv(EnvAnswers), webAnswers: os.Getenv(EnvWebAnswers), seen: shapes.File{}, webSeen: shapes.File{}}
	if e.Server == "" || e.Token == "" {
		return nil, ErrNotStarted
	}

	return e, nil
}

// Connect is a new connection to the Home Assistant, which notes what every command answers when that was asked for. Nothing is dialled
// until it is first called on, and whoever takes it closes it.
func (e *Env) Connect(opts ...homeassistantws.Option) (*homeassistantws.Conn, error) {
	if e.answers != "" {
		opts = append(opts, homeassistantws.WithAnswers(e.note))
	}

	return homeassistantws.New(e.Server, e.Token, opts...)
}

// note merges the shape of one answer into what has been seen.
func (e *Env) note(method string, answer json.RawMessage) {
	seen, err := shapes.Of(method, answer)

	e.mu.Lock()
	defer e.mu.Unlock()

	if err != nil {
		e.failed = errors.Join(e.failed, err)

		return
	}
	e.seen[method] = shapes.Merge(e.seen[method], seen)
}

// Save merges what was seen this run into the files of answers, where one was named. A suite calls it once, after its tests.
func (e *Env) Save() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.failed != nil {
		return e.failed
	}

	return errors.Join(merge(e.answers, e.seen), merge(e.webAnswers, e.webSeen))
}

// merge merges what was seen into a file of answers, when one was named.
func merge(file string, seen shapes.File) error {
	if file == "" {
		return nil
	}

	kept, err := shapes.Load(file)
	if err != nil {
		return err
	}
	for key, shape := range seen {
		kept[key] = shapes.Merge(kept[key], shape)
	}

	return kept.Save(file)
}
