package testenv

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
)

// lamp is a pretend device with one part of each kind.
var lamp = Device{Slug: "unit_lamp", Name: "Unit Lamp", Model: "Lamp 9", Parts: []Part{
	{Kind: "switch", Slug: "relay", Name: "Relay", Says: "ON"},
	{Kind: "sensor", Slug: "battery", Name: "Battery", Class: "battery", Unit: "%", Says: "40"},
	{Kind: "binary_sensor", Slug: "motion", Name: "Motion", Class: "motion", Says: "OFF"},
}}

// broker is a stand-in Home Assistant with MQTT set up, as far as a pretend device can tell: it keeps what is published, sets an entity up
// for each announcement, and shows what each says on its topic, or unavailable when its device does not say it is online.
type broker struct {
	mu        sync.Mutex
	kept      map[string]string
	published []string
	// deaf drops what is published, as a Home Assistant whose broker went away does
	deaf bool
}

// brokered is a broker and the pretend devices of a client connected to it, given a moment to show what they are told.
func brokered(t *testing.T) (*broker, *Pretend) {
	t.Helper()

	b := &broker{kept: map[string]string{}}
	home := homeassistanttest.New(t)
	home.Handle("call_service", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		var call struct {
			Domain, Service string
			Data            struct {
				Topic, Payload string
				Retain         bool
			} `json:"service_data"`
		}
		if err := json.Unmarshal(fields["domain"], &call.Domain); err != nil || call.Domain != "mqtt" {
			return nil, &homeassistanttest.Refusal{Code: "not_found", Message: "only MQTT's publish is stood in for"}
		}
		if err := json.Unmarshal(fields["service_data"], &call.Data); err != nil || !call.Data.Retain {
			return nil, &homeassistanttest.Refusal{Code: "invalid_format", Message: "a publish that is not kept would be lost on whoever listens later"}
		}

		b.mu.Lock()
		defer b.mu.Unlock()

		b.published = append(b.published, call.Data.Topic+" "+call.Data.Payload)
		if !b.deaf {
			b.kept[call.Data.Topic] = call.Data.Payload
		}

		return map[string]any{"context": map[string]any{"id": "c"}}, nil
	})
	home.Handle("get_states", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) { return b.states(), nil })

	conn, err := homeassistantws.New(home.Address(), homeassistanttest.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	ha, err := homeassistantclient.New(conn)
	if err != nil {
		t.Fatal(err)
	}

	devices := Pretending(ha)
	devices.settle = 300 * time.Millisecond

	return b, devices
}

// states is what Home Assistant would show for what the broker keeps.
func (b *broker) states() []map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()

	states := []map[string]any{}
	for topic, payload := range b.kept {
		if !strings.HasPrefix(topic, "homeassistant/") || payload == "" {
			continue
		}

		var announced struct {
			Entity       string `json:"default_entity_id"`
			State        string `json:"state_topic"`
			Availability string `json:"availability_topic"`
		}
		if err := json.Unmarshal([]byte(payload), &announced); err != nil {
			continue
		}

		state := b.kept[announced.State]
		switch {
		case b.kept[announced.Availability] != "online":
			state = "unavailable"
		case state == "":
			state = "unknown"
		case !strings.HasPrefix(announced.Entity, "sensor."):
			state = strings.ToLower(state)
		}
		states = append(states, map[string]any{"entity_id": announced.Entity, "state": state, "attributes": map[string]any{}})
	}

	return states
}

// shows is what the broker's Home Assistant shows for an entity, "" when it shows none.
func (b *broker) shows(entity homeassistant.EntityID) string {
	for _, s := range b.states() {
		if state, isText := s["state"].(string); isText && s["entity_id"] == string(entity) {
			return state
		}
	}

	return ""
}

func TestADevicesPartsAreNamedAndAnnouncedAsDiscoveryTakesThem(t *testing.T) {
	t.Parallel()

	if got := lamp.Entity("battery"); got != "sensor.unit_lamp_battery" {
		t.Errorf("the lamp's battery is %q", got)
	}
	if got := lamp.Entity("none"); got != "" {
		t.Errorf("a part the lamp does not have is %q, want none", got)
	}

	battery := lamp.announcement(lamp.Parts[1])
	for key, want := range map[string]any{"name": "Battery", "unique_id": "unit_lamp_battery", "default_entity_id": "sensor.unit_lamp_battery", "state_topic": "suite/unit_lamp/battery", "availability_topic": "suite/unit_lamp/availability", "device_class": "battery", "unit_of_measurement": "%", "state_class": "measurement"} {
		if battery[key] != want {
			t.Errorf("the battery announces its %s as %v, want %v", key, battery[key], want)
		}
	}
	if _, commanded := battery["command_topic"]; commanded {
		t.Error("a sensor announces a topic to be told what to do on")
	}

	device, isRecord := battery["device"].(map[string]any)
	if ids, isList := device["identifiers"].([]string); !isRecord || !isList || !slices.Equal(ids, []string{"unit_lamp"}) || device["name"] != "Unit Lamp" || device["manufacturer"] != Maker || device["model"] != "Lamp 9" {
		t.Errorf("the battery says it is part of %v", battery["device"])
	}

	// a switch is told what to do on a topic of its own, and measures nothing
	relay := lamp.announcement(lamp.Parts[0])
	if relay["command_topic"] != "suite/unit_lamp/relay/set" || relay["unit_of_measurement"] != nil || relay["device_class"] != nil {
		t.Errorf("the relay announces itself as %v", relay)
	}
	if got := lamp.announced(lamp.Parts[0]); got != "homeassistant/switch/unit_lamp/relay/config" {
		t.Errorf("the relay is announced on %q", got)
	}
}

func TestADeviceIsAnnouncedToldWhatToSayAndForgotten(t *testing.T) {
	t.Parallel()

	b, devices := brokered(t)
	ctx := t.Context()

	if err := devices.Announce(ctx, lamp); err != nil {
		t.Fatal(err)
	}
	for part, want := range map[string]string{"relay": "on", "battery": "40", "motion": "off"} {
		if got := b.shows(lamp.Entity(part)); got != want {
			t.Errorf("announced, the %s shows %q, want %q", part, got, want)
		}
	}

	if err := devices.Say(ctx, lamp, "battery", "12"); err != nil {
		t.Fatal(err)
	}
	if err := devices.Say(ctx, lamp, "motion", "ON"); err != nil {
		t.Fatal(err)
	}
	if battery, motion := b.shows(lamp.Entity("battery")), b.shows(lamp.Entity("motion")); battery != "12" || motion != "on" {
		t.Errorf("told to say 12 and ON, the battery shows %q and the motion %q", battery, motion)
	}
	if err := devices.Say(ctx, lamp, "volume", "1"); err == nil || !strings.Contains(err.Error(), `no part "volume"`) {
		t.Errorf("a part the lamp does not have, told to say something = %v", err)
	}

	if err := devices.Reach(ctx, lamp, false); err != nil {
		t.Fatal(err)
	}
	if got := b.shows(lamp.Entity("relay")); got != "unavailable" {
		t.Errorf("out of reach, the relay shows %q", got)
	}
	if err := devices.Reach(ctx, lamp, true); err != nil {
		t.Fatal(err)
	}
	if got := b.shows(lamp.Entity("battery")); got != "12" {
		t.Errorf("back in reach, the battery shows %q, want what it last said", got)
	}

	// announced again, it is back as it starts
	if err := devices.Announce(ctx, lamp); err != nil {
		t.Fatal(err)
	}
	if got := b.shows(lamp.Entity("battery")); got != "40" {
		t.Errorf("announced again, the battery shows %q, want what it starts with", got)
	}

	if err := devices.Forget(ctx, lamp); err != nil {
		t.Fatal(err)
	}
	if left := b.states(); len(left) != 0 {
		t.Errorf("forgotten, the lamp still shows %v", left)
	}
	for topic, payload := range b.kept {
		if payload != "" {
			t.Errorf("forgotten, the broker still keeps %q on %s", payload, topic)
		}
	}
}

func TestADeviceThatNeverShowsWhatItWasToldIsAnErrorSayingWhat(t *testing.T) {
	t.Parallel()

	b, devices := brokered(t)
	ctx := t.Context()

	if err := devices.Announce(ctx, lamp); err != nil {
		t.Fatal(err)
	}

	// what is published from here on reaches nobody
	b.mu.Lock()
	b.deaf = true
	b.mu.Unlock()

	if err := devices.Say(ctx, lamp, "battery", "5"); err == nil || !strings.Contains(err.Error(), `sensor.unit_lamp_battery is "40", want "5"`) {
		t.Errorf("a battery that never shows what it was told = %v", err)
	}
	if err := devices.Reach(ctx, lamp, false); err == nil || !strings.Contains(err.Error(), "with the device offline") {
		t.Errorf("a device that never goes out of reach = %v", err)
	}
	if err := devices.Forget(ctx, lamp); err == nil || !strings.Contains(err.Error(), `want ""`) {
		t.Errorf("a device that never goes = %v", err)
	}
}

func TestTheStandingDevicesAreAnnouncedWithThePlugOutOfReach(t *testing.T) {
	t.Parallel()

	b, devices := brokered(t)

	if err := devices.Standing(t.Context()); err != nil {
		t.Fatal(err)
	}
	for entity, want := range map[homeassistant.EntityID]string{Door.Entity("battery"): "7", Door.Entity("contact"): "off", Thermometer.Entity("battery"): "88", Plug.Entity("relay"): "unavailable", Plug.Entity("power"): "unavailable"} {
		if got := b.shows(entity); got != want {
			t.Errorf("%s shows %q, want %q", entity, got, want)
		}
	}
}

func TestAPublishHomeAssistantRefusesIsAnErrorNamingTheTopic(t *testing.T) {
	t.Parallel()

	home := homeassistanttest.New(t)
	home.Refuse("call_service", "not_found", "Service mqtt.publish not found.")

	conn, err := homeassistantws.New(home.Address(), homeassistanttest.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ha, err := homeassistantclient.New(conn)
	if err != nil {
		t.Fatal(err)
	}

	if err := Pretending(ha).Announce(t.Context(), lamp); err == nil || !strings.Contains(err.Error(), "publishing to homeassistant/switch/unit_lamp/relay/config") {
		t.Errorf("announcing on a Home Assistant with no MQTT = %v", err)
	}
}

// asked is a stand-in for the web API's part in setting MQTT up: the entries it lists, how the flow ends, and what the flow was answered.
type asked struct {
	entries  string
	ends     string
	answered map[string]any
	started  int
	// menu has the flow open with the question a Supervisor's Home Assistant asks first, and chose is what was picked from it
	menu  bool
	chose any
}

// setUp is the environment of a suite run against a stand-in web API, with a broker beside it.
func setUp(t *testing.T, a *asked, brokerAt string) *Env {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/config/config_entries/entry" && r.URL.Query().Get("domain") == "mqtt":
			_, _ = w.Write([]byte(a.entries))
		case r.Method == http.MethodPost && r.URL.Path == "/api/config/config_entries/flow" && a.menu:
			a.started++
			_, _ = w.Write([]byte(`{"type": "menu", "flow_id": "f1", "handler": "mqtt", "step_id": "user", "menu_options": ["addon", "broker"]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/config/config_entries/flow":
			a.started++
			_, _ = w.Write([]byte(`{"type": "form", "flow_id": "f1", "handler": "mqtt", "step_id": "broker"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/config/config_entries/flow/f1" && a.menu && a.chose == nil:
			var picked map[string]any
			_ = json.NewDecoder(r.Body).Decode(&picked)
			a.chose = picked["next_step_id"]
			_, _ = w.Write([]byte(`{"type": "form", "flow_id": "f1", "handler": "mqtt", "step_id": "broker"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/config/config_entries/flow/f1":
			_ = json.NewDecoder(r.Body).Decode(&a.answered)
			_, _ = w.Write([]byte(`{"type": "` + a.ends + `", "flow_id": "f1", "handler": "mqtt"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message": "not found"}`))
		}
	}))
	t.Cleanup(server.Close)

	return &Env{Server: server.URL, Token: "a-long-token", broker: brokerAt}
}

func TestMQTTIsSetUpAgainstTheBrokerBesideTheHomeAssistant(t *testing.T) {
	t.Parallel()

	a := &asked{entries: `[]`, ends: "create_entry"}
	if err := setUp(t, a, "the-broker:1884").Broker(t.Context()); err != nil {
		t.Fatal(err)
	}

	settings, isRecord := a.answered["other_settings"].(map[string]any)
	if a.started != 1 || a.answered["broker"] != "the-broker" || a.answered["port"] != float64(1884) || !isRecord || settings["set_ca_cert"] != "off" {
		t.Errorf("%d flows started, and the one answered with %v", a.started, a.answered)
	}
}

// Under the Supervisor, Home Assistant first asks whether the broker is its own add-on; the suites' is one of their own.
func TestMQTTIsSetUpAgainstTheBrokerBesideAHomeAssistantOS(t *testing.T) {
	t.Parallel()

	a := &asked{entries: `[]`, ends: "create_entry", menu: true}
	if err := setUp(t, a, "the-broker:1884").Broker(t.Context()); err != nil {
		t.Fatal(err)
	}

	if a.chose != "broker" || a.answered["broker"] != "the-broker" || a.answered["port"] != float64(1884) {
		t.Errorf("picked %v from the menu, and answered the flow with %v", a.chose, a.answered)
	}
}

func TestMQTTAlreadySetUpIsLeftAsItIs(t *testing.T) {
	t.Parallel()

	a := &asked{entries: `[{"entry_id": "e1", "domain": "mqtt", "state": "loaded"}]`}
	if err := setUp(t, a, "the-broker:1883").Broker(t.Context()); err != nil || a.started != 0 {
		t.Errorf("with MQTT set up: %v, and %d flows started", err, a.started)
	}

	// set up and not working is not something a second setting up puts right
	a = &asked{entries: `[{"entry_id": "e1", "domain": "mqtt", "state": "setup_retry"}]`}
	if err := setUp(t, a, "the-broker:1883").Broker(t.Context()); err == nil || !strings.Contains(err.Error(), "is setup_retry, not loaded") || a.started != 0 {
		t.Errorf("with MQTT set up and retrying: %v, and %d flows started", err, a.started)
	}
}

func TestSettingMQTTUpThatDoesNotEndInItSetUpIsAnError(t *testing.T) {
	t.Parallel()

	// asked again, as when the broker cannot be reached
	a := &asked{entries: `[]`, ends: "form"}
	if err := setUp(t, a, "the-broker:1883").Broker(t.Context()); err == nil || !strings.Contains(err.Error(), "ended in a form") {
		t.Errorf("a flow that asks again = %v", err)
	}

	for _, at := range []string{"", "the-broker"} {
		if err := setUp(t, a, at).Broker(t.Context()); !errors.Is(err, ErrNoBroker) {
			t.Errorf("with the broker at %q: %v, want ErrNoBroker", at, err)
		}
	}
	if err := setUp(t, a, "the-broker:mqtt").Broker(t.Context()); err == nil || errors.Is(err, ErrNoBroker) {
		t.Errorf("with a port that is no number: %v", err)
	}
}
