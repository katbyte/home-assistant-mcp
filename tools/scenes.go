package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// describing are the attributes that say what an entity is rather than what it is set to, which a scene captured from it leaves out: it
// cannot set them, and Home Assistant refuses some.
var describing = []string{
	"friendly_name", "icon", "entity_picture", "supported_features", "supported_color_modes", "device_class", "unit_of_measurement", "state_class",
	"attribution", "assumed_state", "restored", "editable", "id", "min_mireds", "max_mireds", "min_color_temp_kelvin", "max_color_temp_kelvin",
	"effect_list", "hvac_modes", "fan_modes", "preset_modes", "swing_modes", "source_list", "sound_mode_list", "options", "min", "max", "step",
	"min_temp", "max_temp", "target_temp_step", "entity_id", "last_triggered",
}

// captured is what a scene saved from an entity as it is now holds of it: its state, and the attributes that say what it is set to.
func captured(s *homeassistant.State) map[string]any {
	out := map[string]any{"state": s.State}
	for name, value := range s.Attributes {
		if value != nil && !slices.Contains(describing, name) {
			out[name] = value
		}
	}

	return out
}

// sceneEntities are the entities a scene sets, from its state.
func sceneEntities(s *homeassistant.State) []homeassistant.EntityID {
	var out []homeassistant.EntityID
	for _, id := range anyList(s.Attributes["entity_id"]) {
		if t, ok := id.(string); ok {
			out = append(out, homeassistant.EntityID(t))
		}
	}

	return out
}

// anyList is a value Home Assistant sent as a list, nil for anything else.
func anyList(v any) []any {
	if list, ok := v.([]any); ok {
		return list
	}

	return nil
}

// anyRecord is a value Home Assistant sent as a record, nil for anything else.
func anyRecord(v any) map[string]any {
	if record, ok := v.(map[string]any); ok {
		return record
	}

	return nil
}

func registerSceneTools(r *registry) {
	type getIn struct {
		Scene string `json:"scene" jsonschema:"the scene's entity_id (scene.movie_night) or the id it is saved under"`
	}
	type getOut struct {
		EntityID homeassistant.EntityID   `json:"entity_id"`
		ID       string                   `json:"id,omitempty"      jsonschema:"what it is saved under"`
		Name     string                   `json:"name"`
		Entities []homeassistant.EntityID `json:"entities"          jsonschema:"the entities it sets"`
		Applied  string                   `json:"applied,omitempty" jsonschema:"when it was last applied"`
		Editable bool                     `json:"editable"          jsonschema:"whether it is in scenes.yaml, which scene_save can change"`
		Config   map[string]any           `json:"config,omitempty"  jsonschema:"what it is set up as, as saved: name, icon, and entities with what each is set to"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "scene_get",
		Description: "Read one scene, asked for by its entity_id or the id it is saved under: the entities it sets, what it sets each of them to, when it was last applied, and whether it is in scenes.yaml where it can be changed. entity_list with domain scene lists them.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
		s, err := r.findSaved(ctx, scenes, in.Scene)
		if err != nil {
			return nil, getOut{}, err
		}
		config, isEditable, err := r.configOf(ctx, s)
		if err != nil {
			return nil, getOut{}, fmt.Errorf("reading %s: %w", s.entity, err)
		}

		out := getOut{EntityID: s.entity, ID: s.key, Name: s.name(), Entities: []homeassistant.EntityID{}, Editable: isEditable, Config: config}
		if st := s.state; st != nil {
			out.Entities, out.Applied = append(out.Entities, sceneEntities(st)...), st.State
			if out.Applied == "unknown" {
				out.Applied = ""
			}
		}

		return nil, out, nil
	})

	type saveIn struct {
		Scene   string         `json:"scene,omitempty"   jsonschema:"the scene to change, by its entity_id or id; leave out to make a new one"`
		Config  map[string]any `json:"config,omitempty"  jsonschema:"the whole scene: name, icon, and entities, each entity_id with the state to set it to or a record of state and attributes ({\"state\": \"on\", \"brightness\": 120})"`
		Name    string         `json:"name,omitempty"    jsonschema:"with capture, what to call the scene"`
		Capture []string       `json:"capture,omitempty" jsonschema:"or the entities to save as they are now, as the scene editor does: each one's state and what it is set to"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "scene_save",
		Description: "Make a scene, or replace one in scenes.yaml: from a whole config of what each entity is set to, or by capturing entities as they are now, as the scene editor does. Applying it later sets them back to that. Read it with scene_get first to change part of it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in saveIn) (*mcp.CallToolResult, savedOut, error) {
		config := in.Config
		switch {
		case (len(config) == 0) == (len(in.Capture) == 0):
			return nil, savedOut{}, errors.New("give the scene's config, or the entities to capture: one of the two")
		case len(in.Capture) > 0:
			if in.Name == "" {
				return nil, savedOut{}, errors.New("a captured scene needs a name")
			}
			states, err := r.ha.Core.GetStates(ctx)
			if err != nil {
				return nil, savedOut{}, fmt.Errorf("reading the states: %w", err)
			}
			entities := map[string]any{}
			for _, id := range in.Capture {
				i := slices.IndexFunc(states.Answer, func(s homeassistant.State) bool { return string(s.EntityId) == id })
				if i < 0 {
					return nil, savedOut{}, fmt.Errorf("%s has no state to capture: entity_list finds one", id)
				}
				entities[id] = captured(&states.Answer[i])
			}
			config = map[string]any{"name": in.Name, "entities": entities}
		}

		var existing *saved
		var before map[string]any
		key := newKey()
		if in.Scene != "" {
			s, err := r.findSaved(ctx, scenes, in.Scene)
			if err != nil {
				return nil, savedOut{}, err
			}
			saved, isEditable, err := r.configOf(ctx, s)
			if err != nil {
				return nil, savedOut{}, fmt.Errorf("reading %s: %w", s.entity, err)
			}
			if err := editable(s, isEditable); err != nil {
				return nil, savedOut{}, err
			}
			existing, before, key = s, saved, s.key
		}

		out, err := r.save(ctx, scenes, key, existing, before, config, "name", in.DryRun)

		return nil, out, err
	})

	type applyIn struct {
		Scene      string         `json:"scene,omitempty"      jsonschema:"the scene to apply, by its entity_id or id"`
		Entities   map[string]any `json:"entities,omitempty"   jsonschema:"or entities to set at once with no scene saved, the way a scene's config gives them"`
		Transition float64        `json:"transition,omitempty" jsonschema:"seconds to fade lights over, for lights that can"`
		dryRunIn
	}
	type applyOut struct {
		Changed bool              `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string          `json:"changes"`
		States  map[string]string `json:"states"  jsonschema:"each entity's state afterwards, read back"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "scene_apply",
		Description: "Apply a scene, setting each of its entities to what the scene says, or set several entities at once without a scene saved. Answers each entity's state afterwards, read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in applyIn) (*mcp.CallToolResult, applyOut, error) {
		if (in.Scene == "") == (len(in.Entities) == 0) {
			return nil, applyOut{}, errors.New("give the scene to apply, or the entities to set: one of the two")
		}

		var entities []homeassistant.EntityID
		fields := homeassistant.CallServiceFields{Domain: "scene", Service: "apply", ServiceData: map[string]any{"entities": in.Entities}}
		done := &changes{dry: in.DryRun}
		if in.Scene != "" {
			s, err := r.findSaved(ctx, scenes, in.Scene)
			if err != nil {
				return nil, applyOut{}, err
			}
			if s.state == nil {
				return nil, applyOut{}, fmt.Errorf("%s is disabled, so it cannot be applied: enable it first", s.entity)
			}
			entities = sceneEntities(s.state)
			fields = homeassistant.CallServiceFields{Domain: "scene", Service: "turn_on", ServiceData: map[string]any{}, Target: &homeassistant.FieldsTarget{EntityId: s.entity}}
			done.did("applied %s to %d entities", s.entity, len(entities))
		} else {
			for id := range in.Entities {
				entities = append(entities, homeassistant.EntityID(id))
			}
			done.did("set %d entities", len(entities))
		}
		slices.Sort(entities)
		if in.Transition > 0 {
			fields.ServiceData["transition"] = in.Transition
		}

		out := applyOut{Changed: true, Changes: done.list(), States: map[string]string{}}
		if !in.DryRun {
			if _, err := r.ha.Core.CallService(ctx, fields); err != nil {
				return nil, applyOut{}, fmt.Errorf("applying: %w", err)
			}
		}

		states, err := r.ha.Core.GetStates(ctx)
		if err != nil {
			return nil, out, fmt.Errorf("reading the states back: %w", err)
		}
		for _, s := range states.Answer {
			if slices.Contains(entities, s.EntityId) {
				out.States[string(s.EntityId)] = s.State
			}
		}

		return nil, out, nil
	})

	type deleteIn struct {
		Scenes []string `json:"scenes" jsonschema:"the scenes to remove, each by its entity_id or id"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "scene_delete",
		Description: "Remove scenes from scenes.yaml, and so from Home Assistant. The entities they set are left as they are. Every one is found and checked before any is removed, so one that cannot be is an error and nothing changes. A scene written in configuration.yaml cannot be removed here.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out, err := r.deleteSaved(ctx, scenes, in.Scenes, in.DryRun)

		return nil, out, err
	})
}
