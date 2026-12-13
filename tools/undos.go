package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// The kinds of thing a change can be undone for, each read whole and put back as it was.

// The kinds for automations, scripts and scenes, each read and put back through the file it is saved in, by its key.
var _ = []*undoKind{savedUndo(automations), savedUndo(scripts), savedUndo(scenes)}

// savedThing is an automation, script or scene as its undo file keeps it: what is saved, and for an automation whether it is on.
type savedThing struct {
	Config json.RawMessage `json:"config"`
	On     *bool           `json:"on,omitempty"`
}

func savedUndo(k *savedKind) *undoKind {
	return undoable(&undoKind{
		name: k.domain,
		read: func(ctx context.Context, r *registry, key string) (json.RawMessage, error) {
			raw, err := r.readSaved(ctx, k, key)
			if client.StatusCode(err) == http.StatusNotFound {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}

			thing := savedThing{Config: raw}
			if k == automations {
				state, err := r.savedState(ctx, k, key)
				if err != nil {
					return nil, err
				}
				if state != nil {
					thing.On = new(state.State == "on")
				}
			}

			return json.Marshal(thing)
		},
		put: func(ctx context.Context, r *registry, key string, was, _ json.RawMessage) error {
			if was == nil {
				return r.dropSaved(ctx, k, key)
			}
			thing, err := fromJSON[savedThing](was)
			if err != nil {
				return err
			}
			config, err := asRecord(thing.Config)
			if err != nil {
				return err
			}
			if err := r.writeSaved(ctx, k, key, config); err != nil {
				return err
			}

			state, err := r.runningAs(ctx, k, key, text(config["alias"])+text(config["name"]))
			if err != nil || thing.On == nil || (state.State == "on") == *thing.On {
				return err
			}
			turn := map[bool]string{true: "turn_on", false: "turn_off"}[*thing.On]
			_, err = r.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: k.domain, Service: turn, Target: &homeassistant.FieldsTarget{EntityId: state.EntityId}})

			return err
		},
	})
}

// savedState is the state of the automation, script or scene saved under a key, nil when Home Assistant runs none.
func (r *registry) savedState(ctx context.Context, k *savedKind, key string) (*homeassistant.State, error) {
	states, err := r.ha.Core.GetStates(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the states: %w", err)
	}
	for i := range states.Answer {
		if s := &states.Answer[i]; domainOf(s.EntityId) == k.domain && k.keyIn(s) == key {
			return s, nil
		}
	}

	return nil, nil
}

// slug is a name as Home Assistant makes an id of it.
var slug = regexp.MustCompile(`[^a-z0-9]+`)

// savedName is what an automation, script or scene saved under a key is known by: its entity_id, or one its name would make when it is new.
func (r *registry) savedName(ctx context.Context, k *savedKind, key string, config map[string]any) string {
	if s, err := r.savedState(ctx, k, key); err == nil && s != nil {
		return string(s.EntityId)
	}
	if name := strings.Trim(slug.ReplaceAllString(strings.ToLower(text(config["alias"])+text(config["name"])), "_"), "_"); name != "" && k != scripts {
		return k.domain + "." + name
	}

	return k.domain + "." + key
}

// keepSaved keeps an automation, script or scene as it is before a change to it.
func (r *registry) keepSaved(ctx context.Context, k *savedKind, key string, config map[string]any) error {
	if ctx.Value(keptCallKey{}) == nil {
		return nil
	}

	return r.keep(ctx, k.domain, key, r.savedName(ctx, k, key, config))
}

// boardThing is a dashboard as its undo file keeps it: its settings, and its cards, nil while Home Assistant makes them.
type boardThing struct {
	Title     string          `json:"title"`
	Icon      string          `json:"icon,omitempty"`
	Sidebar   bool            `json:"sidebar"`
	AdminOnly bool            `json:"admin_only"`
	Overview  bool            `json:"overview,omitempty"`
	Config    json.RawMessage `json:"config"`
}

// the kind for dashboards, by url
var _ = undoable(&undoKind{
	name: "dashboard",
	read: func(ctx context.Context, r *registry, url string) (json.RawMessage, error) {
		b, err := r.boardAt(ctx, url)
		if b == nil || err != nil {
			return nil, err
		}
		config, saved, err := r.boardConfig(ctx, b)
		if err != nil {
			return nil, err
		}

		thing := boardThing{Title: b.Title, Icon: b.Icon, Sidebar: b.ShowInSidebar, AdminOnly: b.RequireAdmin, Overview: b.standIn}
		if saved {
			if thing.Config, err = json.Marshal(config); err != nil {
				return nil, err
			}
		}

		return json.Marshal(thing)
	},
	put: func(ctx context.Context, r *registry, url string, was, now json.RawMessage) error {
		b, err := r.boardAt(ctx, url)
		if err != nil {
			return err
		}
		if was == nil {
			if b == nil {
				return nil
			}
			_, err = r.ha.LovelaceDashboards.Delete(ctx, homeassistant.LovelaceDashboardsDeleteFields{DashboardId: b.Id})

			return err
		}

		thing, err := fromJSON[boardThing](was)
		if err != nil {
			return err
		}
		switch {
		case now == nil:
			if _, err := r.ha.LovelaceDashboards.Create(ctx, homeassistant.LovelaceDashboardsCreateFields{Title: thing.Title, UrlPath: url, Icon: thing.Icon, Mode: homeassistant.LovelaceDashboardsCreateFieldsModeStorage, ShowInSidebar: new(thing.Sidebar), RequireAdmin: new(thing.AdminOnly)}); err != nil {
				return err
			}
			if b, err = r.boardAt(ctx, url); err != nil || b == nil {
				return cmp.Or(err, fmt.Errorf("the dashboard %s was made, and is not there", url))
			}
		case !b.standIn && (b.Title != thing.Title || b.Icon != thing.Icon || b.ShowInSidebar != thing.Sidebar || b.RequireAdmin != thing.AdminOnly):
			fields := homeassistant.LovelaceDashboardsUpdateFields{DashboardId: b.Id, Title: thing.Title, Icon: client.Null[string](), ShowInSidebar: new(thing.Sidebar), RequireAdmin: new(thing.AdminOnly)}
			if thing.Icon != "" {
				fields.Icon = client.NullableOf(thing.Icon)
			}
			if _, err := r.ha.LovelaceDashboards.Update(ctx, fields); err != nil {
				return err
			}
		}

		if orNil(thing.Config) == nil {
			_, err = r.ha.LovelaceConfig.Delete(ctx, homeassistant.LovelaceConfigDeleteFields{UrlPath: b.url()})
			if refused := new(client.CallError); errors.As(err, &refused) && refused.ErrName == "config_not_found" {
				return nil
			}

			return err
		}
		config, err := asRecord(thing.Config)
		if err != nil {
			return err
		}

		return r.saveBoard(ctx, b, config)
	},
})

// boardAt is the dashboard at a url, nil when there is none.
func (r *registry) boardAt(ctx context.Context, url string) (*board, error) {
	all, err := r.boards(ctx)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(all, func(b board) bool { return b.UrlPath == url }); i >= 0 {
		return &all[i], nil
	}

	return nil, nil
}

// keepBoard keeps a dashboard as it is before a change to it.
func (r *registry) keepBoard(ctx context.Context, url string) error {
	return r.keep(ctx, "dashboard", url, "dashboard."+url)
}

// the kind for helpers, by their domain and id, as input_boolean/porch
var _ = undoable(&undoKind{
	name: "helper",
	read: func(ctx context.Context, r *registry, id string) (json.RawMessage, error) {
		row, err := r.helperByID(ctx, id)
		if row == nil || err != nil {
			return nil, err
		}

		return json.Marshal(row.record)
	},
	put: func(ctx context.Context, r *registry, id string, was, now json.RawMessage) error {
		domain, key, _ := strings.Cut(id, "/")
		i := slices.IndexFunc(r.helperKinds(), func(k helperKind) bool { return k.domain == domain })
		if i < 0 {
			return fmt.Errorf("%s is not a kind of helper", domain)
		}
		k := r.helperKinds()[i]
		if was == nil {
			return k.remove.send(ctx, map[string]any{domain + "_id": key})
		}

		record, err := asRecord(was)
		if err != nil {
			return err
		}
		delete(record, "id")
		if now != nil {
			record[domain+"_id"] = key

			return k.update.send(ctx, record)
		}

		// made again, it is given an id from its name, so it is made with its old id as its name first and then renamed, which keeps its id and
		// so its entity
		named := maps.Clone(record)
		named["name"] = key
		if err := k.create.send(ctx, named); err != nil {
			return err
		}
		row, err := r.helperByID(ctx, id)
		if err != nil {
			return err
		}
		if row == nil {
			return fmt.Errorf("%s was made again, and Home Assistant gave it a new id: it is named %s until renamed", id, key)
		}
		record[domain+"_id"] = key

		return k.update.send(ctx, record)
	},
})

// helperByID is the helper kept by a domain and id, as input_boolean/porch, nil when there is none.
func (r *registry) helperByID(ctx context.Context, id string) (*helperRow, error) {
	domain, key, _ := strings.Cut(id, "/")
	kinds := r.helperKinds()
	i := slices.IndexFunc(kinds, func(k helperKind) bool { return k.domain == domain })
	if i < 0 {
		return nil, fmt.Errorf("%s is not a kind of helper", domain)
	}
	rows, err := r.helpersOf(ctx, nil, kinds[i:i+1])
	if err != nil {
		return nil, err
	}
	if j := slices.IndexFunc(rows, func(row helperRow) bool { return row.id() == key }); j >= 0 {
		return &rows[j], nil
	}

	return nil, nil
}

// helperName is what a helper's undo file is named for: its entity_id, or its domain and id before it has one.
func helperName(row helperRow) string {
	if row.entity != "" {
		return string(row.entity)
	}

	return row.kind.domain + "." + row.id()
}

// keepHelper keeps a helper as it is before a change to it.
func (r *registry) keepHelper(ctx context.Context, row helperRow) error {
	return r.keep(ctx, "helper", row.kind.domain+"/"+row.id(), helperName(row))
}

// listed is a kind of thing Home Assistant keeps in a list, with commands to make, change and remove one: what of one is kept and put back,
// and, for a thing that holds others, what is in it, which removing it empties.
type listed struct {
	name                         string
	list, create, update, remove string
	// idField is what the list keys one by, and idSent what the commands take it as, the same unless set
	idField, idSent string
	// scoped is a kind kept per scope, whose id is its scope and its own id, as automation/01J...
	scoped bool
	// noNulls is a kind whose commands refuse a field sent as null, which is left out instead
	noNulls bool
	fields  []string
	// members are what is in one, by what holds them: areas, devices or entities
	members func(h *home, id string) map[string][]string
	// rejoin puts what was in one back in it, once it is made again
	rejoin func(ctx context.Context, r *registry, id string, members map[string][]string) error
}

// listedKinds are areas, floors, labels, zones and categories.
var listedKinds = []*listed{
	{
		name: "area", list: "config/area_registry/list", create: "config/area_registry/create", update: "config/area_registry/update", remove: "config/area_registry/delete", idField: "area_id",
		fields: []string{"name", "aliases", "floor_id", "icon", "labels", "picture", "temperature_entity_id", "humidity_entity_id"},
		members: func(h *home, id string) map[string][]string {
			in := map[string][]string{}
			for _, d := range h.devices {
				if string(d.AreaId) == id {
					in["devices"] = append(in["devices"], string(d.Id))
				}
			}
			for _, e := range h.entities {
				if string(e.AreaId) == id {
					in["entities"] = append(in["entities"], string(e.EntityId))
				}
			}

			return in
		},
		rejoin: func(ctx context.Context, r *registry, id string, members map[string][]string) error {
			for _, d := range members["devices"] {
				if err := r.send(ctx, "config/device_registry/update", map[string]any{"device_id": d, "area_id": id}); err != nil {
					return err
				}
			}
			for _, e := range members["entities"] {
				if err := r.send(ctx, "config/entity_registry/update", map[string]any{"entity_id": e, "area_id": id}); err != nil {
					return err
				}
			}

			return nil
		},
	},
	{
		name: "floor", list: "config/floor_registry/list", create: "config/floor_registry/create", update: "config/floor_registry/update", remove: "config/floor_registry/delete", idField: "floor_id",
		fields: []string{"name", "aliases", "icon", "level"},
		members: func(h *home, id string) map[string][]string {
			in := map[string][]string{}
			for _, a := range h.areas {
				if string(a.FloorId) == id {
					in["areas"] = append(in["areas"], string(a.AreaId))
				}
			}

			return in
		},
		rejoin: func(ctx context.Context, r *registry, id string, members map[string][]string) error {
			for _, a := range members["areas"] {
				if err := r.send(ctx, "config/area_registry/update", map[string]any{"area_id": a, "floor_id": id}); err != nil {
					return err
				}
			}

			return nil
		},
	},
	{
		name: "label", list: "config/label_registry/list", create: "config/label_registry/create", update: "config/label_registry/update", remove: "config/label_registry/delete", idField: "label_id",
		fields: []string{"name", "color", "description", "icon"},
		members: func(h *home, id string) map[string][]string {
			in := map[string][]string{}
			for _, a := range h.areas {
				if slices.Contains(a.Labels, homeassistant.LabelID(id)) {
					in["areas"] = append(in["areas"], string(a.AreaId))
				}
			}
			for _, d := range h.devices {
				if slices.Contains(d.Labels, homeassistant.LabelID(id)) {
					in["devices"] = append(in["devices"], string(d.Id))
				}
			}
			for _, e := range h.entities {
				if slices.Contains(e.Labels, homeassistant.LabelID(id)) {
					in["entities"] = append(in["entities"], string(e.EntityId))
				}
			}

			return in
		},
		rejoin: func(ctx context.Context, r *registry, id string, members map[string][]string) error {
			h, err := r.home(ctx)
			if err != nil {
				return err
			}
			label := homeassistant.LabelID(id)
			for _, a := range members["areas"] {
				if got := h.area[homeassistant.AreaID(a)]; got != nil && !slices.Contains(got.Labels, label) {
					if err := r.send(ctx, "config/area_registry/update", map[string]any{"area_id": a, "labels": append(slices.Clone(got.Labels), label)}); err != nil {
						return err
					}
				}
			}
			for _, d := range members["devices"] {
				if got := h.device[homeassistant.DeviceID(d)]; got != nil && !slices.Contains(got.Labels, label) {
					if err := r.send(ctx, "config/device_registry/update", map[string]any{"device_id": d, "labels": append(slices.Clone(got.Labels), label)}); err != nil {
						return err
					}
				}
			}
			for _, e := range members["entities"] {
				if got := h.registered[homeassistant.EntityID(e)]; got != nil && !slices.Contains(got.Labels, label) {
					if err := r.send(ctx, "config/entity_registry/update", map[string]any{"entity_id": e, "labels": append(slices.Clone(got.Labels), label)}); err != nil {
						return err
					}
				}
			}

			return nil
		},
	},
	{
		name: "zone", list: "zone/list", create: "zone/create", update: "zone/update", remove: "zone/delete", idField: "id", idSent: "zone_id",
		noNulls: true, fields: []string{"name", "icon", "latitude", "longitude", "passive", "radius"},
	},
	{
		name: "category", list: "config/category_registry/list", create: "config/category_registry/create", update: "config/category_registry/update", remove: "config/category_registry/delete", idField: "category_id",
		scoped: true, fields: []string{"name", "icon"},
		members: func(h *home, id string) map[string][]string {
			scope, key, _ := strings.Cut(id, "/")
			in := map[string][]string{}
			for _, e := range h.entities {
				if text(e.Categories[scope]) == key {
					in["entities"] = append(in["entities"], string(e.EntityId))
				}
			}

			return in
		},
		rejoin: func(ctx context.Context, r *registry, id string, members map[string][]string) error {
			scope, key, _ := strings.Cut(id, "/")
			for _, e := range members["entities"] {
				if err := r.send(ctx, "config/entity_registry/update", map[string]any{"entity_id": e, "categories": map[string]any{scope: key}}); err != nil {
					return err
				}
			}

			return nil
		},
	},
}

var _ = func() bool {
	for _, l := range listedKinds {
		undoable(&undoKind{name: l.name, read: l.read, put: l.put, same: func(raw json.RawMessage) json.RawMessage {
			thing, err := asRecord(raw)
			if err != nil {
				return raw
			}
			delete(thing, "members")
			out, _ := json.Marshal(thing)

			return out
		}})
	}

	return true
}()

// send sends a command with its fields, without reading what it answers.
func (r *registry) send(ctx context.Context, command string, fields map[string]any) error {
	return r.conn.Call(ctx, command, []any{fields}, nil)
}

// ids are the id one is listed by and the fields a command takes to name it, from its id as its undo file keeps it.
func (l *listed) ids(id string) (key string, named map[string]any) {
	named = map[string]any{}
	if l.scoped {
		scope, rest, _ := strings.Cut(id, "/")
		named["scope"], key = scope, rest
	} else {
		key = id
	}
	named[cmp.Or(l.idSent, l.idField)] = key

	return key, named
}

// find is one as Home Assistant lists it, nil when there is none.
func (l *listed) find(ctx context.Context, r *registry, id string) (map[string]any, error) {
	key, named := l.ids(id)
	var params []any
	if l.scoped {
		params = []any{map[string]any{"scope": named["scope"]}}
	}
	var all []map[string]any
	if err := r.conn.Call(ctx, l.list, params, &all); err != nil {
		return nil, err
	}
	for _, one := range all {
		if text(one[l.idField]) == key {
			return one, nil
		}
	}

	return nil, nil
}

func (l *listed) read(ctx context.Context, r *registry, id string) (json.RawMessage, error) {
	one, err := l.find(ctx, r, id)
	if one == nil || err != nil {
		return nil, err
	}

	thing := map[string]any{}
	for _, f := range l.fields {
		thing[f] = one[f]
	}
	if l.members != nil {
		h, err := r.home(ctx)
		if err != nil {
			return nil, err
		}
		if in := l.members(h, id); len(in) > 0 {
			thing["members"] = in
		}
	}

	return json.Marshal(thing)
}

func (l *listed) put(ctx context.Context, r *registry, id string, was, now json.RawMessage) error {
	key, named := l.ids(id)
	if was == nil {
		return r.send(ctx, l.remove, named)
	}

	thing, err := asRecord(was)
	if err != nil {
		return err
	}
	fields := maps.Clone(named)
	for _, f := range l.fields {
		if thing[f] != nil || !l.noNulls {
			fields[f] = thing[f]
		}
	}
	if now != nil {
		return r.send(ctx, l.update, fields)
	}

	// made again, it is given an id from its name, so it is made with its old id as its name first and then renamed, which keeps its id; a
	// category is given a new id whatever it is named
	made := maps.Clone(fields)
	delete(made, cmp.Or(l.idSent, l.idField))
	maps.DeleteFunc(made, func(_ string, v any) bool { return v == nil })
	if !l.scoped {
		made["name"] = key
	}
	var answer map[string]any
	if err := r.conn.Call(ctx, l.create, []any{made}, &answer); err != nil {
		return err
	}
	if got := text(answer[l.idField]); got != key {
		if !l.scoped {
			return fmt.Errorf("the %s %s was made again, and Home Assistant gave it the id %s: it is named %s until renamed", l.name, text(thing["name"]), got, key)
		}
		id = text(named["scope"]) + "/" + got
		fields[cmp.Or(l.idSent, l.idField)] = got
		r.made(ctx, l.name, id, l.name+"."+slugOf(text(thing["name"])))
	}
	if err := r.send(ctx, l.update, fields); err != nil {
		return err
	}

	members, err := fromJSON[struct {
		Members map[string][]string `json:"members"`
	}](was)
	if err != nil || l.rejoin == nil || len(members.Members) == 0 {
		return err
	}

	return l.rejoin(ctx, r, id, members.Members)
}

// slugOf is a name as Home Assistant makes an id of it, lower case words joined by underscores.
func slugOf(name string) string {
	return strings.Trim(slug.ReplaceAllString(strings.ToLower(name), "_"), "_")
}

// keepListed keeps an area, floor, label, zone or category as it is before a change to it; a category's id is its scope and its own id.
func (r *registry) keepListed(ctx context.Context, kind, id, name string) error {
	return r.keep(ctx, kind, id, kind+"."+slugOf(name))
}

// madeListed keeps an area, floor, label, zone or category a change made.
func (r *registry) madeListed(ctx context.Context, kind, id, name string) {
	r.made(ctx, kind, id, kind+"."+slugOf(name))
}

// deviceThing is a device's settings as its undo file keeps them.
type deviceThing struct {
	Name       *string  `json:"name_by_user"`
	Area       *string  `json:"area_id"`
	Labels     []string `json:"labels"`
	DisabledBy *string  `json:"disabled_by"`
}

// the kind for a device's settings, by its id
var _ = undoable(&undoKind{
	name: "device",
	read: func(ctx context.Context, r *registry, id string) (json.RawMessage, error) {
		var all []deviceThingListed
		if err := r.conn.Call(ctx, "config/device_registry/list", nil, &all); err != nil {
			return nil, err
		}
		for _, d := range all {
			if d.ID == id {
				return json.Marshal(d.deviceThing)
			}
		}

		return nil, nil
	},
	put: func(ctx context.Context, r *registry, id string, was, now json.RawMessage) error {
		if was == nil || now == nil {
			return errors.New("a device is made and removed by its integration, so only its settings are put back")
		}
		before, err := fromJSON[deviceThing](was)
		if err != nil {
			return err
		}
		current, err := fromJSON[deviceThing](now)
		if err != nil {
			return err
		}

		fields := map[string]any{"device_id": id, "name_by_user": before.Name, "area_id": before.Area, "labels": orEmpty(before.Labels)}
		if (before.DisabledBy == nil) != (current.DisabledBy == nil) {
			fields["disabled_by"] = userOrNone(before.DisabledBy)
		}

		return r.send(ctx, "config/device_registry/update", fields)
	},
})

// deviceThingListed is a device as the device list has it.
type deviceThingListed struct {
	ID string `json:"id"`
	deviceThing
}

// setupThing is a setup of an integration's settings as its undo file keeps them.
type setupThing struct {
	Title       string `json:"title"`
	Disabled    bool   `json:"disabled"`
	NewDisabled bool   `json:"pref_disable_new_entities"`
	NoPolling   bool   `json:"pref_disable_polling"`
}

// the kind for a setup of an integration's settings, by its entry_id
var _ = undoable(&undoKind{
	name: "integration",
	read: func(ctx context.Context, r *registry, id string) (json.RawMessage, error) {
		got, err := r.ha.ConfigEntries.GetSingle(ctx, homeassistant.ConfigEntriesGetSingleFields{EntryId: homeassistant.ConfigEntryID(id)})
		if refused := new(client.CallError); errors.As(err, &refused) && refused.ErrName == "not_found" {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if got.Answer == nil || got.Answer.ConfigEntry == nil {
			return nil, nil
		}
		e := got.Answer.ConfigEntry

		return json.Marshal(setupThing{Title: e.Title, Disabled: e.DisabledBy != "", NewDisabled: e.PrefDisableNewEntities, NoPolling: e.PrefDisablePolling})
	},
	put: func(ctx context.Context, r *registry, id string, was, now json.RawMessage) error {
		if was == nil || now == nil {
			return errors.New("a setup removed is not put back from its settings: it is set up again from the start")
		}
		before, err := fromJSON[setupThing](was)
		if err != nil {
			return err
		}
		current, err := fromJSON[setupThing](now)
		if err != nil {
			return err
		}

		e := &homeassistant.ConfigEntry{EntryId: homeassistant.ConfigEntryID(id), Title: current.Title}
		fields := homeassistant.ConfigEntriesUpdateFields{EntryId: e.EntryId, Title: before.Title, PrefDisableNewEntities: new(before.NewDisabled), PrefDisablePolling: new(before.NoPolling)}
		_, err = r.changeSetup(ctx, e, fields, current.Disabled && !before.Disabled, before.Disabled && !current.Disabled)

		return err
	},
})

// userOrNone is what disabled_by or hidden_by is put back as: only the user can be set, and Home Assistant sets the rest itself.
func userOrNone(by *string) any {
	if by == nil {
		return nil
	}

	return "user"
}

// keepDevice keeps a device's settings as they are before a change to them.
func (r *registry) keepDevice(ctx context.Context, d *homeassistant.Device) error {
	return r.keep(ctx, "device", string(d.Id), "device."+slugOf(deviceName(d)))
}

// entityThing is an entity's settings as its undo file keeps them, with whether Assist sees it.
type entityThing struct {
	EntityID    string         `json:"entity_id"`
	Name        *string        `json:"name"`
	Icon        *string        `json:"icon"`
	Area        *string        `json:"area_id"`
	Categories  map[string]any `json:"categories"`
	Labels      []string       `json:"labels"`
	Aliases     []*string      `json:"aliases"`
	DisabledBy  *string        `json:"disabled_by"`
	HiddenBy    *string        `json:"hidden_by"`
	DeviceClass *string        `json:"device_class"`
	Sensor      map[string]any `json:"sensor,omitempty"`
	Voice       bool           `json:"voice"`
}

// the kind for an entity's settings, by the id Home Assistant keeps it by, which stays when its entity_id is changed
var _ = undoable(&undoKind{
	name: "entity",
	read: func(ctx context.Context, r *registry, id string) (json.RawMessage, error) {
		entityID, err := r.entityByKey(ctx, id)
		if entityID == "" || err != nil {
			return nil, err
		}
		var thing struct {
			entityThing
			Options map[string]map[string]any `json:"options"`
		}
		if err := r.conn.Call(ctx, "config/entity_registry/get", []any{map[string]any{"entity_id": entityID}}, &thing); err != nil {
			return nil, err
		}
		voice, err := r.exposed(ctx)
		if err != nil {
			return nil, err
		}
		thing.Sensor, thing.Voice = thing.Options["sensor"], voice[entityID]

		return json.Marshal(thing.entityThing)
	},
	put: func(ctx context.Context, r *registry, _ string, was, now json.RawMessage) error {
		if was == nil || now == nil {
			return errors.New("an entity is made and removed by its integration, so only its settings are put back")
		}
		before, err := fromJSON[entityThing](was)
		if err != nil {
			return err
		}
		current, err := fromJSON[entityThing](now)
		if err != nil {
			return err
		}

		fields := map[string]any{"entity_id": current.EntityID, "name": before.Name, "icon": before.Icon, "area_id": before.Area, "labels": orEmpty(before.Labels), "aliases": orEmpty(before.Aliases), "device_class": before.DeviceClass}
		if before.EntityID != current.EntityID {
			fields["new_entity_id"] = before.EntityID
		}
		categories := map[string]any{}
		for scope := range current.Categories {
			categories[scope] = nil
		}
		maps.Copy(categories, before.Categories)
		if len(categories) > 0 {
			fields["categories"] = categories
		}
		if (before.DisabledBy == nil) != (current.DisabledBy == nil) {
			fields["disabled_by"] = userOrNone(before.DisabledBy)
		}
		if (before.HiddenBy == nil) != (current.HiddenBy == nil) {
			fields["hidden_by"] = userOrNone(before.HiddenBy)
		}
		if !sameJSON(asRaw(before.Sensor), asRaw(current.Sensor)) {
			sensor := before.Sensor
			if sensor == nil {
				sensor = map[string]any{}
			}
			fields["options_domain"], fields["options"] = "sensor", sensor
		}
		if err := r.send(ctx, "config/entity_registry/update", fields); err != nil {
			return err
		}

		if before.Voice != current.Voice {
			return r.send(ctx, "homeassistant/expose_entity", map[string]any{"assistants": []string{"conversation"}, "entity_ids": []string{before.EntityID}, "should_expose": before.Voice})
		}

		return nil
	},
})

// asRaw is a value read from JSON as JSON again.
func asRaw(v any) json.RawMessage {
	raw, _ := json.Marshal(v)

	return raw
}

// orEmpty is a list, empty rather than nil, which Home Assistant would refuse.
func orEmpty[T any](list []T) []T {
	if list == nil {
		return []T{}
	}

	return list
}

// entityByKey is the entity_id of the entity Home Assistant keeps by an id, empty when there is none.
func (r *registry) entityByKey(ctx context.Context, key string) (string, error) {
	var all []struct {
		ID       string `json:"id"`
		EntityID string `json:"entity_id"`
	}
	if err := r.conn.Call(ctx, "config/entity_registry/list", nil, &all); err != nil {
		return "", err
	}
	for _, e := range all {
		if e.ID == key {
			return e.EntityID, nil
		}
	}

	return "", nil
}

// keepEntity keeps an entity's settings as they are before a change to them.
func (r *registry) keepEntity(ctx context.Context, key string, entityID homeassistant.EntityID) error {
	return r.keep(ctx, "entity", key, string(entityID))
}

// appThing is an installed app's settings as its undo file keeps them.
type appThing struct {
	Options    map[string]any `json:"options"`
	Network    map[string]any `json:"network,omitempty"`
	Boot       string         `json:"boot"`
	AutoUpdate bool           `json:"auto_update"`
	Watchdog   bool           `json:"watchdog"`
}

// the kind for an installed app's settings, by its slug
var _ = undoable(&undoKind{
	name: "app",
	read: func(ctx context.Context, r *registry, slug string) (json.RawMessage, error) {
		a, err := r.readApp(ctx, slug)
		if err != nil || !a.installed() {
			return nil, err
		}

		return json.Marshal(appThing{Options: a.Options, Network: a.Network, Boot: a.Boot, AutoUpdate: a.AutoUpdate, Watchdog: a.Watchdog})
	},
	put: func(ctx context.Context, r *registry, slug string, was, now json.RawMessage) error {
		if was == nil || now == nil {
			return errors.New("an app is installed and removed apart from its settings, so only its settings are put back")
		}
		thing, err := fromJSON[appThing](was)
		if err != nil {
			return err
		}
		body := map[string]any{"options": orEmptyMap(thing.Options), "boot": thing.Boot, "auto_update": thing.AutoUpdate, "watchdog": thing.Watchdog}
		if thing.Network != nil {
			body["network"] = thing.Network
		}

		return r.supervisor(ctx, "post", "/addons/"+slug+"/options", body, appRunWait, nil)
	},
})

// orEmptyMap is a record, empty rather than nil.
func orEmptyMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}

	return m
}

// serverThing is the home's settings as its undo file keeps them, where it is among them, which the file alone holds.
type serverThing struct {
	Name        string  `json:"location_name"`
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
	Elevation   int     `json:"elevation"`
	Radius      int     `json:"radius"`
	UnitSystem  string  `json:"unit_system"`
	TimeZone    string  `json:"time_zone"`
	Currency    string  `json:"currency"`
	Country     any     `json:"country"`
	Language    string  `json:"language"`
	InternalURL any     `json:"internal_url"`
	ExternalURL any     `json:"external_url"`
}

// the kind for the home's settings, of which there is one
var _ = undoable(&undoKind{
	name: "server", called: "the home's settings",
	read: func(ctx context.Context, r *registry, _ string) (json.RawMessage, error) {
		got, err := r.ha.Core.GetConfig(ctx)
		if err != nil || got.Answer == nil {
			return nil, cmp.Or(err, errors.New("no answer came of reading the settings"))
		}
		c := got.Answer
		thing := serverThing{Name: c.LocationName, Latitude: c.Latitude, Longitude: c.Longitude, Elevation: c.Elevation, Radius: c.Radius, UnitSystem: unitSystemOf(c.UnitSystem), TimeZone: c.TimeZone, Currency: c.Currency, Language: c.Language, InternalURL: c.InternalUrl, ExternalURL: c.ExternalUrl}
		if c.Country != "" {
			thing.Country = c.Country
		}

		return json.Marshal(thing)
	},
	put: func(ctx context.Context, r *registry, _ string, was, _ json.RawMessage) error {
		fields, err := asRecord(was)
		if err != nil {
			return err
		}

		return r.send(ctx, "config/core/update", fields)
	},
})

// energyKeys are the lists of the energy dashboard's settings, as Home Assistant keeps them.
var energyKeys = []string{"energy_sources", "device_consumption", "device_consumption_water", "device_consumption_gas"}

// the kind for the energy dashboard's settings, of which there is one
var _ = undoable(&undoKind{
	name: "energy", called: "the energy dashboard's settings",
	read: func(ctx context.Context, r *registry, _ string) (json.RawMessage, error) {
		var prefs map[string]any
		err := r.conn.Call(ctx, "energy/get_prefs", nil, &prefs)
		if refused := new(client.CallError); errors.As(err, &refused) && refused.ErrName == "not_found" {
			err = nil
		}
		if err != nil {
			return nil, err
		}

		thing := map[string]any{}
		for _, key := range energyKeys {
			thing[key] = cmp.Or[any](prefs[key], []any{})
		}

		return json.Marshal(thing)
	},
	put: func(ctx context.Context, r *registry, _ string, was, _ json.RawMessage) error {
		prefs, err := asRecord(was)
		if err != nil {
			return err
		}

		return r.send(ctx, "energy/save_prefs", prefs)
	},
})

// the kind for a to-do list's items, in order, by the list's entity_id: an item removed comes back with a new uid, so items are compared
// without theirs, and one whose uid is gone is found by its summary
var _ = undoable(&undoKind{
	name: "todo",
	same: func(raw json.RawMessage) json.RawMessage {
		items, err := fromJSON[[]todoItem](raw)
		if err != nil {
			return raw
		}
		for i := range items {
			items[i].Item = ""
		}

		return asRaw(items)
	},
	read: func(ctx context.Context, r *registry, list string) (json.RawMessage, error) {
		items, err := r.todoItems(ctx, homeassistant.EntityID(list))
		if err != nil {
			return nil, err
		}

		return json.Marshal(items)
	},
	put: func(ctx context.Context, r *registry, list string, was, now json.RawMessage) error {
		before, err := fromJSON[[]todoItem](was)
		if err != nil {
			return err
		}
		current, err := fromJSON[[]todoItem](now)
		if err != nil {
			return err
		}
		l, err := r.todoListAsked(ctx, list, 0, "")
		if err != nil {
			return err
		}
		// each item before, matched to one now by its uid, or by its summary when its uid is gone
		matched := map[string]*todoItem{}
		taken := map[string]bool{}
		for _, by := range []func(b, c todoItem) bool{func(b, c todoItem) bool { return b.Item == c.Item }, func(b, c todoItem) bool { return b.Summary == c.Summary }} {
			for _, b := range before {
				if matched[b.Item] != nil {
					continue
				}
				if i := slices.IndexFunc(current, func(c todoItem) bool { return !taken[c.Item] && by(b, c) }); i >= 0 {
					matched[b.Item], taken[current[i].Item] = &current[i], true
				}
			}
		}

		var gone []string
		for _, c := range current {
			if !taken[c.Item] {
				gone = append(gone, c.Item)
			}
		}
		if len(gone) > 0 {
			if err := r.todoCall(ctx, l, "remove_item", map[string]any{"item": gone}); err != nil {
				return err
			}
		}

		// what each item is now, by its uid before, which an item added again does not keep
		uids := map[string]string{}
		for _, b := range before {
			c := matched[b.Item]
			if c == nil {
				if c, err = r.todoAgain(ctx, l, b); err != nil {
					return err
				}
			}
			uids[b.Item] = c.Item

			data := map[string]any{"item": c.Item}
			if c.Summary != b.Summary {
				data["rename"] = b.Summary
			}
			if c.Done != b.Done {
				data["status"] = map[bool]string{true: "completed", false: "needs_action"}[b.Done]
			}
			if !sameMoment(c.Due, b.Due) {
				field, _, _ := todoDue(cmp.Or(b.Due, c.Due))
				data[field] = nilIfEmpty(b.Due)
			}
			if c.Description != b.Description {
				data["description"] = nilIfEmpty(b.Description)
			}
			if len(data) > 1 {
				if err := r.todoCall(ctx, l, "update_item", data); err != nil {
					return err
				}
			}
		}

		if l.bits&todoMoves == 0 {
			return nil
		}
		items, err := r.todoItems(ctx, l.List)
		if err != nil {
			return err
		}
		order := make([]string, 0, len(before))
		for _, b := range before {
			order = append(order, uids[b.Item])
		}
		if slices.Equal(order, itemUIDs(items)) {
			return nil
		}
		for i, uid := range order {
			after := ""
			if i > 0 {
				after = order[i-1]
			}
			if _, err := r.ha.TodoItem.Move(ctx, homeassistant.TodoItemMoveFields{EntityId: l.List, Uid: uid, PreviousUid: after}); err != nil {
				return err
			}
		}

		return nil
	},
})

// todoAgain adds an item that was removed back to a list, and answers it as it is now, with its new uid.
func (r *registry) todoAgain(ctx context.Context, l *todoList, item todoItem) (*todoItem, error) {
	known, err := r.todoItems(ctx, l.List)
	if err != nil {
		return nil, err
	}
	data := map[string]any{"item": item.Summary}
	if item.Due != "" {
		field, _, _ := todoDue(item.Due)
		data[field] = item.Due
	}
	if item.Description != "" {
		data["description"] = item.Description
	}
	if err := r.todoCall(ctx, l, "add_item", data); err != nil {
		return nil, err
	}

	items, err := r.todoItems(ctx, l.List)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if !slices.Contains(itemUIDs(known), items[i].Item) {
			return &items[i], nil
		}
	}

	return nil, fmt.Errorf("%q was added to %s again, and is not there", item.Summary, l.Name)
}

// itemUIDs are the uids of items, in order.
func itemUIDs(items []todoItem) []string {
	uids := make([]string, 0, len(items))
	for _, i := range items {
		uids = append(uids, i.Item)
	}

	return uids
}

// nilIfEmpty is a text, or null to clear it.
func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}

	return s
}

// the kind for a calendar event, by its calendar, uid and, for one time of a repeating one, its recurrence_id, as calendar.home|uid|time: an
// event removed comes back with a new uid
var _ = undoable(&undoKind{
	name: "event",
	read: func(ctx context.Context, r *registry, id string) (json.RawMessage, error) {
		c, uid, recurrence := eventKey(id)
		now := time.Now()
		all, err := r.events(ctx, c, now.Add(-calendarBack), now.Add(calendarOnward))
		if err != nil {
			return nil, err
		}
		for i := range all {
			if all[i].Event == uid && (recurrence == "" || all[i].Recurrence == recurrence) {
				return json.Marshal(all[i])
			}
		}

		return nil, nil
	},
	put: func(ctx context.Context, r *registry, id string, was, now json.RawMessage) error {
		c, uid, recurrence := eventKey(id)
		if was == nil {
			_, err := r.ha.CalendarEvent.Delete(ctx, homeassistant.CalendarEventDeleteFields{EntityId: c.Calendar, Uid: uid})

			return err
		}

		e, err := fromJSON[eventRow](was)
		if err != nil {
			return err
		}
		event := &homeassistant.FieldsEvent{Summary: e.Summary, Dtstart: e.Start, Dtend: e.End, Description: e.Description, Location: e.Location}
		if recurrence == "" {
			event.Rrule = e.Repeats
		}
		if now != nil {
			fields := homeassistant.CalendarEventUpdateFields{EntityId: c.Calendar, Uid: uid, Event: event}
			if recurrence != "" {
				fields.RecurrenceId = client.NullableOf(recurrence)
			}
			_, err = r.ha.CalendarEvent.Update(ctx, fields)

			return err
		}

		if _, err := r.ha.CalendarEvent.Create(ctx, homeassistant.CalendarEventCreateFields{EntityId: c.Calendar, Event: event}); err != nil {
			return err
		}
		again, err := r.eventStarting(ctx, c, e.Start, func(found *eventRow) bool { return found.Summary == e.Summary && found.Event != uid })
		if err != nil || again == nil {
			return cmp.Or(err, fmt.Errorf("the event %q was made again, and is not there", e.Summary))
		}
		r.madeEvent(ctx, c.Calendar, again)

		return nil
	},
})

// eventKey is the calendar, uid and recurrence_id of an event's id as its undo file keeps it.
func eventKey(id string) (c *calendarRow, uid, recurrence string) {
	parts := strings.SplitN(id, "|", 3)
	for len(parts) < 3 {
		parts = append(parts, "")
	}

	return &calendarRow{Calendar: homeassistant.EntityID(parts[0]), Name: parts[0]}, parts[1], parts[2]
}

// keepEvent keeps an event, or one time of a repeating one, as it is before a change to it.
func (r *registry) keepEvent(ctx context.Context, calendar homeassistant.EntityID, e *eventRow, recurrence string) error {
	return r.keep(ctx, "event", string(calendar)+"|"+e.Event+"|"+recurrence, string(calendar)+"-"+slugOf(e.Summary))
}

// madeEvent keeps an event a change made.
func (r *registry) madeEvent(ctx context.Context, calendar homeassistant.EntityID, e *eventRow) {
	r.made(ctx, "event", string(calendar)+"|"+e.Event+"|", string(calendar)+"-"+slugOf(e.Summary))
}
