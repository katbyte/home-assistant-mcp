package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// sameName is whether two names are one to Home Assistant, which tells an area, floor or label's names apart by neither case nor spaces.
func sameName(a, b string) bool {
	plain := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), " ", "") }

	return plain(a) == plain(b)
}

// pick is the one of a kind asked for by its id or its exact name, whatever its case; lister is the tool that lists them.
func pick[T any](kind, lister string, list []T, asked string, id, name func(*T) string) (*T, error) {
	var found []*T
	for i := range list {
		if id(&list[i]) == asked {
			return &list[i], nil
		}
		if strings.EqualFold(name(&list[i]), asked) {
			found = append(found, &list[i])
		}
	}

	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no %s has the id or the name %q: %s lists them", kind, asked, lister)
	case 1:
		return found[0], nil
	}
	ids := make([]string, 0, len(found))
	for _, f := range found {
		ids = append(ids, id(f))
	}

	return nil, fmt.Errorf("%d %s are named %q: ask for one by its id, %s", len(found), kinds(kind), asked, strings.Join(ids, " or "))
}

// kinds is more than one of a kind, as "areas" or "categories".
func kinds(kind string) string {
	if stem, ok := strings.CutSuffix(kind, "y"); ok {
		return stem + "ies"
	}

	return kind + "s"
}

// picks is each one of a kind asked for, once, in the order asked.
func picks[T any](kind, lister string, list []T, asked []string, id, name func(*T) string) ([]*T, error) {
	if len(asked) == 0 {
		return nil, fmt.Errorf("name the %s, by id or name", kinds(kind))
	}

	out := make([]*T, 0, len(asked))
	for _, one := range asked {
		found, err := pick(kind, lister, list, one, id, name)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, found) {
			out = append(out, found)
		}
	}

	return out, nil
}

// nameTaken refuses a name another of a kind has, as Home Assistant would; except is the id of the one being renamed.
func nameTaken[T any](kind string, list []T, name string, id, nameOf func(*T) string, except string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("give the %s a name", kind)
	}
	for i := range list {
		if id(&list[i]) != except && sameName(nameOf(&list[i]), name) {
			return fmt.Errorf("the %s %s is already named %q, which Home Assistant takes as the same name", kind, id(&list[i]), nameOf(&list[i]))
		}
	}

	return nil
}

// cleaned is names as Home Assistant keeps them: trimmed, without empty ones or repeats, sorted.
func cleaned(names []string) []string {
	out := []string{}
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)

	return out
}

// aliasesSent is the aliases to send, cleaned, as the client takes them; an empty list, never nil, so that none clears them.
func aliasesSent(names []string) []any {
	kept := cleaned(names)
	out := make([]any, 0, len(kept))
	for _, n := range kept {
		out = append(out, n)
	}

	return out
}

// sensorFor refuses an entity that is not the kind of sensor an area takes for its temperature or its humidity.
func (h *home) sensorFor(id, class string) error {
	s := h.state[homeassistant.EntityID(id)]
	if s == nil {
		return fmt.Errorf("no entity is %s", id)
	}
	if domainOf(s.EntityId) != "sensor" || text(s.Attributes["device_class"]) != class {
		return fmt.Errorf("%s is not a %s sensor, which is what an area takes", id, class)
	}

	return nil
}

func areaID(a *homeassistant.Area) string      { return string(a.AreaId) }
func areaNamed(a *homeassistant.Area) string   { return a.Name }
func floorID(f *homeassistant.Floor) string    { return string(f.FloorId) }
func floorNamed(f *homeassistant.Floor) string { return f.Name }

// findArea is the area asked for by its id or its exact name, whatever its case.
func (h *home) findArea(asked string) (*homeassistant.Area, error) {
	return pick("area", "area_list", h.areas, asked, areaID, areaNamed)
}

// areaOut is an area as the tools that change areas read it back.
type areaOut struct {
	AreaID      homeassistant.AreaID    `json:"area_id"`
	Name        string                  `json:"name"`
	Floor       string                  `json:"floor,omitempty"       jsonschema:"the floor it is on, by name"`
	Icon        string                  `json:"icon,omitempty"`
	Aliases     []string                `json:"aliases,omitempty"     jsonschema:"other names a voice assistant knows it by"`
	Labels      []homeassistant.LabelID `json:"labels,omitempty"`
	Temperature string                  `json:"temperature,omitempty" jsonschema:"the sensor whose temperature is the area's"`
	Humidity    string                  `json:"humidity,omitempty"    jsonschema:"the sensor whose humidity is the area's"`
}

func (h *home) areaOut(a *homeassistant.Area) areaOut {
	out := areaOut{AreaID: a.AreaId, Name: a.Name, Icon: a.Icon, Aliases: cleaned(a.Aliases), Labels: a.Labels, Temperature: text(a.TemperatureEntityId), Humidity: text(a.HumidityEntityId)}
	if f := h.floor[a.FloorId]; f != nil {
		out.Floor = f.Name
	}

	return out
}

// floorOut is a floor as the floor tools answer it.
type floorOut struct {
	FloorID homeassistant.FloorID `json:"floor_id"`
	Name    string                `json:"name"`
	Level   *int                  `json:"level,omitempty"   jsonschema:"0 is the ground floor, 1 the one above, -1 the one below; absent for none"`
	Icon    string                `json:"icon,omitempty"`
	Aliases []string              `json:"aliases,omitempty" jsonschema:"other names a voice assistant knows it by"`
	Areas   int                   `json:"areas"             jsonschema:"how many areas are on it"`
}

func (h *home) floorOut(f *homeassistant.Floor) floorOut {
	out := floorOut{FloorID: f.FloorId, Name: f.Name, Level: f.Level, Icon: f.Icon, Aliases: cleaned(f.Aliases)}
	for _, a := range h.areas {
		if a.FloorId == f.FloorId {
			out.Areas++
		}
	}

	return out
}

// levelOrder is where a floor's level sorts: by the level, and a floor given none after every other.
func levelOrder(level *int) int {
	if level != nil {
		return *level
	}

	return math.MaxInt
}

// within is how many devices and entities of their own are in an area, said, as "2 devices and 1 entity".
func (h *home) within(id homeassistant.AreaID) string {
	var devices, entities int
	for _, d := range h.devices {
		if d.AreaId == id {
			devices++
		}
	}
	for _, e := range h.entities {
		if e.AreaId == id {
			entities++
		}
	}

	return many(devices, "device", "devices") + " and " + many(entities, "entity", "entities")
}

func registerAreaWriteTools(r *registry) {
	type createIn struct {
		Name        string   `json:"name"`
		Floor       string   `json:"floor,omitempty"       jsonschema:"the floor it is on, by name or floor_id"`
		Icon        string   `json:"icon,omitempty"        jsonschema:"an icon such as mdi:sofa"`
		Aliases     []string `json:"aliases,omitempty"     jsonschema:"other names a voice assistant knows it by"`
		Labels      []string `json:"labels,omitempty"      jsonschema:"labels to put on it, by id or name"`
		Temperature string   `json:"temperature,omitempty" jsonschema:"a temperature sensor in it, by entity_id, whose reading is the area's"`
		Humidity    string   `json:"humidity,omitempty"    jsonschema:"a humidity sensor in it, by entity_id, whose reading is the area's"`
		dryRunIn
	}
	type createOut struct {
		Changed bool     `json:"changed"        jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
		Area    *areaOut `json:"area,omitempty" jsonschema:"the area as Home Assistant made it; absent with a dry run"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "area_create",
		Description: "Make an area, a room or a part of the home, as Settings > Areas does: its name, the floor it is on, an icon, other names for voice, labels, and the sensors that say its temperature and humidity. Devices and entities are put in it from their own settings.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, createOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, createOut{}, err
		}
		if err := nameTaken("area", h.areas, in.Name, areaID, areaNamed, ""); err != nil {
			return nil, createOut{}, err
		}

		fields := homeassistant.ConfigAreaRegistryCreateFields{Name: strings.TrimSpace(in.Name), Icon: in.Icon, Aliases: aliasesSent(in.Aliases)}
		if in.Floor != "" {
			f, pickErr := pick("floor", "floor_list", h.floors, in.Floor, floorID, floorNamed)
			if pickErr != nil {
				return nil, createOut{}, pickErr
			}
			fields.FloorId = f.FloorId
		}
		if fields.Labels, err = r.labelsAsked(ctx, in.Labels); err != nil {
			return nil, createOut{}, err
		}
		for _, s := range []struct {
			id, class string
			to        *client.Nullable[string]
		}{{in.Temperature, "temperature", &fields.TemperatureEntityId}, {in.Humidity, "humidity", &fields.HumidityEntityId}} {
			if s.id == "" {
				continue
			}
			if err := h.sensorFor(s.id, s.class); err != nil {
				return nil, createOut{}, err
			}
			*s.to = client.NullableOf(s.id)
		}

		done := &changes{dry: in.DryRun}
		out := createOut{Changed: true}
		if done.did("made the area %s", fields.Name) {
			made, err := r.ha.ConfigAreaRegistry.Create(ctx, fields)
			if err != nil {
				return nil, out, fmt.Errorf("making the area %s: %w", fields.Name, err)
			}
			if made.Answer == nil {
				return nil, out, errors.New("no answer came of the area made")
			}
			r.madeListed(ctx, "area", string(made.Answer.AreaId), made.Answer.Name)
			out.Area = new(h.areaOut(made.Answer))
		}
		out.Changes = done.list()

		return nil, out, nil
	})

	type updateIn struct {
		Area         string   `json:"area"                    jsonschema:"the area to change, by name or area_id"`
		Name         string   `json:"name,omitempty"          jsonschema:"a new name"`
		Floor        string   `json:"floor,omitempty"         jsonschema:"the floor to put it on, by name or floor_id, or none for no floor"`
		Icon         string   `json:"icon,omitempty"          jsonschema:"an icon such as mdi:sofa"`
		ResetIcon    bool     `json:"reset_icon,omitempty"    jsonschema:"take its icon away"`
		Aliases      []string `json:"aliases,omitempty"       jsonschema:"other names a voice assistant knows it by, in place of the ones it has; an empty list for none"`
		AddLabels    []string `json:"add_labels,omitempty"    jsonschema:"labels to put on it, by id or name"`
		RemoveLabels []string `json:"remove_labels,omitempty" jsonschema:"labels to take off it, by id or name"`
		Temperature  string   `json:"temperature,omitempty"   jsonschema:"a temperature sensor in it, by entity_id, whose reading is the area's; none for none"`
		Humidity     string   `json:"humidity,omitempty"      jsonschema:"a humidity sensor in it, by entity_id, whose reading is the area's; none for none"`
		dryRunIn
	}
	type updateOut struct {
		Changed bool     `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
		Area    areaOut  `json:"area"    jsonschema:"the area read back afterwards; with a dry run, as it is now"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "area_update",
		Description: "Change an area as its settings in the app do: rename it, move it to another floor, give it an icon, other names for voice, labels, or the sensors that say its temperature and humidity. Answers the area read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		if in.Name == "" && in.Floor == "" && in.Icon == "" && !in.ResetIcon && in.Aliases == nil && len(in.AddLabels)+len(in.RemoveLabels) == 0 && in.Temperature == "" && in.Humidity == "" {
			return nil, updateOut{}, errors.New("nothing was given to change")
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		a, err := h.findArea(in.Area)
		if err != nil {
			return nil, updateOut{}, err
		}

		fields := homeassistant.ConfigAreaRegistryUpdateFields{AreaId: a.AreaId}
		var said []string
		if in.Name != "" && in.Name != a.Name {
			if err := nameTaken("area", h.areas, in.Name, areaID, areaNamed, string(a.AreaId)); err != nil {
				return nil, updateOut{}, err
			}
			fields.Name, said = in.Name, append(said, fmt.Sprintf("renamed it %q", in.Name))
		}
		switch {
		case strings.EqualFold(in.Floor, "none"):
			if a.FloorId != "" {
				fields.FloorId, said = client.Null[homeassistant.FloorID](), append(said, "took it off its floor")
			}
		case in.Floor != "":
			f, pickErr := pick("floor", "floor_list", h.floors, in.Floor, floorID, floorNamed)
			if pickErr != nil {
				return nil, updateOut{}, pickErr
			}
			if f.FloorId != a.FloorId {
				fields.FloorId, said = client.NullableOf(f.FloorId), append(said, "put it on "+f.Name)
			}
		}
		switch {
		case in.ResetIcon && a.Icon != "":
			fields.Icon, said = client.Null[string](), append(said, "took its icon away")
		case in.Icon != "" && in.Icon != a.Icon:
			fields.Icon, said = client.NullableOf(in.Icon), append(said, "gave it the icon "+in.Icon)
		}
		if in.Aliases != nil && !slices.Equal(cleaned(in.Aliases), cleaned(a.Aliases)) {
			fields.Aliases, said = aliasesSent(in.Aliases), append(said, "gave it the aliases "+cmp.Or(joined(cleaned(in.Aliases)), "none"))
		}

		add, err := r.labelsAsked(ctx, in.AddLabels)
		if err != nil {
			return nil, updateOut{}, err
		}
		remove, err := r.labelsAsked(ctx, in.RemoveLabels)
		if err != nil {
			return nil, updateOut{}, err
		}
		if labels, added, removed := relabelled(a.Labels, add, remove); len(added)+len(removed) > 0 {
			fields.Labels, said = append([]homeassistant.LabelID{}, labels...), append(said, saidLabels(added, removed))
		}

		for _, s := range []struct {
			asked, class, now string
			to                *client.Nullable[string]
		}{{in.Temperature, "temperature", text(a.TemperatureEntityId), &fields.TemperatureEntityId}, {in.Humidity, "humidity", text(a.HumidityEntityId), &fields.HumidityEntityId}} {
			switch {
			case strings.EqualFold(s.asked, "none"):
				if s.now != "" {
					*s.to, said = client.Null[string](), append(said, "has no sensor say its "+s.class)
				}
			case s.asked != "" && s.asked != s.now:
				if err := h.sensorFor(s.asked, s.class); err != nil {
					return nil, updateOut{}, err
				}
				*s.to, said = client.NullableOf(s.asked), append(said, "has "+s.asked+" say its "+s.class)
			}
		}

		done := &changes{dry: in.DryRun}
		out := updateOut{Area: h.areaOut(a)}
		if len(said) > 0 && done.didTo(a.Name, said) {
			if err := r.keepListed(ctx, "area", string(a.AreaId), a.Name); err != nil {
				return nil, out, err
			}
			got, err := r.ha.ConfigAreaRegistry.Update(ctx, fields)
			if err != nil {
				return nil, out, fmt.Errorf("changing the area %s: %w", a.Name, err)
			}
			if got.Answer != nil {
				out.Area = h.areaOut(got.Answer)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type deleteIn struct {
		Areas []string `json:"areas" jsonschema:"the areas to remove, by name or area_id"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "area_delete",
		Description: "Remove areas. What was in one is left in no area: its devices, and the entities given it apart from their device. Automations that name an area are not changed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		areas, err := picks("area", "area_list", h.areas, in.Areas, areaID, areaNamed)
		if err != nil {
			return nil, out, err
		}

		done := &changes{dry: in.DryRun}
		for _, a := range areas {
			if !done.did("removed the area %s and left %s in no area", a.Name, h.within(a.AreaId)) {
				continue
			}
			if err := r.keepListed(ctx, "area", string(a.AreaId), a.Name); err != nil {
				return nil, out, err
			}
			if _, err := r.ha.ConfigAreaRegistry.Delete(ctx, homeassistant.ConfigAreaRegistryDeleteFields{AreaId: a.AreaId}); err != nil {
				return nil, out, fmt.Errorf("removing the area %s: %w", a.Name, err)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}

func registerFloorTools(r *registry) {
	type listOut struct {
		Floors []floorOut `json:"floors" jsonschema:"from the lowest level up; floors given no level last"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "floor_list",
		Description: "List the floors of the home: each one's level, icon and how many areas are on it, from the lowest up.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpregistry.PageIn) (*mcp.CallToolResult, listOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, listOut{}, err
		}

		rows := make([]floorOut, 0, len(h.floors))
		for i := range h.floors {
			rows = append(rows, h.floorOut(&h.floors[i]))
		}
		slices.SortStableFunc(rows, func(a, b floorOut) int {
			return cmp.Or(cmp.Compare(levelOrder(a.Level), levelOrder(b.Level)), cmp.Compare(a.Name, b.Name))
		})

		var out listOut
		out.Floors, out.PageOut = mcpregistry.Page(rows, in)

		return nil, out, nil
	})

	type createIn struct {
		Name    string   `json:"name"`
		Level   *int     `json:"level,omitempty"   jsonschema:"0 for the ground floor, 1 for the one above, -1 for the one below"`
		Icon    string   `json:"icon,omitempty"    jsonschema:"an icon such as mdi:home-floor-1"`
		Aliases []string `json:"aliases,omitempty" jsonschema:"other names a voice assistant knows it by"`
		dryRunIn
	}
	type createOut struct {
		Changed bool      `json:"changed"         jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string  `json:"changes"`
		Floor   *floorOut `json:"floor,omitempty" jsonschema:"the floor as Home Assistant made it; absent with a dry run"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "floor_create",
		Description: "Make a floor of the home, as Settings > Areas does: its name, level, icon and other names for voice. area_update puts areas on it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, createOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, createOut{}, err
		}
		if err := nameTaken("floor", h.floors, in.Name, floorID, floorNamed, ""); err != nil {
			return nil, createOut{}, err
		}

		fields := homeassistant.ConfigFloorRegistryCreateFields{Name: strings.TrimSpace(in.Name), Aliases: aliasesSent(in.Aliases)}
		if in.Icon != "" {
			fields.Icon = client.NullableOf(in.Icon)
		}
		if in.Level != nil {
			fields.Level = client.NullableOf(*in.Level)
		}

		done := &changes{dry: in.DryRun}
		out := createOut{Changed: true}
		if done.did("made the floor %s", fields.Name) {
			made, err := r.ha.ConfigFloorRegistry.Create(ctx, fields)
			if err != nil {
				return nil, out, fmt.Errorf("making the floor %s: %w", fields.Name, err)
			}
			if made.Answer == nil {
				return nil, out, errors.New("no answer came of the floor made")
			}
			r.madeListed(ctx, "floor", string(made.Answer.FloorId), made.Answer.Name)
			out.Floor = new(h.floorOut(made.Answer))
		}
		out.Changes = done.list()

		return nil, out, nil
	})

	type updateIn struct {
		Floor     string   `json:"floor"                jsonschema:"the floor to change, by name or floor_id"`
		Name      string   `json:"name,omitempty"       jsonschema:"a new name"`
		Level     *int     `json:"level,omitempty"      jsonschema:"0 for the ground floor, 1 for the one above, -1 for the one below"`
		Icon      string   `json:"icon,omitempty"       jsonschema:"an icon such as mdi:home-floor-1"`
		ResetIcon bool     `json:"reset_icon,omitempty" jsonschema:"take its icon away"`
		Aliases   []string `json:"aliases,omitempty"    jsonschema:"other names a voice assistant knows it by, in place of the ones it has; an empty list for none"`
		dryRunIn
	}
	type updateOut struct {
		Changed bool     `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
		Floor   floorOut `json:"floor"   jsonschema:"the floor read back afterwards; with a dry run, as it is now"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "floor_update",
		Description: "Change a floor: rename it, or change its level, icon or other names for voice. Answers the floor read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		if in.Name == "" && in.Level == nil && in.Icon == "" && !in.ResetIcon && in.Aliases == nil {
			return nil, updateOut{}, errors.New("nothing was given to change")
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		f, err := pick("floor", "floor_list", h.floors, in.Floor, floorID, floorNamed)
		if err != nil {
			return nil, updateOut{}, err
		}

		fields := homeassistant.ConfigFloorRegistryUpdateFields{FloorId: f.FloorId}
		var said []string
		if in.Name != "" && in.Name != f.Name {
			if err := nameTaken("floor", h.floors, in.Name, floorID, floorNamed, string(f.FloorId)); err != nil {
				return nil, updateOut{}, err
			}
			fields.Name, said = in.Name, append(said, fmt.Sprintf("renamed it %q", in.Name))
		}
		if in.Level != nil && (f.Level == nil || *f.Level != *in.Level) {
			fields.Level, said = client.NullableOf(*in.Level), append(said, fmt.Sprintf("made its level %d", *in.Level))
		}
		switch {
		case in.ResetIcon && f.Icon != "":
			fields.Icon, said = client.Null[string](), append(said, "took its icon away")
		case in.Icon != "" && in.Icon != f.Icon:
			fields.Icon, said = client.NullableOf(in.Icon), append(said, "gave it the icon "+in.Icon)
		}
		if in.Aliases != nil && !slices.Equal(cleaned(in.Aliases), cleaned(f.Aliases)) {
			fields.Aliases, said = aliasesSent(in.Aliases), append(said, "gave it the aliases "+cmp.Or(joined(cleaned(in.Aliases)), "none"))
		}

		done := &changes{dry: in.DryRun}
		out := updateOut{Floor: h.floorOut(f)}
		if len(said) > 0 && done.didTo(f.Name, said) {
			if err := r.keepListed(ctx, "floor", string(f.FloorId), f.Name); err != nil {
				return nil, out, err
			}
			got, err := r.ha.ConfigFloorRegistry.Update(ctx, fields)
			if err != nil {
				return nil, out, fmt.Errorf("changing the floor %s: %w", f.Name, err)
			}
			if got.Answer != nil {
				out.Floor = h.floorOut(got.Answer)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type deleteIn struct {
		Floors []string `json:"floors" jsonschema:"the floors to remove, by name or floor_id"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "floor_delete",
		Description: "Remove floors. The areas that were on one are kept, on no floor, with everything in them.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		floors, err := picks("floor", "floor_list", h.floors, in.Floors, floorID, floorNamed)
		if err != nil {
			return nil, out, err
		}

		done := &changes{dry: in.DryRun}
		for _, f := range floors {
			if !done.did("removed the floor %s and left %s on no floor", f.Name, many(h.floorOut(f).Areas, "area", "areas")) {
				continue
			}
			if err := r.keepListed(ctx, "floor", string(f.FloorId), f.Name); err != nil {
				return nil, out, err
			}
			if _, err := r.ha.ConfigFloorRegistry.Delete(ctx, homeassistant.ConfigFloorRegistryDeleteFields{FloorId: f.FloorId}); err != nil {
				return nil, out, fmt.Errorf("removing the floor %s: %w", f.Name, err)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}
