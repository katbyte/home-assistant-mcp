package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// entryOut is one setup of an integration as the integration tools answer it.
type entryOut struct {
	EntryID     homeassistant.ConfigEntryID `json:"entry_id"              jsonschema:"what this one setup is known by"`
	Domain      string                      `json:"domain"                jsonschema:"the integration"`
	Title       string                      `json:"title"`
	State       string                      `json:"state"                 jsonschema:"loaded when it works; setup_error, setup_retry or migration_error when it does not; not_loaded when disabled or not started"`
	Reason      string                      `json:"reason,omitempty"      jsonschema:"why it is not loaded, in Home Assistant's words"`
	Source      string                      `json:"source"                jsonschema:"how it came to be set up: user, a discovery such as zeroconf or mqtt, or ignore for something found and ignored"`
	DisabledBy  string                      `json:"disabled_by,omitempty" jsonschema:"who disabled it, when it is"`
	NewEntities bool                        `json:"new_entities"          jsonschema:"entities it finds from now on are added enabled"`
	Polling     bool                        `json:"polling"               jsonschema:"it asks its devices for changes on its own, for an integration that has to"`
	Options     bool                        `json:"options"               jsonschema:"it has options to change"`
	Reconfigure bool                        `json:"reconfigure"           jsonschema:"what it was set up with can be changed"`
}

func entryOf(e *homeassistant.ConfigEntry) entryOut {
	return entryOut{
		EntryID: e.EntryId, Domain: e.Domain, Title: e.Title, State: string(e.State), Reason: reasonOf(e), Source: e.Source, DisabledBy: e.DisabledBy,
		NewEntities: !e.PrefDisableNewEntities, Polling: !e.PrefDisablePolling, Options: e.SupportsOptions, Reconfigure: e.SupportsReconfigure,
	}
}

// setups is every setup of every integration.
func (r *registry) setups(ctx context.Context) ([]homeassistant.ConfigEntry, error) {
	got, err := r.ha.ConfigEntries.Get(ctx, homeassistant.ConfigEntriesGetFields{})
	if err != nil {
		return nil, fmt.Errorf("reading the integrations: %w", err)
	}

	return got.Answer, nil
}

// setup is one setup, read as it is now.
func (r *registry) setup(ctx context.Context, id homeassistant.ConfigEntryID) (*homeassistant.ConfigEntry, error) {
	got, err := r.ha.ConfigEntries.GetSingle(ctx, homeassistant.ConfigEntriesGetSingleFields{EntryId: id})
	if err != nil {
		return nil, fmt.Errorf("reading the setup %s: %w", id, err)
	}
	if got.Answer == nil || got.Answer.ConfigEntry == nil {
		return nil, fmt.Errorf("no answer came of reading the setup %s", id)
	}

	return got.Answer.ConfigEntry, nil
}

// setupAsked is the setup asked for by its entry_id, its title, or its domain when that integration is set up once.
func setupAsked(entries []homeassistant.ConfigEntry, asked string) (*homeassistant.ConfigEntry, error) {
	var titled, of []*homeassistant.ConfigEntry
	for i := range entries {
		e := &entries[i]
		switch {
		case string(e.EntryId) == asked:
			return e, nil
		case strings.EqualFold(e.Title, asked):
			titled = append(titled, e)
		case strings.EqualFold(e.Domain, asked):
			of = append(of, e)
		}
	}

	found := titled
	if len(found) == 0 {
		found = of
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no integration is set up with the entry_id, title or domain %q: integration_list lists them", asked)
	case 1:
		return found[0], nil
	}
	named := make([]string, 0, len(found))
	for _, e := range found {
		named = append(named, fmt.Sprintf("%s (%s)", setupTitle(e), e.EntryId))
	}

	return nil, fmt.Errorf("%d setups go by %q: ask for one by its entry_id, %s", len(found), asked, strings.Join(named, " or "))
}

// setupsAsked is each setup asked for, once, in the order asked.
func setupsAsked(entries []homeassistant.ConfigEntry, asked []string) ([]*homeassistant.ConfigEntry, error) {
	if len(asked) == 0 {
		return nil, errors.New("name the integrations, each by entry_id, title, or domain when it is set up once")
	}

	out := make([]*homeassistant.ConfigEntry, 0, len(asked))
	for _, one := range asked {
		e, err := setupAsked(entries, one)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}

	return out, nil
}

// restartNote is what a change that Home Assistant could not finish without a restart says of it.
const restartNote = "Home Assistant needs a restart to finish this"

// stepAnswer is what a tool that starts or goes on with a flow answers.
type stepAnswer struct {
	Changed bool     `json:"changed"        jsonschema:"an integration was set up, or a setup changed; a dry run changes nothing"`
	Changes []string `json:"changes"`
	Step    *stepOut `json:"step,omitempty" jsonschema:"where it has got to: questions to answer or a menu to pick from with integration_flow, or how it ended; absent with a dry run"`
}

// answerStep is a tool's answer from a flow's step, with what came of it.
func (r *registry) answerStep(ctx context.Context, f *homeassistantweb.FlowResult, options bool, done *changes) (*mcp.CallToolResult, stepAnswer, error) {
	step, made, err := r.stepped(ctx, f, options)
	if err != nil {
		return nil, stepAnswer{}, err
	}
	if made != "" {
		done.said = append(done.said, made)
	}

	return nil, stepAnswer{Changed: made != "", Changes: done.list(), Step: &step}, nil
}

func registerIntegrationWriteTools(r *registry) {
	registerFoundTools(r)
	registerFlowTools(r)
	registerSetupTools(r)
}

// registerFoundTools adds the tools for what Home Assistant has found and offers to set up.
func registerFoundTools(r *registry) {
	type foundOut struct {
		FlowID      string `json:"flow_id"            jsonschema:"what integration_flow goes on with it by, and integration_ignore ignores it by"`
		Integration string `json:"integration"        jsonschema:"the integration that would set it up, by domain"`
		Name        string `json:"name,omitempty"     jsonschema:"what was found, as the integration names it"`
		Source      string `json:"source"             jsonschema:"how it was found: zeroconf, ssdp, dhcp, bluetooth, usb, mqtt and so on; reauth for a setup that needs signing in again"`
		Step        string `json:"step"`
		EntryID     string `json:"entry_id,omitempty" jsonschema:"the setup it is for, when it signs one in again"`
	}
	type foundList struct {
		Found []foundOut `json:"found" jsonschema:"sorted by integration, then name"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "integration_discovered",
		Description: "List what Home Assistant has found and offers to set up, as Settings > Devices & services shows under Discovered, and setups that need signing in again: each one's integration, what was found and how. integration_flow goes on with one by its flow_id; integration_ignore ignores it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, foundList, error) {
		got, err := r.ha.ConfigEntriesFlow.Progress(ctx)
		if err != nil {
			return nil, foundList{}, fmt.Errorf("reading what was found: %w", err)
		}

		out := foundList{Found: make([]foundOut, 0, len(got.Answer))}
		for _, f := range got.Answer {
			row := foundOut{FlowID: f.FlowId, Integration: f.Handler, Step: f.StepId}
			if c := f.Context; c != nil {
				row.Source, row.EntryID, row.Name = c.Source, string(c.EntryId), c.TitlePlaceholders["name"]
				if row.Name == "" {
					row.Name = strings.Join(slices.Sorted(maps.Values(c.TitlePlaceholders)), ", ")
				}
			}
			out.Found = append(out.Found, row)
		}
		slices.SortFunc(out.Found, func(a, b foundOut) int {
			return cmp.Or(cmp.Compare(a.Integration, b.Integration), cmp.Compare(a.Name, b.Name), cmp.Compare(a.FlowID, b.FlowID))
		})

		return nil, out, nil
	})

	type ignoreIn struct {
		Flows []string `json:"flows" jsonschema:"what to ignore, by the flow_id integration_discovered gives"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "integration_ignore",
		Description: "Ignore what Home Assistant found, as Discovered's Ignore does, so it is not offered again. Each becomes a setup with the source ignore; integration_delete removes that to stop ignoring it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ignoreIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		if len(in.Flows) == 0 {
			return nil, out, errors.New("name what to ignore, by the flow_id integration_discovered gives")
		}
		got, err := r.ha.ConfigEntriesFlow.Progress(ctx)
		if err != nil {
			return nil, out, fmt.Errorf("reading what was found: %w", err)
		}

		type found struct{ id, title, said string }
		ignoring := make([]found, 0, len(in.Flows))
		for _, id := range in.Flows {
			i := slices.IndexFunc(got.Answer, func(f homeassistant.ConfigEntriesFlowProgressResultItem) bool { return f.FlowId == id })
			if i < 0 {
				return nil, out, fmt.Errorf("nothing found waits as %s, so nothing was ignored: integration_discovered lists what does", id)
			}
			f := got.Answer[i]
			switch {
			case f.Context != nil && f.Context.Source == "reauth":
				return nil, out, fmt.Errorf("%s is %s asking to be signed in again, which cannot be ignored, so nothing was", id, f.Handler)
			case f.Context == nil || f.Context.UniqueId == "":
				return nil, out, fmt.Errorf("%s cannot be ignored, so nothing was: %s does not say which thing it found", id, f.Handler)
			}
			name := f.Context.TitlePlaceholders["name"]
			one := found{id: id, title: cmp.Or(name, f.Handler), said: fmt.Sprintf("what %s found by %s", f.Handler, f.Context.Source)}
			if name != "" {
				one.said = fmt.Sprintf("%q, which %s found by %s", name, f.Handler, f.Context.Source)
			}
			ignoring = append(ignoring, one)
		}

		done := &changes{dry: in.DryRun}
		for _, f := range ignoring {
			if !done.did("ignored %s", f.said) {
				continue
			}
			if _, err := r.ha.ConfigEntries.IgnoreFlow(ctx, homeassistant.ConfigEntriesIgnoreFlowFields{FlowId: f.id, Title: f.title}); err != nil {
				return nil, out, fmt.Errorf("ignoring %s: %w", f.said, err)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}

// registerFlowTools adds the tools that set an integration up, or change a setup, by answering its questions.
func registerFlowTools(r *registry) {
	type addIn struct {
		Integration string `json:"integration" jsonschema:"the integration to set up, by domain, such as hue, mqtt or template"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "integration_add",
		Description: "Start setting up an integration, as Settings > Devices & services > Add integration does. Answers its first step: the questions it asks with their labels, choices and defaults, or a menu, which integration_flow answers. One that asks nothing is set up at once. A dry run checks it can be set up and starts nothing.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in addIn) (*mcp.CallToolResult, stepAnswer, error) {
		domain := strings.ToLower(strings.TrimSpace(in.Integration))
		handlers, err := r.web.Config.GetConfigConfigEntriesFlowHandlers(ctx)
		if err != nil {
			return nil, stepAnswer{}, fmt.Errorf("reading what can be set up: %w", err)
		}
		if !slices.Contains(handlers.Answer, domain) {
			return nil, stepAnswer{}, fmt.Errorf("no integration %q can be set up from the app: it is set up in configuration.yaml, or Home Assistant has none of that name; an integration is named by its domain, such as hue", in.Integration)
		}

		done := &changes{dry: in.DryRun}
		if !done.did("started setting up %s", domain) {
			return nil, stepAnswer{Changes: done.list()}, nil
		}
		started, err := r.web.Config.PostConfigConfigEntriesFlow(ctx, mustJSON(map[string]any{"handler": domain}))
		if err != nil {
			return nil, stepAnswer{}, fmt.Errorf("setting up %s: %w", domain, err)
		}
		if started.Answer == nil {
			return nil, stepAnswer{}, fmt.Errorf("no answer came of setting up %s", domain)
		}

		return r.answerStep(ctx, started.Answer, false, done)
	})

	type flowIn struct {
		FlowID  string         `json:"flow_id"           jsonschema:"the flow to go on with, from integration_add, integration_options or integration_discovered"`
		Answers map[string]any `json:"answers,omitempty" jsonschema:"a form's answers, by each question's name; a section's are an object under its name; {} for a step that asks nothing, such as a confirmation; one left out keeps what is suggested, and \"\" clears it"`
		Pick    string         `json:"pick,omitempty"    jsonschema:"the menu option to go on to"`
		Stop    bool           `json:"stop,omitempty"    jsonschema:"stop it, so that nothing is set up or changed"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "integration_flow",
		Description: "Go on with setting up an integration or changing a setup: answer a form's questions, pick from a menu, or stop it. Given none of these, answers where it has got to. Answers are checked against the questions before they are sent, and a dry run only checks them. A password is sent, never shown back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in flowIn) (*mcp.CallToolResult, stepAnswer, error) {
		given := 0
		for _, set := range []bool{in.Answers != nil, in.Pick != "", in.Stop} {
			if set {
				given++
			}
		}
		if given > 1 {
			return nil, stepAnswer{}, errors.New("give answers, a pick or stop, only one")
		}

		at, options, err := r.flowAt(ctx, in.FlowID)
		if err != nil {
			return nil, stepAnswer{}, err
		}
		done := &changes{dry: in.DryRun}
		if given == 0 {
			return r.answerStep(ctx, at, options, done)
		}

		step, _, err := r.stepped(ctx, at, options)
		if err != nil {
			return nil, stepAnswer{}, err
		}
		what := step.doing

		var body map[string]any
		switch {
		case in.Stop:
			if !done.did("stopped %s", what) {
				return nil, stepAnswer{Changes: done.list(), Step: &step}, nil
			}
			if err := r.flowStop(ctx, in.FlowID, options); err != nil {
				return nil, stepAnswer{}, err
			}
			step = stepOut{Integration: step.Integration, Kind: "stopped", Reason: "stopped as asked"}

			return nil, stepAnswer{Changes: done.list(), Step: &step}, nil
		case in.Pick != "":
			if step.Kind != "menu" {
				return nil, stepAnswer{}, fmt.Errorf("the %s step of %s is a %s, not a menu", step.Step, what, step.Kind)
			}
			if !slices.ContainsFunc(step.Menu, func(c choiceOut) bool { return fmt.Sprint(c.Value) == in.Pick }) {
				names := make([]string, 0, len(step.Menu))
				for _, c := range step.Menu {
					names = append(names, fmt.Sprint(c.Value))
				}

				return nil, stepAnswer{}, fmt.Errorf("the menu of %s has no %q: it offers %s", what, in.Pick, strings.Join(names, ", "))
			}
			done.did("picked %s in %s", in.Pick, what)
			body = map[string]any{"next_step_id": in.Pick}
		default:
			if step.Kind != "form" {
				return nil, stepAnswer{}, fmt.Errorf("the %s step of %s is a %s, which takes no answers", step.Step, what, step.Kind)
			}
			names := answered(in.Answers)
			var kept []string
			if kept, err = answerable(step.Fields, in.Answers); err != nil {
				return nil, stepAnswer{}, fmt.Errorf("nothing was sent: %w", err)
			}
			done.did("answered the %s step of %s with %s", step.Step, what, names)
			if len(kept) > 0 {
				done.did("kept what it suggests for %s", strings.Join(kept, ", "))
			}
			body = in.Answers
		}
		if in.DryRun {
			return nil, stepAnswer{Changes: done.list(), Step: &step}, nil
		}

		next, err := r.flowAnswer(ctx, in.FlowID, options, body)
		if err != nil {
			return nil, stepAnswer{}, err
		}

		return r.answerStep(ctx, next, options, done)
	})

	type optionsIn struct {
		Integration string `json:"integration"           jsonschema:"the setup, by entry_id, title, or domain when it is set up once"`
		Reconfigure bool   `json:"reconfigure,omitempty" jsonschema:"change what it was set up with, such as the address it reaches its devices at, rather than its options"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "integration_options",
		Description: "Start changing a setup's options, as its Configure button does, or what it was set up with, as Reconfigure does. Answers the first step, which integration_flow answers. A dry run checks it can be changed and starts nothing.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in optionsIn) (*mcp.CallToolResult, stepAnswer, error) {
		entries, err := r.setups(ctx)
		if err != nil {
			return nil, stepAnswer{}, err
		}
		e, err := setupAsked(entries, in.Integration)
		if err != nil {
			return nil, stepAnswer{}, err
		}

		done := &changes{dry: in.DryRun}
		var started *homeassistantweb.FlowResult
		if in.Reconfigure {
			if !e.SupportsReconfigure {
				return nil, stepAnswer{}, fmt.Errorf("%s (%s) cannot be reconfigured: what it was set up with stays as it is", setupTitle(e), e.Domain)
			}
			if !done.did("started reconfiguring %s", setupTitle(e)) {
				return nil, stepAnswer{Changes: done.list()}, nil
			}
			got, err := r.web.Config.PostConfigConfigEntriesFlow(ctx, mustJSON(map[string]any{"handler": e.Domain, "entry_id": e.EntryId}))
			if err != nil {
				return nil, stepAnswer{}, fmt.Errorf("reconfiguring %s: %w", setupTitle(e), err)
			}
			started = got.Answer
		} else {
			if !e.SupportsOptions {
				return nil, stepAnswer{}, fmt.Errorf("%s (%s) has no options to change", setupTitle(e), e.Domain)
			}
			if !done.did("started changing the options of %s", setupTitle(e)) {
				return nil, stepAnswer{Changes: done.list()}, nil
			}
			got, err := r.web.Config.PostConfigConfigEntriesOptionsFlow(ctx, mustJSON(map[string]any{"handler": e.EntryId}))
			if err != nil {
				return nil, stepAnswer{}, fmt.Errorf("changing the options of %s: %w", setupTitle(e), err)
			}
			started = got.Answer
		}
		if started == nil {
			return nil, stepAnswer{}, fmt.Errorf("no answer came of starting to change %s", setupTitle(e))
		}

		return r.answerStep(ctx, started, !in.Reconfigure, done)
	})
}

// registerSetupTools adds the tools that change, reload and remove setups.
func registerSetupTools(r *registry) {
	type updateIn struct {
		Integration string `json:"integration"            jsonschema:"the setup, by entry_id, title, or domain when it is set up once"`
		Title       string `json:"title,omitempty"        jsonschema:"a new title"`
		Enabled     *bool  `json:"enabled,omitempty"      jsonschema:"false disables it with its devices and entities; true enables it and sets it up again"`
		NewEntities *bool  `json:"new_entities,omitempty" jsonschema:"false leaves the entities it finds from now on disabled; true adds them enabled"`
		Polling     *bool  `json:"polling,omitempty"      jsonschema:"false stops it asking its devices for changes on its own, so they change only when something asks"`
		dryRunIn
	}
	type updateOut struct {
		Changed bool     `json:"changed"                  jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
		Setup   entryOut `json:"setup"                    jsonschema:"the setup read back afterwards; with a dry run, as it is now"`
		Restart bool     `json:"restart_needed,omitempty" jsonschema:"Home Assistant needs a restart to finish the change"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "integration_update",
		Description: "Change a setup of an integration: its title, whether it is enabled, whether entities it finds later are added enabled, and whether it polls. Answers the setup read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		if in.Title == "" && in.Enabled == nil && in.NewEntities == nil && in.Polling == nil {
			return nil, updateOut{}, errors.New("nothing was given to change")
		}
		entries, err := r.setups(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		e, err := setupAsked(entries, in.Integration)
		if err != nil {
			return nil, updateOut{}, err
		}

		fields := homeassistant.ConfigEntriesUpdateFields{EntryId: e.EntryId}
		var said []string
		if title := strings.TrimSpace(in.Title); title != "" && title != e.Title {
			fields.Title, said = title, append(said, fmt.Sprintf("renamed it %q", title))
		}
		if in.NewEntities != nil && *in.NewEntities == e.PrefDisableNewEntities {
			fields.PrefDisableNewEntities, said = new(!*in.NewEntities), append(said, map[bool]string{true: "made it add the entities it finds enabled", false: "made it leave the entities it finds disabled"}[*in.NewEntities])
		}
		if in.Polling != nil && *in.Polling == e.PrefDisablePolling {
			fields.PrefDisablePolling, said = new(!*in.Polling), append(said, map[bool]string{true: "made it poll", false: "stopped it polling"}[*in.Polling])
		}
		enable := in.Enabled != nil && *in.Enabled && e.DisabledBy != ""
		disable := in.Enabled != nil && !*in.Enabled && e.DisabledBy == ""
		switch {
		case enable:
			said = append(said, "enabled it")
		case disable:
			said = append(said, "disabled it and its devices and entities")
		}

		done := &changes{dry: in.DryRun}
		out := updateOut{Setup: entryOf(e)}
		if len(said) == 0 || !done.didTo(setupTitle(e), said) {
			out.Changed, out.Changes = len(done.said) > 0, done.list()

			return nil, out, nil
		}

		if err := r.keep(ctx, "integration", string(e.EntryId), "integration."+slugOf(setupTitle(e))); err != nil {
			return nil, out, err
		}
		if out.Restart, err = r.changeSetup(ctx, e, fields, enable, disable); err != nil {
			return nil, out, err
		}

		now, err := r.setup(ctx, e.EntryId)
		if err != nil {
			return nil, out, err
		}
		out.Setup = entryOf(now)
		if out.Restart {
			done.said = append(done.said, restartNote)
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})

	type setupsIn struct {
		Integrations []string `json:"integrations" jsonschema:"the setups, each by entry_id, title, or domain when it is set up once"`
		dryRunIn
	}
	type reloadOut struct {
		Changed bool       `json:"changed"                  jsonschema:"something was reloaded; with a dry run, something would be"`
		Changes []string   `json:"changes"`
		Setups  []entryOut `json:"setups"                   jsonschema:"each setup read back afterwards; with a dry run, as it is now"`
		Restart bool       `json:"restart_needed,omitempty" jsonschema:"Home Assistant needs a restart to finish reloading one"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "integration_reload",
		Description: "Reload setups of integrations, as Reload in an integration's menu does: each is stopped and set up again, which picks up a device that came back or a change made outside the app. Answers each read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in setupsIn) (*mcp.CallToolResult, reloadOut, error) {
		out := reloadOut{Changes: []string{}, Setups: []entryOut{}}
		entries, err := r.setups(ctx)
		if err != nil {
			return nil, out, err
		}
		asked, err := setupsAsked(entries, in.Integrations)
		if err != nil {
			return nil, out, err
		}
		for _, e := range asked {
			if e.DisabledBy != "" {
				return nil, out, fmt.Errorf("%s is disabled, so it was not reloaded, nor any other: integration_update enables it, which sets it up", setupTitle(e))
			}
		}

		done := &changes{dry: in.DryRun}
		for _, e := range asked {
			now := e
			if done.did("reloaded %s", setupTitle(e)) {
				got, err := r.web.Config.PostConfigConfigEntriesEntryByEntryIdReload(ctx, string(e.EntryId))
				if err != nil {
					return nil, out, fmt.Errorf("reloading %s: %w", setupTitle(e), err)
				}
				out.Restart = out.Restart || got.Answer != nil && got.Answer.RequireRestart
				if now, err = r.setup(ctx, e.EntryId); err != nil {
					return nil, out, err
				}
			}
			out.Setups = append(out.Setups, entryOf(now))
		}
		if out.Restart {
			done.said = append(done.said, restartNote)
		}
		out.Changed, out.Changes = len(asked) > 0, done.list()

		return nil, out, nil
	})

	add(r, deleteTool, &mcp.Tool{
		Name:        "integration_delete",
		Description: "Remove setups of integrations with their devices and entities, as Delete in an integration's menu does. Removing an ignored one stops ignoring it, so it is offered again when it is found.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in setupsIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		asked, err := setupsAsked(h.entries, in.Integrations)
		if err != nil {
			return nil, out, err
		}

		devices, entities := h.perEntry()
		done := &changes{dry: in.DryRun}
		restart := false
		for _, e := range asked {
			said := fmt.Sprintf("removed %s (%s) and its %s and %s", setupTitle(e), e.Domain, many(devices[e.EntryId], "device", "devices"), many(entities[e.EntryId], "entity", "entities"))
			switch {
			case e.Source == "ignore" && e.Title == e.Domain:
				said = "stopped ignoring what " + e.Domain + " found"
			case e.Source == "ignore":
				said = fmt.Sprintf("stopped ignoring %q, which %s found", e.Title, e.Domain)
			}
			if !done.did("%s", said) {
				continue
			}
			got, err := r.web.Config.DeleteConfigConfigEntriesEntryByEntryId(ctx, string(e.EntryId))
			if err != nil {
				return nil, out, fmt.Errorf("removing %s: %w", setupTitle(e), err)
			}
			restart = restart || got.Answer != nil && got.Answer.RequireRestart
		}
		if restart {
			done.said = append(done.said, restartNote)
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}

// changeSetup sends a setup's changes: its title and settings, then whether it is enabled. It reports whether Home Assistant needs a restart
// to finish them.
func (r *registry) changeSetup(ctx context.Context, e *homeassistant.ConfigEntry, fields homeassistant.ConfigEntriesUpdateFields, enable, disable bool) (bool, error) {
	restart := false
	if fields.Title != "" || fields.PrefDisableNewEntities != nil || fields.PrefDisablePolling != nil {
		got, err := r.ha.ConfigEntries.Update(ctx, fields)
		if err != nil {
			return false, fmt.Errorf("changing %s: %w", setupTitle(e), err)
		}
		restart = got.Answer != nil && got.Answer.RequireRestart
	}
	if !enable && !disable {
		return restart, nil
	}

	by := client.Null[homeassistant.ConfigBy]()
	if disable {
		by = client.NullableOf(homeassistant.ConfigBy("user"))
	}
	got, err := r.ha.ConfigEntries.Disable(ctx, homeassistant.ConfigEntriesDisableFields{EntryId: e.EntryId, DisabledBy: by})
	if err != nil {
		return false, fmt.Errorf("changing whether %s is enabled: %w", setupTitle(e), err)
	}

	return restart || got.Answer != nil && got.Answer.RequireRestart, nil
}

// mustJSON is a record as JSON; a record of texts and ids always is.
func mustJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}

	return data
}

// setupTitle is what a setup is called: its title, or its integration's domain for one with none, as ZHA's on a radio reached over the network.
func setupTitle(e *homeassistant.ConfigEntry) string { return cmp.Or(e.Title, e.Domain) }
