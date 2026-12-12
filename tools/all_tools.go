// Package tools defines the MCP tools home-assistant-mcp serves, split by what they act on (server.go, devices.go, ...). Tools are named
// resource first (server_*, device_*, entity_*, audit_*) so they group by what they act on.
//
// Every tool is registered through add with a kind: read tools never change what Home Assistant holds, write tools do and are only
// registered with --enable-write, and delete tools remove what cannot be put back and are only registered with --enable-delete as well. A
// session reads until it is told it may do more. --toolsets picks the groups a session needs, and --allow-tools and --deny-tools narrow them.
package tools

import (
	"errors"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Options controls which tools are registered.
type Options struct {
	// EnableWrite registers the tools that change something. Off unless the operator opts in: with nothing said, a session can only read.
	EnableWrite bool
	// EnableDelete registers the tools that delete. A delete is a change, so it needs EnableWrite too, and is refused without it.
	EnableDelete bool
	// Toolsets, when set, limits registration to the named groups (see Toolsets). Core is always included.
	Toolsets []string
	// Allow asks for tools by name: exact names, a pattern with one "*" at either end (device_*, *_list), or the essential preset. Beside
	// Toolsets it adds to them; on its own it is only the tools it names. It lets nothing past EnableWrite or EnableDelete.
	Allow []string
	// Deny takes matching tools out of whatever Toolsets and Allow asked for.
	Deny []string
}

// Toolsets group the tools by the job someone is doing, so a client loads the part it needs and not all of them: every tool's definition is
// spent from a client's context before anyone asks a question. Every tool belongs to exactly one set (TestEveryToolIsInExactlyOneToolset
// proves it), and core comes along with whatever else is asked for.
var Toolsets = map[string][]string{
	// enough to know which Home Assistant this is, find what it holds, and read what it says is wrong with itself: the base every other set
	// assumes
	mcpregistry.Core: {
		"server_info", "integration_list", "device_list", "device_get", "entity_list", "entity_get", "area_list", "repair_list", "log_list",
	},
	// find what is wrong: each audit only reports, and changes nothing
	"audit": {
		"audit_all", "audit_integrations", "audit_repairs", "audit_entities", "audit_devices", "audit_batteries", "audit_updates", "audit_automations", "audit_backups", "audit_names",
	},
}

// ToolsetOrder is the order a listing shows the sets in: the base first.
var ToolsetOrder = []string{mcpregistry.Core, "audit"}

// EssentialTools is the preset --allow-tools essential asks for: enough to know which Home Assistant this is and find a device or an entity.
var EssentialTools = []string{
	"server_info", "device_list", "entity_list", "entity_get",
}

// The kinds a tool is added with, in go-kt's registry's terms.
const (
	readTool = mcpregistry.Read
)

// registry is this application's tools and what they share. Which of them a session gets, and what each tells a client about itself, is
// go-kt's registry's work.
type registry struct {
	// conn is the connection to the one Home Assistant this process works on, and ha the generated client, which calls through it
	conn *homeassistantws.Conn
	ha   *homeassistantclient.Client
	opts Options
	// tools holds every tool queued, made when the first is (see queued)
	tools *mcpregistry.Registry
	// errorLog is where a handler's panic is logged; nil is the process's log
	errorLog func(format string, args ...any)
}

// toolHints are what a write tool tells a client about itself beyond its kind: additive when it only ever adds, idempotent when calling it
// again with the same arguments changes nothing more. Every write tool has an entry (TestEveryWriteToolIsHinted).
var toolHints = map[string]mcpregistry.Hints{}

// queued is every tool queued so far, in go-kt's registry, which is made when the first tool is.
func (r *registry) queued() *mcpregistry.Registry {
	if r.tools == nil {
		r.tools = mcpregistry.New(mcpregistry.Config{
			Toolsets:       Toolsets,
			Essential:      EssentialTools,
			Hints:          toolHints,
			LogError:       r.errorLog,
			CleanAnswers:   answerLength,
			LeaveAsIs:      handles,
			BlankAddresses: serverSaid,
		})
	}

	return r.tools
}

// add queues a typed tool. go-kt's registry sets its annotations from its kind and hints, turns a panic into an error, and sends an empty
// list as [] rather than null, which a client would read as "not fetched".
func add[In, Out any](r *registry, kind mcpregistry.Kind, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	mcpregistry.Add(r.queued(), kind, t, h)
}

// queueTools queues every tool there is; which of them a session gets is decided after.
func queueTools(r *registry) {
	registerServerTools(r)
	registerIntegrationTools(r)
	registerDeviceTools(r)
	registerEntityTools(r)
	registerAreaTools(r)
	registerDiagnoseTools(r)
	registerAudits(r)
}

// check refuses options that contradict each other.
func (o *Options) check() error {
	if o.EnableDelete && !o.EnableWrite {
		return errors.New("--enable-delete needs --enable-write (HOME_ASSISTANT_ENABLE_WRITE=true) beside it: a delete is a change, and no change is made without that")
	}

	return nil
}

// selection is the options in go-kt's registry's terms.
func (o *Options) selection() mcpregistry.Selection {
	return mcpregistry.Selection{ReadOnly: !o.EnableWrite, EnableDelete: o.EnableDelete, Toolsets: o.Toolsets, Allow: o.Allow, Deny: o.Deny}
}

// RegisterAll adds every tool the options permit to the MCP server and returns the names registered. A toolset or pattern that names no
// tool is refused, so a typo cannot quietly hide one. Home Assistant is not called: one that is down is something the tools report.
func RegisterAll(server *mcp.Server, conn *homeassistantws.Conn, opts Options) ([]string, error) {
	if err := opts.check(); err != nil {
		return nil, err
	}

	ha, err := homeassistantclient.New(conn)
	if err != nil {
		return nil, err
	}
	r := &registry{conn: conn, ha: ha, opts: opts}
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
