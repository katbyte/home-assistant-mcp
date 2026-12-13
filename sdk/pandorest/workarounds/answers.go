package workarounds

import (
	"regexp"

	"github.com/katbyte/pandorest/shapes"
)

// What the live suites hear Home Assistant answer is noted as shapes in api-defs/<service>-answers-<release>.json, and the import types each
// answer the source leaves untyped from them. These rules say what the shapes alone cannot.

// Answers are the rules for what the socket answers, and WebAnswers for what the web API does.
var (
	Answers    = shapes.Rules{Keyed: keyed, KeyedEnds: keyedEnds, FieldEnds: fieldEnds, AnythingEnds: anythingEnds, Records: Records, NotField: notField}
	WebAnswers = shapes.Rules{Keyed: keyed, KeyedEnds: keyedEnds, FieldEnds: fieldEnds, AnythingEnds: anythingEnds, Records: WebRecords, NotField: notField}
)

// notField matches a name no field has: one with a capital, a dot, a space, a colon, a slash or a dash, one starting with a digit, or an id.
// Home Assistant writes its fields in small letters, so a name with a capital is a key: an integration's own name for a thing.
var notField = regexp.MustCompile(`[A-Z. :/-]|^\d|^[0-9a-f]{32}$`)

// keyed are the places in an answer that are kept by key whatever the keys look like, where a key reads like a field's name: the
// services of a domain, the panels, an entity's attributes. A place is a method and the way down from its answer: .name into a field, []
// into a list's items, {} into the values kept by key.
var keyed = []string{
	"application_credentials/config.integrations",
	"automation/config.config",
	"blueprint/list{}.metadata.input",
	"blueprint/import.blueprint.metadata.input",
	"frontend/get_icons.resources",
	"frontend/get_icons.resources{}",
	"frontend/get_icons.resources{}{}.state_attributes",
	"frontend/get_translations.resources",
	"integration/descriptions.core.helper",
	"integration/descriptions.core.integration",
	"integration/descriptions.core.integration{}.integrations",
	"integration/descriptions.custom.helper",
	"integration/descriptions.custom.integration",
	"script/config.config",
	"trace/get.config",
	"backup/info.agent_errors",
	"config_entries/get[].error_reason_translation_placeholders",
	"get_panels",
	"get_panels{}.config",
	"get_services",
	"get_services{}",
	"get_services{}{}.fields",
	"get_services{}{}.fields{}",
	"get_services{}{}.target",
	"get_services{}{}.response",
	// text to put in a service's description, by the name the description uses for it
	"get_services{}{}.description_placeholders",
	"get_states[].attributes",
	"frontend/get_themes.themes",
	"repairs/list_issues.issues[].translation_placeholders",

	// the web API's, by verb and address
	"GET /api/services[].services",
	"GET /api/services[].services{}.fields",
	"GET /api/services[].services{}.fields{}",
	"GET /api/services[].services{}.target",
	"GET /api/services[].services{}.response",
	"GET /api/config/config_entries/entry[].error_reason_translation_placeholders",
}

// keyedEnds are the places kept by key wherever they sit in the answers of a group of commands, by the group's name and how the place ends.
// An entity's capabilities, categories and options are each integration's own, and the options are kept by integration.
var keyedEnds = map[string][]string{
	"config/entity_registry/": {".capabilities", ".categories", ".options", ".options{}"},
	// the kinds of part an integration takes are its own, and so are the names a flow fills into its title: a device's name, model, serial
	"config_entries/": {".supported_subentry_types", ".context.title_placeholders"},
	// what an integration matches over SSDP, and the features it lets people try early, are named by the integration
	"manifest/": {".ssdp[]", ".preview_features"},
	// a state's attributes as the history keeps them, under a
	"history/": {".a"},

	// the web API's: a state's attributes wherever a state is answered, and what a flow's question is made of
	"GET /api/states":                  {".attributes"},
	"POST /api/states":                 {".attributes"},
	"POST /api/services/":              {".attributes"},
	"GET /api/history/":                {".attributes"},
	"GET /api/logbook":                 {".attributes"},
	"GET /api/config/config_entries/":  {".description_placeholders", ".selector", ".errors", ".supported_subentry_types"},
	"POST /api/config/config_entries/": {".description_placeholders", ".selector", ".errors", ".supported_subentry_types"},
	"GET /api/repairs/":                {".description_placeholders", ".selector", ".errors"},
	"POST /api/repairs/":               {".description_placeholders", ".selector", ".errors"},
	"POST /auth/login_flow":            {".description_placeholders", ".selector", ".errors"},
	"GET /api/diagnostics/":            {".setup_times", ".custom_components"},
}

// fieldEnds are the places that are records of fields wherever they sit in the answers of a group of commands, though a name reads like a key:
// the Supervisor names what it adds to a backup with a dot.
var fieldEnds = map[string][]string{
	"backup/": {".extra_metadata"},
}

// anythingEnds are the places that hold whatever an integration put there, so no kind is noted for them however alike the ones seen were: what
// one light can do says nothing of what a thermostat can.
var anythingEnds = map[string][]string{
	"config/entity_registry/": {".capabilities{}", ".options{}{}"},
	// what a panel is set up with is its own, and the frontend keeps whatever it likes for everyone and for each person
	"get_panels": {".config{}"},
	// what one step of a run did and the variables it set are that step's own: a call's settings, a condition's verdict, a light's state
	"trace/get": {".trace{}[].result", ".trace{}[].changed_variables", ".trace{}[].variables"},
	// what a blueprint's input starts as is whatever its selector picks: a number of seconds, a text, a list of entities; and the selector is
	// one of dozens of kinds, each with settings of its own
	"blueprint/": {".input{}.default", ".input{}.selector"},
	// what an action answers is its own: a script's response variable, a weather forecast, a calendar's events
	"call_service": {".response"},
	// an attribute is whatever the integration set it to: a light's brightness, a list of effects, a colour
	"history/": {".a{}"},
	// what a schedule's state carries while one of its times is on is whatever its owner gave it: a mode, a temperature, a flag
	"schedule/": {".data"},
	// what a repair puts in its text is usually text, but the statistics repair puts a number
	"repairs/list_issues":      {".issues[].translation_placeholders{}"},
	"frontend/get_system_data": {".value"},
	"frontend/get_user_data":   {".value"},
	// a way to find an integration's devices on the network is a name, or a record of what to match, and a LoRaWAN network's id is a number or
	// text; typed once pandorest types a choice between text and something else
	"manifest/": {".zeroconf[]", ".lorawan[][]"},
	// what the Supervisor answers is whatever it was asked for: an app's details, the host's disks, nothing at all
	"supervisor/api": {""},

	// the web API's: what an integration says of itself for a bug report, and what each kind of question takes
	"GET /api/diagnostics/": {".data"},
	// a saved automation, script or scene is whatever its owner wrote, read whole so that it can be written back with nothing lost
	"GET /api/config/automation/config/": {"{config_key}"},
	"GET /api/config/script/config/":     {"{config_key}"},
	"GET /api/config/scene/config/":      {"{config_key}"},
	// what a setup asks is its integration's own: choices of numbers or of texts, a section of more questions, a menu named by a list or by
	// labels; and the options one was set up with are whatever it keeps
	"GET /api/config/config_entries/":  {".selector{}", ".data_schema[].options", ".data_schema[].schema", ".menu_options", ".options"},
	"POST /api/config/config_entries/": {".selector{}", ".data_schema[].options", ".data_schema[].schema", ".menu_options", ".options"},
	"GET /api/repairs/":                {".selector{}"},
	"POST /api/repairs/":               {".selector{}"},
	"POST /auth/login_flow":            {".selector{}"},
}
