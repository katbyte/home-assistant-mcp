//go:build acceptance

package homeassistant_test

import (
	"testing"
	"time"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/pandorest/client"
	"github.com/katbyte/pandorest/sweep"
)

// What the sweep asks about: the pretend home's own, and the automation, script and scene .scripts/testenv.sh writes.
const (
	sweepLight      = "light.bed_light"
	sweepSensor     = "sensor.outside_temperature"
	sweepDevice     = "Bed Light"
	sweepCamera     = "camera.demo_camera"
	sweepBrowser    = "media_player.browse"
	sweepSearcher   = "media_player.search"
	sweepVacuum     = "vacuum.demo_vacuum_0_ground_floor"
	sweepTodo       = "todo.shopping_list"
	sweepUpdate     = "update.demo_update_with_progress"
	sweepTTS        = "tts.demo_tts"
	sweepAutomation = "automation.suite_automation"
	sweepScript     = "script.suite_script"
	sweepIssues     = "kitchen_sink"
	sweepIssue      = "bad_psu"
	sweepEnglish    = "en"
	sweepStatistic  = "kitchen_sink:temperature_outdoor"
	// sweepSumStatistic is one that adds up, so a read of it answers a sum and a change, which one of a temperature leaves empty, and
	// sweepMeterStatistic one Home Assistant records from a meter, which answers the meter's reading as its state too
	sweepSumStatistic   = "kitchen_sink:energy_consumption_kwh"
	sweepMeterStatistic = "sensor.total_energy_kwh"
)

// with is a case that asks a command with the fields given.
func with(fields any) sweep.Case {
	return sweep.Case{Arguments: map[string]any{"fields": fields}}
}

// planted is what the sweep's reads are pointed at that the home does not come with: found or made before the sweep and removed after it.
type planted struct {
	device homeassistant.DeviceID
	// the pretend door sensor, which is announced over MQTT
	announced homeassistant.DeviceID
	entry     homeassistant.ConfigEntryID
	// the pretend ESPHome plug and its setup, which only a Home Assistant in a container has beside it
	esphome      homeassistant.DeviceID
	esphomeEntry homeassistant.ConfigEntryID
	// the pretend Zigbee plug, by its Zigbee address, and a Zigbee group it is in, which only a Home Assistant in a container has
	zigbee      string
	zigbeeGroup int
	// an hour either side of now, and a month ago, which is as far back as the pretend statistics go
	since, until, longAgo homeassistant.Time
	pipeline, run         string
}

// plant looks up the pretend home's own and makes what it lacks: a floor and a label, so their lists have something in them, and a run of
// the suite's script, so there is a trace to read.
func plant(t *testing.T, conn *homeassistantws.Conn, ha *homeassistantclient.Client) planted {
	t.Helper()

	ctx := t.Context()
	after := ktenv.CleanupContext(t)
	p := planted{since: homeassistant.Time{Time: time.Now().Add(-time.Hour)}, until: homeassistant.Time{Time: time.Now().Add(time.Hour)}, longAgo: homeassistant.Time{Time: time.Now().AddDate(0, -1, 0)}}

	devices, err := ha.ConfigDeviceRegistry.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devices.Answer {
		if d.Name == testenv.Door.Name {
			p.announced = d.Id
		}
		if d.Name == testenv.ESPHomePlug && len(d.ConfigEntries) > 0 {
			p.esphome, p.esphomeEntry = d.Id, d.ConfigEntries[0]
		}
		if d.Name == testenv.ZigbeePlug {
			for _, id := range d.Identifiers {
				if len(id) == 2 && id[0] == "zha" {
					p.zigbee = id[1]
				}
			}
		}
		if d.Name == sweepDevice {
			p.device = d.Id
			if len(d.ConfigEntries) > 0 {
				p.entry = d.ConfigEntries[0]
			}
		}
	}
	if p.device == "" || p.entry == "" {
		t.Fatalf("the pretend home has no device called %s with an integration behind it", sweepDevice)
	}
	if p.announced == "" {
		t.Fatalf("the pretend home has no device called %s, which the suite announces before its tests", testenv.Door.Name)
	}

	leftovers(t, conn)

	if p.zigbee != "" {
		group, e := ha.ZhaGroup.Add(ctx, homeassistant.ZhaGroupAddFields{GroupName: "Suite Sweep Group", Members: []homeassistant.ZhaGroupAddFieldsMembers{{Ieee: p.zigbee, EndpointId: 1}}})
		if e != nil {
			t.Fatal(e)
		}
		p.zigbeeGroup = said[struct {
			GroupID int `json:"group_id"`
		}](t, group.Answer).GroupID
		t.Cleanup(func() {
			_, _ = ha.ZhaGroup.Remove(after, homeassistant.ZhaGroupRemoveFields{GroupIds: []int{p.zigbeeGroup}})
		})
	}

	floor, err := ha.ConfigFloorRegistry.Create(ctx, homeassistant.ConfigFloorRegistryCreateFields{Name: "Suite Sweep Floor"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = ha.ConfigFloorRegistry.Delete(after, homeassistant.ConfigFloorRegistryDeleteFields{FloorId: floor.FloorId})
	})
	// a floor with no level, changed, so that a level is seen missing in what every floor command answers: no level is not the ground floor
	if _, err := ha.ConfigFloorRegistry.Update(ctx, homeassistant.ConfigFloorRegistryUpdateFields{FloorId: floor.FloorId, Icon: client.NullableOf("mdi:stairs")}); err != nil {
		t.Fatal(err)
	}

	label, err := ha.ConfigLabelRegistry.Create(ctx, homeassistant.ConfigLabelRegistryCreateFields{Name: "Suite Sweep Label"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = ha.ConfigLabelRegistry.Delete(after, homeassistant.ConfigLabelRegistryDeleteFields{LabelId: label.LabelId})
	})

	category, err := ha.ConfigCategoryRegistry.Create(ctx, homeassistant.ConfigCategoryRegistryCreateFields{Scope: "automation", Name: "Suite Sweep Category"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Call(after, "config/category_registry/delete", []any{map[string]any{"scope": "automation", "category_id": said[map[string]any](t, category.Answer)["category_id"]}}, nil)
	})

	// an item in every list Home Assistant keeps, so each list has something in it
	keep(t, conn, ha)

	// something on the shopping list, which is also the home's one to-do list
	if _, err := ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "shopping_list", Service: "add_item", ServiceData: map[string]any{"name": "Suite Sweep Item"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = ha.Core.CallService(after, homeassistant.CallServiceFields{Domain: "shopping_list", Service: "remove_item", ServiceData: map[string]any{"name": "Suite Sweep Item"}})
	})

	// the light is used, and left as it was, so that there is something for Home Assistant to say is commonly used, and so the suite's automation
	// runs on it, for a trace that says what set it off
	toggled(ctx, t, ha)
	toggled(ctx, t, ha)

	// a run of the suite's script, for a trace to read
	if _, err := ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "script", Service: "suite_script"}); err != nil {
		t.Fatal(err)
	}
	var traces []map[string]any
	if err := conn.Call(ctx, "trace/list", []any{map[string]any{"domain": "script", "item_id": "suite_script"}}, &traces); err != nil || len(traces) == 0 {
		t.Fatalf("the traces of the suite's script after it ran = %d, %v", len(traces), err)
	}
	p.run = textOf(traces[0]["run_id"])

	// the list of pipelines is one of the commands the client does not have yet
	var pipelines map[string]any
	if err := conn.Call(ctx, "assist_pipeline/pipeline/list", nil, &pipelines); err != nil {
		t.Fatal(err)
	}
	p.pipeline = textOf(pipelines["preferred_pipeline"])

	return p
}

// Why a read answers as it does on the home under test, said more than once.
const (
	newHome      = "a home set up a minute ago has none"
	noCloud      = "the home under test is not logged into Home Assistant Cloud"
	noSuchEntity = "the pretend home has no entity of the kind"
	inAContainer = "a container has none"
	notLoggedIn  = "not_logged_in"
	notFound     = "not_found"
	keysOfItsOwn = "its field is an automation's trigger, condition or action, which carries keys of the integration's own that the typed record cannot yet"
)

// sweepCases is what each read that cannot simply be called is asked, or why it answers as it does, by the read's name.
func sweepCases(t *testing.T, conn *homeassistantws.Conn, ha *homeassistantclient.Client) map[string]sweep.Case {
	t.Helper()

	p := plant(t, conn, ha)
	lit := homeassistant.TargetFieldsTarget{EntityId: []homeassistant.EntityID{sweepLight}}

	cases := map[string]sweep.Case{
		"AutomationConfig":                          with(homeassistant.AutomationConfigFields{EntityId: sweepAutomation}),
		"BlueprintList":                             with(homeassistant.BlueprintListFields{Domain: "automation"}),
		"CameraCapabilities":                        with(homeassistant.CameraCapabilitiesFields{EntityId: sweepCamera}),
		"CameraGetPrefs":                            with(homeassistant.CameraGetPrefsFields{EntityId: sweepCamera}),
		"ConfigCategoryRegistryList":                with(homeassistant.ConfigCategoryRegistryListFields{Scope: "automation"}),
		"ConfigEntityRegistryGet":                   with(homeassistant.ConfigEntityRegistryGetFields{EntityId: sweepLight}),
		"ConfigEntityRegistryGetAutomaticEntityIds": with(homeassistant.ConfigEntityRegistryGetAutomaticEntityIdsFields{EntityIds: []homeassistant.EntityID{sweepLight}}),
		"ConfigEntityRegistryGetEntries":            with(homeassistant.ConfigEntityRegistryGetEntriesFields{EntityIds: []homeassistant.EntityID{sweepLight}}),
		"ConfigEntriesGetSingle":                    with(homeassistant.ConfigEntriesGetSingleFields{EntryId: p.entry}),
		"ExplainTarget":                             with(homeassistant.ExplainTargetFields{Target: new(homeassistant.FieldsTarget{EntityId: []string{sweepLight}})}),
		"ExtractFromTarget":                         with(homeassistant.ExtractFromTargetFields{Target: &lit}),
		"GetConditionsForTarget":                    with(homeassistant.GetConditionsForTargetFields{Target: &lit}),
		"GetServicesForTarget":                      with(homeassistant.GetServicesForTargetFields{Target: &lit}),
		"GetTriggersForTarget":                      with(homeassistant.GetTriggersForTargetFields{Target: &lit}),
		"Slugify":                                   with(homeassistant.SlugifyFields{Text: "Bed Light"}),
		"TestCondition":                             with(homeassistant.TestConditionFields{Condition: map[string]any{"condition": "state", "entity_id": sweepLight, "state": "on"}}),
		"ValidateConfig":                            with(homeassistant.ValidateConfigFields{Conditions: map[string]any{"condition": "state", "entity_id": sweepLight, "state": "on"}}),
		"DeviceAutomationActionList":                with(homeassistant.DeviceAutomationActionListFields{DeviceId: p.device}),
		"DeviceAutomationConditionList":             with(homeassistant.DeviceAutomationConditionListFields{DeviceId: p.device}),
		"DeviceAutomationTriggerList":               with(homeassistant.DeviceAutomationTriggerListFields{DeviceId: p.device}),
		"MqttDeviceDebugInfo":                       with(homeassistant.MqttDeviceDebugInfoFields{DeviceId: p.announced}),
		"DiagnosticsGet":                            with(homeassistant.DiagnosticsGetFields{Domain: "backup"}),
		"FrontendGetIcons":                          with(homeassistant.FrontendGetIconsFields{Category: "entity_component"}),
		"FrontendGetTranslations":                   with(homeassistant.FrontendGetTranslationsFields{Category: "title", Language: sweepEnglish, Integration: []string{"light"}}),
		"HistoryHistoryDuringPeriod":                with(homeassistant.HistoryHistoryDuringPeriodFields{EntityIds: []homeassistant.EntityID{sweepLight, sweepSensor}, StartTime: p.since, EndTime: p.until}),
		"HomeassistantExposeNewEntitiesGet":         with(homeassistant.HomeassistantExposeNewEntitiesGetFields{Assistant: "conversation"}),
		"LogbookGetEvents":                          with(homeassistant.LogbookGetEventsFields{StartTime: p.since, EndTime: p.until}),
		"ManifestGet":                               with(homeassistant.ManifestGetFields{Integration: "light"}),
		"MediaPlayerBrowseMedia":                    with(homeassistant.MediaPlayerBrowseMediaFields{EntityId: sweepBrowser}),
		"NumberDeviceClassConvertibleUnits":         with(homeassistant.NumberDeviceClassConvertibleUnitsFields{DeviceClass: "temperature"}),
		"RecorderStatisticsDuringPeriod":            with(homeassistant.RecorderStatisticsDuringPeriodFields{StartTime: p.longAgo, Period: "hour", StatisticIds: []string{sweepStatistic, sweepSumStatistic, sweepMeterStatistic}, Types: []string{"change", "last_reset", "max", "mean", "min", "state", "sum"}}),
		"RecorderStatisticDuringPeriod":             with(homeassistant.RecorderStatisticDuringPeriodFields{StatisticId: sweepStatistic}),
		"ScriptConfig":                              with(homeassistant.ScriptConfigFields{EntityId: sweepScript}),
		"SearchRelated":                             with(homeassistant.SearchRelatedFields{ItemType: "entity", ItemId: sweepLight}),
		"SensorDeviceClassConvertibleUnits":         with(homeassistant.SensorDeviceClassConvertibleUnitsFields{DeviceClass: "temperature"}),
		"TodoItemList":                              with(homeassistant.TodoItemListFields{EntityId: sweepTodo}),
		"TraceList":                                 with(homeassistant.TraceListFields{Domain: "automation", ItemId: "suite_automation"}),
		"TraceContexts":                             with(homeassistant.TraceContextsFields{Domain: "script", ItemId: "suite_script"}),
		"TtsEngineGet":                              with(homeassistant.TtsEngineGetFields{EngineId: sweepTTS}),
		"UpdateReleaseNotes":                        with(homeassistant.UpdateReleaseNotesFields{EntityId: sweepUpdate}),
		"VacuumGetSegments":                         with(homeassistant.VacuumGetSegmentsFields{EntityId: sweepVacuum}),
		"MediaPlayerSearchMedia":                    with(homeassistant.MediaPlayerSearchMediaFields{EntityId: sweepSearcher, SearchQuery: "a"}),
		"MediaSourceSearchMedia":                    {Arguments: map[string]any{"fields": homeassistant.MediaSourceSearchMediaFields{SearchQuery: "a"}}, Refused: "search_media_failed", Why: "nothing on the home's media shelf can be searched"},
		"RecorderDatabaseUsage":                     with(homeassistant.RecorderDatabaseUsageFields{Refresh: new(true)}),
		"TraceGet":                                  with(homeassistant.TraceGetFields{Domain: "script", ItemId: "suite_script", RunId: p.run}),

		"AssistPipelinePipelineGet": with(homeassistant.AssistPipelinePipelineGetFields{PipelineId: p.pipeline}),

		// asked, and answered with nothing, because the home under test has nothing of the kind
		"ApplicationCredentialsList":              {Empty: "no login for a cloud service: " + newHome},
		"ImageList":                               {Empty: "no picture has been uploaded: " + newHome},
		"AiTaskPreferencesGet":                    {Empty: "no entity is chosen for AI tasks: " + newHome},
		"ApplicationCredentialsConfigEntry":       {Arguments: map[string]any{"fields": homeassistant.ApplicationCredentialsConfigEntryFields{ConfigEntryId: p.entry}}, Empty: "the pretend devices' integration logs in nowhere"},
		"AssistPipelineDeviceList":                {Empty: "no device with a microphone: " + newHome},
		"AssistPipelinePipelineDebugList":         {Arguments: map[string]any{"fields": homeassistant.AssistPipelinePipelineDebugListFields{PipelineId: p.pipeline}}, Empty: "nothing has been said to the assistant"},
		"BackupDetails":                           {Arguments: map[string]any{"fields": homeassistant.BackupDetailsFields{BackupId: "no-such-backup"}}, Empty: "no backup has been made"},
		"ConfigDeviceRegistryListCompositeSplits": {Empty: "no device was ever split in two: " + newHome},
		"ConfigDeviceRegistryListLinkedDevices":   {Arguments: map[string]any{"fields": homeassistant.ConfigDeviceRegistryListLinkedDevicesFields{DeviceId: p.device}}, Empty: "the pretend light is linked to no other device"},
		"ConfigEntityRegistrySettingsGet":         {Empty: "how entity ids are made is left as it comes"},
		"ConfigEntriesSubentriesList":             {Arguments: map[string]any{"fields": homeassistant.ConfigEntriesSubentriesListFields{EntryId: p.entry}}, Empty: "the pretend devices' integration has no entries under it"},
		"ConversationSentencesList":               {Empty: "no sentences of the home's own: " + newHome},
		"Analytics":                               {Empty: "the suite's owner turned every kind of reporting down"},
		"Ping":                                    {Empty: "a ping is answered with a pong and nothing else"},
		"EnergyInfo":                              {Empty: "no energy settings: " + newHome},
		"EnergySolarForecast":                     {Empty: "no energy settings: " + newHome},
		"EnergyValidate":                          {Empty: "no energy settings: " + newHome},
		"FrontendGetSystemData":                   {Arguments: map[string]any{"fields": homeassistant.FrontendGetSystemDataFields{Key: "core"}}, Empty: "nothing has been saved for everyone: " + newHome},
		"FrontendGetUserData":                     {Empty: "nothing has been saved for the suite's owner"},
		"HardwareInfo":                            {Empty: "no board of its own: " + inAContainer},
		"RecorderEntityOptionsGet":                {Arguments: map[string]any{"fields": homeassistant.RecorderEntityOptionsGetFields{EntityId: sweepLight}}, Empty: "the pretend light is recorded as every entity is"},
		"RepairsGetIssueData":                     {Arguments: map[string]any{"fields": homeassistant.RepairsGetIssueDataFields{Domain: sweepIssues, IssueId: sweepIssue}}, Empty: "the pretend repair carries nothing more than the list says of it"},
		"TraceDebugBreakpointList":                {Empty: "no script is being stepped through"},
		"TtsEngineVoices":                         {Arguments: map[string]any{"fields": homeassistant.TtsEngineVoicesFields{EngineId: sweepTTS, Language: sweepEnglish}}, Empty: "the pretend voice has one voice and does not name it"},
		"UsbListSerialPorts":                      {MayBeEmpty: "a container sees the serial ports of the machine it runs on, which a laptop has none of and GitHub's runners have"},
		"WebhookList":                             {Empty: "no webhooks: " + newHome},

		// asked, and refused, for a reason that is the home's and not the client's
		"AssistPipelinePipelineDebugGet":  {Arguments: map[string]any{"fields": homeassistant.AssistPipelinePipelineDebugGetFields{PipelineId: p.pipeline, PipelineRunId: "no-such-run"}}, Refused: notFound, Why: "nothing has been said to the assistant"},
		"AssistSatelliteGetConfiguration": {Arguments: map[string]any{"fields": homeassistant.AssistSatelliteGetConfigurationFields{EntityId: "assist_satellite.no_such_entity"}}, Refused: notFound, Why: noSuchEntity},
		"BackupCanDecryptOnDownload":      {Arguments: map[string]any{"fields": homeassistant.BackupCanDecryptOnDownloadFields{AgentId: localBackups(t, ha), BackupId: "no-such-backup", Password: "none"}}, Refused: "home_assistant_error", Why: "no backup has been made"},
		"CameraWebrtcGetClientConfig":     {Arguments: map[string]any{"fields": homeassistant.CameraWebrtcGetClientConfigFields{EntityId: sweepCamera}}, Refused: "webrtc_get_client_config_failed", Why: "the pretend camera streams another way"},
		"CloudAlexaEntities":              {Refused: notLoggedIn, Why: noCloud},
		"CloudAlexaEntitiesGet":           {Arguments: map[string]any{"fields": homeassistant.CloudAlexaEntitiesGetFields{EntityId: sweepLight}}, Refused: notLoggedIn, Why: noCloud},
		"CloudGoogleAssistantEntities":    {Refused: notLoggedIn, Why: noCloud},
		"CloudGoogleAssistantEntitiesGet": {Arguments: map[string]any{"fields": homeassistant.CloudGoogleAssistantEntitiesGetFields{EntityId: sweepLight}}, Refused: notLoggedIn, Why: noCloud},
		"CloudWebrtcIceServers":           {Refused: notLoggedIn, Why: noCloud},
		"EnergyFossilEnergyConsumption":   {Arguments: map[string]any{"fields": homeassistant.EnergyFossilEnergyConsumptionFields{Co2StatisticId: sweepStatistic, EnergyStatisticIds: []string{sweepStatistic}, StartTime: p.since, EndTime: p.until, Period: "hour"}}, Empty: "no energy was measured: " + newHome},
		"EnergyGetPrefs":                  {Refused: notFound, Why: "no energy settings: " + newHome},
		"LovelaceConfig":                  {Refused: "config_not_found", Why: "the dashboard is the one Home Assistant lays out itself until someone edits it"},
		"NotifyHtml5Appkey":               {Refused: "unknown_command", Why: "the home under test runs notify, and not the browser notifications this belongs to"},
		"TimerListItemList":               {Arguments: map[string]any{"fields": homeassistant.TimerListItemListFields{EntityId: "timer_list.no_such_entity"}}, Refused: notFound, Why: noSuchEntity},
		"WakeWordInfo":                    {Arguments: map[string]any{"fields": homeassistant.WakeWordInfoFields{EntityId: "wake_word.no_such_entity"}}, Refused: notFound, Why: noSuchEntity},

		// not asked
		"DeviceAutomationActionCapabilities":    {Skip: keysOfItsOwn},
		"DeviceAutomationConditionCapabilities": {Skip: keysOfItsOwn},
		"DeviceAutomationTriggerCapabilities":   {Skip: keysOfItsOwn},
	}

	if p.esphome != "" {
		cases["EsphomeGetEncryptionKey"] = with(homeassistant.EsphomeGetEncryptionKeyFields{EntryId: p.esphomeEntry})
		cases["EsphomeGetDeviceCapabilities"] = sweep.Case{Arguments: map[string]any{"fields": homeassistant.EsphomeGetDeviceCapabilitiesFields{DeviceId: p.esphome}}, Empty: "the pretend ESPHome plug is no proxy of any kind"}
		cases["EsphomeGetDeviceWizard"] = sweep.Case{Arguments: map[string]any{"fields": homeassistant.EsphomeGetDeviceWizardFields{DeviceId: p.esphome}}, Empty: "the pretend ESPHome plug has no setup pages"}
	}
	if p.zigbee != "" {
		onOff := homeassistant.ZhaDevicesClustersAttributesFields{Ieee: p.zigbee, EndpointId: 1, ClusterId: 6, ClusterType: "in"}
		cases["ZhaDevice"] = with(homeassistant.ZhaDeviceFields{Ieee: p.zigbee})
		cases["ZhaDevicesBindable"] = with(homeassistant.ZhaDevicesBindableFields{Ieee: p.zigbee})
		cases["ZhaDevicesClusters"] = with(homeassistant.ZhaDevicesClustersFields{Ieee: p.zigbee})
		cases["ZhaDevicesClustersAttributes"] = with(onOff)
		cases["ZhaDevicesClustersCommands"] = with(homeassistant.ZhaDevicesClustersCommandsFields(onOff))
		cases["ZhaGroup"] = with(homeassistant.ZhaGroupFields{GroupId: p.zigbeeGroup})
		cases["ZhaTopologyUpdate"] = sweep.Case{Skip: "it starts a scan of the Zigbee network and is never answered, so the sweep would only wait out its time"}
	}

	return cases
}
