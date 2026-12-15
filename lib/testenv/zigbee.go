package testenv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
)

// The pretend Zigbee radio .scripts/testenv.sh starts beside the Home Assistant: the address ZHA reaches it at, and its container. Home
// Assistant OS has none.
const (
	EnvZigbee          = "HOME_ASSISTANT_TEST_ZIGBEE_INSIDE"
	EnvZigbeeContainer = "HOME_ASSISTANT_TEST_ZIGBEE_CONTAINER"
)

// The pretend devices on the radio's network, as ZHA names them: a plug heard well, a sensor heard badly that reaches the network through the
// plug, and a remote that sleeps half a minute after it joins and is never heard again. ZigbeeQuiet is how long ZHA is set to give a device, in seconds, before it counts as gone: a
// minute, so the remote goes quiet while the suites run.
const (
	ZigbeePlug   = "Tools Suite Pretend Plug"
	ZigbeeSensor = "Tools Suite Pretend Sensor"
	ZigbeeRemote = "Tools Suite Pretend Remote"
	ZigbeeQuiet  = 60
)

// zigbeeFade is the default fade of a light, in seconds, that ZHA is set to.
const zigbeeFade = 0.5

// ErrNoZigbee is a Home Assistant with no pretend Zigbee radio beside it, as Home Assistant OS has none.
var ErrNoZigbee = errors.New(EnvZigbee + " is not set: .scripts/testenv.sh starts a pretend Zigbee radio and prints it")

// ZigbeeContainer is the pretend Zigbee radio's container, or nothing when there is none.
func ZigbeeContainer() string { return os.Getenv(EnvZigbeeContainer) }

// Zigbee sets ZHA up on the pretend radio unless it already is, gives a device ZigbeeQuiet seconds before it counts as gone, lets the pretend
// devices join, waits for all three, and has ZHA find who hears whom; ErrNoZigbee when there is no radio. It is the web API that sets ZHA up, by answering its questions.
func (e *Env) Zigbee(ctx context.Context) error {
	radio := os.Getenv(EnvZigbee)
	if radio == "" {
		return ErrNoZigbee
	}

	api, err := e.Web()
	if err != nil {
		return err
	}
	entries, err := api.Config.GetConfigConfigEntriesEntry(ctx, homeassistantweb.GetConfigConfigEntriesEntryOptions{Domain: "zha"})
	if err != nil {
		return err
	}
	if len(entries.Answer) == 0 {
		if err := setUpZHA(ctx, api, radio); err != nil {
			return err
		}
	}

	conn, err := e.Connect()
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	ha, err := homeassistantclient.New(conn)
	if err != nil {
		return err
	}

	if err := quietAfter(ctx, ha); err != nil {
		return err
	}
	if _, err := api.Services.PostServicesByDomainByService(ctx, "zha", "permit", json.RawMessage(`{"duration": 60}`), ""); err != nil {
		return fmt.Errorf("letting the pretend Zigbee devices join: %w", err)
	}
	if err := joined(ctx, ha); err != nil {
		return err
	}

	return mapped(ctx, ha)
}

// setUpZHA answers what setting ZHA up asks: where the radio is, what kind it is, how it is reached, and to form a new network on it.
func setUpZHA(ctx context.Context, api *homeassistantwebclient.Client, radio string) error {
	asked, err := api.Config.PostConfigConfigEntriesFlow(ctx, json.RawMessage(`{"handler": "zha"}`))
	if err != nil {
		return err
	}
	id := asked.Answer.FlowId

	answer := func(body map[string]any) (*homeassistantweb.FlowResult, error) {
		data, e := json.Marshal(body)
		if e != nil {
			return nil, e
		}
		got, e := api.Config.PostConfigConfigEntriesFlowByFlowId(ctx, id, data)
		if e != nil {
			return nil, e
		}

		return got.Answer, nil
	}

	// no kind of radio answers at a WebSocket's address when ZHA tries each in turn, so it asks which kind this is
	step, err := answer(map[string]any{"path": radio})
	if err != nil {
		return err
	}
	if step.StepId != "manual_pick_radio_type" || len(step.DataSchema) == 0 {
		return fmt.Errorf("setting ZHA up on %s asked %q, not what kind of radio it is", radio, step.StepId)
	}
	// each kind is offered as its value and its label, which are the same
	var offered [][]string
	if raw, err := json.Marshal(step.DataSchema[0].Options); err == nil {
		_ = json.Unmarshal(raw, &offered)
	}
	kind := slices.IndexFunc(offered, func(k []string) bool { return len(k) > 0 && strings.HasPrefix(k[0], "Ziggurat") })
	if kind < 0 {
		return fmt.Errorf("ZHA offers no Ziggurat radio, only %v", offered)
	}

	for _, body := range []map[string]any{
		{"radio_type": offered[kind][0]},
		{"path": radio, "baudrate": 115200, "flow_control": "none"},
		{"next_step_id": "setup_strategy_recommended"},
	} {
		if step, err = answer(body); err != nil {
			return err
		}
	}

	// forming the network takes a few seconds, while the flow shows its progress; reading it again moves it on once it is done
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for step.Type == "progress" || step.Type == "progress_done" {
		select {
		case <-ctx.Done():
			return fmt.Errorf("forming a Zigbee network on %s took too long: the flow is still at %s", radio, step.StepId)
		case <-time.After(look):
		}
		got, err := api.Config.GetConfigConfigEntriesFlowByFlowId(ctx, id)
		if err != nil {
			return err
		}
		step = got.Answer
	}
	if step.Type != "create_entry" {
		return fmt.Errorf("setting ZHA up on %s ended in a %s at %s, not in it set up: %s %v", radio, step.Type, step.StepId, step.Reason, step.Errors)
	}

	return nil
}

// quietAfter sets how long ZHA gives a device before it counts as gone, on mains or battery, to ZigbeeQuiet seconds, unless it is already.
// ZHA reloads itself to take it. A light's default fade is set to half a second with it, so the SDK suite sees that ZHA keeps it as a fraction.
func quietAfter(ctx context.Context, ha *homeassistantclient.Client) error {
	got, err := ha.Zha.Configuration(ctx)
	if err != nil {
		return err
	}
	if got.ZhaConfigurationResult == nil || got.Data == nil || got.Data.ZhaOptions == nil {
		return errors.New("ZHA answered no settings")
	}
	now := got.Data.ZhaOptions
	if now.ConsiderUnavailableMains == ZigbeeQuiet && now.ConsiderUnavailableBattery == ZigbeeQuiet && now.DefaultLightTransition == zigbeeFade {
		return nil
	}

	// what is sent replaces every setting, so the rest go back as they are
	options := *now
	options.ConsiderUnavailableMains, options.ConsiderUnavailableBattery, options.DefaultLightTransition = ZigbeeQuiet, ZigbeeQuiet, zigbeeFade
	if _, err := ha.ZhaConfiguration.Update(ctx, homeassistant.ZhaConfigurationUpdateFields{Data: &homeassistant.ZhaConfigurationUpdateFieldsData{ZhaOptions: &options}}); err != nil {
		return fmt.Errorf("setting how long ZHA gives a device: %w", err)
	}

	return nil
}

// joined waits for ZHA to list the three pretend devices, which it does once it has asked each what it is.
// mapped asks ZHA to find who hears whom now, which it does on its own only four hours after it starts, and waits until the radio and the plug
// have said. ZHA never answers the asking, so it is sent with a short wait.
func mapped(ctx context.Context, ha *homeassistantclient.Client) error {
	asking, cancel := context.WithTimeout(ctx, 2*time.Second)
	_, err := ha.ZhaTopology.Update(asking)
	cancel()
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("asking ZHA who hears whom on the pretend Zigbee network: %w", err)
	}

	ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for {
		said := 0
		if got, err := ha.Zha.Devices(ctx); err == nil {
			for _, d := range got.Answer {
				if (d.DeviceType == "Coordinator" || d.Name == ZigbeePlug) && len(d.Neighbors) > 0 {
					said++
				}
			}
		}
		if said == 2 {
			return nil
		}

		select {
		case <-ctx.Done():
			return errors.New("ZHA never found who hears whom on the pretend Zigbee network: the radio and the plug list no neighbours")
		case <-time.After(look):
		}
	}
}

func joined(ctx context.Context, ha *homeassistantclient.Client) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	var names []string
	for {
		names = names[:0]
		if got, err := ha.Zha.Devices(ctx); err == nil {
			for _, d := range got.Answer {
				names = append(names, d.Name)
			}
		}
		if slices.Contains(names, ZigbeePlug) && slices.Contains(names, ZigbeeSensor) && slices.Contains(names, ZigbeeRemote) {
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("the pretend Zigbee devices never all joined: ZHA lists %v", names)
		case <-time.After(look):
		}
	}
}
