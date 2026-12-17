package tools

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// problem is something wrong with an automation or a script, and where in it.
type problem struct {
	Part    string `json:"part"         jsonschema:"triggers, conditions, actions or sequence, or what it names: entity, device, area, action"`
	At      string `json:"at,omitempty" jsonschema:"where in the config, e.g. actions[2].target.entity_id"`
	Message string `json:"message"`
}

// checked is what a check of a config found: what Home Assistant refuses, and what it takes and will fail on when it runs.
type checked struct {
	Valid    bool      `json:"valid"              jsonschema:"whether Home Assistant takes it; one that is not is refused when saved"`
	Problems []problem `json:"problems,omitempty" jsonschema:"what Home Assistant refuses, part by part"`
	Warnings []problem `json:"warnings,omitempty" jsonschema:"what it takes and will fail on or skip when it runs: an entity, device, area or action that is not there, or an entity that is disabled"`
	Note     string    `json:"note,omitempty"`
}

// parts are an automation's triggers, conditions and actions, or a script's sequence, under the names a config may give them: the plural
// ones Home Assistant writes now, or the singular ones it still reads.
func parts(config map[string]any) (triggers, conditions, actions any) {
	triggers = cmp.Or(config["triggers"], config["trigger"])
	conditions = cmp.Or(config["conditions"], config["condition"])
	actions = cmp.Or(config["actions"], config["action"], config["sequence"])

	return triggers, conditions, actions
}

// check holds a config to what Home Assistant takes, part by part, and to what is there for it to act on.
func (r *registry) check(ctx context.Context, config map[string]any, sequence string) (checked, error) {
	out := checked{Valid: true}
	if config["use_blueprint"] != nil {
		out.Note = "made from a blueprint: Home Assistant checks what is given for each input when it is saved, and the references below are the ones written out"
	} else {
		triggers, conditions, actions := parts(config)
		fields := homeassistant.ValidateConfigFields{Triggers: triggers, Conditions: conditions, Actions: actions}
		got, err := r.ha.Core.ValidateConfig(ctx, fields)
		if err != nil {
			return out, fmt.Errorf("checking the config: %w", err)
		}
		if a := got.Answer; a != nil {
			if p := a.Triggers; p != nil && !p.Valid {
				out.Problems = append(out.Problems, problem{Part: "triggers", Message: p.Error})
			}
			if p := a.Conditions; p != nil && !p.Valid {
				out.Problems = append(out.Problems, problem{Part: "conditions", Message: p.Error})
			}
			if p := a.Actions; p != nil && !p.Valid {
				out.Problems = append(out.Problems, problem{Part: sequence, Message: p.Error})
			}
		}
		out.Valid = len(out.Problems) == 0
	}

	warnings, err := r.missing(ctx, config)
	if err != nil {
		return out, err
	}
	out.Warnings = warnings

	return out, nil
}

// actionName is an action as a config names one, domain.action: light.turn_on.
var actionName = regexp.MustCompile(`^[a-z0-9_]+\.[a-z0-9_]+$`)

// references are what a config names, each with where.
type references struct {
	entities, devices, areas, actions map[string][]string
}

// walk notes everything a value names, under the path to it. A template is worked out when it runs, so what it names is not noted.
func (refs *references) walk(v any, at string) {
	switch v := v.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			here := key
			if at != "" {
				here = at + "." + key
			}
			switch key {
			case "entity_id":
				refs.note(refs.entities, v[key], here)
			case "device_id":
				refs.note(refs.devices, v[key], here)
			case "area_id":
				refs.note(refs.areas, v[key], here)
			case "action", "service":
				if name, ok := v[key].(string); ok && actionName.MatchString(name) {
					refs.actions[name] = append(refs.actions[name], here)
				}
			}
			refs.walk(v[key], here)
		}
	case []any:
		for i, item := range v {
			refs.walk(item, fmt.Sprintf("%s[%d]", at, i))
		}
	}
}

// note keeps each name a value holds, one or a list of them, that is not a template or a word for all or none.
func (*references) note(into map[string][]string, v any, at string) {
	var names []any
	switch v := v.(type) {
	case string:
		names = []any{v}
	case []any:
		names = v
	}
	for _, name := range names {
		s, ok := name.(string)
		if !ok || strings.Contains(s, "{{") || strings.Contains(s, "{%") || s == "all" || s == "none" || s == "" {
			continue
		}
		into[s] = append(into[s], at)
	}
}

// missing is everything a config names that Home Assistant does not have, or has disabled.
func (r *registry) missing(ctx context.Context, config map[string]any) ([]problem, error) {
	refs := &references{entities: map[string][]string{}, devices: map[string][]string{}, areas: map[string][]string{}, actions: map[string][]string{}}
	refs.walk(config, "")

	h, err := r.home(ctx)
	if err != nil {
		return nil, err
	}
	services, err := r.ha.Core.GetServices(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the actions: %w", err)
	}

	// a device's trigger, condition or action names its entity by the id Home Assistant keeps for it, which stays the same through a rename
	kept := byKey(h.entities, func(e *homeassistant.ConfigEntityRegistryListResultItem) string { return e.Id })

	var out []problem
	for _, name := range slices.Sorted(maps.Keys(refs.entities)) {
		id := homeassistant.EntityID(name)
		if e := kept[name]; e != nil {
			id = e.EntityId
		}

		e, s := h.registered[id], h.state[id]
		switch {
		case e == nil && s == nil:
			out = append(out, problem{Part: "entity", At: refs.entities[name][0], Message: name + " does not exist"})
		case e != nil && e.DisabledBy != "":
			out = append(out, problem{Part: "entity", At: refs.entities[name][0], Message: string(id) + " is disabled (by " + e.DisabledBy + "), so it has no state to act on"})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(refs.devices)) {
		if h.device[homeassistant.DeviceID(name)] == nil {
			out = append(out, problem{Part: "device", At: refs.devices[name][0], Message: "no device has the id " + name})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(refs.areas)) {
		if h.area[homeassistant.AreaID(name)] == nil {
			out = append(out, problem{Part: "area", At: refs.areas[name][0], Message: "no area has the id " + name})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(refs.actions)) {
		domain, action, _ := strings.Cut(name, ".")
		if _, ok := services.Answer[domain][action]; !ok {
			out = append(out, problem{Part: "action", At: refs.actions[name][0], Message: "no integration offers the action " + name})
		}
	}

	return out, nil
}
