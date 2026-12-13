package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// entityOut is one entity as a tool that changes entities reads it back.
type entityOut struct {
	entityRow
	Icon    string   `json:"icon,omitempty"    jsonschema:"the icon its owner gave it"`
	Aliases []string `json:"aliases,omitempty" jsonschema:"the names a voice assistant knows it by, its own among them where it is one"`
	Voice   bool     `json:"voice"             jsonschema:"whether Assist, the voice assistant, may see and control it"`
}

// entitiesAsked is every entity asked for that Home Assistant keeps a record of, each once, in the order asked.
func (h *home) entitiesAsked(asked []string) ([]*homeassistant.ConfigEntityRegistryListResultItem, error) {
	if len(asked) == 0 {
		return nil, errors.New("name the entities, by entity_id")
	}

	var out []*homeassistant.ConfigEntityRegistryListResultItem
	for _, one := range asked {
		e := h.registered[homeassistant.EntityID(one)]
		switch {
		case e == nil && h.state[homeassistant.EntityID(one)] != nil:
			return nil, fmt.Errorf("%s is written in configuration.yaml without a unique_id, so Home Assistant keeps no record of it to change: only that file can", one)
		case e == nil:
			return nil, fmt.Errorf("no entity is %s: entity_list finds one by a part of its name", one)
		}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}

	return out, nil
}

// exposed is whether each entity Assist may see is, by its id.
func (r *registry) exposed(ctx context.Context) (map[string]bool, error) {
	got, err := r.ha.HomeassistantExposeEntity.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading what Assist may see: %w", err)
	}

	out := map[string]bool{}
	if got.Answer != nil {
		for id, to := range got.Answer.ExposedEntities {
			out[id] = to.Conversation
		}
	}

	return out, nil
}

// entityChange is what one entity is to be sent, and what is said of it.
type entityChange struct {
	// key is the id Home Assistant keeps the entity by, which stays when its entity_id is changed
	key    string
	fields homeassistant.ConfigEntityRegistryUpdateFields
	send   bool
	voice  *bool
	said   []string
}

// aliasText is an alias as text: the entity's name for the alias with none, which stands for its own name whatever it is renamed to.
func aliasText(alias *string, name string) string {
	if alias == nil {
		return name
	}

	return *alias
}

// aliased is the names a voice assistant is to know an entity by: its own name where it is one, as it was, then the ones given. Answers
// whether that changes anything.
func aliased(have []*string, given []string) ([]*string, bool) {
	out := []*string{}
	var texts []string
	for _, a := range have {
		if a == nil {
			out = append(out, nil)

			continue
		}
		texts = append(texts, *a)
	}

	var kept []string
	for _, a := range given {
		if a = strings.TrimSpace(a); a != "" && !slices.Contains(kept, a) {
			kept = append(kept, a)
			out = append(out, &a)
		}
	}

	return out, !slices.Equal(texts, kept)
}

// options is a copy of an entity's settings for one domain, to change and send back whole.
func options(e *homeassistant.EntityEntry, domain string) map[string]any {
	out := maps.Clone(e.Options[domain])
	if out == nil {
		out = map[string]any{}
	}

	return out
}

func registerEntityWriteTools(r *registry) {
	type updateIn struct {
		Entities      []string `json:"entities"                  jsonschema:"the entities to change, by entity_id: one, or several to move, label, show, hide, enable or disable together"`
		Name          string   `json:"name,omitempty"            jsonschema:"a new name, for one entity"`
		ResetName     bool     `json:"reset_name,omitempty"      jsonschema:"go back to the name its integration gives it"`
		EntityID      string   `json:"entity_id,omitempty"       jsonschema:"a new entity_id, for one entity; what names the old one is changed only with update_uses"`
		ResetEntityID bool     `json:"reset_entity_id,omitempty" jsonschema:"give them the entity_id Home Assistant makes from their area, device and name, as the app's Recreate entity ID does; what names the old one is changed only with update_uses"`
		UpdateUses    bool     `json:"update_uses,omitempty"     jsonschema:"with entity_id or reset_entity_id, also change what names an old entity_id to name the new one: automations, scripts and scenes saved in the app, saved dashboards and the energy dashboard, as entity_used_by finds them"`
		Icon          string   `json:"icon,omitempty"            jsonschema:"an icon such as mdi:lamp; icon_suggest finds one"`
		ResetIcon     bool     `json:"reset_icon,omitempty"      jsonschema:"go back to the icon its integration gives it"`
		Area          string   `json:"area,omitempty"            jsonschema:"an area to put them in apart from their device, by name or area_id; device to follow their device's area again"`
		Category      string   `json:"category,omitempty"        jsonschema:"for automations, scripts, scenes and helpers, the category of their page to put them in, by name or category_id; none takes them out of theirs. Not the config or diagnostic category an entity is answered with"`
		AddLabels     []string `json:"add_labels,omitempty"      jsonschema:"labels to put on them, by id or name"`
		RemoveLabels  []string `json:"remove_labels,omitempty"   jsonschema:"labels to take off them, by id or name"`
		Aliases       []string `json:"aliases,omitempty"         jsonschema:"for one entity, the other names a voice assistant knows it by, in place of the ones it has; an empty list for none. Its own name stays one"`
		Voice         *bool    `json:"voice,omitempty"           jsonschema:"whether Assist, the voice assistant, may see and control them"`
		Enabled       *bool    `json:"enabled,omitempty"         jsonschema:"false disables them, so they have no state; true enables them again"`
		Hidden        *bool    `json:"hidden,omitempty"          jsonschema:"true hides them from the dashboards made for you, false shows them"`
		DeviceClass   string   `json:"device_class,omitempty"    jsonschema:"what kind of thing they are, such as door or window for a binary sensor; it changes how they are shown"`
		Unit          string   `json:"unit,omitempty"            jsonschema:"for sensors, the unit to show them in, converted by Home Assistant, such as °F or kWh"`
		Precision     *int     `json:"precision,omitempty"       jsonschema:"for sensors, how many decimal places to show"`
		dryRunIn
	}
	type updateOut struct {
		Changed  bool        `json:"changed"             jsonschema:"something was changed; with a dry run, something would be"`
		Changes  []string    `json:"changes"`
		Entities []entityOut `json:"entities"            jsonschema:"each entity read back afterwards, by its entity_id now; with a dry run, as it is now"`
		Note     string      `json:"note,omitempty"`
		UsesLeft []string    `json:"uses_left,omitempty" jsonschema:"what names an old entity_id and could not be changed with it"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "entity_update",
		Description: "Change entities as the entity settings in the app do: rename one, change its entity_id or give it back the one Home Assistant would make, and change what names it to match, give it an icon, an area apart from its device, labels, or other names for voice, put an automation, script, scene or helper in a category, let Assist see it or not, enable, disable, hide or show it, or change how a sensor is shown: its device class, unit and decimal places. Answers each entity read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		if in.Name == "" && !in.ResetName && in.EntityID == "" && !in.ResetEntityID && in.Icon == "" && !in.ResetIcon && in.Area == "" && in.Category == "" && len(in.AddLabels)+len(in.RemoveLabels) == 0 && in.Aliases == nil && in.Voice == nil && in.Enabled == nil && in.Hidden == nil && in.DeviceClass == "" && in.Unit == "" && in.Precision == nil {
			return nil, updateOut{}, errors.New("nothing was given to change")
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		entities, err := h.entitiesAsked(in.Entities)
		if err != nil {
			return nil, updateOut{}, err
		}
		n := len(entities)
		if err := errors.Join(onlyOne(n, "a name", in.Name != "" || in.ResetName), onlyOne(n, "an entity_id", in.EntityID != ""), onlyOne(n, "a list of aliases", in.Aliases != nil)); err != nil {
			return nil, updateOut{}, err
		}
		switch {
		case in.EntityID != "" && in.ResetEntityID:
			return nil, updateOut{}, errors.New("give a new entity_id or reset_entity_id, not both")
		case in.UpdateUses && in.EntityID == "" && !in.ResetEntityID:
			return nil, updateOut{}, errors.New("update_uses changes what names an entity to its new entity_id, so it goes with entity_id or reset_entity_id")
		}
		if in.EntityID != "" && domainOf(homeassistant.EntityID(in.EntityID)) != domainOf(entities[0].EntityId) {
			return nil, updateOut{}, fmt.Errorf("an entity_id keeps its domain: %s can become %s.<something>, not %s", entities[0].EntityId, domainOf(entities[0].EntityId), in.EntityID)
		}
		if in.Unit != "" || in.Precision != nil {
			for _, e := range entities {
				if domainOf(e.EntityId) != "sensor" {
					return nil, updateOut{}, fmt.Errorf("a unit and decimal places are a sensor's, and %s is not one", e.EntityId)
				}
			}
		}

		var area *homeassistant.Area
		if in.Area != "" && !strings.EqualFold(in.Area, "device") {
			if area, err = h.findArea(in.Area); err != nil {
				return nil, updateOut{}, err
			}
		}
		add, err := r.labelsAsked(ctx, in.AddLabels)
		if err != nil {
			return nil, updateOut{}, err
		}
		remove, err := r.labelsAsked(ctx, in.RemoveLabels)
		if err != nil {
			return nil, updateOut{}, err
		}
		voice, err := r.exposed(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		filed, err := r.filing(ctx, in.Category, entities)
		if err != nil {
			return nil, updateOut{}, err
		}

		// the entity_ids Home Assistant would make, each kept from the others asked for
		var automatic map[string]string
		if in.ResetEntityID {
			ids := make([]homeassistant.EntityID, 0, n)
			for _, e := range entities {
				ids = append(ids, e.EntityId)
			}
			got, autoErr := r.ha.ConfigEntityRegistry.GetAutomaticEntityIds(ctx, homeassistant.ConfigEntityRegistryGetAutomaticEntityIdsFields{EntityIds: ids})
			if autoErr != nil {
				return nil, updateOut{}, fmt.Errorf("finding the entity_ids Home Assistant would make: %w", autoErr)
			}
			automatic = got.Answer
		}

		done := &changes{dry: in.DryRun}
		var plans []entityChange
		for _, listed := range entities {
			got, readErr := r.ha.ConfigEntityRegistry.Get(ctx, homeassistant.ConfigEntityRegistryGetFields{EntityId: listed.EntityId})
			if readErr != nil || got.Answer == nil {
				return nil, updateOut{}, fmt.Errorf("reading %s: %w", listed.EntityId, readErr)
			}
			e := got.Answer
			c := entityChange{key: e.Id, fields: homeassistant.ConfigEntityRegistryUpdateFields{EntityId: e.EntityId}}
			note := func(said string) { c.send, c.said = true, append(c.said, said) }

			switch {
			case in.ResetName && e.Name != "":
				c.fields.Name = client.Null[string]()
				note("gave it back the name its integration gives it")
			case in.Name != "" && in.Name != cmp.Or(e.Name, e.OriginalName):
				c.fields.Name = client.NullableOf(in.Name)
				note(fmt.Sprintf("renamed it %q", in.Name))
			}
			if newID := cmp.Or(in.EntityID, automatic[string(e.EntityId)]); newID != "" && newID != string(e.EntityId) {
				c.fields.NewEntityId = homeassistant.EntityID(newID)
				note("made its entity_id " + newID)
			}
			switch {
			case in.ResetIcon && e.Icon != "":
				c.fields.Icon = client.Null[string]()
				note("gave it back the icon its integration gives it")
			case in.Icon != "" && in.Icon != e.Icon:
				c.fields.Icon = client.NullableOf(in.Icon)
				note("gave it the icon " + in.Icon)
			}
			switch {
			case area != nil && e.AreaId != area.AreaId:
				c.fields.AreaId = client.NullableOf(area.AreaId)
				note("put it in " + area.Name)
			case strings.EqualFold(in.Area, "device") && e.AreaId != "":
				c.fields.AreaId = client.Null[homeassistant.AreaID]()
				note("has it follow its device's area again")
			}
			if f, ok := filed[e.EntityId]; ok {
				now := text(e.Categories[f.scope])
				switch {
				case f.category == nil && now != "":
					c.fields.Categories = map[string]any{f.scope: nil}
					note("took it out of its category")
				case f.category != nil && now != f.category.CategoryId:
					c.fields.Categories = map[string]any{f.scope: f.category.CategoryId}
					note("put it in the category " + f.category.Name)
				}
			}
			if labels, added, removed := relabelled(e.Labels, add, remove); len(added)+len(removed) > 0 {
				if labels == nil {
					labels = []homeassistant.LabelID{}
				}
				c.fields.Labels = labels
				note(saidLabels(added, removed))
			}
			if list, changed := aliased(e.Aliases, in.Aliases); in.Aliases != nil && changed {
				c.fields.Aliases = list
				note("gave it the aliases " + cmp.Or(joined(in.Aliases), "none"))
			}
			if in.Enabled != nil && (e.DisabledBy == "") != *in.Enabled {
				c.fields.DisabledBy = enabledBy(*in.Enabled)
				note(map[bool]string{true: "enabled it", false: "disabled it"}[*in.Enabled])
			}
			if in.Hidden != nil && (e.HiddenBy != "") != *in.Hidden {
				c.fields.HiddenBy = enabledBy(!*in.Hidden)
				note(map[bool]string{true: "hid it", false: "showed it"}[*in.Hidden])
			}
			if in.DeviceClass != "" && in.DeviceClass != e.DeviceClass {
				c.fields.DeviceClass = client.NullableOf(in.DeviceClass)
				note("made its device class " + in.DeviceClass)
			}
			if in.Unit != "" || in.Precision != nil {
				sensor := options(e, "sensor")
				if in.Unit != "" && in.Unit != text(sensor["unit_of_measurement"]) {
					sensor["unit_of_measurement"] = in.Unit
					note("shows it in " + in.Unit)
				}
				if p := in.Precision; p != nil && (sensor["display_precision"] == nil || number(sensor["display_precision"]) != float64(*p)) {
					sensor["display_precision"] = *p
					note(fmt.Sprintf("shows it to %d decimal places", *p))
				}
				if !maps.Equal(sensor, options(e, "sensor")) {
					c.fields.OptionsDomain, c.fields.Options = "sensor", client.NullableOf(sensor)
				}
			}
			if in.Voice != nil && voice[string(e.EntityId)] != *in.Voice {
				c.voice = in.Voice
				c.said = append(c.said, map[bool]string{true: "let Assist see it", false: "hid it from Assist"}[*in.Voice])
			}

			if len(c.said) > 0 {
				done.didTo(string(e.EntityId), c.said)
				plans = append(plans, c)
			}
		}

		// what names the old entity_ids, found while it still does
		renamed := map[homeassistant.EntityID]homeassistant.EntityID{}
		for _, c := range plans {
			if c.fields.NewEntityId != "" {
				renamed[c.fields.EntityId] = c.fields.NewEntityId
			}
		}
		var uses []useChange
		var usesLeft []string
		if in.UpdateUses && len(renamed) > 0 {
			if uses, usesLeft, err = r.usesToRename(ctx, renamed); err != nil {
				return nil, updateOut{}, err
			}
			for _, u := range uses {
				done.did("%s", u.said)
			}
		}

		out := updateOut{Changed: len(done.said) > 0, Changes: done.list(), Entities: []entityOut{}, UsesLeft: usesLeft}
		if in.Enabled != nil && out.Changed {
			out.Note = "an entity enabled or disabled is set up or stopped when its integration reloads, which Home Assistant does by itself about 30 seconds later"
		}

		ids := make([]homeassistant.EntityID, 0, n)
		for _, e := range entities {
			ids = append(ids, e.EntityId)
		}
		if !in.DryRun {
			for _, c := range plans {
				id := c.fields.EntityId
				if err := r.keepEntity(ctx, c.key, id); err != nil {
					return nil, out, err
				}
				if c.voice != nil {
					if _, err := r.ha.Homeassistant.ExposeEntity(ctx, homeassistant.HomeassistantExposeEntityFields{Assistants: []string{"conversation"}, EntityIds: []homeassistant.EntityID{id}, ShouldExpose: *c.voice}); err != nil {
						return nil, out, fmt.Errorf("changing whether Assist sees %s: %w", id, err)
					}
				}
				if c.send {
					if _, err := r.ha.ConfigEntityRegistry.Update(ctx, c.fields); err != nil {
						return nil, out, fmt.Errorf("changing %s: %w", id, err)
					}
					if c.fields.NewEntityId != "" {
						ids[slices.Index(ids, id)] = c.fields.NewEntityId
					}
				}
			}
			if len(uses) > 0 {
				rename := renaming(renamed)
				for _, u := range uses {
					if err := r.rewrite(ctx, u, rename); err != nil {
						return nil, out, err
					}
				}
			}
			if h, err = r.home(ctx); err != nil {
				return nil, out, err
			}
			if voice, err = r.exposed(ctx); err != nil {
				return nil, out, err
			}
		}

		for _, id := range ids {
			got, err := r.ha.ConfigEntityRegistry.Get(ctx, homeassistant.ConfigEntityRegistryGetFields{EntityId: id})
			if err != nil || got.Answer == nil {
				return nil, out, fmt.Errorf("reading %s back: %w", id, err)
			}
			row := entityOut{entityRow: h.entityRow(id), Icon: got.Answer.Icon, Voice: voice[string(id)]}
			for _, alias := range got.Answer.Aliases {
				row.Aliases = append(row.Aliases, aliasText(alias, row.Name))
			}
			out.Entities = append(out.Entities, row)
		}

		return nil, out, nil
	})

	type deleteIn struct {
		Entities []string `json:"entities" jsonschema:"the entities to remove, by entity_id"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "entity_delete",
		Description: "Remove entities Home Assistant keeps a record of and nothing provides any more, as an integration that was removed or a device that is gone leaves behind: unavailable and restored from the record, or with no state at all. One still provided is refused, naming it, and nothing is removed: disable it with entity_update, or remove its device.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		entities, err := h.entitiesAsked(in.Entities)
		if err != nil {
			return nil, out, err
		}
		for _, e := range entities {
			s := h.state[e.EntityId]
			if s != nil {
				if restored, ok := s.Attributes["restored"].(bool); !ok || !restored {
					return nil, out, fmt.Errorf("%s is still provided by %s, so it was not removed, nor any other: disable it with entity_update, or remove its device with device_delete", e.EntityId, e.Platform)
				}
			}

			// one with no state is disabled, or being set up again, which a running integration would do and then provide it
			if s == nil && h.entry[e.ConfigEntryId] != nil && h.stopped(e.ConfigEntryId) == nil {
				return nil, out, fmt.Errorf("%s has no state, and %s, which provides it, is running, so it was not removed, nor any other: it is disabled, or about to be set up again", e.EntityId, e.Platform)
			}
		}

		done := &changes{dry: in.DryRun}
		for _, e := range entities {
			if !done.did("removed %s, left behind by %s", e.EntityId, e.Platform) {
				continue
			}
			if _, err := r.ha.ConfigEntityRegistry.Remove(ctx, homeassistant.ConfigEntityRegistryRemoveFields{EntityId: e.EntityId}); err != nil {
				return nil, out, fmt.Errorf("removing %s: %w", e.EntityId, err)
			}
		}
		out.Changes, out.Changed = done.list(), len(done.said) > 0

		return nil, out, nil
	})

	type iconIn struct {
		Entity string `json:"entity,omitempty" jsonschema:"the entity to find an icon for, by entity_id: its name and kind are what is looked for"`
		Words  string `json:"words,omitempty"  jsonschema:"or words to look for, such as desk lamp or water leak; beside entity, these instead of its name"`
		Limit  int    `json:"limit,omitempty"  jsonschema:"how many to suggest, 10 unless given, 50 at most"`
	}
	type suggestion struct {
		Icon    string   `json:"icon"    jsonschema:"what entity_update takes as icon"`
		Matched []string `json:"matched" jsonschema:"the words it matched, by its name or what it is known as"`
	}
	type iconOut struct {
		EntityID    homeassistant.EntityID `json:"entity_id,omitempty"`
		Icon        string                 `json:"icon,omitempty"      jsonschema:"the icon its owner gave it"`
		Default     string                 `json:"default,omitempty"   jsonschema:"the icon of its kind, by its domain and device class, which it shows unless it or its integration has its own"`
		Words       []string               `json:"words"               jsonschema:"what was looked for"`
		Suggestions []suggestion           `json:"suggestions"         jsonschema:"the best first"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "icon_suggest",
		Description: "Suggest icons for an entity, or for words, from the icons the Home Assistant runs offers, as its icon picker finds them: by an icon's name and the words it is known by. Answers the entity's own icon and its kind's beside them. entity_update gives it one.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in iconIn) (*mcp.CallToolResult, iconOut, error) {
		if in.Entity == "" && strings.TrimSpace(in.Words) == "" {
			return nil, iconOut{}, errors.New("give the entity to find an icon for, or words to look for")
		}

		out := iconOut{Suggestions: []suggestion{}}
		words := in.Words
		if in.Entity != "" {
			h, err := r.home(ctx)
			if err != nil {
				return nil, iconOut{}, err
			}
			id := homeassistant.EntityID(in.Entity)
			if h.registered[id] == nil && h.state[id] == nil {
				return nil, iconOut{}, fmt.Errorf("no entity is %s: entity_list finds one by a part of its name", id)
			}
			row := h.entityRow(id)
			out.EntityID = id
			own := row.Name
			if e := h.registered[id]; e != nil {
				out.Icon, own = e.Icon, cmp.Or(e.Name, e.OriginalName, own)
			}
			if out.Default, err = r.kindIcon(ctx, domainOf(id), row.DeviceClass); err != nil {
				return nil, iconOut{}, err
			}

			// its own name, without its device's, and what kind of thing it is; a sensor's domain says nothing of what it measures
			if strings.TrimSpace(words) == "" {
				words = own + " " + strings.ReplaceAll(row.DeviceClass, "_", " ")
				if d := domainOf(id); d != "sensor" && d != "binary_sensor" {
					words += " " + strings.ReplaceAll(d, "_", " ")
				}
			}
		}
		out.Words = wordsOf(words)

		icons, err := r.iconList(ctx)
		if err != nil {
			return nil, iconOut{}, err
		}
		limit := min(cmp.Or(in.Limit, 10), 50)
		for _, found := range rankIcons(icons, out.Words, limit) {
			out.Suggestions = append(out.Suggestions, suggestion{Icon: "mdi:" + found.name, Matched: found.matched})
		}

		return nil, out, nil
	})
}

// kindIcon is the icon Home Assistant gives an entity of a domain and device class that has none of its own, "" when it gives none.
func (r *registry) kindIcon(ctx context.Context, domain, deviceClass string) (string, error) {
	got, err := r.ha.Frontend.GetIcons(ctx, homeassistant.FrontendGetIconsFields{Category: homeassistant.FrontendGetIconsFieldsCategoryEntityComponent, Integration: []string{domain}})
	if err != nil {
		return "", fmt.Errorf("reading the icons of %s: %w", domain, err)
	}
	if got.Answer == nil {
		return "", nil
	}

	kinds := got.Answer.Resources[domain]
	if icon := kinds[deviceClass].Default; deviceClass != "" && icon != "" {
		return icon, nil
	}

	return kinds["_"].Default, nil
}

// icon is one icon of the list Home Assistant's icon picker searches: its name, and the words it is also known by.
type icon struct {
	Name     string   `json:"name"`
	Keywords []string `json:"keywords"`
}

// iconList is every icon the Home Assistant offers, which its frontend serves for its icon picker, read once.
func (r *registry) iconList(ctx context.Context) ([]icon, error) {
	r.iconsOnce.Lock()
	defer r.iconsOnce.Unlock()

	if r.icons != nil {
		return r.icons, nil
	}

	req, err := r.web.Client.NewRequest(ctx, client.RequestOptions{HTTPMethod: http.MethodGet, Path: "/static/mdi/iconList.json", Accept: "application/json", ExpectedStatusCodes: []int{http.StatusOK}, Operation: "IconList"})
	if err != nil {
		return nil, err
	}
	resp, err := req.Execute(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the icons Home Assistant offers: %w", err)
	}
	var icons []icon
	if err := resp.Unmarshal(&icons); err != nil {
		return nil, fmt.Errorf("reading the icons Home Assistant offers: %w", err)
	}
	r.icons = icons

	return icons, nil
}

// wordsOf is the words of a text to look icons up by: in lower case, without the small words every name has.
func wordsOf(s string) []string {
	small := []string{"the", "a", "an", "of", "and", "in", "on", "for", "to", "with", "my"}

	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) }) {
		if len(w) > 1 && !slices.Contains(small, w) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}

	return out
}

// ranked is an icon and how well it matched.
type ranked struct {
	name    string
	matched []string
	score   int
	parts   int
}

// rankIcons is the icons that match the words best, best first: a word that is a whole part of an icon's name, or a whole word it is known by,
// counts most, then one in its name or in a word it is known by. An icon of fewer, shorter parts wins a tie, as the plainest is usually meant.
func rankIcons(icons []icon, words []string, limit int) []ranked {
	var found []ranked
	for _, ic := range icons {
		parts := strings.Split(ic.Name, "-")
		known := make([]string, 0, len(ic.Keywords))
		for _, k := range ic.Keywords {
			known = append(known, strings.ToLower(k))
		}
		knownParts := wordsOf(strings.Join(known, " "))

		hit := ranked{name: ic.Name, parts: len(parts)}
		for _, w := range words {
			switch {
			case slices.Contains(parts, w) || slices.Contains(known, w):
				hit.score += 4
			case len(w) >= 3 && strings.Contains(ic.Name, w), slices.Contains(knownParts, w):
				hit.score += 2
			case len(w) >= 3 && slices.ContainsFunc(known, func(k string) bool { return strings.Contains(k, w) }):
				hit.score++
			default:
				continue
			}
			hit.matched = append(hit.matched, w)
		}
		if hit.score > 0 {
			found = append(found, hit)
		}
	}

	slices.SortFunc(found, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.parts, b.parts), cmp.Compare(len(a.name), len(b.name)), cmp.Compare(a.name, b.name))
	})

	return found[:min(limit, len(found))]
}
