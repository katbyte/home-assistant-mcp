package tools

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// home is everything Home Assistant keeps about what it runs, read once for one answer: its integrations, devices, entities and their
// states, and the areas and floors they are put in. The lists name each other by id, so an answer that says which area a device is in, or
// which device an entity belongs to, needs them all.
type home struct {
	entries  []homeassistant.ConfigEntry
	devices  []homeassistant.Device
	entities []homeassistant.ConfigEntityRegistryListResultItem
	areas    []homeassistant.Area
	floors   []homeassistant.Floor
	states   []homeassistant.State

	entry      map[homeassistant.ConfigEntryID]*homeassistant.ConfigEntry
	device     map[homeassistant.DeviceID]*homeassistant.Device
	registered map[homeassistant.EntityID]*homeassistant.ConfigEntityRegistryListResultItem
	area       map[homeassistant.AreaID]*homeassistant.Area
	floor      map[homeassistant.FloorID]*homeassistant.Floor
	state      map[homeassistant.EntityID]*homeassistant.State

	// clock tells the times read from it
	clock clock
}

// home reads everything Home Assistant keeps about what it runs.
func (r *registry) home(ctx context.Context) (*home, error) {
	h := &home{clock: r.clock(ctx)}

	entries, err := r.ha.ConfigEntries.Get(ctx, homeassistant.ConfigEntriesGetFields{})
	if err != nil {
		return nil, fmt.Errorf("reading the integrations: %w", err)
	}
	devices, err := r.ha.ConfigDeviceRegistry.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the devices: %w", err)
	}
	entities, err := r.ha.ConfigEntityRegistry.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the entities: %w", err)
	}
	areas, err := r.ha.ConfigAreaRegistry.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the areas: %w", err)
	}
	floors, err := r.ha.ConfigFloorRegistry.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the floors: %w", err)
	}
	states, err := r.ha.Core.GetStates(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the states: %w", err)
	}
	h.entries, h.devices, h.entities, h.areas, h.floors, h.states = entries.Answer, devices.Answer, entities.Answer, areas.Answer, floors.Answer, states.Answer

	h.entry = byKey(h.entries, func(e *homeassistant.ConfigEntry) homeassistant.ConfigEntryID { return e.EntryId })
	h.device = byKey(h.devices, func(d *homeassistant.Device) homeassistant.DeviceID { return d.Id })
	h.registered = byKey(h.entities, func(e *homeassistant.ConfigEntityRegistryListResultItem) homeassistant.EntityID { return e.EntityId })
	h.area = byKey(h.areas, func(a *homeassistant.Area) homeassistant.AreaID { return a.AreaId })
	h.floor = byKey(h.floors, func(f *homeassistant.Floor) homeassistant.FloorID { return f.FloorId })
	h.state = byKey(h.states, func(s *homeassistant.State) homeassistant.EntityID { return s.EntityId })

	return h, nil
}

// byKey is a list's rows by the key each has.
func byKey[K comparable, T any](rows []T, key func(*T) K) map[K]*T {
	out := make(map[K]*T, len(rows))
	for i := range rows {
		out[key(&rows[i])] = &rows[i]
	}

	return out
}

// deviceName is what a device goes by: the name its owner gave it, or the one it came with.
func deviceName(d *homeassistant.Device) string {
	if d == nil {
		return ""
	}

	return cmp.Or(d.NameByUser, d.Name)
}

// areaName is an area's name from its id, "" for no area.
func (h *home) areaName(id homeassistant.AreaID) string {
	if a := h.area[id]; a != nil {
		return a.Name
	}

	return ""
}

// integrationOf is the integration a device came from, by its domain.
func (h *home) integrationOf(d *homeassistant.Device) string {
	if e := h.entry[d.PrimaryConfigEntry]; e != nil {
		return e.Domain
	}

	return ""
}

// perEntry is how many devices and entities each setup of an integration brought.
func (h *home) perEntry() (devices, entities map[homeassistant.ConfigEntryID]int) {
	devices, entities = map[homeassistant.ConfigEntryID]int{}, map[homeassistant.ConfigEntryID]int{}
	for _, d := range h.devices {
		for _, entry := range d.ConfigEntries {
			devices[entry]++
		}
	}
	for _, e := range h.entities {
		entities[e.ConfigEntryId]++
	}

	return devices, entities
}

// stopped is the setup a device or an entity comes from when that is not working, which is then why they cannot be reached; nil when it is.
func (h *home) stopped(id homeassistant.ConfigEntryID) *homeassistant.ConfigEntry {
	if e := h.entry[id]; e != nil && e.State != homeassistant.ConfigEntryStateLoaded {
		return e
	}

	return nil
}

// reasonOf is why a setup is not loaded, in Home Assistant's words; "" when it gave none, which some integrations send as the word None.
func reasonOf(e *homeassistant.ConfigEntry) string {
	if e.Reason == "None" {
		return ""
	}

	return e.Reason
}

// unreachable is the devices that cannot be reached, each with how many enabled entities it has: every one of them is unavailable, or is a
// sensor of the device's connection that says it is not connected, as ESPHome's status sensor stays available to say. A device with none
// enabled is not one of them.
func (h *home) unreachable() map[homeassistant.DeviceID]int {
	enabled, unavailable := map[homeassistant.DeviceID]int{}, map[homeassistant.DeviceID]int{}
	for _, e := range h.entities {
		if e.DisabledBy != "" || e.DeviceId == "" {
			continue
		}

		enabled[e.DeviceId]++
		if s := h.state[e.EntityId]; s != nil && (s.State == "unavailable" || disconnected(s)) {
			unavailable[e.DeviceId]++
		}
	}

	out := map[homeassistant.DeviceID]int{}
	for id, n := range enabled {
		if unavailable[id] == n {
			out[id] = n
		}
	}

	return out
}

// disconnected is whether a state is a sensor of a device's connection saying it is not connected.
func disconnected(s *homeassistant.State) bool {
	return domainOf(s.EntityId) == "binary_sensor" && text(s.Attributes["device_class"]) == "connectivity" && s.State == "off"
}

// entityIDs is every entity there is, sorted: the ones Home Assistant keeps a record of, which may be disabled and have no state, and the
// ones that only have a state, which it keeps no record of.
func (h *home) entityIDs() []homeassistant.EntityID {
	ids := make([]homeassistant.EntityID, 0, len(h.states))
	for id := range h.state {
		ids = append(ids, id)
	}
	for id := range h.registered {
		if h.state[id] == nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)

	return ids
}

// entityRow is one entity as a list gives it.
type entityRow struct {
	EntityID    homeassistant.EntityID  `json:"entity_id"              jsonschema:"what the entity is asked for by, e.g. light.kitchen"`
	Name        string                  `json:"name"                   jsonschema:"what it is shown as"`
	State       string                  `json:"state,omitempty"        jsonschema:"its state as text; unavailable is a device that cannot be reached, unknown one that has not reported; absent for a disabled entity"`
	Unit        string                  `json:"unit,omitempty"         jsonschema:"the unit a measurement's state is in"`
	DeviceClass string                  `json:"device_class,omitempty" jsonschema:"what kind of thing it measures or is, e.g. battery, temperature, door"`
	Integration string                  `json:"integration,omitempty"  jsonschema:"the integration it comes from, by domain"`
	DeviceID    homeassistant.DeviceID  `json:"device_id,omitempty"    jsonschema:"the device it belongs to, for device_get"`
	Device      string                  `json:"device,omitempty"       jsonschema:"that device's name"`
	Area        string                  `json:"area,omitempty"         jsonschema:"the area it is in: its own, or its device's"`
	DisabledBy  string                  `json:"disabled_by,omitempty"  jsonschema:"who disabled it (user, integration, device, config_entry); a disabled entity has no state"`
	HiddenBy    string                  `json:"hidden_by,omitempty"    jsonschema:"who hid it from the dashboards (user, integration)"`
	Category    string                  `json:"category,omitempty"     jsonschema:"config or diagnostic for an entity that sets up or reports on its device and is not part of the home"`
	Labels      []homeassistant.LabelID `json:"labels,omitempty"`
	Changed     string                  `json:"changed,omitempty"      jsonschema:"when its state last changed"`

	// areaID is the id of the area it is in, for filtering by one
	areaID homeassistant.AreaID
}

// entityRow is everything a list says of one entity, from its record and its state, whichever it has.
func (h *home) entityRow(id homeassistant.EntityID) entityRow {
	row := entityRow{EntityID: id, Name: string(id)}

	if e := h.registered[id]; e != nil {
		row.Name = cmp.Or(e.Name, e.OriginalName, string(id))
		row.Integration, row.DeviceID = e.Platform, e.DeviceId
		row.DisabledBy, row.HiddenBy, row.Category, row.Labels = e.DisabledBy, e.HiddenBy, string(e.EntityCategory), e.Labels
		row.areaID = e.AreaId

		if d := h.device[row.DeviceID]; d != nil {
			row.Device = deviceName(d)
			row.areaID = cmp.Or(row.areaID, d.AreaId)
		}
		row.Area = h.areaName(row.areaID)
	}

	if s := h.state[id]; s != nil {
		row.State, row.Changed = s.State, h.clock.when(s.LastChanged)
		row.Name = cmp.Or(text(s.Attributes["friendly_name"]), row.Name)
		row.Unit, row.DeviceClass = text(s.Attributes["unit_of_measurement"]), text(s.Attributes["device_class"])
	}

	return row
}
