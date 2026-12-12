package testenv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
)

// EnvBroker is where the Home Assistant reaches the MQTT broker .scripts/testenv.sh started beside it, as host:port.
const EnvBroker = "HOME_ASSISTANT_TEST_BROKER_INSIDE"

// mqtt is the integration pretend devices are announced through.
const mqtt = "mqtt"

// settle is how long a pretend device is given to show what it was told to say, and look how often it is looked at meanwhile.
const (
	settle = 20 * time.Second
	look   = 100 * time.Millisecond
)

// ErrNoBroker is a suite run against a Home Assistant with no broker beside it.
var ErrNoBroker = errors.New(EnvBroker + " is not set: .scripts/testenv.sh prints it")

// Device is a pretend device announced over MQTT, which Home Assistant sets up like any real one. Each part of it is an entity named
// <kind>.<slug>_<part's slug>, so a test knows what to look for.
type Device struct {
	Slug  string
	Name  string
	Model string
	Parts []Part
}

// Part is one entity of a pretend device, and what it says when the device is announced.
type Part struct {
	// Kind is the kind of entity: sensor, binary_sensor or switch
	Kind string
	Slug string
	Name string
	// Class is the device class, such as battery, and Unit what a sensor measures in
	Class string
	Unit  string
	Says  string
}

// The pretend devices both suites keep standing: a door sensor whose battery is nearly flat, a plug that cannot be reached, and a
// thermometer with nothing wrong with it.
var (
	Door        = Device{Slug: "suite_door", Name: "Suite Door Sensor", Model: "Door 1", Parts: []Part{{Kind: "binary_sensor", Slug: "contact", Name: "Contact", Class: "door", Says: "OFF"}, {Kind: "sensor", Slug: "battery", Name: "Battery", Class: "battery", Unit: "%", Says: "7"}}}
	Plug        = Device{Slug: "suite_plug", Name: "Suite Plug", Model: "Plug 2", Parts: []Part{{Kind: "switch", Slug: "relay", Name: "Relay", Says: "ON"}, {Kind: "sensor", Slug: "power", Name: "Power", Class: "power", Unit: "W", Says: "12.5"}}}
	Thermometer = Device{Slug: "suite_thermometer", Name: "Suite Thermometer", Model: "Thermo 3", Parts: []Part{{Kind: "sensor", Slug: "temperature", Name: "Temperature", Class: "temperature", Unit: "°C", Says: "21.5"}, {Kind: "sensor", Slug: "battery", Name: "Battery", Class: "battery", Unit: "%", Says: "88"}}}
)

// Maker is who the pretend devices say made them.
const Maker = "Suite"

// Entity is the entity a part of the device is.
func (d Device) Entity(part string) homeassistant.EntityID {
	for _, p := range d.Parts {
		if p.Slug == part {
			return homeassistant.EntityID(p.Kind + "." + d.Slug + "_" + p.Slug)
		}
	}

	return ""
}

// availability is the topic the device says on whether it can be reached.
func (d Device) availability() string { return "suite/" + d.Slug + "/availability" }

// topic is the topic a part says its state on.
func (d Device) topic(p Part) string { return "suite/" + d.Slug + "/" + p.Slug }

// announced is the topic a part is announced on, where Home Assistant listens for devices.
func (d Device) announced(p Part) string {
	return "homeassistant/" + p.Kind + "/" + d.Slug + "/" + p.Slug + "/config"
}

// announcement is what a part tells Home Assistant of itself, in the words MQTT discovery takes.
func (d Device) announcement(p Part) map[string]any {
	said := map[string]any{
		"name":               p.Name,
		"unique_id":          d.Slug + "_" + p.Slug,
		"default_entity_id":  string(d.Entity(p.Slug)),
		"state_topic":        d.topic(p),
		"availability_topic": d.availability(),
		"device":             map[string]any{"identifiers": []string{d.Slug}, "name": d.Name, "manufacturer": Maker, "model": d.Model},
	}
	if p.Class != "" {
		said["device_class"] = p.Class
	}
	if p.Unit != "" {
		said["unit_of_measurement"] = p.Unit
		said["state_class"] = "measurement"
	}
	if p.Kind == "switch" {
		said["command_topic"] = d.topic(p) + "/set"
	}

	return said
}

// shown is what Home Assistant shows for what a part says: a switch and a binary sensor say ON and OFF and are shown on and off.
func shown(p Part, says string) string {
	if p.Kind == "sensor" {
		return says
	}
	if says == "ON" {
		return "on"
	}

	return "off"
}

// Broker sets MQTT up on the Home Assistant against the broker beside it, unless it already is. It is the web API that sets an integration
// up, by answering its questions.
func (e *Env) Broker(ctx context.Context) error {
	host, port, err := net.SplitHostPort(e.broker)
	if err != nil {
		return ErrNoBroker
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		return fmt.Errorf("%s: %w", EnvBroker, err)
	}

	api, err := e.Web()
	if err != nil {
		return err
	}

	entries, err := api.Config.GetConfigConfigEntriesEntry(ctx, homeassistantweb.GetConfigConfigEntriesEntryOptions{Domain: mqtt})
	if err != nil {
		return err
	}
	if len(entries.Answer) > 0 {
		if state := entries.Answer[0].State; state != "loaded" {
			return fmt.Errorf("MQTT is set up on the Home Assistant and is %s, not loaded", state)
		}

		return nil
	}

	ask, err := json.Marshal(map[string]any{"handler": mqtt})
	if err != nil {
		return err
	}
	asked, err := api.Config.PostConfigConfigEntriesFlow(ctx, ask)
	if err != nil {
		return err
	}

	// under the Supervisor, Home Assistant first asks whether the broker is its own add-on or another
	if asked.Answer.Type == "menu" {
		var broker []byte
		if broker, err = json.Marshal(map[string]any{"next_step_id": "broker"}); err != nil {
			return err
		}
		if _, err = api.Config.PostConfigConfigEntriesFlowByFlowId(ctx, asked.Answer.FlowId, broker); err != nil {
			return err
		}
	}

	// no certificates: the broker takes anyone on the containers' own network
	answer, err := json.Marshal(map[string]any{"broker": host, "port": number, "protocol": "5", "other_settings": map[string]any{"set_client_cert": false, "set_ca_cert": "off"}})
	if err != nil {
		return err
	}
	done, err := api.Config.PostConfigConfigEntriesFlowByFlowId(ctx, asked.Answer.FlowId, answer)
	if err != nil {
		return err
	}
	if done.Answer.Type != "create_entry" {
		return fmt.Errorf("setting MQTT up against %s ended in a %s, not in it set up", e.broker, done.Answer.Type)
	}

	return nil
}

// Pretend announces pretend devices and says what they report, through Home Assistant's own service for publishing to the broker.
type Pretend struct {
	ha *homeassistantclient.Client
	// settle is how long a device is given to show what it was told to say
	settle time.Duration
}

// Pretending is the pretend devices of the Home Assistant a client calls. MQTT has to be set up on it first: see Broker.
func Pretending(ha *homeassistantclient.Client) *Pretend {
	return &Pretend{ha, settle}
}

// publish says something on a topic, kept by the broker for whoever listens later.
func (p *Pretend) publish(ctx context.Context, topic, payload string) error {
	if _, err := p.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: mqtt, Service: "publish", ServiceData: map[string]any{"topic": topic, "payload": payload, "retain": true}}); err != nil {
		return fmt.Errorf("publishing to %s: %w", topic, err)
	}

	return nil
}

// states is the state of every entity, by its id.
func (p *Pretend) states(ctx context.Context) (map[homeassistant.EntityID]string, error) {
	all, err := p.ha.Core.GetStates(ctx)
	if err != nil {
		return nil, err
	}

	by := make(map[homeassistant.EntityID]string, len(all.Answer))
	for _, s := range all.Answer {
		by[s.EntityId] = s.State
	}

	return by, nil
}

// wait looks at the state of every entity until a check finds nothing wrong, and says what was wrong when it never does.
func (p *Pretend) wait(ctx context.Context, check func(states map[homeassistant.EntityID]string) error) error {
	deadline := time.Now().Add(p.settle)
	for {
		states, err := p.states(ctx)
		if err != nil {
			return err
		}

		wrong := check(states)
		if wrong == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("after %s: %w", p.settle, wrong)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(look):
		}
	}
}

// until waits for the entities' states to be as wanted, "" for an entity that is to be gone.
func (p *Pretend) until(ctx context.Context, want map[homeassistant.EntityID]string) error {
	return p.wait(ctx, func(states map[homeassistant.EntityID]string) (wrong error) {
		for entity, state := range want {
			if got, there := states[entity]; got != state || there != (state != "") {
				wrong = errors.Join(wrong, fmt.Errorf("%s is %q, want %q", entity, got, state))
			}
		}

		return wrong
	})
}

// Announce tells Home Assistant of a device and has each part say what it starts with, and is done when Home Assistant shows them all.
// Announcing a device that is there puts it back as it starts.
func (p *Pretend) Announce(ctx context.Context, d Device) error {
	want := map[homeassistant.EntityID]string{}
	for _, part := range d.Parts {
		said, err := json.Marshal(d.announcement(part))
		if err != nil {
			return err
		}
		if err := p.publish(ctx, d.announced(part), string(said)); err != nil {
			return err
		}
		if err := p.publish(ctx, d.topic(part), part.Says); err != nil {
			return err
		}
		want[d.Entity(part.Slug)] = shown(part, part.Says)
	}
	if err := p.publish(ctx, d.availability(), "online"); err != nil {
		return err
	}

	return p.until(ctx, want)
}

// Say has a part of a device say something new, and is done when Home Assistant shows it.
func (p *Pretend) Say(ctx context.Context, d Device, part, says string) error {
	for _, candidate := range d.Parts {
		if candidate.Slug != part {
			continue
		}
		if err := p.publish(ctx, d.topic(candidate), says); err != nil {
			return err
		}

		return p.until(ctx, map[homeassistant.EntityID]string{d.Entity(part): shown(candidate, says)})
	}

	return fmt.Errorf("the pretend device %s has no part %q", d.Name, part)
}

// Reach makes a device reachable or not, and is done when every part of it shows that: unavailable, or what it last said.
func (p *Pretend) Reach(ctx context.Context, d Device, reachable bool) error {
	says := "offline"
	if reachable {
		says = "online"
	}
	if err := p.publish(ctx, d.availability(), says); err != nil {
		return err
	}

	return p.wait(ctx, func(states map[homeassistant.EntityID]string) (wrong error) {
		for _, part := range d.Parts {
			if state, there := states[d.Entity(part.Slug)]; !there || (state == "unavailable") == reachable {
				wrong = errors.Join(wrong, fmt.Errorf("%s is %q with the device %s", d.Entity(part.Slug), state, says))
			}
		}

		return wrong
	})
}

// Forget takes a device back, with everything the broker kept of it, and is done when Home Assistant shows none of it.
func (p *Pretend) Forget(ctx context.Context, d Device) error {
	want := map[homeassistant.EntityID]string{}
	for _, part := range d.Parts {
		for _, topic := range []string{d.announced(part), d.topic(part)} {
			if err := p.publish(ctx, topic, ""); err != nil {
				return err
			}
		}
		want[d.Entity(part.Slug)] = ""
	}
	if err := p.publish(ctx, d.availability(), ""); err != nil {
		return err
	}

	return p.until(ctx, want)
}

// Standing announces the devices both suites keep standing, and leaves the plug unreachable.
func (p *Pretend) Standing(ctx context.Context) error {
	for _, d := range []Device{Door, Plug, Thermometer} {
		if err := p.Announce(ctx, d); err != nil {
			return fmt.Errorf("announcing the pretend device %s: %w", d.Name, err)
		}
	}

	return p.Reach(ctx, Plug, false)
}
