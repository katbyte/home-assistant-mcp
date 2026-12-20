package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// helperKind is one kind of helper, as Settings > Devices & services > Helpers makes it: what the tools call it, the domain Home Assistant
// keeps it under, the settings it takes beyond a name and an icon, the ones it cannot do without, and its commands.
type helperKind struct {
	kind, domain, called   string
	settings, needs        []string
	create, update, remove command
}

// command is one of the client's commands that takes a record: check refuses a record that does not fit its fields, and send sends it.
type command struct {
	check func(record map[string]any) error
	send  func(ctx context.Context, record map[string]any) error
}

// commandOf is a command of the client as one that takes a record, so that every kind of helper is changed the same way.
func commandOf[F, A any](call func(context.Context, F) (A, error)) command {
	fit := func(record map[string]any) (F, error) {
		var fields F
		raw, err := json.Marshal(record)
		if err == nil {
			err = json.Unmarshal(raw, &fields)
		}

		return fields, unfit(err)
	}

	return command{
		check: func(record map[string]any) error {
			_, err := fit(record)

			return err
		},
		send: func(ctx context.Context, record map[string]any) error {
			fields, err := fit(record)
			if err != nil {
				return err
			}
			_, err = call(ctx, fields)

			return err
		},
	}
}

// unfit is a setting of the wrong kind said in words: initial is a whole number, not 2.5.
func unfit(err error) error {
	var wrong *json.UnmarshalTypeError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &wrong):
		return fmt.Errorf("%s is %s, not %s", cmp.Or(wrong.Field, "one of the settings"), typeWords(wrong.Type), valueWords(wrong.Value))
	default:
		return fmt.Errorf("the settings do not fit: %w", err)
	}
}

// typeWords is what a setting holds, in words.
func typeWords(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Pointer:
		return typeWords(t.Elem())
	case reflect.Bool:
		return "true or false"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "a whole number"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.String:
		return "text"
	case reflect.Slice, reflect.Array:
		return "a list"
	default:
		return "a record"
	}
}

// valueWords is what was given for a setting, in words.
func valueWords(v string) string {
	switch v {
	case "string":
		return "text"
	case "bool":
		return "true or false"
	case "array":
		return "a list"
	case "object":
		return "a record"
	case "number":
		return "a number"
	default:
		return strings.TrimPrefix(v, "number ")
	}
}

// helperKinds are the kinds of helper Home Assistant makes in the app, each with the settings its own page offers.
func (r *registry) helperKinds() []helperKind {
	ha := r.ha

	return []helperKind{
		{kind: "toggle", domain: "input_boolean", called: "toggle", settings: []string{"initial"}, create: commandOf(ha.InputBoolean.Create), update: commandOf(ha.InputBoolean.Update), remove: commandOf(ha.InputBoolean.Delete)},
		{kind: "button", domain: "input_button", called: "button", create: commandOf(ha.InputButton.Create), update: commandOf(ha.InputButton.Update), remove: commandOf(ha.InputButton.Delete)},
		{
			kind: "number", domain: "input_number", called: "number", settings: []string{"min", "max", "step", "initial", "mode", "unit_of_measurement", "device_class"}, needs: []string{"min", "max"},
			create: commandOf(ha.InputNumber.Create), update: commandOf(ha.InputNumber.Update), remove: commandOf(ha.InputNumber.Delete),
		},
		{
			kind: "dropdown", domain: "input_select", called: "dropdown", settings: []string{"options", "initial"}, needs: []string{"options"},
			create: commandOf(ha.InputSelect.Create), update: commandOf(ha.InputSelect.Update), remove: commandOf(ha.InputSelect.Delete),
		},
		{
			kind: "text", domain: "input_text", called: "text", settings: []string{"min", "max", "initial", "pattern", "mode", "unit_of_measurement"},
			create: commandOf(ha.InputText.Create), update: commandOf(ha.InputText.Update), remove: commandOf(ha.InputText.Delete),
		},
		{
			kind: "datetime", domain: "input_datetime", called: "date and time", settings: []string{"has_date", "has_time", "initial"},
			create: commandOf(ha.InputDatetime.Create), update: commandOf(ha.InputDatetime.Update), remove: commandOf(ha.InputDatetime.Delete),
		},
		{
			kind: "counter", domain: "counter", called: "counter", settings: []string{"initial", "minimum", "maximum", "step", "restore"},
			create: commandOf(ha.Counter.Create), update: commandOf(ha.Counter.Update), remove: commandOf(ha.Counter.Delete),
		},
		{kind: "timer", domain: "timer", called: "timer", settings: []string{"duration", "restore"}, create: commandOf(ha.Timer.Create), update: commandOf(ha.Timer.Update), remove: commandOf(ha.Timer.Delete)},
		{
			kind: "schedule", domain: "schedule", called: "schedule", settings: []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"},
			create: commandOf(ha.Schedule.Create), update: commandOf(ha.Schedule.Update), remove: commandOf(ha.Schedule.Delete),
		},
	}
}

// helperKindsAsked are the kinds of helper asked for, by what the tools call them or their domain: every kind when none is.
func (r *registry) helperKindsAsked(asked string) ([]helperKind, error) {
	kinds := r.helperKinds()
	if asked == "" {
		return kinds, nil
	}

	for _, k := range kinds {
		if strings.EqualFold(asked, k.kind) || strings.EqualFold(asked, k.domain) {
			return []helperKind{k}, nil
		}
	}
	names := make([]string, 0, len(kinds))
	for _, k := range kinds {
		names = append(names, k.kind)
	}

	return nil, fmt.Errorf("there is no kind of helper %q: it is one of %s", asked, strings.Join(names, ", "))
}

// settingsFor refuses settings a kind of helper does not take.
func (k helperKind) settingsFor(settings map[string]any) error {
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		if slices.Contains(k.settings, name) {
			continue
		}
		if len(k.settings) == 0 {
			return fmt.Errorf("a %s takes no settings beyond its name and icon, so not %s", k.called, name)
		}

		return fmt.Errorf("%s is not a setting of a %s, which takes %s", name, k.called, joined(k.settings))
	}

	return nil
}

// neededIn refuses a record missing a setting a kind of helper cannot do without.
func (k helperKind) neededIn(record map[string]any) error {
	for _, name := range k.needs {
		if record[name] == nil {
			return fmt.Errorf("a %s needs %s", k.called, joined(k.needs))
		}
	}

	return nil
}

// helperRow is one helper as Home Assistant keeps it, with its kind and its entity.
type helperRow struct {
	kind   helperKind
	record map[string]any
	entity homeassistant.EntityID
}

func (row helperRow) id() string   { return text(row.record["id"]) }
func (row helperRow) name() string { return text(row.record["name"]) }

// said is a helper as a change names it: the counter "Cups" (counter.cups).
func (row helperRow) said() string {
	if row.entity == "" {
		return fmt.Sprintf("the %s %q", row.kind.called, row.name())
	}

	return fmt.Sprintf("the %s %q (%s)", row.kind.called, row.name(), row.entity)
}

// helperOut is a helper as the helper tools answer it: its kind, its entity and what it is now, and what it was made with.
type helperOut struct {
	Kind     string                 `json:"kind"`
	ID       string                 `json:"id"                  jsonschema:"what Home Assistant keeps it by"`
	EntityID homeassistant.EntityID `json:"entity_id,omitempty" jsonschema:"its entity, which automations and actions name it by"`
	Name     string                 `json:"name"`
	Icon     string                 `json:"icon,omitempty"`
	State    string                 `json:"state,omitempty"     jsonschema:"what it is now"`
	Settings map[string]any         `json:"settings,omitempty"  jsonschema:"what it was made with beyond its name and icon, as helper_create takes them"`

	Integration bool `json:"integration,omitempty" jsonschema:"set up as an integration, as a group or a template is: its kind is the integration and its id the setup, which integration_options changes and integration_delete removes"`
}

func (h *home) helperOut(row helperRow) helperOut {
	out := helperOut{Kind: row.kind.kind, ID: row.id(), EntityID: row.entity, Name: row.name(), Icon: text(row.record["icon"])}
	if s := h.state[row.entity]; s != nil {
		out.State = s.State
	}
	for name, value := range row.record {
		if name == "id" || name == "name" || name == "icon" {
			continue
		}
		if out.Settings == nil {
			out.Settings = map[string]any{}
		}
		out.Settings[name] = value
	}

	return out
}

// helpersOf are the helpers of some kinds made in the app, read as Home Assistant keeps them: a change sends a helper whole, and a record read
// through the client's types would lose a setting left out, as the start of a toggle that keeps its state over a restart. With no home, no
// helper's entity is found.
func (r *registry) helpersOf(ctx context.Context, h *home, kinds []helperKind) ([]helperRow, error) {
	entity := map[string]homeassistant.EntityID{}
	if h != nil {
		for _, e := range h.entities {
			entity[e.Platform+"/"+e.UniqueId] = e.EntityId
		}
	}

	var rows []helperRow
	for _, k := range kinds {
		var records []map[string]any
		if err := r.conn.Call(ctx, k.domain+"/list", nil, &records); err != nil {
			return nil, fmt.Errorf("reading the %s helpers: %w", k.called, err)
		}
		for _, record := range records {
			rows = append(rows, helperRow{kind: k, record: record, entity: entity[k.domain+"/"+text(record["id"])]})
		}
	}

	return rows, nil
}

// setUpHelpers are the helpers set up as an integration, as a group, a template or a utility meter is: one for each of its entities, as the
// app's Helpers page lists them. Their settings are its options, which only integration_options reads, so none are given.
func (r *registry) setUpHelpers(ctx context.Context, h *home) ([]helperOut, error) {
	got, err := r.ha.ConfigEntries.Get(ctx, homeassistant.ConfigEntriesGetFields{TypeFilter: []string{"helper"}})
	if err != nil {
		return nil, fmt.Errorf("reading the helpers set up as integrations: %w", err)
	}

	var out []helperOut
	for _, e := range got.Answer {
		if e.Source == "ignore" {
			continue
		}

		row := helperOut{Kind: e.Domain, ID: string(e.EntryId), Name: e.Title, Integration: true}
		entities := 0
		for _, entity := range h.entities {
			if entity.ConfigEntryId != e.EntryId {
				continue
			}
			one := row
			one.EntityID = entity.EntityId
			if s := h.state[entity.EntityId]; s != nil {
				one.State = s.State
			}
			out, entities = append(out, one), entities+1
		}
		if entities == 0 {
			out = append(out, row)
		}
	}

	return out, nil
}

// setUpAsked says how to change a helper set up as an integration, when that is what was asked for; nil when none goes by it.
func (r *registry) setUpAsked(ctx context.Context, h *home, asked string) error {
	setUp, err := r.setUpHelpers(ctx, h)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(setUp, func(row helperOut) bool {
		return string(row.EntityID) == asked || row.ID == asked || sameName(row.Name, asked)
	})
	if i < 0 {
		return nil
	}

	row := setUp[i]

	return fmt.Errorf("the %s %q is set up as an integration: integration_options %s changes it and integration_delete removes it", row.Kind, row.Name, row.ID)
}

// helperAsked is the one helper asked for, by entity_id, name or id. An entity_id names its kind, so only that kind is read.
func (r *registry) helperAsked(ctx context.Context, h *home, asked string) (helperRow, error) {
	kinds := r.helperKinds()
	if domain, _, found := strings.Cut(asked, "."); found {
		if i := slices.IndexFunc(kinds, func(k helperKind) bool { return k.domain == domain }); i >= 0 {
			kinds = kinds[i : i+1]
		}
	}
	rows, err := r.helpersOf(ctx, h, kinds)
	if err != nil {
		return helperRow{}, err
	}

	if i := slices.IndexFunc(rows, func(row helperRow) bool { return string(row.entity) == asked || row.id() == asked }); i >= 0 {
		return rows[i], nil
	}
	var named []helperRow
	for _, row := range rows {
		if sameName(row.name(), asked) {
			named = append(named, row)
		}
	}
	switch len(named) {
	case 0:
		if err := r.setUpAsked(ctx, h, asked); err != nil {
			return helperRow{}, err
		}

		return helperRow{}, fmt.Errorf("no helper made in the app goes by %q: helper_list lists them", asked)
	case 1:
		return named[0], nil
	default:
		said := make([]string, 0, len(named))
		for _, row := range named {
			said = append(said, row.said())
		}

		return helperRow{}, fmt.Errorf("%d helpers go by %q: ask for one by its entity_id, %s", len(named), asked, joined(said))
	}
}

// helperBack is a helper read back after a change, as Home Assistant now keeps it.
func (r *registry) helperBack(ctx context.Context, k helperKind, id string) (*home, helperRow, error) {
	h, err := r.home(ctx)
	if err != nil {
		return nil, helperRow{}, err
	}
	rows, err := r.helpersOf(ctx, h, []helperKind{k})
	if err != nil {
		return nil, helperRow{}, err
	}
	if i := slices.IndexFunc(rows, func(row helperRow) bool { return row.id() == id }); i >= 0 {
		return h, rows[i], nil
	}

	return nil, helperRow{}, fmt.Errorf("the %s %s was changed, but is no longer listed", k.called, id)
}

// settingSaid is a setting changed, said in words.
func settingSaid(name string, value any) string {
	switch value.(type) {
	case []any, map[string]any:
		return "changed its " + name
	default:
		raw, _ := json.Marshal(value)

		return fmt.Sprintf("set its %s to %s", name, raw)
	}
}

// helperSettings describes the settings each kind of helper takes, for the tools that make and change them.
const helperSettings = "by kind: toggle initial (true or false; left out, it keeps its state over a restart); number min and max (needed), step, initial, mode (slider or box), unit_of_measurement, device_class; dropdown options (needed, a list), initial; text min and max (its length), initial, pattern, mode (text or password), unit_of_measurement; datetime has_date, has_time, initial; counter initial, minimum, maximum, step, restore; timer duration (00:05:00), restore; schedule monday to sunday, each a list of {from, to, data} as {from: 07:00:00, to: 09:00:00}; button none"

func registerHelperTools(r *registry) {
	type listIn struct {
		Kind  string `json:"kind,omitempty"  jsonschema:"only this kind: toggle, button, number, dropdown, text, datetime, counter, timer or schedule, or the integration of one set up as one, such as group"`
		Query string `json:"query,omitempty" jsonschema:"only those whose name or entity_id has this in it"`
		mcpregistry.PageIn
	}
	type listOut struct {
		Helpers []helperOut `json:"helpers" jsonschema:"by kind, then by name; those set up as integrations last"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "helper_list",
		Description: "List the helpers, as Settings > Devices & services > Helpers does: toggles, buttons, numbers, dropdowns, texts, dates and times, counters, timers and schedules, each with its entity, what it is now and its settings, and those set up as an integration, such as a group, a template or a utility meter, whose settings are that integration's options.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
		kinds, unknown := r.helperKindsAsked(in.Kind)
		h, err := r.home(ctx)
		if err != nil {
			return nil, listOut{}, err
		}
		rows, err := r.helpersOf(ctx, h, kinds)
		if err != nil {
			return nil, listOut{}, err
		}

		order := map[string]int{}
		for i, k := range r.helperKinds() {
			order[k.kind] = i
		}
		found := []helperOut{}
		for _, row := range rows {
			if has(in.Query, row.name(), string(row.entity)) {
				found = append(found, h.helperOut(row))
			}
		}

		if in.Kind == "" || unknown != nil {
			setUp, err := r.setUpHelpers(ctx, h)
			if err != nil {
				return nil, listOut{}, err
			}
			domains := map[string]bool{}
			for _, row := range setUp {
				domains[row.Kind] = true
				if (unknown == nil || strings.EqualFold(row.Kind, in.Kind)) && has(in.Query, row.Name, string(row.EntityID)) {
					order[row.Kind] = len(kinds)
					found = append(found, row)
				}
			}
			if unknown != nil && !slices.ContainsFunc(slices.Collect(maps.Keys(domains)), func(d string) bool { return strings.EqualFold(d, in.Kind) }) {
				if len(domains) == 0 {
					return nil, listOut{}, unknown
				}

				return nil, listOut{}, fmt.Errorf("%w; or the integration of one set up as one: %s", unknown, joined(slices.Sorted(maps.Keys(domains))))
			}
		}
		slices.SortFunc(found, func(a, b helperOut) int {
			return cmp.Or(cmp.Compare(order[a.Kind], order[b.Kind]), cmp.Compare(a.Kind, b.Kind), cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.EntityID, b.EntityID), cmp.Compare(a.ID, b.ID))
		})

		var out listOut
		out.Helpers, out.PageOut = mcpregistry.Page(found, in.PageIn)

		return nil, out, nil
	})

	type createIn struct {
		Kind     string         `json:"kind"               jsonschema:"toggle, button, number, dropdown, text, datetime, counter, timer or schedule"`
		Name     string         `json:"name"`
		Icon     string         `json:"icon,omitempty"     jsonschema:"an icon such as mdi:toggle-switch"`
		Settings map[string]any `json:"settings,omitempty" jsonschema:"what it is made with beyond its name and icon, by kind"`
		dryRunIn
	}
	type createOut struct {
		Changed bool       `json:"changed"          jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string   `json:"changes"`
		Helper  *helperOut `json:"helper,omitempty" jsonschema:"the helper as Home Assistant made it; absent with a dry run"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "helper_create",
		Description: "Make a helper, as Settings > Devices & services > Helpers does: a toggle, button, number, dropdown, text, date and time, counter, timer or schedule, with its settings " + helperSettings + ". Answers the helper made, with its entity.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, createOut, error) {
		if in.Kind == "" {
			return nil, createOut{}, errors.New("kind is needed: toggle, button, number, dropdown, text, datetime, counter, timer or schedule")
		}
		kinds, err := r.helperKindsAsked(in.Kind)
		if err != nil {
			return nil, createOut{}, err
		}
		k := kinds[0]
		name := strings.TrimSpace(in.Name)
		if name == "" {
			return nil, createOut{}, fmt.Errorf("a %s needs a name", k.called)
		}
		if err := k.settingsFor(in.Settings); err != nil {
			return nil, createOut{}, err
		}

		record := map[string]any{"name": name}
		for setting, value := range in.Settings {
			if value != nil {
				record[setting] = value
			}
		}
		if in.Icon != "" {
			record["icon"] = in.Icon
		}
		if err := k.neededIn(record); err != nil {
			return nil, createOut{}, err
		}
		if err := k.create.check(record); err != nil {
			return nil, createOut{}, err
		}

		done := &changes{dry: in.DryRun}
		out := createOut{Changed: true}
		if done.did("made the %s %q", k.called, name) {
			before, err := r.helpersOf(ctx, nil, kinds)
			if err != nil {
				return nil, out, err
			}
			if err := k.create.send(ctx, record); err != nil {
				return nil, out, fmt.Errorf("making the %s %q: %w", k.called, name, err)
			}

			h, err := r.home(ctx)
			if err != nil {
				return nil, out, err
			}
			after, err := r.helpersOf(ctx, h, kinds)
			if err != nil {
				return nil, out, err
			}
			for _, row := range after {
				if !slices.ContainsFunc(before, func(b helperRow) bool { return b.id() == row.id() }) {
					made := h.helperOut(row)
					out.Helper = &made
					r.made(ctx, "helper", k.domain+"/"+row.id(), helperName(row))
				}
			}
			if out.Helper == nil {
				return nil, out, fmt.Errorf("the %s %q was made, but is not listed", k.called, name)
			}
		}
		out.Changes = done.list()

		return nil, out, nil
	})

	type updateIn struct {
		Helper   string         `json:"helper"             jsonschema:"the helper to change, by entity_id, name or id"`
		Name     string         `json:"name,omitempty"     jsonschema:"a new name"`
		Icon     string         `json:"icon,omitempty"     jsonschema:"an icon such as mdi:counter; none for none"`
		Settings map[string]any `json:"settings,omitempty" jsonschema:"the settings to change, as helper_create takes them; null takes one away, as a counter's maximum"`
		dryRunIn
	}
	type updateOut struct {
		Changed bool      `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string  `json:"changes"`
		Helper  helperOut `json:"helper"  jsonschema:"the helper read back afterwards; with a dry run, as it is now"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "helper_update",
		Description: "Change a helper made in the app: rename it, change its icon, or change its settings, as helper_create takes them. Settings not given are kept. Answers the helper read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		if in.Name == "" && in.Icon == "" && len(in.Settings) == 0 {
			return nil, updateOut{}, errors.New("nothing was given to change")
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		row, err := r.helperAsked(ctx, h, in.Helper)
		if err != nil {
			return nil, updateOut{}, err
		}
		k := row.kind
		if err := k.settingsFor(in.Settings); err != nil {
			return nil, updateOut{}, err
		}

		record := maps.Clone(row.record)
		var said []string
		if name := strings.TrimSpace(in.Name); name != "" && name != row.name() {
			record["name"], said = name, append(said, fmt.Sprintf("renamed it %q", name))
		}
		switch {
		case strings.EqualFold(in.Icon, "none"):
			if record["icon"] != nil {
				delete(record, "icon")
				said = append(said, "took its icon away")
			}
		case in.Icon != "" && in.Icon != text(record["icon"]):
			record["icon"], said = in.Icon, append(said, "made its icon "+in.Icon)
		}
		for _, setting := range slices.Sorted(maps.Keys(in.Settings)) {
			value := in.Settings[setting]
			switch {
			case value == nil:
				if record[setting] != nil {
					delete(record, setting)
					said = append(said, "took its "+setting+" away")
				}
			case !reflect.DeepEqual(normal(record[setting]), normal(value)):
				record[setting], said = value, append(said, settingSaid(setting, value))
			}
		}
		if err := k.neededIn(record); err != nil {
			return nil, updateOut{}, err
		}
		delete(record, "id")
		record[k.domain+"_id"] = row.id()
		if err := k.update.check(record); err != nil {
			return nil, updateOut{}, err
		}

		done := &changes{dry: in.DryRun}
		out := updateOut{Helper: h.helperOut(row)}
		if len(said) > 0 && done.did("changed %s: %s", row.said(), strings.Join(said, ", ")) {
			if err := r.keepHelper(ctx, row); err != nil {
				return nil, out, err
			}
			if err := k.update.send(ctx, record); err != nil {
				return nil, out, fmt.Errorf("changing %s: %w", row.said(), err)
			}
			back, now, err := r.helperBack(ctx, k, row.id())
			if err != nil {
				return nil, out, err
			}
			out.Helper = back.helperOut(now)
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type deleteIn struct {
		Helpers []string `json:"helpers" jsonschema:"the helpers to remove, by entity_id, name or id"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "helper_delete",
		Description: "Remove helpers made in the app, and their entities. Every one asked for is found before any is removed. An automation, script or dashboard that names one is left naming an entity that is gone.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		if len(in.Helpers) == 0 {
			return nil, out, errors.New("no helpers were given to remove")
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}

		var gone []helperRow
		for _, asked := range in.Helpers {
			row, err := r.helperAsked(ctx, h, asked)
			if err != nil {
				return nil, out, err
			}
			if !slices.ContainsFunc(gone, func(g helperRow) bool { return g.kind.domain == row.kind.domain && g.id() == row.id() }) {
				gone = append(gone, row)
			}
		}

		done := &changes{dry: in.DryRun}
		for _, row := range gone {
			if !done.did("removed %s", row.said()) {
				continue
			}
			if err := r.keepHelper(ctx, row); err != nil {
				return nil, out, err
			}
			if err := row.kind.remove.send(ctx, map[string]any{row.kind.domain + "_id": row.id()}); err != nil {
				return nil, out, fmt.Errorf("removing %s: %w", row.said(), err)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}
