package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// runRow is one run of an automation or a script.
type runRow struct {
	RunID    string `json:"run_id"              jsonschema:"what the run is asked for by, as run_id"`
	Started  string `json:"started"`
	Finished string `json:"finished,omitempty"  jsonschema:"absent while it runs"`
	Outcome  string `json:"outcome"             jsonschema:"finished; failed_conditions when a condition stopped it; error when a step failed; cancelled, aborted or timeout; failed_single or failed_max_runs when it was set off while running and its mode turned the new run away"`
	Error    string `json:"error,omitempty"     jsonschema:"why it failed, in Home Assistant's words"`
	Trigger  string `json:"trigger,omitempty"   jsonschema:"what set it off, in Home Assistant's words"`
	LastStep string `json:"last_step,omitempty" jsonschema:"the step it ended at, e.g. action/2"`
}

// runRowOf is a run as a list of them gives it.
func runRowOf(t homeassistant.TraceListResultItem, c clock) runRow {
	row := runRow{RunID: t.RunId, Outcome: t.ScriptExecution, Error: t.Error, Trigger: t.Trigger, LastStep: t.LastStep}
	if t.Timestamp != nil {
		row.Started, row.Finished = c.when(t.Timestamp.Start), c.when(t.Timestamp.Finish)
	}
	if row.Outcome == "" && t.State == "running" {
		row.Outcome = "running"
	}

	return row
}

// stepRow is one step of a run.
type stepRow struct {
	Path      string `json:"path"                jsonschema:"where in the automation or script it is: trigger, condition/0, action/2, action/1/sequence/0"`
	At        string `json:"at"`
	Error     string `json:"error,omitempty"     jsonschema:"why it failed"`
	Result    any    `json:"result,omitempty"    jsonschema:"what it did: the call an action made, a condition's verdict, how a wait ended"`
	Variables any    `json:"variables,omitempty" jsonschema:"the variables it set; on the trigger step, what set the run off"`
	SetOff    string `json:"set_off,omitempty"   jsonschema:"the automation or script this step set off, as domain.id, with its run_id after a space"`
}

// runs is every run Home Assistant keeps of an automation or a script, the latest first.
func (r *registry) runs(ctx context.Context, s *saved) ([]runRow, error) {
	listed, err := r.ha.Trace.List(ctx, homeassistant.TraceListFields{Domain: homeassistant.TraceFieldsDomain(s.kind.domain), ItemId: s.key})
	if err != nil {
		return nil, fmt.Errorf("reading the runs of %s: %w", s.entity, err)
	}

	// by when they started, not by the text of it, which an hour's change of the clocks would put out of order
	slices.SortFunc(listed.Answer, func(a, b homeassistant.TraceListResultItem) int { return startOf(b).Compare(startOf(a)) })

	c, rows := r.clock(ctx), make([]runRow, 0, len(listed.Answer))
	for _, t := range listed.Answer {
		rows = append(rows, runRowOf(t, c))
	}

	return rows, nil
}

// startOf is when a run started, or no time for one that does not say.
func startOf(t homeassistant.TraceListResultItem) time.Time {
	if t.Timestamp == nil {
		return time.Time{}
	}

	return t.Timestamp.Start.Time
}

// stepsOf is every step of a run in the order they were taken. A step taken more than once, in a loop, is there each time.
func stepsOf(trace map[string][]homeassistant.TraceGetResultTraceValueItem, c clock) []stepRow {
	var steps []stepRow
	var at []time.Time
	for _, taken := range trace {
		for _, step := range taken {
			row := stepRow{Path: step.Path, At: c.when(step.Timestamp), Error: step.Error, Result: c.toldAll(step.Result), Variables: c.toldAll(quiet(step.ChangedVariables))}
			if c := step.ChildId; c != nil {
				row.SetOff = c.Domain + "." + c.ItemId + " " + c.RunId
			}
			steps, at = append(steps, row), append(at, step.Timestamp.Time)
		}
	}

	order := make([]int, len(steps))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Or(at[a].Compare(at[b]), cmp.Compare(steps[a].Path, steps[b].Path)) })

	out := make([]stepRow, 0, len(steps))
	for _, i := range order {
		out = append(out, steps[i])
	}

	return out
}

// quiet is the variables a step set without the two every run carries: the automation's own state, and what it was done as part of.
func quiet(variables any) any {
	set, ok := variables.(map[string]any)
	if !ok {
		return variables
	}

	out := maps.Clone(set)
	delete(out, "this")
	delete(out, "context")
	if len(out) == 0 {
		return nil
	}

	return out
}

// lastRun waits for a run of an automation or a script that is not among the ones before, and answers it once it has finished, or as it is
// when the wait is over.
func (r *registry) lastRun(ctx context.Context, s *saved, before []runRow, wait time.Duration) (*runRow, error) {
	old := map[string]bool{}
	for _, run := range before {
		old[run.RunID] = true
	}

	deadline := time.Now().Add(wait)
	for {
		runs, err := r.runs(ctx, s)
		if err != nil {
			return nil, err
		}
		var found *runRow
		for i := range runs {
			if !old[runs[i].RunID] {
				found = &runs[i]

				break
			}
		}
		if (found != nil && found.Finished != "") || time.Now().After(deadline) {
			return found, nil
		}

		select {
		case <-ctx.Done():
			return found, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// waitFor is how long a run is waited for: 10 seconds unless asked, 120 at most.
func waitFor(seconds int) time.Duration {
	return min(mcpregistry.WaitFor(seconds, 10*time.Second), 120*time.Second)
}

func registerAutomationTools(r *registry) {
	type getIn struct {
		Automation string `json:"automation" jsonschema:"the automation's entity_id (automation.kitchen_lights) or the id it is saved under"`
	}
	type getOut struct {
		EntityID      homeassistant.EntityID `json:"entity_id"`
		ID            string                 `json:"id,omitempty"             jsonschema:"what it is saved under, and its runs kept under"`
		Name          string                 `json:"name"`
		State         string                 `json:"state,omitempty"          jsonschema:"on when its triggers set it off, off when they do not; unavailable when its config is wrong; absent when it is disabled"`
		LastTriggered string                 `json:"last_triggered,omitempty"`
		Running       int                    `json:"running,omitempty"        jsonschema:"how many runs of it are going now"`
		Editable      bool                   `json:"editable"                 jsonschema:"whether it is in automations.yaml, which automation_save can change; otherwise it is written in configuration.yaml or a file it includes"`
		Config        map[string]any         `json:"config,omitempty"         jsonschema:"what it is set up as, as saved: alias, description, triggers, conditions, actions and mode, or use_blueprint"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "automation_get",
		Description: "Read one automation, asked for by its entity_id or the id it is saved under: everything it is set up as (its triggers, conditions and actions, or the blueprint it is made from), whether it is on, when it last ran, and whether it is in automations.yaml where it can be changed. entity_list with domain automation lists them.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
		s, err := r.findSaved(ctx, automations, in.Automation)
		if err != nil {
			return nil, getOut{}, err
		}
		config, isEditable, err := r.configOf(ctx, s)
		if err != nil {
			return nil, getOut{}, fmt.Errorf("reading %s: %w", s.entity, err)
		}

		out := getOut{EntityID: s.entity, ID: s.key, Name: s.name(), Editable: isEditable, Config: config}
		if st := s.state; st != nil {
			out.State, out.LastTriggered = st.State, r.clock(ctx).told(text(st.Attributes["last_triggered"]))
			out.Running = int(number(st.Attributes["current"]))
		}

		return nil, out, nil
	})

	type traceIn struct {
		Automation string `json:"automation"       jsonschema:"the automation's entity_id or id; or a script's entity_id (script.morning), whose runs are kept the same way"`
		RunID      string `json:"run_id,omitempty" jsonschema:"one run to read step by step; without it, the runs are listed"`
		mcpregistry.PageIn
	}
	type traceOut struct {
		EntityID homeassistant.EntityID `json:"entity_id"`
		Runs     []runRow               `json:"runs,omitempty"   jsonschema:"the runs Home Assistant keeps, the latest first; it keeps the last five unless the automation says otherwise"`
		Run      *runRow                `json:"run,omitempty"    jsonschema:"the run asked for"`
		Steps    []stepRow              `json:"steps,omitempty"  jsonschema:"what each step of it did, in order"`
		Config   map[string]any         `json:"config,omitempty" jsonschema:"what the automation or script was set up as when it ran, which may differ from now"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "automation_trace",
		Description: "Debug an automation or a script by its runs: without run_id, the runs Home Assistant keeps, each with when, what set it off, how it ended, why it failed and the step it ended at; with run_id, that run step by step, with what each step did, the variables it set, which other automation or script it set off, and the config it ran with.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in traceIn) (*mcp.CallToolResult, traceOut, error) {
		kind := automations
		if domainOf(homeassistant.EntityID(in.Automation)) == "script" {
			kind = scripts
		}
		s, err := r.findSaved(ctx, kind, in.Automation)
		if err != nil {
			return nil, traceOut{}, err
		}
		if s.key == "" {
			return nil, traceOut{}, fmt.Errorf("%s was written without an id, so its runs are not kept apart from others like it: give it one in its file", s.entity)
		}

		out := traceOut{EntityID: s.entity}
		runs, err := r.runs(ctx, s)
		if err != nil {
			return nil, traceOut{}, err
		}
		if in.RunID == "" {
			out.Runs, out.PageOut = mcpregistry.Page(runs, in.PageIn)

			return nil, out, nil
		}

		i := slices.IndexFunc(runs, func(run runRow) bool { return run.RunID == in.RunID })
		if i < 0 {
			return nil, traceOut{}, fmt.Errorf("%s has no run %s kept: automation_trace without run_id lists the ones it has", s.entity, in.RunID)
		}
		got, err := r.ha.Trace.Get(ctx, homeassistant.TraceGetFields{Domain: homeassistant.TraceFieldsDomain(kind.domain), ItemId: s.key, RunId: in.RunID})
		if err != nil {
			return nil, traceOut{}, fmt.Errorf("reading run %s of %s: %w", in.RunID, s.entity, err)
		}
		out.Run = &runs[i]
		if t := got.Answer; t != nil {
			out.Steps, out.Config = stepsOf(t.Trace, r.clock(ctx)), t.Config
		}

		return nil, out, nil
	})

	type checkIn struct {
		Automation string         `json:"automation,omitempty" jsonschema:"an automation to check as it is saved, by its entity_id or id"`
		Config     map[string]any `json:"config,omitempty"     jsonschema:"or a config to check before saving it: alias, triggers, conditions, actions"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "automation_check",
		Description: "Check an automation, saved or not, without changing anything: whether Home Assistant takes each of its triggers, conditions and actions, and what it names that is not there to act on (an entity, device, area or action) or is disabled. A broken automation is often valid and fails only when it runs: automation_trace says how it failed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in checkIn) (*mcp.CallToolResult, checked, error) {
		config := in.Config
		switch {
		case (in.Automation == "") == (config == nil):
			return nil, checked{}, errors.New("give the automation to check, or a config: one of the two")
		case in.Automation != "":
			s, err := r.findSaved(ctx, automations, in.Automation)
			if err != nil {
				return nil, checked{}, err
			}
			if config, _, err = r.configOf(ctx, s); err != nil {
				return nil, checked{}, fmt.Errorf("reading %s: %w", s.entity, err)
			}
		}

		out, err := r.check(ctx, config, "actions")

		return nil, out, err
	})

	type saveIn struct {
		Automation string         `json:"automation,omitempty" jsonschema:"the automation to change, by its entity_id or id; leave out to make a new one"`
		Config     map[string]any `json:"config"               jsonschema:"the whole automation, as automation_get gives it: alias, description, triggers, conditions, actions, mode; or use_blueprint with its path and input. It replaces what is saved."`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "automation_save",
		Description: "Make an automation, or replace one in automations.yaml, with a whole config: its alias, description, triggers, conditions, actions and mode, or the blueprint it is made from and what to give each input. It is checked first: what Home Assistant refuses is an error naming the part, and what it names that is not there is a warning. Home Assistant runs it as soon as it is saved. Read it with automation_get first to change part of it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in saveIn) (*mcp.CallToolResult, savedOut, error) {
		if len(in.Config) == 0 {
			return nil, savedOut{}, errNoConfig
		}

		var existing *saved
		var before map[string]any
		key := newKey()
		if in.Automation != "" {
			s, err := r.findSaved(ctx, automations, in.Automation)
			if err != nil {
				return nil, savedOut{}, err
			}
			config, isEditable, err := r.configOf(ctx, s)
			if err != nil {
				return nil, savedOut{}, fmt.Errorf("reading %s: %w", s.entity, err)
			}
			if err := editable(s, isEditable); err != nil {
				return nil, savedOut{}, err
			}
			existing, before, key = s, config, s.key
		}

		out, err := r.save(ctx, automations, key, existing, before, in.Config, "alias", in.DryRun)

		return nil, out, err
	})

	type updateIn struct {
		Automation  string `json:"automation"            jsonschema:"the automation, by its entity_id or id"`
		Enabled     *bool  `json:"enabled,omitempty"     jsonschema:"true to have its triggers set it off, false to stop them, as its switch in the app does; a run going now is stopped"`
		Alias       string `json:"alias,omitempty"       jsonschema:"a new name for it, which leaves its entity_id as it is"`
		Description string `json:"description,omitempty" jsonschema:"what it is for"`
		Mode        string `json:"mode,omitempty"        jsonschema:"what happens when it is set off while running: single (the new run is turned away), restart, queued or parallel"`
		dryRunIn
	}
	type updateOut struct {
		Changed  bool                   `json:"changed"         jsonschema:"something was changed; with a dry run, something would be"`
		Changes  []string               `json:"changes"`
		EntityID homeassistant.EntityID `json:"entity_id"`
		State    string                 `json:"state,omitempty" jsonschema:"on or off, read back"`
		Name     string                 `json:"name"`
		Mode     string                 `json:"mode,omitempty"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "automation_update",
		Description: "Change part of an automation without sending all of it: turn it on or off, as its switch in the app does, rename it, describe it, or change what happens when it is set off while it is running. Turning one on or off works on any automation; the rest only on one in automations.yaml. automation_save replaces the whole of one.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		if in.Enabled == nil && in.Alias == "" && in.Description == "" && in.Mode == "" {
			return nil, updateOut{}, errors.New("nothing was given to change: enabled, alias, description or mode")
		}
		if in.Mode != "" && !slices.Contains([]string{"single", "restart", "queued", "parallel"}, in.Mode) {
			return nil, updateOut{}, fmt.Errorf("mode is single, restart, queued or parallel, not %s", in.Mode)
		}
		s, err := r.findSaved(ctx, automations, in.Automation)
		if err != nil {
			return nil, updateOut{}, err
		}
		config, isEditable, err := r.configOf(ctx, s)
		if err != nil {
			return nil, updateOut{}, fmt.Errorf("reading %s: %w", s.entity, err)
		}

		done := &changes{dry: in.DryRun}
		after := maps.Clone(config)
		for _, f := range []struct{ field, value, said string }{{"alias", in.Alias, "renamed %s from %q to %q"}, {"description", in.Description, "described %s as %[3]q"}, {"mode", in.Mode, "changed the mode of %s from %s to %s"}} {
			if f.value == "" || text(config[f.field]) == f.value {
				continue
			}
			if err := editable(s, isEditable); err != nil {
				return nil, updateOut{}, err
			}
			done.did(f.said, s.entity, cmp.Or(text(config[f.field]), "single"), f.value)
			after[f.field] = f.value
		}
		rewrite := len(done.said) > 0

		turn := ""
		if in.Enabled != nil && s.state != nil && (s.state.State == "on") != *in.Enabled {
			turn = map[bool]string{true: "turn_on", false: "turn_off"}[*in.Enabled]
			done.did("turned %s %s", s.entity, map[bool]string{true: "on", false: "off"}[*in.Enabled])
		}

		out := updateOut{Changed: len(done.said) > 0, Changes: done.list(), EntityID: s.entity, Name: cmp.Or(text(after["alias"]), s.name()), Mode: cmp.Or(text(after["mode"]), "single")}
		if s.state != nil {
			out.State = s.state.State
		}
		if in.DryRun || !out.Changed {
			return nil, out, nil
		}

		if rewrite {
			if err := r.writeSaved(ctx, automations, s.key, after); err != nil {
				return nil, updateOut{}, err
			}
			if _, err := r.runningAs(ctx, automations, s.key, text(after["alias"])); err != nil {
				return nil, out, err
			}
		}
		if turn != "" {
			if s.key != "" {
				if err := r.keepSaved(ctx, automations, s.key, after); err != nil {
					return nil, out, err
				}
			}
			if _, err := r.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "automation", Service: turn, Target: &homeassistant.FieldsTarget{EntityId: s.entity}}); err != nil {
				return nil, out, fmt.Errorf("turning %s %s: %w", s.entity, turn, err)
			}
		}

		now, err := r.findSaved(ctx, automations, cmp.Or(s.key, string(s.entity)))
		if err != nil {
			return nil, out, err
		}
		if now.state != nil {
			out.State, out.Name = now.state.State, now.name()
		}

		return nil, out, nil
	})

	type runIn struct {
		Automation     string `json:"automation"                jsonschema:"the automation, by its entity_id or id"`
		SkipConditions bool   `json:"skip_conditions,omitempty" jsonschema:"run its actions whatever its conditions say, as Run actions in the app does; by default its conditions are checked, as when a trigger sets it off"`
		Wait           int    `json:"wait,omitempty"            jsonschema:"seconds to wait for the run to finish, 10 unless given, 120 at most"`
		dryRunIn
	}
	type runOut struct {
		Changed  bool                   `json:"changed"        jsonschema:"something was changed; with a dry run, something would be"`
		Changes  []string               `json:"changes"`
		EntityID homeassistant.EntityID `json:"entity_id"`
		Run      *runRow                `json:"run,omitempty"  jsonschema:"the run it made, read back, finished or as it was when the wait was over; automation_trace with its run_id reads it step by step"`
		Note     string                 `json:"note,omitempty"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "automation_run",
		Description: "Set an automation off now, as if a trigger had, to try it: its conditions are checked unless skip_conditions says otherwise, and its actions really run. Waits for the run to finish and says how it ended and why it failed, with the run_id automation_trace reads it step by step by.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in runIn) (*mcp.CallToolResult, runOut, error) {
		s, err := r.findSaved(ctx, automations, in.Automation)
		if err != nil {
			return nil, runOut{}, err
		}
		if s.state == nil {
			return nil, runOut{}, fmt.Errorf("%s is disabled, so it cannot run: enable it first", s.entity)
		}

		done := &changes{dry: in.DryRun}
		done.did("set %s off", s.entity)
		out := runOut{Changed: true, Changes: done.list(), EntityID: s.entity}
		if s.state.State == "off" {
			out.Note = "it is off: a trigger would not set it off, and running it by hand does"
		}
		if in.DryRun {
			return nil, out, nil
		}

		var before []runRow
		if s.key != "" {
			if before, err = r.runs(ctx, s); err != nil {
				return nil, runOut{}, err
			}
		}
		if _, err := r.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "automation", Service: "trigger", ServiceData: map[string]any{"skip_condition": in.SkipConditions}, Target: &homeassistant.FieldsTarget{EntityId: s.entity}}); err != nil {
			return nil, out, fmt.Errorf("setting %s off: %w", s.entity, err)
		}
		if s.key == "" {
			out.Note = "it was set off; it was written without an id, so its run is not kept apart to read back"

			return nil, out, nil
		}

		if out.Run, err = r.lastRun(ctx, s, before, waitFor(in.Wait)); err != nil {
			return nil, out, err
		}
		if out.Run == nil {
			out.Note = "it was set off and no run of it was kept: its conditions may have stopped it before it began, which a trace does not keep"
		}

		return nil, out, nil
	})

	type deleteIn struct {
		Automations []string `json:"automations" jsonschema:"the automations to remove, each by its entity_id or id"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "automation_delete",
		Description: "Remove automations from automations.yaml, and so from Home Assistant: each stops at once, and its runs are forgotten. Every one is found and checked before any is removed, so one that cannot be is an error and nothing changes. An automation written in configuration.yaml cannot be removed here.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out, err := r.deleteSaved(ctx, automations, in.Automations, in.DryRun)

		return nil, out, err
	})
}

// removedOut is what a tool that removes things answers: what it removed, or would have.
type removedOut struct {
	Changed bool     `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
	Changes []string `json:"changes"`
	undoOut
}

// deleteSaved removes automations, scripts or scenes from their file once every one has been found and can be.
func (r *registry) deleteSaved(ctx context.Context, k *savedKind, asked []string, dry bool) (removedOut, error) {
	out := removedOut{Changes: []string{}}
	if len(asked) == 0 {
		return out, fmt.Errorf("name the %ss to remove", k.domain)
	}

	var found []*saved
	for _, one := range asked {
		s, err := r.findSaved(ctx, k, one)
		if err != nil {
			return out, err
		}
		_, isEditable, err := r.configOf(ctx, s)
		if err != nil {
			return out, fmt.Errorf("reading %s: %w", s.entity, err)
		}
		if err := editable(s, isEditable); err != nil {
			return out, err
		}
		if !slices.ContainsFunc(found, func(f *saved) bool { return f.entity == s.entity }) {
			found = append(found, s)
		}
	}

	done := &changes{dry: dry}
	for _, s := range found {
		if !done.did("removed %s (%s)", s.entity, s.name()) {
			continue
		}
		if err := r.dropSaved(ctx, k, s.key); err != nil {
			return out, fmt.Errorf("removing %s: %w", s.entity, err)
		}
		if err := r.gone(ctx, s.entity); err != nil {
			return out, err
		}
	}
	out.Changes, out.Changed = done.list(), len(done.said) > 0

	return out, nil
}

// refusedParts is an automation or script Home Assistant would refuse, with each part it would refuse it for.
func refusedParts(noun string, problems []problem) error {
	said := make([]string, 0, len(problems))
	for _, p := range problems {
		said = append(said, p.Part+": "+p.Message)
	}

	return fmt.Errorf("the %s would be refused, so nothing was saved: %s", noun, joined(said))
}

// number is a number Home Assistant sent, 0 for anything else.
func number(v any) float64 {
	switch v := v.(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}

	return 0
}
