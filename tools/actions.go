package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// actionsSet is the toolset that runs actions. An action does to the home what a person would, unlocking a door as readily as turning on a
// light, so all does not bring service_call: it is there only when asked for by name.
const actionsSet = "actions"

// refusedActions stop Home Assistant or the machine it runs on, and nothing here can start either again.
var refusedActions = []string{"homeassistant.stop", "hassio.host_shutdown"}

// actionTarget is what an action is asked to act on, picked as Developer tools > Actions picks it.
type actionTarget struct {
	Entities []string `json:"entities,omitempty" jsonschema:"entity_ids, as light.kitchen; a group stands for its members"`
	Devices  []string `json:"devices,omitempty"  jsonschema:"devices, by id or exact name, with the area in front of a name two share: kitchen sink plug"`
	Areas    []string `json:"areas,omitempty"    jsonschema:"areas, by area_id or exact name"`
	Floors   []string `json:"floors,omitempty"   jsonschema:"floors, by floor_id or exact name"`
	Labels   []string `json:"labels,omitempty"   jsonschema:"labels, by label_id or exact name"`
}

func (t actionTarget) empty() bool {
	return len(t.Entities)+len(t.Devices)+len(t.Areas)+len(t.Floors)+len(t.Labels) == 0
}

// actedOut is one entity an action acts on, and its state.
type actedOut struct {
	EntityID homeassistant.EntityID `json:"entity_id"`
	Name     string                 `json:"name,omitempty"`
	State    string                 `json:"state,omitempty"`
}

// targetKeys are what a target is given as in an action's data, the way older automations name it.
var targetKeys = []string{"entity_id", "device_id", "area_id", "floor_id", "label_id"}

// actionFields are the fields an action takes, by name, with those in a folded section of the app's form beside the rest.
func actionFields(fields map[string]map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for name, field := range fields {
		inner, isSection := field["fields"].(map[string]any)
		if !isSection {
			out[name] = field

			continue
		}
		for innerName, innerField := range inner {
			if f, ok := innerField.(map[string]any); ok {
				out[innerName] = f
			}
		}
	}

	return out
}

// targetIDs is a target with every name in it made an id, as Home Assistant takes it.
func (r *registry) targetIDs(ctx context.Context, h *home, t actionTarget) (homeassistant.TargetFieldsTarget, error) {
	var ids homeassistant.TargetFieldsTarget
	for _, asked := range t.Entities {
		entity := homeassistant.EntityID(asked)
		if h.state[entity] == nil && h.registered[entity] == nil {
			return ids, fmt.Errorf("there is no entity %s: entity_list finds one", asked)
		}
		ids.EntityId = append(ids.EntityId, entity)
	}

	if len(t.Devices) > 0 {
		devices, err := h.devicesAsked(t.Devices)
		if err != nil {
			return ids, err
		}
		for _, d := range devices {
			ids.DeviceId = append(ids.DeviceId, d.Id)
		}
	}

	for _, asked := range t.Areas {
		a, err := h.findArea(asked)
		if err != nil {
			return ids, err
		}
		ids.AreaId = append(ids.AreaId, a.AreaId)
	}

	if len(t.Floors) > 0 {
		floors, err := picks("floor", "floor_list", h.floors, t.Floors, floorID, floorNamed)
		if err != nil {
			return ids, err
		}
		for _, f := range floors {
			ids.FloorId = append(ids.FloorId, f.FloorId)
		}
	}

	if len(t.Labels) > 0 {
		labels, err := r.labels(ctx)
		if err != nil {
			return ids, err
		}
		picked, err := picks("label", "label_list", labels, t.Labels, labelID, labelNamed)
		if err != nil {
			return ids, err
		}
		for _, l := range picked {
			ids.LabelId = append(ids.LabelId, l.LabelId)
		}
	}

	return ids, nil
}

// orNone is a list as a target sends it: left out when empty.
func orNone[T any](list []T) any {
	if len(list) == 0 {
		return nil
	}

	return list
}

// actsOn reports whether an action acts on an entity, by the kinds of entity it says it takes: any, when it says none.
func (h *home) actsOn(kinds []homeassistant.GetServicesResultValueValueTargetValueItem, entity homeassistant.EntityID) bool {
	if len(kinds) == 0 {
		return true
	}

	features := 0
	if s := h.state[entity]; s != nil {
		if n, ok := s.Attributes["supported_features"].(float64); ok {
			features = int(n)
		}
	}
	for _, k := range kinds {
		if len(k.Domain) > 0 && !slices.Contains(k.Domain, domainOf(entity)) {
			continue
		}
		if e := h.registered[entity]; k.Integration != "" && (e == nil || e.Platform != k.Integration) {
			continue
		}
		if len(k.SupportedFeatures) > 0 && !slices.ContainsFunc(k.SupportedFeatures, func(f int) bool { return features&f == f }) {
			continue
		}

		return true
	}

	return false
}

// actedOn is the entities an action acts on, with their state now.
func (h *home) actedOn(entities []homeassistant.EntityID) []actedOut {
	out := make([]actedOut, 0, len(entities))
	for _, entity := range entities {
		row := actedOut{EntityID: entity}
		if s := h.state[entity]; s != nil {
			row.State, row.Name = s.State, text(s.Attributes["friendly_name"])
		}
		out = append(out, row)
	}

	return out
}

func registerActionTools(r *registry) {
	type fieldRow struct {
		Name        string `json:"name"`
		Label       string `json:"label,omitempty"`
		Description string `json:"description,omitempty"`
		Required    bool   `json:"required,omitempty"`
		Kind        string `json:"kind,omitempty"        jsonschema:"what it holds, as the app's form asks for it: text, number, boolean, select, entity, object and more"`
		Example     any    `json:"example,omitempty"`
	}
	type actionRow struct {
		Action      string     `json:"action"                jsonschema:"as service_call takes it: light.turn_on"`
		Name        string     `json:"name,omitempty"`
		Description string     `json:"description,omitempty"`
		Target      []string   `json:"target,omitempty"      jsonschema:"the kinds of entity it acts on, for one that takes a target; any for any kind"`
		Answers     bool       `json:"answers,omitempty"     jsonschema:"it answers with a response"`
		Fields      []fieldRow `json:"fields,omitempty"`
	}
	type listIn struct {
		Domain string `json:"domain,omitempty" jsonschema:"only this integration's actions: light, notify, script"`
		Query  string `json:"query,omitempty"  jsonschema:"only actions with this in their id, name or description"`
		mcpregistry.PageIn
	}
	type listOut struct {
		Actions []actionRow `json:"actions" jsonschema:"sorted by action"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "service_list",
		Description: "List the actions Home Assistant can run, as Developer tools > Actions offers them: what each does, the kinds of entity it acts on, whether it answers, and every field it takes with an example. There are hundreds: narrow it by domain or query.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
		services, err := r.ha.Core.GetServices(ctx)
		if err != nil {
			return nil, listOut{}, fmt.Errorf("reading the actions: %w", err)
		}

		var domains []string
		for domain := range services.Answer {
			if same(in.Domain, domain) {
				domains = append(domains, domain)
			}
		}
		words := map[string]string{}
		if len(domains) > 0 {
			if got, err := r.ha.Frontend.GetTranslations(ctx, homeassistant.FrontendGetTranslationsFields{Category: "services", Integration: domains, Language: "en"}); err == nil && got.Answer != nil {
				words = got.Answer.Resources
			}
		}

		rows := []actionRow{}
		for _, domain := range domains {
			for name, a := range services.Answer[domain] {
				key := "component." + domain + ".services." + name
				row := actionRow{Action: domain + "." + name, Name: cmp.Or(words[key+".name"], a.Name), Description: cmp.Or(words[key+".description"], a.Description), Answers: a.Response != nil}
				for placeholder, value := range a.DescriptionPlaceholders {
					row.Description = strings.ReplaceAll(row.Description, "{"+placeholder+"}", value)
				}
				if !has(in.Query, row.Action, row.Name, row.Description) {
					continue
				}

				if a.Target != nil {
					for _, kind := range a.Target["entity"] {
						row.Target = append(row.Target, kind.Domain...)
					}
					slices.Sort(row.Target)
					row.Target = slices.Compact(row.Target)
					if len(row.Target) == 0 {
						row.Target = []string{"any"}
					}
				}

				fields := actionFields(a.Fields)
				for _, fieldName := range slices.Sorted(maps.Keys(fields)) {
					f := fields[fieldName]
					field := fieldRow{Name: fieldName, Label: words[key+".fields."+fieldName+".name"], Description: words[key+".fields."+fieldName+".description"], Required: isTrue(f["required"]), Example: f["example"]}
					if selector, ok := f["selector"].(map[string]any); ok {
						for kind := range selector {
							field.Kind = kind
						}
					}
					row.Fields = append(row.Fields, field)
				}
				rows = append(rows, row)
			}
		}
		slices.SortFunc(rows, func(a, b actionRow) int { return cmp.Compare(a.Action, b.Action) })

		var out listOut
		out.Actions, out.PageOut = mcpregistry.Page(rows, in.PageIn)

		return nil, out, nil
	})

	type callIn struct {
		Action string         `json:"action"          jsonschema:"the action, as light.turn_on; service_list lists them"`
		Target actionTarget   `json:"target,omitzero" jsonschema:"what it acts on, for an action that takes a target"`
		Data   map[string]any `json:"data,omitempty"  jsonschema:"what it is given, by the names of its fields, as {brightness_pct: 50}"`
		Wait   int            `json:"wait,omitempty"  jsonschema:"seconds to wait for it to finish, 10 unless given, 120 at most; one still running then goes on"`
		dryRunIn
	}
	type callOut struct {
		Changed  bool       `json:"changed"            jsonschema:"the action ran; with a dry run, it would have"`
		Changes  []string   `json:"changes"`
		ActsOn   []actedOut `json:"acts_on"            jsonschema:"the entities its target reaches that it acts on, with their state read right after it ran; with a dry run, as they are now"`
		Response any        `json:"response,omitempty" jsonschema:"what the action answered, for one that answers"`
		Note     string     `json:"note,omitempty"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "service_call",
		Description: "Run an action, as Developer tools > Actions does: turn a light on, send a notification, lock a door. Its target is entities, devices, areas, floors or labels, by id or name, and its data is what service_list says it takes. A dry run checks it and lists the entities it would act on. Answers their states right after it ran, and what the action answered. Stopping Home Assistant or the machine it runs on is refused.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in callIn) (*mcp.CallToolResult, callOut, error) {
		domain, name, found := strings.Cut(in.Action, ".")
		if !found || domain == "" || name == "" {
			return nil, callOut{}, fmt.Errorf("an action is named by its domain and its name, as light.turn_on, not %q", in.Action)
		}
		if slices.Contains(refusedActions, in.Action) {
			return nil, callOut{}, fmt.Errorf("%s is not run: nothing here could start Home Assistant again", in.Action)
		}

		services, err := r.ha.Core.GetServices(ctx)
		if err != nil {
			return nil, callOut{}, fmt.Errorf("reading the actions: %w", err)
		}
		a, known := services.Answer[domain][name]
		if !known {
			return nil, callOut{}, fmt.Errorf("there is no action %s: service_list lists them", in.Action)
		}
		fields := actionFields(a.Fields)
		for _, fieldName := range slices.Sorted(maps.Keys(fields)) {
			if _, given := in.Data[fieldName]; isTrue(fields[fieldName]["required"]) && !given {
				return nil, callOut{}, fmt.Errorf("%s needs %s in its data", in.Action, fieldName)
			}
		}
		if a.Target == nil && !in.Target.empty() {
			return nil, callOut{}, fmt.Errorf("%s takes no target: what it acts on, if anything, goes in its data", in.Action)
		}

		h, err := r.home(ctx)
		if err != nil {
			return nil, callOut{}, err
		}
		var sent *homeassistant.FieldsTarget
		var reached []homeassistant.EntityID
		if !in.Target.empty() {
			var ids homeassistant.TargetFieldsTarget
			if ids, err = r.targetIDs(ctx, h, in.Target); err != nil {
				return nil, callOut{}, err
			}
			var got homeassistant.ExtractFromTargetResponse
			if got, err = r.ha.Core.ExtractFromTarget(ctx, homeassistant.ExtractFromTargetFields{Target: &ids, ExpandGroup: new(true)}); err != nil {
				return nil, callOut{}, fmt.Errorf("working out what the target reaches: %w", err)
			}
			if got.Answer != nil {
				// Home Assistant skips an entity it cannot reach now
				for _, entity := range got.Answer.ReferencedEntities {
					if e := homeassistant.EntityID(entity); h.state[e] != nil && h.state[e].State != "unavailable" && h.actsOn(a.Target["entity"], e) {
						reached = append(reached, e)
					}
				}
			}
			slices.Sort(reached)
			if len(reached) == 0 {
				return nil, callOut{}, fmt.Errorf("the target reaches nothing %s acts on that is available now, so it was not run", in.Action)
			}
			sent = &homeassistant.FieldsTarget{EntityId: orNone(ids.EntityId), DeviceId: orNone(ids.DeviceId), AreaId: orNone(ids.AreaId), FloorId: orNone(ids.FloorId), LabelId: orNone(ids.LabelId)}
		}

		done := &changes{dry: in.DryRun}
		switch {
		case len(reached) > 5:
			done.did("ran %s on %d entities", in.Action, len(reached))
		case len(reached) > 0:
			names := make([]string, 0, len(reached))
			for _, entity := range reached {
				names = append(names, string(entity))
			}
			done.did("ran %s on %s", in.Action, joined(names))
		default:
			done.did("ran %s", in.Action)
		}
		out := callOut{Changed: true, Changes: done.list(), ActsOn: h.actedOn(reached)}
		if a.Target != nil && in.Target.empty() && !slices.ContainsFunc(targetKeys, func(k string) bool { _, given := in.Data[k]; return given }) {
			// Home Assistant runs an action that acts on its target without one, and does nothing
			out.Note = fmt.Sprintf("no target was given, and %s acts on what its target reaches, so it may do nothing", in.Action)
		}
		if in.DryRun {
			return nil, out, nil
		}

		fieldsSent := homeassistant.CallServiceFields{Domain: domain, Service: name, ServiceData: in.Data, Target: sent}
		if a.Response != nil {
			fieldsSent.ReturnResponse = new(true)
		}
		wait := waitFor(in.Wait)
		running, cancel := context.WithTimeout(ctx, wait)
		answered, err := r.ha.Core.CallService(running, fieldsSent)
		cancel()
		switch {
		case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
			out.Note = fmt.Sprintf("it is still running after %s, and goes on", wait)
		case err != nil:
			return nil, callOut{}, fmt.Errorf("running %s: %w", in.Action, err)
		case answered.Answer != nil:
			out.Response = answered.Answer.Response
		}

		if len(reached) > 0 {
			if h, err = r.home(ctx); err != nil {
				return nil, out, err
			}
			out.ActsOn = h.actedOn(reached)
		}

		return nil, out, nil
	})
}
