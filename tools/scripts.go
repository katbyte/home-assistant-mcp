package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// savedOut is what a tool that saves an automation, a script or a scene answers.
type savedOut struct {
	Changed  bool                   `json:"changed"             jsonschema:"something was changed; with a dry run, something would be"`
	Changes  []string               `json:"changes"`
	EntityID homeassistant.EntityID `json:"entity_id,omitempty" jsonschema:"what it runs as; absent on a dry run of a new one whose entity_id its name will make"`
	ID       string                 `json:"id"                  jsonschema:"what it is saved under"`
	State    string                 `json:"state,omitempty"     jsonschema:"its state once Home Assistant runs it; unavailable when it took it and cannot set it up"`
	Warnings []problem              `json:"warnings,omitempty"  jsonschema:"what it names that is not there or is disabled: it is saved, and fails or skips that when it runs"`
	After    map[string]any         `json:"after,omitempty"     jsonschema:"what is saved now, read back; with a dry run, what would be"`
	undoOut
}

// save checks a config and writes it under a key, as a new one or over one found, then reads back what Home Assistant runs.
func (r *registry) save(ctx context.Context, k *savedKind, key string, existing *saved, before, config map[string]any, nameField string, dry bool) (savedOut, error) {
	config = maps.Clone(config)
	if k != scripts {
		config["id"] = key
	}

	var warnings []problem
	if k != scenes {
		found, err := r.check(ctx, config, map[*savedKind]string{automations: "actions", scripts: "sequence"}[k])
		if err != nil {
			return savedOut{}, err
		}
		if !found.Valid {
			return savedOut{}, refusedParts(k.domain, found.Problems)
		}
		warnings = found.Warnings
	}

	out := savedOut{ID: key, Warnings: warnings, After: config}
	done := &changes{dry: dry}
	if existing == nil {
		done.did("made the %s %s", k.domain, cmp.Or(text(config[nameField]), key))
	} else {
		out.EntityID = existing.entity
		if changed := partsChanged(before, config); len(changed) > 0 {
			done.did("changed the %s of %s", joined(changed), existing.entity)
		}
	}
	out.Changes, out.Changed = done.list(), len(done.said) > 0
	if dry || !out.Changed {
		if existing != nil && existing.state != nil {
			out.State = existing.state.State
		}

		return out, nil
	}

	if err := r.writeSaved(ctx, k, key, config); err != nil {
		return savedOut{}, err
	}
	state, err := r.runningAs(ctx, k, key, text(config[nameField]))
	if err != nil {
		return out, err
	}
	out.EntityID, out.State = state.EntityId, state.State
	raw, err := r.readSaved(ctx, k, key)
	if err != nil {
		return out, fmt.Errorf("reading %s back: %w", state.EntityId, err)
	}
	out.After, err = asRecord(raw)

	return out, err
}

func registerScriptTools(r *registry) {
	type getIn struct {
		Script string `json:"script" jsonschema:"the script's entity_id (script.good_night) or the id it is saved under (good_night)"`
	}
	type getOut struct {
		EntityID      homeassistant.EntityID `json:"entity_id"`
		ID            string                 `json:"id"                       jsonschema:"what it is saved under, the part of its entity_id after script."`
		Name          string                 `json:"name"`
		State         string                 `json:"state,omitempty"          jsonschema:"on while it runs, off when it does not; absent when it is disabled"`
		LastTriggered string                 `json:"last_triggered,omitempty" jsonschema:"when it last ran"`
		Running       int                    `json:"running,omitempty"        jsonschema:"how many runs of it are going now"`
		Fields        map[string]any         `json:"fields,omitempty"         jsonschema:"what it asks for when it is run, by name, each with what it is and whether it must be given"`
		Editable      bool                   `json:"editable"                 jsonschema:"whether it is in scripts.yaml, which script_save can change; otherwise it is written in configuration.yaml or a file it includes"`
		Config        map[string]any         `json:"config,omitempty"         jsonschema:"what it is set up as, as saved: alias, description, icon, mode, fields and sequence, or use_blueprint"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "script_get",
		Description: "Read one script, asked for by its entity_id or the id it is saved under: everything it is set up as (its sequence of actions, what it asks for when run, its mode), whether it is running, when it last ran, and whether it is in scripts.yaml where it can be changed. automation_trace reads its runs. entity_list with domain script lists them.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
		s, err := r.findSaved(ctx, scripts, in.Script)
		if err != nil {
			return nil, getOut{}, err
		}
		config, isEditable, err := r.configOf(ctx, s)
		if err != nil {
			return nil, getOut{}, fmt.Errorf("reading %s: %w", s.entity, err)
		}

		out := getOut{EntityID: s.entity, ID: s.key, Name: s.name(), Editable: isEditable, Config: config}
		if fields, ok := config["fields"].(map[string]any); ok {
			out.Fields = fields
		}
		if st := s.state; st != nil {
			out.State, out.LastTriggered, out.Running = st.State, r.clock(ctx).told(text(st.Attributes["last_triggered"])), int(number(st.Attributes["current"]))
		}

		return nil, out, nil
	})

	type saveIn struct {
		Script string         `json:"script,omitempty" jsonschema:"the script to change, by its entity_id or id; leave out to make a new one"`
		ID     string         `json:"id,omitempty"     jsonschema:"for a new script, the id to save it under, which makes its entity_id script.<id>; made from its alias when not given"`
		Config map[string]any `json:"config"           jsonschema:"the whole script, as script_get gives it: alias, description, icon, mode, fields and sequence; or use_blueprint with its path and input. It replaces what is saved."`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "script_save",
		Description: "Make a script, or replace one in scripts.yaml, with a whole config: its alias, description, icon, mode, what it asks for when run, and its sequence of actions. It is checked first: what Home Assistant refuses is an error naming the part, and what it names that is not there is a warning. Read it with script_get first to change part of it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in saveIn) (*mcp.CallToolResult, savedOut, error) {
		if len(in.Config) == 0 {
			return nil, savedOut{}, errNoConfig
		}
		if in.Script != "" && in.ID != "" {
			return nil, savedOut{}, errors.New("give the script to change, or the id for a new one: one of the two")
		}

		var existing *saved
		var before map[string]any
		key := in.ID
		if in.Script != "" {
			s, err := r.findSaved(ctx, scripts, in.Script)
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
		} else {
			if key == "" {
				alias := text(in.Config["alias"])
				if alias == "" {
					return nil, savedOut{}, errors.New("a new script needs an id, or an alias to make one from")
				}
				slug, err := r.ha.Core.Slugify(ctx, homeassistant.SlugifyFields{Text: alias})
				if err != nil || slug.Answer == nil {
					return nil, savedOut{}, fmt.Errorf("making an id from %q: %w", alias, err)
				}
				key = slug.Answer.Slug
			}
			if s, err := r.findSaved(ctx, scripts, key); err == nil {
				return nil, savedOut{}, fmt.Errorf("%s is there already: name it as script to replace it, or give another id", s.entity)
			}
		}

		out, err := r.save(ctx, scripts, key, existing, before, in.Config, "alias", in.DryRun)
		if out.EntityID == "" && in.DryRun {
			out.EntityID = homeassistant.EntityID("script." + key)
		}

		return nil, out, err
	})

	type runIn struct {
		Script    string         `json:"script"              jsonschema:"the script, by its entity_id or id"`
		Variables map[string]any `json:"variables,omitempty" jsonschema:"what to give it, by the names of its fields"`
		Wait      int            `json:"wait,omitempty"      jsonschema:"seconds to wait for it to finish, 10 unless given, 120 at most; one still running then goes on"`
		dryRunIn
	}
	type runOut struct {
		Changed  bool                   `json:"changed"            jsonschema:"something was changed; with a dry run, something would be"`
		Changes  []string               `json:"changes"`
		EntityID homeassistant.EntityID `json:"entity_id"`
		Response any                    `json:"response,omitempty" jsonschema:"what the script answered, when it stops with a response"`
		Run      *runRow                `json:"run,omitempty"      jsonschema:"the run it made, read back; automation_trace with its run_id reads it step by step"`
		Note     string                 `json:"note,omitempty"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "script_run",
		Description: "Run a script now with what it asks for, and wait for it to finish: its actions really run. Answers what it responded with, how the run ended and why it failed, with the run_id automation_trace reads it step by step by. A script that takes longer than the wait goes on running.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in runIn) (*mcp.CallToolResult, runOut, error) {
		s, err := r.findSaved(ctx, scripts, in.Script)
		if err != nil {
			return nil, runOut{}, err
		}
		if s.state == nil {
			return nil, runOut{}, fmt.Errorf("%s is disabled, so it cannot run: enable it first", s.entity)
		}

		done := &changes{dry: in.DryRun}
		done.did("ran %s", s.entity)
		out := runOut{Changed: true, Changes: done.list(), EntityID: s.entity}
		if in.DryRun {
			return nil, out, nil
		}

		before, err := r.runs(ctx, s)
		if err != nil {
			return nil, runOut{}, err
		}
		wait := waitFor(in.Wait)
		running, cancel := context.WithTimeout(ctx, wait)
		answered, err := r.ha.Core.CallService(running, homeassistant.CallServiceFields{Domain: "script", Service: s.key, ServiceData: in.Variables, ReturnResponse: new(true)})
		cancel()
		switch {
		case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
			out.Note = fmt.Sprintf("it is still running after %s, and goes on", wait)
		case err != nil:
			return nil, out, fmt.Errorf("running %s: %w", s.entity, err)
		case answered.Answer != nil:
			out.Response = answered.Answer.Response
		}

		if out.Run, err = r.lastRun(ctx, s, before, 0); err != nil {
			return nil, out, err
		}

		return nil, out, nil
	})

	type deleteIn struct {
		Scripts []string `json:"scripts" jsonschema:"the scripts to remove, each by its entity_id or id"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "script_delete",
		Description: "Remove scripts from scripts.yaml, and so from Home Assistant: each stops at once, and an automation that runs one fails at that step from then on. Every one is found and checked before any is removed, so one that cannot be is an error and nothing changes. A script written in configuration.yaml cannot be removed here.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out, err := r.deleteSaved(ctx, scripts, in.Scripts, in.DryRun)

		return nil, out, err
	})
}
