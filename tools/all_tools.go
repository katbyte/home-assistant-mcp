// Package tools defines the MCP tools home-assistant-mcp serves, split by what they act on (server.go, devices.go, ...). Tools are named
// resource first (server_*, device_*, entity_*, audit_*) so they group by what they act on.
//
// Every tool is registered through add with a kind: read tools never change what Home Assistant holds, write tools do and are only
// registered with --enable-write, and delete tools remove what cannot be put back and are only registered with --enable-delete as well. A
// session reads until it is told it may do more. --toolsets picks the groups a session needs, and --allow-tools and --deny-tools narrow them.
package tools

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Options controls which tools are registered.
type Options struct {
	// EnableWrite registers the tools that change something. Off unless the operator opts in: with nothing said, a session can only read.
	EnableWrite bool
	// EnableDelete registers the tools that delete. A delete is a change, so it needs EnableWrite too, and is refused without it.
	EnableDelete bool
	// Ask has each call of a tool that changes or deletes, as EnableWrite and EnableDelete load them, wait for the person at the client to say yes
	// first. It needs EnableWrite: with nothing loaded that changes, there is nothing to ask about. A client that cannot ask its user is refused.
	Ask bool
	// Toolsets, when set, limits registration to the named groups (see Toolsets). Core is always included.
	Toolsets []string
	// Allow asks for tools by name: exact names, a pattern with one "*" at either end (device_*, *_list), or the essential preset. Beside
	// Toolsets it adds to them; on its own it is only the tools it names. It lets nothing past EnableWrite or EnableDelete.
	Allow []string
	// Deny takes matching tools out of whatever Toolsets and Allow asked for.
	Deny []string
	// Undo has each change keep what it changed in a file in UndoDir first, and answer the file, which the undo tool takes to put it back.
	Undo bool
	// UndoDir is where the undo files are kept; home-assistant-mcp/undos under $XDG_STATE_HOME or ~/.local/state unless set.
	UndoDir string
	// TimeZone is the zone the answers tell their times in, as America/Vancouver or UTC; the home's own unless set.
	TimeZone string
}

// Toolsets group the tools by the job someone is doing, so a client loads the part it needs and not all of them: every tool's definition is
// spent from a client's context before anyone asks a question. Every tool belongs to exactly one set (TestEveryToolIsInExactlyOneToolset
// proves it), and core comes along with whatever else is asked for.
var Toolsets = map[string][]string{
	// enough to know which Home Assistant this is, find what it holds, and read what it says is wrong with itself: the base every other set
	// assumes
	mcpregistry.Core: {
		"server_info", "integration_list", "device_list", "device_get", "entity_list", "entity_get", "area_list", "repair_list", "log_list",
		// registered with --enable-write, to put back what a change made with --undo changed
		"undo",
	},
	// find what is wrong: each audit only reports, and changes nothing
	"audit": {
		"audit_all", "audit_integrations", "audit_repairs", "audit_entities", "audit_devices", "audit_batteries", "audit_updates", "audit_esphome", "audit_zigbee", "audit_machine", "audit_automations", "audit_references", "audit_backups", "audit_names",
		"audit_statistics", "audit_energy", "audit_categories",
	},
	// read, debug, write and run automations, scripts, scenes and blueprints: what one is set up as, how its runs went step by step, what
	// changed and why, whether a template or a condition does what is meant; and with --enable-write make, change and run them, and with
	// --enable-delete remove them
	"automations": {
		"automation_get", "automation_trace", "automation_check", "automation_save", "automation_update", "automation_run", "automation_delete",
		"script_get", "script_save", "script_run", "script_delete",
		"scene_get", "scene_save", "scene_apply", "scene_delete",
		"blueprint_list", "blueprint_import", "blueprint_delete",
		"logbook_list", "history_get", "template_render", "condition_test",
	},
	// change devices and entities as their pages in the app do: names, areas, labels, icons, what Assist sees, enabled or not; and remove the
	// ones left behind
	"devices": {
		"device_update", "device_delete", "entity_update", "entity_delete", "entity_used_by", "icon_suggest",
	},
	// the places of the home and what sorts its things: areas, the floors they are on, labels, zones, and the categories of automations,
	// scripts, scenes and helpers, listed, made, changed and removed
	"areas": {
		"area_create", "area_update", "area_delete", "floor_list", "floor_create", "floor_update", "floor_delete",
		"label_list", "label_create", "label_update", "label_delete", "zone_list", "zone_create", "zone_update", "zone_delete",
		"category_list", "category_create", "category_update", "category_delete",
	},
	// add, set up and change integrations as Settings > Devices & services does: what was found, the questions a setup asks, its options,
	// and whether it is enabled; reload, ignore and remove them; and read what one gives for debugging
	"integrations": {
		"integration_discovered", "integration_diagnostics", "integration_add", "integration_flow", "integration_options", "integration_update", "integration_reload", "integration_ignore", "integration_delete",
	},
	// the helpers made in the app: toggles, numbers, dropdowns, texts, dates and times, buttons, counters, timers and schedules, listed, made,
	// changed and removed
	"helpers": {"helper_list", "helper_create", "helper_update", "helper_delete"},
	// the dashboards and their cards, as Settings > Dashboards and each dashboard's editor do: listed, read, made, saved a view or a card at a
	// time, and removed
	"dashboards": {
		"dashboard_list", "dashboard_get", "dashboard_create", "dashboard_update", "dashboard_save", "dashboard_delete",
		"dashboard_card_add", "dashboard_card_update", "dashboard_card_move", "dashboard_card_remove",
	},
	// the apps Home Assistant OS runs beside Home Assistant, called add-ons before 2026, as Settings > Apps does: listed, read with their log,
	// installed, set up, started, stopped and removed
	"apps": {"app_list", "app_get", "app_install", "app_update", "app_start", "app_stop", "app_restart", "app_uninstall"},
	// the machine Home Assistant OS runs on, as Settings > System > Hardware and Network do: read it, rename it, set its network and restart it
	"machine": {"machine_get", "machine_update", "machine_restart"},
	// the to-do lists, as the app's To-do lists page does: listed, read, and their items added, changed, moved and removed
	"todos": {"todo_list", "todo_get", "todo_item_add", "todo_item_update", "todo_item_move", "todo_item_remove"},
	// the calendars, as the app's Calendar page does: listed, their events read over a stretch of time, made, changed and removed
	"calendars": {"calendar_list", "calendar_get", "calendar_event_create", "calendar_event_update", "calendar_event_delete"},
	// the long-term statistics, as Developer tools > Statistics does: listed, read over a stretch of time, put right or removed, and hours of
	// one written in
	"statistics": {"statistic_list", "statistic_get", "statistic_update", "statistic_import", "statistic_delete"},
	// the Marketplace, which took HACS's place in 2026.11: what other people publish on GitHub as integrations, dashboard cards, templates and
	// themes, listed, read, installed and uninstalled, and repositories of one's own added to its list and taken off
	"marketplace": {"marketplace_list", "marketplace_get", "marketplace_install", "marketplace_uninstall", "marketplace_repository_add", "marketplace_repository_remove"},
	// the energy dashboard's settings, as Settings > Dashboards > Energy keeps them: read and set
	"energy": {"energy_get", "energy_update"},
	// the ESPHome devices, as Home Assistant knows them: online or not, the firmware they run and what is waiting, and whether they are encrypted
	"esphome": {"esphome_list"},
	// the Zigbee network ZHA runs: its radio and channel, each device's signal and when it was last heard from, and who reaches the network
	// through whom, and with writes on pair devices through a chosen router and remove them
	"zigbee": {"zigbee_get", "zigbee_list", "zigbee_links", "zigbee_scan", "zigbee_attributes", "zigbee_permit", "zigbee_remove", "zigbee_reconfigure", "zigbee_backup", "zigbee_update", "zigbee_bind", "zigbee_unbind"},
	// look after Home Assistant itself, as Settings > System and Developer tools > YAML do: check, reload and restart it, change its name,
	// place and units, raise one integration's logging, install or skip updates and ignore repairs; and read and change the YAML files in
	// the configuration folder, as configuration.yaml, through the File editor app, credentials hidden
	"server": {"server_check", "server_http", "server_reload", "server_restart", "server_update", "log_level", "update_install", "update_skip", "repair_ignore", "file_get", "file_update"},
	// the backups, as Settings > System > Backups does: listed and made; all does not bring backup_restore, which is there only when this set
	// is asked for by name
	backupsSet: {"backup_list", "backup_create", "backup_restore"},
	// run any action, as Developer tools > Actions does; all does not bring service_call, which is there only when this set is asked for by name
	actionsSet: {"service_list", "service_call"},
}

// ToolsetOrder is the order a listing shows the sets in: the base first.
var ToolsetOrder = []string{mcpregistry.Core, "audit", "automations", "devices", "areas", "integrations", "helpers", "dashboards", "todos", "calendars", "statistics", "energy", "marketplace", "esphome", "zigbee", "apps", "machine", "server", backupsSet, actionsSet}

// EssentialTools is the preset --allow-tools essential asks for: enough to know which Home Assistant this is and find a device or an entity.
var EssentialTools = []string{
	"server_info", "device_list", "entity_list", "entity_get",
}

// The kinds a tool is added with, in go-kt's registry's terms.
const (
	readTool   = mcpregistry.Read
	writeTool  = mcpregistry.Write
	deleteTool = mcpregistry.Delete
)

// registry is this application's tools and what they share. Which of them a session gets, and what each tells a client about itself, is
// go-kt's registry's work.
type registry struct {
	// conn is the connection to the one Home Assistant this process works on, and ha the generated client, which calls through it. web is
	// its web API, for what the socket cannot do: an automation, a script or a scene saved, a template worked out.
	conn *homeassistantws.Conn
	ha   *homeassistantclient.Client
	web  *homeassistantwebclient.Client
	opts Options
	// tools holds every tool queued, made when the first is (see queued)
	tools *mcpregistry.Registry
	// errorLog is where a handler's panic is logged; nil is the process's log
	errorLog func(format string, args ...any)
	// icons is the list of icons Home Assistant offers, read the first time icon_suggest is called, under iconsOnce
	icons     []icon
	iconsOnce sync.Mutex

	// zone is where the answers tell their times, from the options; nil for the home's own, which homesZone keeps once read, under homesZoneLock
	zone          *time.Location
	homesZone     *time.Location
	homesZoneLock sync.Mutex
}

// secretArguments are argument names, at any depth, whose values are blanked where a call is shown or written down.
var secretArguments = []string{"code", "pin", "passcode", "otp", "pass", "pwd", "key", "psk", "noise_psk", "pre_shared_key", "preshared_key", "network_key", "encryption_key", "auth_key", "access_key", "master_key"}

// undoneDeletes are the deletes that keep what they remove in a file with --undo, which undo takes to put it back.
var undoneDeletes = []string{
	"automation_delete", "script_delete", "scene_delete", "dashboard_delete", "dashboard_card_remove", "helper_delete", "area_delete", "floor_delete",
	"label_delete", "zone_delete", "category_delete", "calendar_event_delete", "todo_item_remove",
}

// hints are toolHints, and with --undo the deletes undo can put back say so to the person asked whether to run one (--ask).
func (r *registry) hints() map[string]mcpregistry.Hints {
	if !r.opts.Undo {
		return toolHints
	}

	hints := maps.Clone(toolHints)
	for _, tool := range undoneDeletes {
		h := hints[tool]
		h.Risk = "It deletes, and undo can put it back."
		hints[tool] = h
	}

	return hints
}

// toolHints are what a write tool tells a client about itself beyond its kind: additive when it only ever adds, idempotent when calling it
// again with the same arguments changes nothing more. Every write tool has an entry (TestEveryWriteToolIsHinted). A risk is what the person is
// told is at stake with --ask, where the words for the tool's kind would mislead.
var toolHints = map[string]mcpregistry.Hints{
	// replaces what is saved, and makes a new one each time it is not told which
	"automation_save":   {},
	"automation_update": {Idempotent: true},
	"script_save":       {},
	"scene_save":        {},
	// replaces a blueprint only when told to, and saves another each time it is given a new path
	"blueprint_import": {},
	// its actions really run, and do whatever they do
	"automation_run": {Risk: "Its actions run now."},
	"script_run":     {Risk: "Its actions run now."},
	// sets each entity to what the scene says, which a second time changes nothing more
	"scene_apply": {Idempotent: true},
	// set what they are given, which a second time changes nothing more
	"device_update":   {Idempotent: true},
	"entity_update":   {Idempotent: true},
	"area_update":     {Idempotent: true},
	"floor_update":    {Idempotent: true},
	"label_update":    {Idempotent: true},
	"zone_update":     {Idempotent: true},
	"category_update": {Idempotent: true},
	// make one more each time, or refuse a name already taken, and so only ever add
	"area_create":     {Additive: true},
	"floor_create":    {Additive: true},
	"label_create":    {Additive: true},
	"zone_create":     {Additive: true},
	"category_create": {Additive: true},
	// start or move a setup along a step, which a second time starts another or answers the next step
	"integration_add":     {},
	"integration_flow":    {},
	"integration_options": {},
	"integration_update":  {Idempotent: true},
	"integration_reload":  {Idempotent: true, Risk: "The integration stops for a moment."},
	"integration_ignore":  {Idempotent: true},
	// makes one more each time, only adding; sets what it is given, which a second time changes nothing more
	"helper_create": {Additive: true},
	"helper_update": {Idempotent: true},
	// make a dashboard or add a card each time, or refuse a url already taken; a save adds a view each time it is told to, and a move a second
	// time moves whatever is then at the place named
	"dashboard_create":    {Additive: true},
	"dashboard_save":      {},
	"dashboard_card_add":  {Additive: true},
	"dashboard_card_move": {},
	// set what they are given, which a second time changes nothing more
	"dashboard_update":      {Idempotent: true},
	"dashboard_card_update": {Idempotent: true},
	// installs one, or refuses one installed already; a restart stops it for a while each time
	"app_install": {},
	"app_restart": {Risk: "The app stops until it comes back."},
	// sets what it is given, which a second time changes nothing more; a restart restarts again
	"machine_update":  {Idempotent: true},
	"machine_restart": {Risk: "The machine stops until it comes back."},
	// set what they are given, or leave one as asked, which a second time changes nothing more
	"app_update": {Idempotent: true},
	"app_start":  {Idempotent: true},
	"app_stop":   {Idempotent: true, Risk: "The app stops until it is started again."},
	// adds one more item or event each time, and a move a second time moves whatever is then at the place named
	"todo_item_add":         {Additive: true},
	"todo_item_move":        {},
	"calendar_event_create": {Additive: true},
	// set what they are given, which a second time changes nothing more
	"todo_item_update":      {Idempotent: true},
	"calendar_event_update": {Idempotent: true},
	// relabels or converts to the unit given, which a second time changes nothing more; an adjustment adds again each time
	"statistic_update": {},
	// writes the hours given, which a second time changes nothing more
	"statistic_import": {Idempotent: true},
	// sets the lists given, which a second time changes nothing more
	"energy_update": {Idempotent: true},
	// installs the version asked for, and adds the repository named, which a second time changes nothing more
	"marketplace_install":        {Idempotent: true},
	"marketplace_repository_add": {Idempotent: true, Additive: true},
	// puts back what was, or is refused once it has
	"undo": {Idempotent: true},
	// reloading or setting the same again changes nothing more
	"server_reload": {Idempotent: true},
	"server_update": {Idempotent: true},
	"log_level":     {Idempotent: true},
	"update_skip":   {Idempotent: true},
	"repair_ignore": {Idempotent: true},
	// each stops everything for a while, or makes one more
	"server_restart": {Risk: "Home Assistant stops until it comes back."},
	"update_install": {Risk: "What it updates can stop for a while."},
	"backup_create":  {Additive: true},
	// an action does whatever it does, and many do more each time they are run
	"service_call": {},
	// lets devices join, and backs up, which only ever add
	"zigbee_permit":      {Additive: true, Risk: "Any Zigbee device nearby can join for a while."},
	"zigbee_backup":      {Additive: true},
	"zigbee_reconfigure": {Idempotent: true},
	"zigbee_update":      {Idempotent: true},
	"zigbee_bind":        {Idempotent: true},
	"zigbee_unbind":      {Idempotent: true},
	// replaces text that is there, which a second time is not; a whole file given again changes nothing more, but a part is not told apart
	"file_update": {},
	// a restore is a delete, as it replaces what is there, and the words for a delete would mislead
	"backup_restore": {Risk: "It replaces the whole setup with the backup's."},
}

// queued is every tool queued so far, in go-kt's registry, which is made when the first tool is.
func (r *registry) queued() *mcpregistry.Registry {
	if r.tools == nil {
		r.tools = mcpregistry.New(mcpregistry.Config{
			Toolsets:       Toolsets,
			Essential:      EssentialTools,
			Hints:          r.hints(),
			LogError:       r.errorLog,
			CleanAnswers:   answerLength,
			LeaveAsIs:      handles,
			BlankAddresses: serverSaid,
			// most of what an idle server holds is its tools' schemas, so each is built when first called; the server is made with
			// server.FixedTools, and TestCheckSchemas builds them all
			SchemasOnFirstCall: true,
			// every tool that changes something takes dry_run, and one given it changes nothing, so with --ask it is run without asking;
			// TestEveryChangeTakesDryRun keeps it so
			DryRun: "dry_run",
			// a setup's answers, an app's options and an action's data hold these under names that do not read as a credential: an alarm's or
			// a lock's code, a PIN, and keys such as a Zigbee network's or an ESPHome device's
			SecretArguments: secretArguments,
		})
	}

	return r.tools
}

// add queues a typed tool. go-kt's registry sets its annotations from its kind and hints, turns a panic into an error, and sends an empty
// list as [] rather than null, which a client would read as "not fetched".
func add[In, Out any](r *registry, kind mcpregistry.Kind, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	if kind != readTool && r.opts.Undo {
		h = undoing(r, t.Name, h)
	}
	mcpregistry.Add(r.queued(), kind, t, h)
}

// undoing has a tool keep what it changes, and answer the undo files written of it.
func undoing[In, Out any](r *registry, tool string, h mcp.ToolHandlerFor[In, Out]) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		k := &keptCall{}
		res, out, err := h(context.WithValue(ctx, keptCallKey{}, k), req, in)

		files, fileErr := r.undoFiles(ctx, k, tool)
		if u, ok := any(&out).(interface{ setUndo(files []string) }); ok {
			u.setUndo(files)
		}

		return res, out, errors.Join(err, fileErr)
	}
}

// queueTools queues every tool there is; which of them a session gets is decided after.
func queueTools(r *registry) {
	registerServerTools(r)
	registerUndoTools(r)
	registerIntegrationTools(r)
	registerDeviceTools(r)
	registerEntityTools(r)
	registerUseTools(r)
	registerAreaTools(r)
	registerDiagnoseTools(r)
	registerAudits(r)
	registerAutomationTools(r)
	registerScriptTools(r)
	registerSceneTools(r)
	registerBlueprintTools(r)
	registerDebugTools(r)
	registerDeviceWriteTools(r)
	registerEntityWriteTools(r)
	registerAreaWriteTools(r)
	registerFloorTools(r)
	registerLabelTools(r)
	registerZoneTools(r)
	registerCategoryTools(r)
	registerIntegrationWriteTools(r)
	registerDiagnosticsTools(r)
	registerHelperTools(r)
	registerDashboardTools(r)
	registerTodoTools(r)
	registerCalendarTools(r)
	registerStatisticTools(r)
	registerMarketplaceTools(r)
	registerEnergyTools(r)
	registerESPHomeTools(r)
	registerZigbeeTools(r)
	registerZigbeeChanges(r)
	registerAppTools(r)
	registerMachineTools(r)
	registerSystemTools(r)
	registerFileTools(r)
	registerUpkeepTools(r)
	registerBackupTools(r)
	registerActionTools(r)
}

// check refuses options that contradict each other.
func (o *Options) check() error {
	if o.Ask && !o.EnableWrite {
		return errors.New("--ask needs --enable-write (HOME_ASSISTANT_ENABLE_WRITE=true) beside it: it asks before each change that loads, and with none there is nothing to ask about")
	}
	if o.Undo && !o.EnableWrite {
		return errors.New("--undo needs --enable-write (HOME_ASSISTANT_ENABLE_WRITE=true) beside it: with nothing changed there is nothing to undo")
	}
	if o.EnableDelete && !o.EnableWrite {
		return errors.New("--enable-delete needs --enable-write (HOME_ASSISTANT_ENABLE_WRITE=true) beside it: a delete is a change, and no change is made without that")
	}
	if _, err := o.zone(); err != nil {
		return err
	}

	return nil
}

// zone is the time zone the options name, or nil for the home's own.
func (o *Options) zone() (*time.Location, error) {
	if o.TimeZone == "" {
		return nil, nil //nolint:nilnil // no zone named is no error: the home's own is used
	}

	zone, err := time.LoadLocation(o.TimeZone)
	if err != nil {
		return nil, fmt.Errorf("--time-zone %q is no time zone: give one as America/Vancouver, or UTC", o.TimeZone)
	}

	return zone, nil
}

// askedByName are the tools all does not bring, each with the set and the family that bring it when named: an action does to the home what a
// person would, unlocking a door as readily as turning on a light, and a restore puts an older home back over the one there is.
var askedByName = map[string][2]string{"service_call": {actionsSet, "service"}, "backup_restore": {backupsSet, "backup"}}

// askedFor reports whether a tool all leaves out was asked for by name: its set or family among the toolsets, or itself among the tools allowed.
func (o *Options) askedFor(tool string) bool {
	named := askedByName[tool]
	for _, sets := range o.Toolsets {
		for set := range strings.SplitSeq(sets, ",") {
			if set = strings.TrimSpace(set); set == named[0] || set == named[1] {
				return true
			}
		}
	}
	for _, allowed := range o.Allow {
		for one := range strings.SplitSeq(allowed, ",") {
			// a name, or a pattern with one "*" at either end
			if matched, _ := path.Match(strings.TrimSpace(one), tool); matched {
				return true
			}
		}
	}

	return false
}

// selection is the options in go-kt's registry's terms, with the tools all does not bring left out unless they were asked for by name.
func (o *Options) selection() mcpregistry.Selection {
	deny := slices.Clone(o.Deny)
	for _, tool := range slices.Sorted(maps.Keys(askedByName)) {
		if !o.askedFor(tool) {
			deny = append(deny, tool)
		}
	}

	return mcpregistry.Selection{EnableWrite: o.EnableWrite, EnableDelete: o.EnableDelete, Toolsets: o.Toolsets, Allow: o.Allow, Deny: deny, Ask: o.Ask}
}

// RegisterAll adds every tool the options permit to the MCP server and returns the names registered, the tools calling Home Assistant over
// conn and, for what the socket cannot do, its web API over web. A toolset or pattern that names no tool is refused, so a typo cannot quietly
// hide one. Home Assistant is not called: one that is down is something the tools report.
func RegisterAll(server *mcp.Server, conn *homeassistantws.Conn, web *homeassistantwebclient.Client, opts Options) ([]string, error) {
	if err := opts.check(); err != nil {
		return nil, err
	}

	ha, err := homeassistantclient.New(conn)
	if err != nil {
		return nil, err
	}
	zone, err := opts.zone()
	if err != nil {
		return nil, err
	}
	r := &registry{conn: conn, ha: ha, web: web, opts: opts, zone: zone}
	queueTools(r)

	return r.queued().Register(server, opts.selection())
}

// ToolInfo describes a tool the options would register.
type ToolInfo = mcpregistry.Info

// described is every tool queued with no Home Assistant behind it, for the answers that need none.
func described(opts Options) *mcpregistry.Registry {
	r := &registry{opts: opts}
	queueTools(r)

	return r.queued()
}

// Describe lists the tools the options would register, for `home-assistant-mcp tools`. It needs no Home Assistant.
func Describe(opts Options) ([]ToolInfo, error) {
	if err := opts.check(); err != nil {
		return nil, err
	}

	return described(opts).Describe(opts.selection())
}

// ToolsetNames lists the curated toolsets, for help output.
func ToolsetNames() []string {
	return mcpregistry.New(mcpregistry.Config{Toolsets: Toolsets}).ToolsetNames()
}

// FamilyNames lists the resource prefixes --toolsets takes, for help output.
func FamilyNames() []string {
	return described(Options{}).FamilyNames()
}
