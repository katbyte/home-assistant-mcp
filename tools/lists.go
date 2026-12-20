package tools

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerIntegrationTools(r *registry) {
	type row struct {
		EntryID    homeassistant.ConfigEntryID `json:"entry_id"              jsonschema:"what this one setup of the integration is known by"`
		Domain     string                      `json:"domain"                jsonschema:"the integration, e.g. zha, mqtt, hue"`
		Title      string                      `json:"title"                 jsonschema:"what this setup is called"`
		State      string                      `json:"state"                 jsonschema:"loaded when it works; setup_error, setup_retry or migration_error when it does not; not_loaded when disabled or not started"`
		Reason     string                      `json:"reason,omitempty"      jsonschema:"why it is not loaded, in Home Assistant's words"`
		Source     string                      `json:"source"                jsonschema:"how it came to be set up: user, import (from configuration.yaml), or a discovery such as zeroconf, usb, mqtt"`
		DisabledBy string                      `json:"disabled_by,omitempty" jsonschema:"who disabled it, when it is"`
		Devices    int                         `json:"devices"               jsonschema:"how many devices it brought"`
		Entities   int                         `json:"entities"              jsonschema:"how many entities it brought"`
	}
	type in struct {
		Domain string `json:"domain,omitempty" jsonschema:"only this integration's setups, e.g. mqtt"`
		State  string `json:"state,omitempty"  jsonschema:"only setups in this state, e.g. setup_error"`
		mcpregistry.PageIn
	}
	type out struct {
		Integrations []row `json:"integrations"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "integration_list",
		Description: "List the integrations Home Assistant has set up, one row per setup (an integration set up twice is two rows): its domain and title, whether it loaded and why not, how it came to be set up, and how many devices and entities it brought. Filter by domain or state. Sorted by domain, then title.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in in) (*mcp.CallToolResult, out, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, out{}, err
		}

		devices, entities := h.perEntry()

		rows := []row{}
		for i := range h.entries {
			e := &h.entries[i]
			if !same(in.Domain, e.Domain) || !same(in.State, string(e.State)) {
				continue
			}
			rows = append(rows, row{EntryID: e.EntryId, Domain: e.Domain, Title: e.Title, State: string(e.State), Reason: reasonOf(e), Source: e.Source, DisabledBy: e.DisabledBy, Devices: devices[e.EntryId], Entities: entities[e.EntryId]})
		}
		slices.SortFunc(rows, func(a, b row) int {
			return cmp.Or(cmp.Compare(a.Domain, b.Domain), cmp.Compare(a.Title, b.Title), cmp.Compare(a.EntryID, b.EntryID))
		})

		var o out
		o.Integrations, o.PageOut = mcpregistry.Page(rows, in.PageIn)

		return nil, o, nil
	})
}

// deviceRow is one device as a list gives it.
type deviceRow struct {
	ID           homeassistant.DeviceID      `json:"id"                      jsonschema:"what the device is asked for by, in device_get"`
	Name         string                      `json:"name"                    jsonschema:"what it goes by: the name its owner gave it, or the one it came with"`
	Manufacturer string                      `json:"manufacturer,omitempty"`
	Model        string                      `json:"model,omitempty"`
	Integration  string                      `json:"integration,omitempty"   jsonschema:"the integration it came from, by domain"`
	EntryID      homeassistant.ConfigEntryID `json:"entry_id,omitempty"      jsonschema:"the integration's setup it came from, as integration_update takes it"`
	Area         string                      `json:"area,omitempty"          jsonschema:"the area it is in"`
	Entities     int                         `json:"entities"                jsonschema:"how many entities it has, disabled ones too"`
	Version      string                      `json:"sw_version,omitempty"    jsonschema:"the firmware or software it says it runs"`
	DisabledBy   string                      `json:"disabled_by,omitempty"   jsonschema:"who disabled it, when it is"`
	ViaDeviceID  homeassistant.DeviceID      `json:"via_device_id,omitempty" jsonschema:"the hub or bridge it is reached through"`
	Kind         string                      `json:"kind,omitempty"          jsonschema:"service for something that is not a physical device, such as a weather forecast"`
	Labels       []homeassistant.LabelID     `json:"labels,omitempty"`
}

// deviceRow is everything a list says of one device.
func (h *home) deviceRow(d *homeassistant.Device, entities int) deviceRow {
	return deviceRow{
		ID: d.Id, Name: deviceName(d), Manufacturer: d.Manufacturer, Model: d.Model, Integration: h.integrationOf(d), EntryID: d.PrimaryConfigEntry, Area: h.areaName(d.AreaId),
		Entities: entities, Version: d.SwVersion, DisabledBy: d.DisabledBy, ViaDeviceID: d.ViaDeviceId, Kind: string(d.EntryType), Labels: d.Labels,
	}
}

// entitiesByDevice is how many entities each device has, by the device's id.
func (h *home) entitiesByDevice() map[homeassistant.DeviceID]int {
	count := map[homeassistant.DeviceID]int{}
	for _, e := range h.entities {
		count[e.DeviceId]++
	}

	return count
}

// findDevice is the one device asked for by its id or its exact name, whatever the name's case. A name several devices share takes the
// area in front, as Home Assistant joins them in entity_ids: "kitchen sink plug".
func (h *home) findDevice(asked string) (*homeassistant.Device, error) {
	if d := h.device[homeassistant.DeviceID(asked)]; d != nil {
		return d, nil
	}

	found := h.devicesNamed(asked, deviceName)
	if len(found) == 0 {
		found = h.devicesNamed(asked, h.areaAndName)
	}

	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no device has the id or the name %q: device_list finds one by a part of its name", asked)
	case 1:
		return found[0], nil
	}

	// each by its area and name, unless that is what was asked or another has it too, and then by its id
	ways := make([]string, 0, len(found))
	for _, d := range found {
		way := h.areaAndName(d)
		if h.areaName(d.AreaId) == "" || strings.EqualFold(way, asked) || len(h.devicesNamed(way, h.areaAndName)) > 1 {
			way = string(d.Id)
		}
		ways = append(ways, strconv.Quote(way))
	}

	return nil, fmt.Errorf("%d devices are named %q: ask for one as %s, with its area in front of its name or by its id", len(found), asked, strings.Join(ways, " or "))
}

// devicesNamed is the devices whose name, as name gives it, is the one asked, whatever its case.
func (h *home) devicesNamed(asked string, name func(*homeassistant.Device) string) []*homeassistant.Device {
	var found []*homeassistant.Device
	for i := range h.devices {
		if strings.EqualFold(name(&h.devices[i]), asked) {
			found = append(found, &h.devices[i])
		}
	}

	return found
}

// areaAndName is a device's area and name together, as Home Assistant joins them in entity_ids: "kitchen sink plug", or its name alone when
// it is in no area.
func (h *home) areaAndName(d *homeassistant.Device) string {
	return strings.TrimSpace(h.areaName(d.AreaId) + " " + deviceName(d))
}

func registerDeviceTools(r *registry) {
	type listIn struct {
		Query        string `json:"query,omitempty"        jsonschema:"only devices with this in their name, manufacturer or model, whatever its case"`
		Area         string `json:"area,omitempty"         jsonschema:"only devices in this area, by its name or area_id; none for devices in no area"`
		Integration  string `json:"integration,omitempty"  jsonschema:"only devices from this integration, by domain"`
		Manufacturer string `json:"manufacturer,omitempty" jsonschema:"only devices from this manufacturer"`
		mcpregistry.PageIn
	}
	type listOut struct {
		Devices []deviceRow `json:"devices"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "device_list",
		Description: "List the devices Home Assistant knows: each one's name, manufacturer, model, the integration it came from, the area it is in, how many entities it has, and whether it is disabled. Filter by a part of the name, by area (none for devices in no area), integration or manufacturer. Sorted by name. device_get describes one with its entities.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, listOut{}, err
		}

		count := h.entitiesByDevice()
		rows := []deviceRow{}
		for i := range h.devices {
			d := &h.devices[i]
			row := h.deviceRow(d, count[d.Id])
			if !has(in.Query, row.Name, row.Manufacturer, row.Model) || !same(in.Integration, row.Integration) || !same(in.Manufacturer, row.Manufacturer) || !inArea(in.Area, string(d.AreaId), row.Area) {
				continue
			}
			rows = append(rows, row)
		}
		slices.SortFunc(rows, func(a, b deviceRow) int {
			return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
		})

		var out listOut
		out.Devices, out.PageOut = mcpregistry.Page(rows, in.PageIn)

		return nil, out, nil
	})

	type getIn struct {
		Device string `json:"device" jsonschema:"the device's id, or its exact name, with its area in front when another has the name: kitchen sink plug"`
	}
	type getOut struct {
		deviceRow
		ModelID       string      `json:"model_id,omitempty"`
		HwVersion     string      `json:"hw_version,omitempty"`
		SerialNumber  string      `json:"serial_number,omitempty"`
		Configuration string      `json:"configuration_url,omitempty" jsonschema:"where the device's own settings page is, when it has one"`
		Created       string      `json:"created,omitempty"           jsonschema:"when Home Assistant first saw it"`
		Modified      string      `json:"modified,omitempty"          jsonschema:"when its record was last changed"`
		EntityRows    []entityRow `json:"entity_rows"                 jsonschema:"its entities with their states, disabled ones too"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "device_get",
		Description: "Describe one device, asked for by its id or its exact name: everything device_list says of it, its hardware and firmware versions and serial number, when Home Assistant first saw it, and every entity it has with its state.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, getOut{}, err
		}
		d, err := h.findDevice(in.Device)
		if err != nil {
			return nil, getOut{}, err
		}

		out := getOut{ModelID: text(d.ModelId), HwVersion: text(d.HwVersion), SerialNumber: text(d.SerialNumber), Configuration: d.ConfigurationUrl, Created: h.clock.stamp(d.CreatedAt.Time), Modified: h.clock.stamp(d.ModifiedAt.Time), EntityRows: []entityRow{}}
		for _, id := range h.entityIDs() {
			if e := h.registered[id]; e != nil && e.DeviceId == d.Id {
				out.EntityRows = append(out.EntityRows, h.entityRow(id))
			}
		}
		out.deviceRow = h.deviceRow(d, len(out.EntityRows))

		return nil, out, nil
	})
}

// inArea reports whether something is in the area asked for, by the area's id or its name; "none" asks for what is in no area.
func inArea(asked, id, name string) bool {
	switch {
	case asked == "":
		return true
	case strings.EqualFold(asked, "none"):
		return id == ""
	default:
		return id != "" && (asked == id || strings.EqualFold(asked, name))
	}
}

func registerEntityTools(r *registry) {
	type listIn struct {
		Query       string `json:"query,omitempty"        jsonschema:"only entities with this in their entity_id or name, whatever its case"`
		Domain      string `json:"domain,omitempty"       jsonschema:"only this kind of entity: light, sensor, switch, binary_sensor, ..."`
		State       string `json:"state,omitempty"        jsonschema:"only entities in this state, e.g. unavailable, on"`
		Area        string `json:"area,omitempty"         jsonschema:"only entities in this area, their own or their device's, by its name or area_id; none for entities in no area"`
		Integration string `json:"integration,omitempty"  jsonschema:"only entities from this integration, by domain"`
		DeviceClass string `json:"device_class,omitempty" jsonschema:"only entities of this device class, e.g. battery, temperature"`
		Disabled    *bool  `json:"disabled,omitempty"     jsonschema:"true for disabled entities only, false to leave them out; both when not given"`
		mcpregistry.PageIn
	}
	type listOut struct {
		Entities []entityRow `json:"entities"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "entity_list",
		Description: "List entities: each one's entity_id, name, state and unit, the integration and device it belongs to, the area it is in, and whether it is disabled or hidden. Disabled entities are listed too, with no state. Filter by a part of the id or name, by domain (light, sensor), state (unavailable), area, integration, device class (battery) or disabled. A home has thousands, so filter. Sorted by entity_id. entity_get gives one with all its attributes.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, listOut{}, err
		}

		rows := []entityRow{}
		for _, id := range h.entityIDs() {
			row := h.entityRow(id)
			if !has(in.Query, string(row.EntityID), row.Name) || !same(in.Domain, domainOf(id)) || !same(in.State, row.State) || !same(in.Integration, row.Integration) || !same(in.DeviceClass, row.DeviceClass) {
				continue
			}
			if !inArea(in.Area, string(row.areaID), row.Area) {
				continue
			}
			if in.Disabled != nil && *in.Disabled != (row.DisabledBy != "") {
				continue
			}
			rows = append(rows, row)
		}

		var out listOut
		out.Entities, out.PageOut = mcpregistry.Page(rows, in.PageIn)

		return nil, out, nil
	})

	type getIn struct {
		EntityID homeassistant.EntityID `json:"entity_id" jsonschema:"the entity, e.g. light.kitchen"`
	}
	type getOut struct {
		entityRow
		Attributes   map[string]any `json:"attributes"              jsonschema:"everything else the entity reports beside its state, as the integration gives it"`
		Updated      string         `json:"updated,omitempty"       jsonschema:"when its state or attributes last changed"`
		Reported     string         `json:"reported,omitempty"      jsonschema:"when it last reported, changed or not"`
		UniqueID     string         `json:"unique_id,omitempty"     jsonschema:"what the integration knows it by; an entity without one cannot be renamed or disabled"`
		OriginalName string         `json:"original_name,omitempty" jsonschema:"the name the integration gave it, before any rename"`
		Icon         string         `json:"icon,omitempty"`
		Aliases      []string       `json:"aliases,omitempty"       jsonschema:"other names the voice assistants know it by, its own name among them where Home Assistant counts it as one"`
		Registered   bool           `json:"registered"              jsonschema:"whether Home Assistant keeps a record of it: one it does not cannot be renamed, moved or disabled"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "entity_get",
		Description: "Describe one entity by its entity_id: everything entity_list says of it, every attribute it reports, when it last changed and last reported, and what Home Assistant records about it (its unique id, original name, icon and aliases).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, getOut{}, err
		}
		if h.state[in.EntityID] == nil && h.registered[in.EntityID] == nil {
			return nil, getOut{}, fmt.Errorf("there is no entity %q: entity_list finds one by a part of its id or name", in.EntityID)
		}

		out := getOut{entityRow: h.entityRow(in.EntityID), Attributes: map[string]any{}}
		if s := h.state[in.EntityID]; s != nil {
			out.Attributes, out.Updated, out.Reported = h.clock.toldEach(s.Attributes), h.clock.when(s.LastUpdated), h.clock.when(s.LastReported)
		}
		if e := h.registered[in.EntityID]; e != nil {
			out.Registered, out.UniqueID, out.OriginalName, out.Icon = true, e.UniqueId, e.OriginalName, e.Icon

			// the names the voice assistants know it by are only in the entity's own record, not in the list of them all
			one, err := r.ha.ConfigEntityRegistry.Get(ctx, homeassistant.ConfigEntityRegistryGetFields{EntityId: in.EntityID})
			if err != nil {
				return nil, getOut{}, fmt.Errorf("reading the record of %s: %w", in.EntityID, err)
			}
			// an alias with no text is how Home Assistant says the entity's own name is one, whatever it is renamed to
			if one.Answer != nil {
				for _, alias := range one.Answer.Aliases {
					out.Aliases = append(out.Aliases, aliasText(alias, out.Name))
				}
			}
		}

		return nil, out, nil
	})
}

func registerAreaTools(r *registry) {
	type row struct {
		AreaID   homeassistant.AreaID    `json:"area_id"           jsonschema:"what the area is asked for by"`
		Name     string                  `json:"name"`
		Floor    string                  `json:"floor,omitempty"   jsonschema:"the floor it is on, by name"`
		Level    *int                    `json:"level,omitempty"   jsonschema:"that floor's level: 0 is the ground floor; absent for a floor given no level"`
		Devices  int                     `json:"devices"           jsonschema:"how many devices are in it"`
		Entities int                     `json:"entities"          jsonschema:"how many entities are in it, by their own area or their device's"`
		Aliases  []string                `json:"aliases,omitempty"`
		Labels   []homeassistant.LabelID `json:"labels,omitempty"`
	}
	type out struct {
		Areas []row `json:"areas"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "area_list",
		Description: "List the areas of the home: each one's name, the floor it is on, and how many devices and entities are in it. An entity counts by its own area, or its device's when it has none of its own. Sorted by name.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpregistry.PageIn) (*mcp.CallToolResult, out, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, out{}, err
		}

		devices, entities := map[homeassistant.AreaID]int{}, map[homeassistant.AreaID]int{}
		for _, d := range h.devices {
			devices[d.AreaId]++
		}
		for _, e := range h.entities {
			area := e.AreaId
			if d := h.device[e.DeviceId]; area == "" && d != nil {
				area = d.AreaId
			}
			entities[area]++
		}

		rows := []row{}
		for _, a := range h.areas {
			one := row{AreaID: a.AreaId, Name: a.Name, Devices: devices[a.AreaId], Entities: entities[a.AreaId], Aliases: a.Aliases, Labels: a.Labels}
			if f := h.floor[a.FloorId]; f != nil {
				one.Floor, one.Level = f.Name, f.Level
			}
			rows = append(rows, one)
		}
		slices.SortFunc(rows, func(a, b row) int {
			return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.AreaID, b.AreaID))
		})

		var o out
		o.Areas, o.PageOut = mcpregistry.Page(rows, in)

		return nil, o, nil
	})
}
