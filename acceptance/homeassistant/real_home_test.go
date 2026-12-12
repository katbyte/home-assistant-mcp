//go:build acceptance

package homeassistant_test

import (
	"reflect"
	"slices"
	"testing"
	"time"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// The tests here each prove an answer a real home gives and a new one does not: what an add-on, an older install or an integration puts
// there is typed as Home Assistant's source allows, not as the one the test home happened to give.

// A panel an add-on adds is set up with a record, where the built-in panels' settings are text.
func TestAPanelAnAddOnAddsIsListedWithWhatItIsSetUpWith(t *testing.T) {
	_, ha := live(t)

	panels, err := ha.Core.GetPanels(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	custom, ok := panels.Answer["suite-panel"].Config["_panel_custom"].(map[string]any)
	if !ok || custom["module_url"] != "/local/suite-panel.js" || custom["name"] != "suite-panel" {
		t.Errorf("the suite's panel is set up with %v", panels.Answer["suite-panel"].Config)
	}
}

// What the frontend keeps for everyone and for each person reads back as it was given, whatever kind it is.
func TestWhatTheFrontendKeepsReadsBackAsItWasGiven(t *testing.T) {
	_, ha := live(t)
	ctx := t.Context()

	for _, value := range []any{map[string]any{"default_panel": "lovelace"}, true, "text", []any{"a", float64(1)}} {
		if _, err := ha.Frontend.SetSystemData(ctx, homeassistant.FrontendSetSystemDataFields{Key: "suite_system", Value: client.NullableOf(value)}); err != nil {
			t.Fatal(err)
		}
		got, err := ha.Frontend.GetSystemData(ctx, homeassistant.FrontendGetSystemDataFields{Key: "suite_system"})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Answer.Value, value) {
			t.Errorf("kept for everyone %#v, read back %#v", value, got.Answer.Value)
		}

		if _, err := ha.Frontend.SetUserData(ctx, homeassistant.FrontendSetUserDataFields{Key: "suite_user", Value: client.NullableOf(value)}); err != nil {
			t.Fatal(err)
		}
		mine, err := ha.Frontend.GetUserData(ctx, homeassistant.FrontendGetUserDataFields{Key: "suite_user"})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(mine.Answer.Value, value) {
			t.Errorf("kept for the owner %#v, read back %#v", value, mine.Answer.Value)
		}
	}

	t.Cleanup(func() {
		ctx := ktenv.CleanupContext(t)
		_, _ = ha.Frontend.SetSystemData(ctx, homeassistant.FrontendSetSystemDataFields{Key: "suite_system", Value: client.Null[any]()})
		_, _ = ha.Frontend.SetUserData(ctx, homeassistant.FrontendSetUserDataFields{Key: "suite_user", Value: client.Null[any]()})
	})
}

// manifested are integrations whose manifests between them use every key Home Assistant's own do, and one not built in, so that every one a
// real home's integrations use is noted.
var manifested = []string{"shelly", "hue", "samsungtv", "zwave_js", "govee_ble", "analytics", "rachio", "sensecap_lorawan", "drop_connect", "bthome", "linode", "suite_custom"}

// An integration finds its devices on the network by a name, or by a record of what to match.
func TestAnIntegrationFindsItsDevicesByANameOrARecord(t *testing.T) {
	_, ha := live(t)

	manifests, err := ha.Manifest.List(t.Context(), homeassistant.ManifestListFields{Integrations: manifested})
	if err != nil {
		t.Fatal(err)
	}

	found := map[string]homeassistant.Manifest{}
	for _, m := range manifests.Answer {
		found[m.Domain] = m
	}
	if len(found) != len(manifested) {
		t.Fatalf("asked for %d manifests, given %d", len(manifested), len(found))
	}

	matcher, ok := found["shelly"].Zeroconf[0].(map[string]any)
	if !ok || matcher["name"] != "shelly*" || matcher["type"] != "_http._tcp.local." {
		t.Errorf("shelly finds its devices by %v, want a record naming what to match", found["shelly"].Zeroconf)
	}
	if name, ok := found["hue"].Zeroconf[0].(string); !ok || name != "_hue._tcp.local." {
		t.Errorf("hue finds its devices by %v, want a name", found["hue"].Zeroconf)
	}

	if got := found["samsungtv"].Ssdp[0]["st"]; got != "urn:samsung.com:device:RemoteControlReceiver:1" {
		t.Errorf("a Samsung TV is matched over SSDP by %v", found["samsungtv"].Ssdp)
	}
	if usb := found["zwave_js"].Usb[0]; usb.Vid != "0658" || usb.Pid != "0200" || len(usb.KnownDevices) != 2 {
		t.Errorf("a Z-Wave stick is matched over USB by %+v", usb)
	}
	if dhcp := found["rachio"].Dhcp[0]; dhcp.Hostname != "rachio-*" || dhcp.Macaddress != "009D6B*" {
		t.Errorf("a Rachio is matched over DHCP by %+v", dhcp)
	}
	govee := false
	for _, b := range found["govee_ble"].Bluetooth {
		govee = govee || (b.ManufacturerId == 34819 && slices.Equal(b.ManufacturerDataStart, []int{236, 0, 0, 1}))
	}
	if !govee {
		t.Errorf("a Govee sensor is matched over Bluetooth by %+v", found["govee_ble"].Bluetooth)
	}
	if bt := found["bthome"].Bluetooth[0]; bt.ServiceDataUuid != "0000181c-0000-1000-8000-00805f9b34fb" || bt.Connectable {
		t.Errorf("a BTHome sensor is matched over Bluetooth by %+v", bt)
	}
	if !reflect.DeepEqual(found["sensecap_lorawan"].Lorawan, [][]any{{"chirpstack", float64(744)}, {"tts", "sensecap"}}) {
		t.Errorf("a SenseCAP sensor is found on LoRaWAN networks by %v", found["sensecap_lorawan"].Lorawan)
	}
	if got := found["drop_connect"].Mqtt; !slices.Equal(got, []string{"drop_connect/discovery/#"}) {
		t.Errorf("a DROP device is found over MQTT by %v", got)
	}
	if got := found["analytics"].PreviewFeatures["snapshots"]; got.FeedbackUrl == "" || got.LearnMoreUrl == "" || got.ReportIssueUrl == "" {
		t.Errorf("analytics' snapshots preview is %+v", got)
	}
	if found["linode"].Disabled == "" {
		t.Error("linode is not said to be disabled")
	}

	custom := found["suite_custom"]
	if custom.Version != "1.2.3" || custom.IssueTracker != "https://example.com/suite_custom/issues" || custom.IsBuiltIn {
		t.Errorf("the integration not built in is %+v", custom)
	}
}

// A blueprint written the older way, as a home set up then still has, names what its selectors pick on the selector itself.
func TestABlueprintWrittenTheOlderWayKeepsWhatItsSelectorsPick(t *testing.T) {
	_, ha := live(t)

	blueprints, err := ha.Blueprint.List(t.Context(), homeassistant.BlueprintListFields{Domain: "automation"})
	if err != nil {
		t.Fatal(err)
	}

	older := blueprints.Answer["suite/older_motion_light.yaml"].Metadata
	if older == nil {
		t.Fatalf("the older blueprint is not listed: %v", blueprints.Answer)
	}

	// a selector is one of dozens of kinds, each with settings of its own, so it is read by name
	picks := func(input, kind string) map[string]any {
		if selector, ok := older.Input[input].Selector.(map[string]any); ok {
			if settings, ok := selector[kind].(map[string]any); ok {
				return settings
			}
		}

		return nil
	}
	if entity := picks("motion_entity", "entity"); !reflect.DeepEqual(entity["domain"], []any{"binary_sensor"}) || !reflect.DeepEqual(entity["device_class"], []any{"motion"}) {
		t.Errorf("the motion sensor's selector picks %+v", entity)
	}
	if device := picks("notify_device", "device"); device["integration"] != "mobile_app" {
		t.Errorf("the phone's selector picks %+v", device)
	}
}

// A service's description names text to put in it, by name.
func TestAServiceDescriptionsPlaceholdersAreTextByName(t *testing.T) {
	_, ha := live(t)

	services, err := ha.Core.GetServices(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	got := services.Answer["kitchen_sink"]["test_service_1"].DescriptionPlaceholders
	if got["meep_1"] != "foo" || got["meep_5"] != "https://example.com" || len(got) != 5 {
		t.Errorf("the pretend service's placeholders are %v", got)
	}
}

// A sensor's history says what it measures, in what unit, and how its readings add up.
func TestASensorsHistorySaysWhatItMeasures(t *testing.T) {
	_, ha := live(t)

	now := time.Now()
	history, err := ha.History.HistoryDuringPeriod(t.Context(), homeassistant.HistoryHistoryDuringPeriodFields{EntityIds: []homeassistant.EntityID{sweepSensor}, StartTime: homeassistant.Time{Time: now.Add(-time.Hour)}, EndTime: homeassistant.Time{Time: now}})
	if err != nil {
		t.Fatal(err)
	}

	states := history.Answer[sweepSensor]
	if len(states) == 0 || states[0].A == nil {
		t.Fatalf("the pretend sensor's history is %+v", history.Answer)
	}
	if got := states[0].A; got["device_class"] != "temperature" || got["unit_of_measurement"] != "°C" || got["state_class"] != "measurement" {
		t.Errorf("the pretend sensor measures %+v", got)
	}
}

// A home reached through a proxy says which proxies it trusts, and keeps a change that could not start to say why.
func TestAHomeBehindAProxySaysWhichProxiesItTrusts(t *testing.T) {
	_, ha := live(t)

	settings, err := ha.Http.Config(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	stable := settings.Answer.Stable
	if stable == nil || !stable.UseXForwardedFor || !slices.Equal(stable.TrustedProxies, []string{"127.0.0.1/32"}) {
		t.Errorf("the web settings in use are %+v", stable)
	}
	if tried := settings.Answer.Pending; tried == nil || tried.Error != "apply_failed" || tried.ErrorMessage != "address already in use" || tried.ServerPort != 8443 {
		t.Errorf("the change that could not start is %+v", tried)
	}
}

// A speech engine of the older kind is listed by name.
func TestAnOlderSpeechEngineIsListedByName(t *testing.T) {
	_, ha := live(t)

	engines, err := ha.TtsEngine.List(t.Context(), homeassistant.TtsEngineListFields{})
	if err != nil {
		t.Fatal(err)
	}

	i := slices.IndexFunc(engines.Answer.Providers, func(p homeassistant.TtsEngineListResultProvidersItem) bool { return p.EngineId == "voicerss" })
	if i < 0 || engines.Answer.Providers[i].Name != "VoiceRSS" {
		t.Errorf("the speech engines are %+v, want VoiceRSS by name", engines.Answer.Providers)
	}
}

// An automation's run says what set it off.
func TestAnAutomationsRunSaysWhatSetItOff(t *testing.T) {
	_, ha := live(t)
	ctx := t.Context()

	// the light turned on, and back as it was, which the suite's automation runs on
	toggled(ctx, t, ha)
	toggled(ctx, t, ha)

	traces, err := ha.Trace.List(ctx, homeassistant.TraceListFields{Domain: "automation", ItemId: "suite_automation"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(traces.Answer, func(r homeassistant.TraceListResultItem) bool { return r.Trigger == "state of "+sweepLight }) {
		t.Errorf("the automation's runs are %+v, want one set off by the light", traces.Answer)
	}
}

// The Supervisor dates when a backup was asked for, as well as when it was made.
func TestTheSupervisorDatesWhenABackupWasAskedFor(t *testing.T) {
	_, ha := live(t)

	if localBackups(t, ha) != "hassio.local" {
		t.Skip("only the Supervisor dates when a backup was asked for, and this Home Assistant runs without one")
	}
	id := backedUp(t, ha)

	info, err := ha.Backup.Info(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(info.Answer.Backups, func(b homeassistant.BackupInfoResultBackupsItem) bool { return b.BackupId == id })
	if i < 0 || info.Answer.Backups[i].ExtraMetadata == nil || info.Answer.Backups[i].ExtraMetadata.SupervisorBackupRequestDate.IsZero() {
		t.Errorf("the backups are %+v, want the suite's dated when it was asked for", info.Answer.Backups)
	}
}
