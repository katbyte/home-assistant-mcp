package testenv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
)

// The pretend ESPHome plug .scripts/testenv.sh starts beside the Home Assistant: where the Home Assistant reaches it, as host:port, the key
// its connection takes, and its container, for a test to stop and start it. Home Assistant OS has none.
const (
	EnvESPHome          = "HOME_ASSISTANT_TEST_ESPHOME_INSIDE"
	EnvESPHomeKey       = "HOME_ASSISTANT_TEST_ESPHOME_KEY"
	EnvESPHomeContainer = "HOME_ASSISTANT_TEST_ESPHOME_CONTAINER"
)

// ESPHomePlug is the name the pretend ESPHome plug gives itself, and ESPHomeStatus the status every ESPHome device has, on while it is
// connected.
const (
	ESPHomePlug   = "Suite ESPHome Plug"
	ESPHomeStatus = "binary_sensor.suite_esphome_plug_status"
)

// ErrNoESPHome is a Home Assistant with no pretend ESPHome plug beside it, as Home Assistant OS has none.
var ErrNoESPHome = errors.New(EnvESPHome + " is not set: .scripts/testenv.sh starts a pretend ESPHome plug and prints it")

// ESPHomeContainer is the pretend ESPHome plug's container, or nothing when there is none.
func ESPHomeContainer() string { return os.Getenv(EnvESPHomeContainer) }

// ESPHome sets the pretend ESPHome plug up on the Home Assistant, unless it already is, and waits for it to connect; ErrNoESPHome when there
// is none. It is the web API that sets an integration up, by answering its questions.
func (e *Env) ESPHome(ctx context.Context) error {
	host, port, err := net.SplitHostPort(os.Getenv(EnvESPHome))
	if err != nil {
		return ErrNoESPHome
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		return fmt.Errorf("%s: %w", EnvESPHome, err)
	}

	api, err := e.Web()
	if err != nil {
		return err
	}

	entries, err := api.Config.GetConfigConfigEntriesEntry(ctx, homeassistantweb.GetConfigConfigEntriesEntryOptions{Domain: "esphome"})
	if err != nil {
		return err
	}
	if len(entries.Answer) == 0 {
		if err := setUpESPHome(ctx, api, host, number); err != nil {
			return err
		}
	}

	return connected(ctx, api)
}

// setUpESPHome answers what setting ESPHome up asks: where the device is, then the key it takes.
func setUpESPHome(ctx context.Context, api *homeassistantwebclient.Client, host string, port int) error {
	ask, err := json.Marshal(map[string]any{"handler": "esphome"})
	if err != nil {
		return err
	}
	asked, err := api.Config.PostConfigConfigEntriesFlow(ctx, ask)
	if err != nil {
		return err
	}

	where, err := json.Marshal(map[string]any{"host": host, "port": port})
	if err != nil {
		return err
	}
	step, err := api.Config.PostConfigConfigEntriesFlowByFlowId(ctx, asked.Answer.FlowId, where)
	if err != nil {
		return err
	}
	if step.Answer.StepId != "encryption_key" {
		return fmt.Errorf("setting ESPHome up against %s:%d asked %q, not for its key: %v", host, port, step.Answer.StepId, step.Answer.Errors)
	}

	key, err := json.Marshal(map[string]any{"noise_psk": os.Getenv(EnvESPHomeKey)})
	if err != nil {
		return err
	}
	done, err := api.Config.PostConfigConfigEntriesFlowByFlowId(ctx, asked.Answer.FlowId, key)
	if err != nil {
		return err
	}
	if done.Answer.Type != "create_entry" {
		return fmt.Errorf("setting ESPHome up against %s:%d ended in a %s, not in it set up: %v", host, port, done.Answer.Type, done.Answer.Errors)
	}

	return nil
}

// connected waits for the pretend ESPHome plug to say it is connected, which it does once Home Assistant has reached it.
func connected(ctx context.Context, api *homeassistantwebclient.Client) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	for {
		if got, err := api.States.GetStatesByEntityId(ctx, ESPHomeStatus); err == nil && got.Answer != nil && got.Answer.State == "on" {
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("the pretend ESPHome plug never said it was connected: %s is not on", ESPHomeStatus)
		case <-time.After(look):
		}
	}
}
