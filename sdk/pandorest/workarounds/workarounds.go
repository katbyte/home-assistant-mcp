// Package workarounds is what pandorest is told about Home Assistant beyond the list of its commands: how the client is laid out, which
// commands change nothing, and what a real Home Assistant does that the list cannot say. The generator and the live suites both read it.
package workarounds

import (
	"time"

	"github.com/katbyte/pandorest/config"
	"github.com/katbyte/pandorest/importer/workarounds"
	"github.com/katbyte/pandorest/openapi"
)

// Service is the name the documents and the generated package go by.
const Service = "homeassistant"

// Ungrouped is the group a command with no group in its name is generated under: get_states is c.Core.GetStates.
const Ungrouped = "core"

// WebService is the name the web API's documents and generated package go by.
const WebService = "homeassistantweb"

// Services are the two clients generated here: every command Home Assistant takes over its socket, and every address of its web API.
var Services = []config.Service{{
	Name:     Service,
	Package:  "homeassistant",
	Output:   "sdk/homeassistant",
	Document: config.JSONRPCDocument,
	Naming:   config.OperationIDNaming,
	// a command is named as Home Assistant names it, config/entity_registry/list, and sent as it is named
	MethodSeparator: "/",
	Ungrouped:       Ungrouped,
	// a record the list writes at two depths of indent is one record
	IgnoreSpacing: true,
	// a package per group of commands, so config/entity_registry/list is c.ConfigEntityRegistry.List
	Grouped:     true,
	TypedUnions: true,
	// groups whose names will not do as a package's: homeassistant is the package of the types, and http and image the standard library's
	Packages: map[string]string{"Homeassistant": "homeassistantcore", "Http": "httpserver", "Image": "imageupload"},
	// named so that a file may import pandorest's own client beside it
	ClientPackage: "homeassistantclient",
	// a field a command needs is always sent: a helper's lowest value of 0 is a value, not one left out
	SendRequired: true,
	// a field Home Assistant clears when it is sent null can be sent null: an entity taken out of its area, a name given back
	SendNull: true,
	// the ids told apart, so that an entity's id is not taken where a device's goes
	IDs:   ids,
	Plain: plain,
	// a zero that is not the same as nothing. A floor with no level is not the ground floor, which is level 0, so the two are told apart in what
	// is read. In what is sent, SendNull already does it for a field that may be null (a floor's level, a counter's lowest value).
	KeepNull: []string{
		"Floor.level", "Counter.maximum", "Counter.minimum",
		// sent: a home at sea level or on the equator, a zone there, and a number that starts at 0, where one left out starts where it was
		"ConfigCoreUpdateFields.elevation", "ConfigCoreUpdateFields.latitude", "ConfigCoreUpdateFields.longitude", "ConfigCoreUpdateFields.radius",
		"InputNumberCreateFields.initial", "InputNumberUpdateFields.initial",
		// an hour in which nothing was used is a sum that did not move, not an hour with no sum
		"RecorderImportStatisticsFieldsStats.max", "RecorderImportStatisticsFieldsStats.mean", "RecorderImportStatisticsFieldsStats.min", "RecorderImportStatisticsFieldsStats.state", "RecorderImportStatisticsFieldsStats.sum",
		"ZoneCreateFields.radius", "ZoneUpdateFields.latitude", "ZoneUpdateFields.longitude", "ZoneUpdateFields.radius",
		// an entity's alias with no text is its own name, which a voice assistant knows it by whatever it is renamed to
		"EntityEntry.aliases", "ConfigEntityRegistryUpdateFields.aliases",
		// a Zigbee device not heard from since Home Assistant started has no signal to tell, which is not the worst signal there is
		"ZhaDevicesResultItem.lqi", "ZhaDevicesResultItem.rssi",
	},
	// a date is sent and read as Home Assistant writes one, with or without parts of a second. One in no form known is kept as its text and read
	// as no date, which the live sweep then fails on, so a new form is found there and not by a tool failing to read a list
	Dates: config.Dates{Send: time.RFC3339Nano, KeepUnread: true},
	Notes: "Every command goes over one socket. A field left empty is left out, which Home Assistant reads as no change. Changing a helper (an input_boolean, a counter, a timer) replaces it, so send every field it was made with. An id is a type of its own for an entity, a device, an area, a floor, a label, an integration's entry and a user.",
	// Home Assistant has no role that may only read, so the commands that change nothing are named (reads.go)
	Reads: reads,
	// the source never says what a command answers, so each answer is typed from what a real Home Assistant was seen to answer (answers.go)
	LearnAnswers: true,
	AnswerRules:  Answers,
}, {
	// every address of the web API, which is what sets an integration up, keeps the automations' file and hands out downloads
	Name:          WebService,
	Package:       "homeassistantweb",
	Output:        "sdk/homeassistantweb",
	Naming:        config.PathNaming,
	PathPrefix:    "/api",
	Grouped:       true,
	TypedUnions:   true,
	ClientPackage: "homeassistantwebclient",
	Auth:          "Bearer",
	// a group named as a package of Go's own is
	Packages:     map[string]string{"Image": "imageupload"},
	SendRequired: true,
	// what is Home Assistant's own about being talked to, declared by hand beside the generated files (sdk/homeassistantweb/service.go)
	ClientService: "service",
	// how the generated New names what it is given, and says where that is found
	Credential: "access token",
	NewDoc:     "New returns a client for the Home Assistant at baseURL (scheme and host, as a\nbrowser takes it) that authenticates with a long-lived access token, made\nunder your profile, Security.",
	// an operation with one option takes it as the argument: GetErrorLog(ctx), GetHistoryPeriod(ctx, entities)
	InlineSingleOptions: true,
	// a login names who checks the password as a pair, the second of which is null for the only one a home has
	KeepNull: []string{"PostAuthLoginFlowRequest.handler"},
	Dates:    config.Dates{Send: time.RFC3339Nano, KeepUnread: true},
	// an answer the source says is JSON, and no more, is typed from what a real Home Assistant was seen to answer (answers.go)
	LearnAnswers: true,
	AnswerRules:  WebAnswers,
}}

// ids are the kinds of id the client tells apart, each by the names it goes under, and where one goes under another name: the short names of
// the list of entities for display, and what a search finds, by kind. Every one is text. Left as they are: a target, which takes one id or a
// list of them under the same name.
var ids = []config.ID{
	{Name: "EntityID", Base: "string", Names: []string{"entity_id", "entity_ids", "new_entity_id", "default_entity_id"}, In: []string{display + " .ei", found + " .entity", found + " .automation", found + " .script", found + " .scene"}, Except: []string{"FieldsTarget .entity_id"}},
	{Name: "DeviceID", Base: "string", Names: []string{"device_id", "device_ids", "via_device_id", "parent_device_id", "device_reg_id"}, In: []string{"Device .id", display + " .di", found + " .device"}, Except: []string{"FieldsTarget .device_id"}},
	{Name: "AreaID", Base: "string", Names: []string{"area_id", "area_ids"}, In: []string{display + " .ai", found + " .area"}, Except: []string{"FieldsTarget .area_id"}},
	{Name: "FloorID", Base: "string", Names: []string{"floor_id", "floor_ids"}, In: []string{found + " .floor"}, Except: []string{"FieldsTarget .floor_id"}},
	{Name: "LabelID", Base: "string", Names: []string{"label_id", "label_ids", "labels"}, In: []string{display + " .lb", found + " .label"}, Except: []string{"FieldsTarget .label_id"}},
	{Name: "ConfigEntryID", Base: "string", Names: []string{"config_entry_id", "entry_id", "config_entries", "primary_config_entry"}, In: []string{found + " .config_entry"}},
	{Name: "UserID", Base: "string", Names: []string{"user_id", "context_user_id"}, In: []string{"ConfigAuthListResultItem .id", "AuthCurrentUserResult .id"}},
}

// The records whose ids go under names of their own: an entity in the list for display, and what a search finds.
const (
	display = "ConfigEntityRegistryListForDisplayResultEntitiesItem"
	found   = "SearchRelatedResult"
)

// plain are the names that look like ids and are left as the text or number they are: the id of a thing nothing else refers to by a type of its
// own, an id from outside Home Assistant such as a USB or Bluetooth maker's, and id, which is a different thing's in every record.
var plain = []string{
	"acknowledge_media_id", "agent_id", "agent_ids", "application_credentials_id", "backup_id", "backup_job_id", "border_agent_id", "category_id", "client_id", "cluster_id", "co2_statistic_id",
	"command_class_id", "confirm_id", "context_id", "conversation_id", "counter_id", "dashboard_id", "dataset_id", "endpoint_id", "energy_statistic_ids", "engine_id", "evaluate_entity_id", "extended_pan_id",
	"file_id", "flow_id", "gen_data_entity_id", "gen_image_entity_id", "group_id", "group_ids", "home_id", "humidity_entity_id", "id", "image_id", "input_boolean_id", "input_button_id", "input_datetime_id", "input_number_id",
	"input_select_id", "input_text_id", "instance_id", "issue_id", "item_id", "item_ids", "manufacturerId", "manufacturer_id", "media_content_id", "mfa_module_id", "node_id", "notification_id",
	"nwk_manager_id", "nwk_update_id", "object_id", "pan_id", "parent_id", "person_id", "pid", "pipeline_id", "pipeline_run_id", "previous_uid", "productId", "profile_id", "recurrence_id", "refresh_token_id", "repository_id",
	"resource_id", "run_id", "satellite_id", "scene_id", "schedule_id", "scope_id", "service_data_uuid", "service_uuid", "session_id", "statistic_id", "statistic_ids", "step_id",
	"subentry_id", "tag_id", "temperature_entity_id", "timer_id", "uid", "unique_id", "uuid", "vid", "wake_word_id", "wake_word_ids", "webhook_id", "zone_id",
}

// All is what a real Home Assistant does that the list of its commands cannot say.
var All = []workarounds.Workaround{
	workarounds.UndeclaredDates(workarounds.About{Name: Service + "-dates", Service: Service, Bug: "the history, the logbook and the statistics check the start and end of a period as plain text and read it as a date themselves"}, "start_time", "end_time"),
	workarounds.UndeclaredUnixDates(workarounds.About{Name: Service + "-moments", Service: Service, Bug: "when a thing was made, changed, logged or happened is answered as a count of seconds, which nothing in the source says is a moment"}, "fractional seconds", "created_at", "modified_at", "when", "first_occurred", "timestamp"),
	workarounds.UndeclaredEnums(workarounds.About{Name: Service + "-words", Service: Service, Bug: "a field that holds one of a few fixed words is answered as plain text, since the source says what a command takes and never what it answers"}, words),
	workarounds.UndeclaredUnixDates(workarounds.About{Name: Service + "-statistics", Service: Service, Bug: "a statistic's hour is answered as a count of milliseconds, which nothing in the source says is a moment"}, "milliseconds", "start", "end"),
	workarounds.UndeclaredProperties(workarounds.About{Name: Service + "-schedule-days", Service: Service, Bug: "a schedule's times are written in the source as a loop over the days of the week, which the scan cannot follow"}, map[string]map[string]*openapi.Schema{
		"ScheduleCreateFields": scheduleDays(),
		"ScheduleUpdateFields": scheduleDays(),
	}),
}

// weekdays are the days of the week, as a schedule names them.
var weekdays = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

// scheduleDays are the times a schedule is on each day of the week, as it is sent.
func scheduleDays() map[string]*openapi.Schema {
	days := map[string]*openapi.Schema{}
	for _, day := range weekdays {
		days[day] = &openapi.Schema{Type: "array", Items: &openapi.Schema{Ref: openapi.SchemaRefPrefix + "ScheduleTime"}}
	}

	return days
}

// scheduleTimes are the places a schedule's times are answered: each day of the week, in a schedule listed, made or changed.
func scheduleTimes() []string {
	places := make([]string, 0, 3*len(weekdays))
	for _, day := range weekdays {
		places = append(places, "schedule/list []."+day+"[]", "schedule/create ."+day+"[]", "schedule/update ."+day+"[]")
	}

	return places
}

// Records are the records several commands answer, each by the name the client gives it and the places it is answered: a command, then after a
// space the steps into its answer, "[]" for an item of a list, "{}" for a value kept by key, ".name" for a field. A caller holds one type wherever the
// record came from, and a field seen in one answer is typed in all of them.
var Records = map[string][]string{
	"Area":        {"config/area_registry/create", "config/area_registry/list []", "config/area_registry/update"},
	"Category":    {"config/category_registry/create", "config/category_registry/list []", "config/category_registry/update"},
	"ConfigEntry": {"config_entries/get []", "config_entries/get_single .config_entry", "config_entries/update .config_entry"},
	"Device":      {"config/device_registry/list []", "config/device_registry/update"},
	"EntityEntry": {"config/entity_registry/get", "config/entity_registry/get_entries {}", "config/entity_registry/update .entity_entry"},
	"Floor":       {"config/floor_registry/create", "config/floor_registry/list []", "config/floor_registry/update"},
	"Label":       {"config/label_registry/create", "config/label_registry/list []", "config/label_registry/update"},

	// what something was done as part of, and by whom: the same three fields on a state, a run and a call
	"Context": {"get_states [].context", "trace/get .context", "call_service .context"},

	// answered in one place, and named for what it is
	"State": {"get_states []"},
	// one time a schedule is on: from when to when, and what its state carries meanwhile
	"ScheduleTime": scheduleTimes(),
	"Issue":        {"repairs/list_issues .issues[]"},

	"BrowseMedia":       {"media_player/browse_media", "media_source/browse_media"},
	"BlueprintMetadata": {"blueprint/list {}.metadata", "blueprint/import .blueprint.metadata"},
	"Manifest":          {"manifest/get", "manifest/list []"},
	"StatisticMetadata": {"recorder/get_statistics_metadata []", "recorder/list_statistic_ids []"},

	// a kept list answers the same item when one is made, listed or changed
	"Counter":           {"counter/create", "counter/list []", "counter/update"},
	"InputBoolean":      {"input_boolean/create", "input_boolean/list []", "input_boolean/update"},
	"InputButton":       {"input_button/create", "input_button/list []", "input_button/update"},
	"InputDatetime":     {"input_datetime/create", "input_datetime/list []", "input_datetime/update"},
	"InputNumber":       {"input_number/create", "input_number/list []", "input_number/update"},
	"InputSelect":       {"input_select/create", "input_select/list []", "input_select/update"},
	"InputText":         {"input_text/create", "input_text/list []", "input_text/update"},
	"LovelaceDashboard": {"lovelace/dashboards/create", "lovelace/dashboards/list []", "lovelace/dashboards/update"},
	"LovelaceResource":  {"lovelace/resources/create", "lovelace/resources []", "lovelace/resources/update"},
	"Person":            {"person/create", "person/list .storage[]", "person/update"},
	"Schedule":          {"schedule/create", "schedule/list []", "schedule/update"},
	"Tag":               {"tag/create", "tag/list []", "tag/update"},
	"Timer":             {"timer/create", "timer/list []", "timer/update"},
	"Zone":              {"zone/create", "zone/list []", "zone/update"},
}

// WebRecords are the records several addresses of the web API answer, as Records are the socket's: a verb and an address, then the steps.
var WebRecords = map[string][]string{
	"ConfigEntry":      {"GET /api/config/config_entries/entry []"},
	"Diagnostics":      {"GET /api/diagnostics/{d_type}/{d_id}", "GET /api/diagnostics/{d_type}/{d_id}/{sub_type}/{sub_id}"},
	"LogbookEntry":     {"GET /api/logbook []", "GET /api/logbook/{datetime} []"},
	"ShoppingListItem": {"GET /api/shopping_list []", "POST /api/shopping_list/item", "POST /api/shopping_list/item/{item_id}"},
	"State":            {"GET /api/states []", "GET /api/states/{entity_id}", "POST /api/states/{entity_id}"},

	// a step of setting something up, whichever kind of thing it is: the question asked, or what came of the answers
	"FlowResult": {
		"POST /api/config/config_entries/flow", "GET /api/config/config_entries/flow/{flow_id}", "POST /api/config/config_entries/flow/{flow_id}",
		"POST /api/config/config_entries/options/flow", "GET /api/config/config_entries/options/flow/{flow_id}", "POST /api/config/config_entries/options/flow/{flow_id}",
		"POST /api/config/config_entries/subentries/flow", "GET /api/config/config_entries/subentries/flow/{flow_id}", "POST /api/config/config_entries/subentries/flow/{flow_id}",
		"GET /api/repairs/issues/fix/{flow_id}", "POST /api/repairs/issues/fix/{flow_id}",
	},
	"LoginFlowResult": {"POST /auth/login_flow", "POST /auth/login_flow/{flow_id}"},
}

// words are the answered fields that hold one of a few fixed words, each with the words as Home Assistant's source lists them, so that a
// caller compares against a constant and the sweep fails on a word a new release adds.
var words = map[string]workarounds.Enum{
	// config_entries.ConfigEntryState
	"state": {Name: "ConfigEntryState", In: []string{"ConfigEntry"}, Values: []string{"loaded", "setup_error", "migration_error", "setup_retry", "not_loaded", "failed_unload", "setup_in_progress", "unload_in_progress"}},
	// device_registry.DeviceEntryType
	"entry_type": {Name: "DeviceEntryType", In: []string{"Device"}, Values: []string{"service"}},
	// const.EntityCategory
	"entity_category": {Name: "EntityCategory", Values: []string{"config", "diagnostic"}},
	// issue_registry.IssueSeverity
	"severity": {Name: "IssueSeverity", Values: []string{"critical", "error", "warning"}},
	// the names Python gives its log levels
	"level": {Name: "LogLevel", In: []string{"SystemLogListResultItem"}, Values: []string{"CRITICAL", "ERROR", "WARNING", "INFO", "DEBUG"}},
}
