package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The apps the Supervisor runs beside Home Assistant on Home Assistant OS, called add-ons until 2026: listed, installed from the store, read
// with their log, set up, started, stopped and removed, as Settings > Apps does. A newer version is installed with update_install.

const (
	// appWait is how long an install is given: the Supervisor downloads the app first, which on a slow line takes minutes
	appWait = 10 * time.Minute
	// appRunWait is how long a start, stop, restart or removal is given
	appRunWait = 2 * time.Minute
	// appLogLines is how much of an app's log app_get answers unless asked for more or less
	appLogLines = 30
)

// errNoSupervisor is an app tool used on a Home Assistant that runs on its own, as in a container.
var errNoSupervisor = errors.New("this Home Assistant has no Supervisor, so it runs no apps: they come with Home Assistant OS")

// colours are the codes that colour a log in a terminal, which are noise anywhere else.
var colours = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// supervisor calls the Supervisor through Home Assistant and decodes its answer into out, unless out is nil. wait is how long the Supervisor
// is given to answer. A refusal is the Supervisor's own words.
func (r *registry) supervisor(ctx context.Context, method, endpoint string, data map[string]any, wait time.Duration, out any) error {
	ctx, cancel := context.WithTimeout(ctx, wait+10*time.Second)
	defer cancel()

	got, err := r.ha.Supervisor.Api(ctx, homeassistant.SupervisorApiFields{Endpoint: endpoint, Method: method, Data: data, Timeout: client.NullableOf(wait.Seconds())})
	if refused := client.CallErrorOf(err); refused != nil {
		if refused.ErrName == "unknown_command" {
			return errNoSupervisor
		}

		return errors.New(cmp.Or(refused.Message, refused.Error()))
	}
	if err != nil || out == nil {
		return err
	}

	return json.Unmarshal(got.Answer, out)
}

// supervisorJob is something the Supervisor is doing, with what it set off.
type supervisorJob struct {
	Name     string          `json:"name"`
	Done     bool            `json:"done"`
	Children []supervisorJob `json:"child_jobs"`
}

// onHomeAssistant is the first job not yet done that works on Home Assistant itself, such as restarting it, or "".
func onHomeAssistant(jobs []supervisorJob) string {
	for _, j := range jobs {
		if !j.Done && strings.HasPrefix(j.Name, "home_assistant_core") {
			return j.Name
		}
		if inner := onHomeAssistant(j.Children); inner != "" {
			return inner
		}
	}

	return ""
}

// settled waits until the Supervisor has finished what it was doing to Home Assistant: it keeps a restart open a few seconds after Home
// Assistant answers again, and turns a restore away until then. A Home Assistant with no Supervisor has nothing to wait for.
func (r *registry) settled(ctx context.Context, wait time.Duration) error {
	start := time.Now()
	for {
		var info struct {
			Jobs []supervisorJob `json:"jobs"`
		}
		err := r.supervisor(ctx, "get", "/jobs/info", nil, appRunWait, &info)
		if errors.Is(err, errNoSupervisor) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("asking the Supervisor what it is doing: %w", err)
		}

		busy := onHomeAssistant(info.Jobs)
		if busy == "" {
			return nil
		}
		if time.Since(start) > wait {
			return fmt.Errorf("the Supervisor is still busy with Home Assistant (%s) after %s: try again once it is done", busy, wait.Round(time.Second))
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// appInfo is an app as the Supervisor describes it, in its lists or on its own.
type appInfo struct {
	Slug               string            `json:"slug"`
	Name               string            `json:"name"`
	Description        string            `json:"description"`
	Repository         string            `json:"repository"`
	Version            string            `json:"version"`
	VersionLatest      string            `json:"version_latest"`
	UpdateAvailable    bool              `json:"update_available"`
	Installed          bool              `json:"installed"`
	Available          bool              `json:"available"`
	State              string            `json:"state"`
	Boot               string            `json:"boot"`
	AutoUpdate         bool              `json:"auto_update"`
	Watchdog           bool              `json:"watchdog"`
	Ingress            bool              `json:"ingress"`
	URL                string            `json:"url"`
	Options            map[string]any    `json:"options"`
	Schema             any               `json:"schema"`
	Network            map[string]any    `json:"network"`
	NetworkDescription map[string]string `json:"network_description"`
}

func appSlug(a *appInfo) string { return a.Slug }
func appName(a *appInfo) string { return a.Name }

// installed reports whether the app is installed: the Supervisor's own list says so by giving a version, its store by a flag.
func (a *appInfo) installed() bool { return a.Installed || a.Version != "" }

// said is the app as a change names it: Mosquitto broker (core_mosquitto).
func (a *appInfo) said() string { return fmt.Sprintf("%s (%s)", a.Name, a.Slug) }

// apps is every app installed and every app the store offers, the installed ones as the Supervisor's own list has them.
func (r *registry) apps(ctx context.Context) ([]appInfo, error) {
	var installed, store struct {
		Addons []appInfo `json:"addons"`
	}
	if err := r.supervisor(ctx, "get", "/addons", nil, appRunWait, &installed); err != nil {
		return nil, fmt.Errorf("reading the apps: %w", err)
	}
	if err := r.supervisor(ctx, "get", "/store/addons", nil, appRunWait, &store); err != nil {
		return nil, fmt.Errorf("reading the store: %w", err)
	}

	all := installed.Addons
	for i := range all {
		all[i].Installed = true
	}
	for _, a := range store.Addons {
		if !slices.ContainsFunc(all, func(b appInfo) bool { return b.Slug == a.Slug }) {
			all = append(all, a)
		}
	}
	slices.SortFunc(all, func(a, b appInfo) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Slug, b.Slug))
	})

	return all, nil
}

// app is the app asked for, by its slug or name, as the Supervisor describes it on its own.
func (r *registry) app(ctx context.Context, asked string) (*appInfo, error) {
	all, err := r.apps(ctx)
	if err != nil {
		return nil, err
	}
	found, err := pick("app", "app_list", all, asked, appSlug, appName)
	if err != nil {
		return nil, err
	}

	return r.readApp(ctx, found.Slug)
}

// readApp is one app as the Supervisor describes it on its own: an installed one with its settings, one in the store with what it would
// start with.
func (r *registry) readApp(ctx context.Context, slug string) (*appInfo, error) {
	var a appInfo
	if err := r.supervisor(ctx, "get", "/addons/"+slug+"/info", nil, appRunWait, &a); err != nil {
		return nil, fmt.Errorf("reading the app %s: %w", slug, err)
	}

	return &a, nil
}

// appRow is an app as the app tools list it.
type appRow struct {
	App         string `json:"app"                   jsonschema:"its slug, which the other app tools take"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Installed   bool   `json:"installed"`
	Version     string `json:"version,omitempty"     jsonschema:"the version installed"`
	Latest      string `json:"latest,omitempty"      jsonschema:"the newest version out"`
	Update      bool   `json:"update,omitempty"      jsonschema:"a newer version is out, which update_install installs"`
	State       string `json:"state,omitempty"       jsonschema:"for one installed: started, stopped, startup or error"`
	Repository  string `json:"repository,omitempty"  jsonschema:"the store it comes from: core is Home Assistant's own, local this machine's own folder"`
	Unavailable bool   `json:"unavailable,omitempty" jsonschema:"it cannot be installed here: it is made for another kind of machine or a newer Home Assistant"`
}

func appRowOf(a *appInfo) appRow {
	row := appRow{App: a.Slug, Name: a.Name, Description: a.Description, Installed: a.installed(), Version: a.Version, Latest: a.VersionLatest, Update: a.UpdateAvailable, Repository: a.Repository, Unavailable: !a.Available}
	if row.Installed {
		row.State = a.State
	}

	return row
}

// appPort is one of an app's ports, as the app tools answer it.
type appPort struct {
	Port  string `json:"port"            jsonschema:"the port in the app, as 8080/tcp, which app_update takes"`
	On    int    `json:"on,omitempty"    jsonschema:"the machine's port it is reached on; absent when it is turned off"`
	About string `json:"about,omitempty"`
}

// appOut is one app as app_get and the app tools that change one answer it.
type appOut struct {
	appRow
	Boot       string           `json:"boot,omitempty"           jsonschema:"auto, started when the machine starts, or manual"`
	AutoUpdate bool             `json:"auto_update"              jsonschema:"new versions are installed by themselves"`
	Watchdog   bool             `json:"watchdog"                 jsonschema:"it is started again when it stops by itself"`
	Options    map[string]any   `json:"options"                  jsonschema:"its settings, which app_update changes"`
	Settings   []map[string]any `json:"settings,omitempty"       jsonschema:"the settings it takes: each one's name, type and whether it must be given"`
	Ports      []appPort        `json:"ports,omitempty"`
	Page       bool             `json:"page,omitempty"           jsonschema:"it has a page of its own that opens inside Home Assistant"`
	Docs       string           `json:"docs,omitempty"           jsonschema:"where its maker describes it"`
	CPU        *float64         `json:"cpu_percent,omitempty"    jsonschema:"for one started, the share of the processor it uses"`
	Memory     *float64         `json:"memory_percent,omitempty" jsonschema:"for one started, the share of memory it uses"`
	Log        []string         `json:"log,omitempty"            jsonschema:"for one installed, the last lines of its log, oldest first"`
}

// appOutOf is the app as it is answered, without what is read apart from it: its use of the machine and its log.
func appOutOf(a *appInfo) appOut {
	out := appOut{appRow: appRowOf(a), AutoUpdate: a.AutoUpdate, Watchdog: a.Watchdog, Options: a.Options, Page: a.Ingress, Docs: a.URL}
	if out.Options == nil {
		out.Options = map[string]any{}
	}
	if out.Installed {
		out.Boot = a.Boot
	}
	for _, field := range anyList(a.Schema) {
		if f := anyRecord(field); f != nil {
			out.Settings = append(out.Settings, f)
		}
	}
	for _, port := range slices.Sorted(maps.Keys(a.Network)) {
		row := appPort{Port: port, About: a.NetworkDescription[port]}
		if on, ok := a.Network[port].(float64); ok {
			row.On = int(on)
		}
		out.Ports = append(out.Ports, row)
	}

	return out
}

// appNow is the app read back from the Supervisor as the app tools answer it, without its log.
func (r *registry) appNow(ctx context.Context, slug string) (appOut, error) {
	a, err := r.readApp(ctx, slug)
	if err != nil {
		return appOut{}, err
	}

	return appOutOf(a), nil
}

// appLog is the last lines of an installed app's log, oldest first.
func (r *registry) appLog(ctx context.Context, slug string, lines int) ([]string, error) {
	got, err := r.web.Hassio.GetHassioByPath(ctx, "addons/"+slug+"/logs")
	if err != nil {
		return nil, fmt.Errorf("reading the log of %s: %w", slug, err)
	}
	body, _ := got.Reader()
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("reading the log of %s: %w", slug, err)
	}

	all := strings.Split(strings.TrimRight(colours.ReplaceAllString(string(raw), ""), "\n"), "\n")
	if len(all) == 1 && all[0] == "" {
		return []string{}, nil
	}

	return all[max(len(all)-lines, 0):], nil
}

// appUse is how much of the machine a started app uses, as percentages.
func (r *registry) appUse(ctx context.Context, slug string) (cpu, memory float64, err error) {
	var stats struct {
		CPU    float64 `json:"cpu_percent"`
		Memory float64 `json:"memory_percent"`
	}
	if err := r.supervisor(ctx, "get", "/addons/"+slug+"/stats", nil, appRunWait, &stats); err != nil {
		return 0, 0, fmt.Errorf("reading what %s uses: %w", slug, err)
	}

	return stats.CPU, stats.Memory, nil
}

// installedApp is the app asked for, which has to be installed.
func (r *registry) installedApp(ctx context.Context, asked string) (*appInfo, error) {
	a, err := r.app(ctx, asked)
	if err != nil {
		return nil, err
	}
	if !a.installed() {
		return nil, fmt.Errorf("%s is not installed: app_install installs it", a.said())
	}

	return a, nil
}

// appChanged is what a tool that changes an app answers.
type appChanged struct {
	Changed bool     `json:"changed"           jsonschema:"something was changed; with a dry run, something would be"`
	Changes []string `json:"changes"`
	Restart bool     `json:"restart,omitempty" jsonschema:"it runs with its old settings until restarted, which app_restart does"`
	App     appOut   `json:"app"               jsonschema:"the app read back afterwards; with a dry run, as it is now"`
	undoOut
}

func registerAppTools(r *registry) {
	type listIn struct {
		Store bool   `json:"store,omitempty" jsonschema:"list what the store offers, installed or not, rather than what is installed"`
		Query string `json:"query,omitempty" jsonschema:"only apps whose name, slug or description has this"`
		mcpregistry.PageIn
	}
	type listOut struct {
		Apps []appRow `json:"apps"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "app_list",
		Description: "List the apps (add-ons) installed beside Home Assistant on Home Assistant OS, as Settings > Apps does: each one's version, whether a newer one is out and whether it is started. Or list what the store offers. Apps were called add-ons before 2026.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
		all, err := r.apps(ctx)
		if err != nil {
			return nil, listOut{}, err
		}
		var rows []appRow
		for i := range all {
			if a := &all[i]; (in.Store || a.installed()) && has(in.Query, a.Name, a.Slug, a.Description) {
				rows = append(rows, appRowOf(a))
			}
		}
		out := listOut{}
		out.Apps, out.PageOut = mcpregistry.Page(rows, in.PageIn)

		return nil, out, nil
	})

	type getIn struct {
		App      string `json:"app"                 jsonschema:"the app, by its slug or name"`
		LogLines int    `json:"log_lines,omitempty" jsonschema:"lines of its log to answer, the last ones; default 30"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "app_get",
		Description: "Read one app (add-on), installed or in the store, as its page in Settings > Apps shows it: its settings and the ones it takes, its ports, whether it starts with the machine, and for one installed the end of its log and what it uses of the machine.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, appOut, error) {
		a, err := r.app(ctx, in.App)
		if err != nil {
			return nil, appOut{}, err
		}
		out := appOutOf(a)
		if a.State == "started" {
			var cpu, memory float64
			if cpu, memory, err = r.appUse(ctx, a.Slug); err != nil {
				return nil, out, err
			}
			out.CPU, out.Memory = &cpu, &memory
		}
		if out.Installed {
			if out.Log, err = r.appLog(ctx, a.Slug, cmp.Or(max(in.LogLines, 0), appLogLines)); err != nil {
				return nil, out, err
			}
		}

		return nil, out, nil
	})

	type installIn struct {
		App string `json:"app" jsonschema:"the app, by its slug or name, as app_list with store lists it"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "app_install",
		Description: "Install an app (add-on) from the store, as its Install button does, and wait up to ten minutes for it to download. It is left stopped, with the settings it comes with: app_update changes them and app_start starts it. Answers the app read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in installIn) (*mcp.CallToolResult, appChanged, error) {
		a, err := r.app(ctx, in.App)
		if err != nil {
			return nil, appChanged{}, err
		}
		out := appChanged{App: appOutOf(a)}
		switch {
		case a.installed():
			return nil, out, fmt.Errorf("%s is installed already, at %s: app_update changes its settings, and update_install installs a newer version", a.said(), a.Version)
		case !a.Available:
			return nil, out, fmt.Errorf("%s cannot be installed here: it is made for another kind of machine or a newer Home Assistant", a.said())
		}

		done := &changes{dry: in.DryRun}
		if done.did("installed %s %s", a.said(), a.VersionLatest) {
			if err := r.supervisor(ctx, "post", "/store/addons/"+a.Slug+"/install", nil, appWait, nil); err != nil {
				return nil, out, fmt.Errorf("installing %s: %w", a.said(), err)
			}
			if out.App, err = r.appNow(ctx, a.Slug); err != nil {
				return nil, out, err
			}
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})

	type updateIn struct {
		App        string         `json:"app"                   jsonschema:"the app, by its slug or name"`
		Options    map[string]any `json:"options,omitempty"     jsonschema:"settings to change, by name, as app_get lists them; the rest are kept, and one set to null goes back to how it comes"`
		Ports      map[string]any `json:"ports,omitempty"       jsonschema:"ports to move, as 8080/tcp: the machine's port to reach it on, or null to turn it off"`
		Boot       string         `json:"boot,omitempty"        jsonschema:"auto to start it when the machine starts, manual to start it only when asked"`
		AutoUpdate *bool          `json:"auto_update,omitempty" jsonschema:"install new versions by themselves"`
		Watchdog   *bool          `json:"watchdog,omitempty"    jsonschema:"start it again when it stops by itself"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "app_update",
		Description: "Change the settings of an installed app (add-on), as its Configuration and Info pages do: its options, its ports, whether it starts with the machine, installs new versions by itself and is started again when it stops. Options are checked by the app first. A started app keeps its old settings until app_restart. Answers the app read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, appChanged, error) {
		a, err := r.installedApp(ctx, in.App)
		if err != nil {
			return nil, appChanged{}, err
		}
		out := appChanged{App: appOutOf(a)}
		if in.Boot != "" && in.Boot != "auto" && in.Boot != "manual" {
			return nil, out, fmt.Errorf("boot is auto or manual, not %s", in.Boot)
		}

		done, body := &changes{dry: in.DryRun}, map[string]any{}
		if len(in.Options) > 0 {
			options := maps.Clone(a.Options)
			if options == nil {
				options = map[string]any{}
			}
			for name, value := range in.Options {
				if value == nil {
					delete(options, name)
				} else {
					options[name] = value
				}
			}
			if changed := partsChanged(a.Options, options); len(changed) > 0 {
				var checked struct {
					Valid   bool   `json:"valid"`
					Message string `json:"message"`
				}
				if err = r.supervisor(ctx, "post", "/addons/"+a.Slug+"/options/validate", options, appRunWait, &checked); err != nil {
					return nil, out, fmt.Errorf("checking the options of %s: %w", a.said(), err)
				}
				if !checked.Valid {
					return nil, out, fmt.Errorf("%s does not take those options: %s", a.said(), checked.Message)
				}
				done.did("changed %s of %s", plural("the option", changed), a.said())
				body["options"] = options
			}
		}

		if len(in.Ports) > 0 {
			ports, moved := maps.Clone(a.Network), []string{}
			for _, port := range slices.Sorted(maps.Keys(in.Ports)) {
				if _, ok := ports[port]; !ok {
					return nil, out, fmt.Errorf("%s has no port %s: it has %s", a.said(), port, joined(slices.Sorted(maps.Keys(a.Network))))
				}
				on, ok := in.Ports[port].(float64)
				switch {
				case in.Ports[port] == nil && ports[port] != nil:
					moved = append(moved, port+" turned off")
				case in.Ports[port] == nil:
				case !ok || on != float64(int(on)) || on < 1 || on > 65535:
					return nil, out, fmt.Errorf("the port %s is reached on a port from 1 to 65535, or turned off with null, not %v", port, in.Ports[port])
				case !reflect.DeepEqual(ports[port], on):
					moved = append(moved, fmt.Sprintf("%s to %d", port, int(on)))
				}
				ports[port] = in.Ports[port]
			}
			if len(moved) > 0 {
				done.did("moved the ports of %s: %s", a.said(), joined(moved))
				body["network"] = ports
			}
		}

		if in.Boot != "" && in.Boot != a.Boot {
			body["boot"] = in.Boot
			if in.Boot == "auto" {
				done.did("set %s to start when the machine starts", a.said())
			} else {
				done.did("set %s to start only when asked", a.said())
			}
		}
		if in.AutoUpdate != nil && *in.AutoUpdate != a.AutoUpdate {
			body["auto_update"] = *in.AutoUpdate
			if *in.AutoUpdate {
				done.did("set %s to install new versions by itself", a.said())
			} else {
				done.did("set %s to install new versions only when asked", a.said())
			}
		}
		if in.Watchdog != nil && *in.Watchdog != a.Watchdog {
			body["watchdog"] = *in.Watchdog
			if *in.Watchdog {
				done.did("set %s to be started again when it stops by itself", a.said())
			} else {
				done.did("set %s not to be started again when it stops by itself", a.said())
			}
		}

		if len(body) > 0 && !in.DryRun {
			if err := r.keep(ctx, "app", a.Slug, "app."+a.Slug); err != nil {
				return nil, out, err
			}
			if err := r.supervisor(ctx, "post", "/addons/"+a.Slug+"/options", body, appRunWait, nil); err != nil {
				return nil, out, fmt.Errorf("changing %s: %w", a.said(), err)
			}
			if out.App, err = r.appNow(ctx, a.Slug); err != nil {
				return nil, out, err
			}
		}
		_, options := body["options"]
		_, network := body["network"]
		out.Changed, out.Changes, out.Restart = len(done.said) > 0, done.list(), (options || network) && a.State == "started"

		return nil, out, nil
	})

	type runIn struct {
		App string `json:"app" jsonschema:"the app, by its slug or name"`
		dryRunIn
	}
	// run is a start, a stop or a restart: what it is, whether the app is already as it would leave it, what to say, and what to say when it
	// cannot be done
	type run struct {
		name, endpoint, description, did, doing string
		done                                    func(a *appInfo) bool
		refuse                                  func(a *appInfo) error
	}
	for _, it := range []run{
		{
			name: "app_start", endpoint: "start", did: "started %s", doing: "starting",
			description: "Start an installed app (add-on), as its Start button does, and wait for it to be running. Does nothing to one started already.",
			done:        func(a *appInfo) bool { return a.State == "started" },
		},
		{
			name: "app_stop", endpoint: "stop", did: "stopped %s", doing: "stopping",
			description: "Stop an installed app (add-on), as its Stop button does. Does nothing to one stopped already.",
			done:        func(a *appInfo) bool { return a.State != "started" && a.State != "startup" },
		},
		{
			name: "app_restart", endpoint: "restart", did: "restarted %s", doing: "restarting",
			description: "Restart a started app (add-on), as its Restart button does, so it runs with settings changed since it started.",
			refuse: func(a *appInfo) error {
				if a.State != "started" {
					return fmt.Errorf("%s is %s, not started: app_start starts it", a.said(), stateSaid(a.State))
				}

				return nil
			},
		},
	} {
		add(r, writeTool, &mcp.Tool{Name: it.name, Description: it.description + " Answers the app read back."}, func(ctx context.Context, _ *mcp.CallToolRequest, in runIn) (*mcp.CallToolResult, appChanged, error) {
			a, err := r.installedApp(ctx, in.App)
			if err != nil {
				return nil, appChanged{}, err
			}
			out := appChanged{App: appOutOf(a), Changes: []string{}}
			if it.refuse != nil {
				if err := it.refuse(a); err != nil {
					return nil, out, err
				}
			}
			if it.done != nil && it.done(a) {
				return nil, out, nil
			}

			done := &changes{dry: in.DryRun}
			if done.did(it.did, a.said()) {
				if err := r.supervisor(ctx, "post", "/addons/"+a.Slug+"/"+it.endpoint, nil, appRunWait, nil); err != nil {
					return nil, out, fmt.Errorf("%s %s: %w", it.doing, a.said(), err)
				}
				if out.App, err = r.appNow(ctx, a.Slug); err != nil {
					return nil, out, err
				}
				if it.endpoint != "stop" && out.App.State != "started" {
					return nil, out, fmt.Errorf("%s did not stay started: it is %s, and app_get shows its log", a.said(), stateSaid(out.App.State))
				}
			}
			out.Changed, out.Changes = true, done.list()

			return nil, out, nil
		})
	}

	type uninstallIn struct {
		Apps        []string `json:"apps"                   jsonschema:"the apps to remove, by slug or name"`
		RemoveFiles bool     `json:"remove_files,omitempty" jsonschema:"also remove the files each keeps in the addon_configs folder, as the app's uninstall asks to"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "app_uninstall",
		Description: "Uninstall apps (add-ons), as their Uninstall button does, with what each keeps inside itself, and with remove_files its files in the addon_configs folder too.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in uninstallIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		all, err := r.apps(ctx)
		if err != nil {
			return nil, out, err
		}
		gone, err := picks("app", "app_list", all, in.Apps, appSlug, appName)
		if err != nil {
			return nil, out, err
		}
		for _, a := range gone {
			if !a.installed() {
				return nil, out, fmt.Errorf("%s is not installed", a.said())
			}
		}

		done := &changes{dry: in.DryRun}
		for _, a := range gone {
			said := "uninstalled %s"
			if in.RemoveFiles {
				said += " and removed its files"
			}
			if done.did(said, a.said()) {
				if err := r.supervisor(ctx, "post", "/addons/"+a.Slug+"/uninstall", map[string]any{"remove_config": in.RemoveFiles}, appRunWait, nil); err != nil {
					return nil, out, fmt.Errorf("uninstalling %s: %w", a.said(), err)
				}
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}

// stateSaid is what the Supervisor says an app is doing, in words: started, stopped, starting, stopped with an error.
func stateSaid(state string) string {
	switch state {
	case "startup":
		return "starting"
	case "error":
		return "stopped with an error"
	default:
		return state
	}
}

// plural names one thing or several: "the option greeting", "the options greeting and loud".
func plural(what string, names []string) string {
	if len(names) == 1 {
		return what + " " + names[0]
	}

	return what + "s " + joined(names)
}
