package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// What the energy dashboard is set up with, as Settings > Dashboards > Energy keeps it: the grid, solar panels, batteries, gas, water and the
// meter of the whole home, and the devices whose use it shows, each with what Home Assistant finds wrong with it.

// energyList is one list of the energy dashboard's settings: what the tools call it, the type of source Home Assistant keeps its items as or
// the key of its list of devices, and what one item is, in words.
type energyList struct{ name, source, key, one string }

var energyLists = []energyList{
	{"grid", "grid", "", "grid connection"},
	{"solar", "solar", "", "solar panels"},
	{"battery", "battery", "", "battery"},
	{"gas", "gas", "", "gas meter"},
	{"water", "water", "", "water meter"},
	{"home", "home", "", "meter of the whole home"},
	{"devices", "", "device_consumption", "device"},
	{"water_devices", "", "device_consumption_water", "water device"},
	{"gas_devices", "", "device_consumption_gas", "gas device"},
}

// deviceFields are the fields a device of the energy dashboard has.
var deviceFields = []string{"stat_consumption", "stat_rate", "name", "included_in_stat"}

// energySettings are the energy dashboard's settings, each item as Home Assistant keeps it with what it finds wrong with it as issues; to
// energy_update, each list given replaces the whole list.
type energySettings struct {
	Grid         []map[string]any `json:"grid,omitempty"          jsonschema:"grid connections: stat_energy_from is the meter of what comes from the grid, stat_energy_to of what goes back; the cost comes from the statistic stat_cost, or a price per unit in the entity entity_energy_price or the number number_energy_price, and what goes back is paid by stat_compensation, entity_energy_price_export or number_energy_price_export; stat_rate is a power sensor; name is what the dashboard calls it"`
	Solar        []map[string]any `json:"solar,omitempty"         jsonschema:"solar panels: stat_energy_from is the meter of what they make, stat_rate a power sensor, config_entry_solar_forecast the entry_ids of forecast integrations"`
	Battery      []map[string]any `json:"battery,omitempty"       jsonschema:"batteries: stat_energy_from is the meter of what comes out and stat_energy_to of what goes in, or per way stat_energy_from_grid, stat_energy_from_solar, stat_energy_to_home and stat_energy_to_grid; stat_soc is the charge in %, capacity the usable kWh, or entity_capacity a sensor of it"`
	Gas          []map[string]any `json:"gas,omitempty"           jsonschema:"gas meters: stat_energy_from is the meter, and its cost as for the grid"`
	Water        []map[string]any `json:"water,omitempty"         jsonschema:"water meters: stat_energy_from is the meter, and its cost as for the grid"`
	Home         []map[string]any `json:"home,omitempty"          jsonschema:"at most one meter of all the home uses, in stat_energy_to"`
	Devices      []map[string]any `json:"devices,omitempty"       jsonschema:"devices whose electricity is shown: stat_consumption is the device's meter, stat_rate its power, included_in_stat the stat_consumption of a device whose meter counts this one too"`
	WaterDevices []map[string]any `json:"water_devices,omitempty" jsonschema:"devices whose water is shown, as devices"`
	GasDevices   []map[string]any `json:"gas_devices,omitempty"   jsonschema:"devices whose gas is shown, as devices"`
}

// lists is each list by its name, to read or set.
func (s *energySettings) lists() map[string]*[]map[string]any {
	return map[string]*[]map[string]any{
		"grid": &s.Grid, "solar": &s.Solar, "battery": &s.Battery, "gas": &s.Gas, "water": &s.Water, "home": &s.Home,
		"devices": &s.Devices, "water_devices": &s.WaterDevices, "gas_devices": &s.GasDevices,
	}
}

// energyIssue is one problem Home Assistant finds with an item of the energy dashboard's settings.
type energyIssue struct {
	Type         string            `json:"type"`
	Affected     [][]any           `json:"affected_entities"`
	Placeholders map[string]string `json:"translation_placeholders"`
}

// energyProblem is an energy issue about one entity, in words.
type energyProblem struct{ entity, check, severity, detail string }

// problems is what an issue says, one for each entity it is about.
func (i energyIssue) problems() []energyProblem {
	units := slices.Sorted(maps.Values(i.Placeholders))
	affected := i.Affected
	if len(affected) == 0 {
		affected = [][]any{{""}}
	}

	out := make([]energyProblem, 0, len(affected))
	for _, a := range affected {
		entity, value := fmt.Sprint(a[0]), any(nil)
		if len(a) > 1 {
			value = a[1]
		}

		p := energyProblem{entity: entity, check: i.Type, severity: warning}
		switch {
		case i.Type == "statistics_not_defined":
			p.detail = "no statistics are kept of " + entity + " yet: Home Assistant starts them within the hour for a sensor with a state class, and never for one without"
		case i.Type == "entity_not_defined":
			p.detail = entity + " is not there: what provides it is not working or is gone"
		case i.Type == "entity_unavailable":
			p.severity, p.detail = notice, entity+" is unavailable"
		case i.Type == "entity_state_non_numeric":
			p.detail = fmt.Sprintf("%s reads %v, which is not a number", entity, value)
		case i.Type == "entity_negative_state":
			p.detail = fmt.Sprintf("%s reads %v, below zero where it cannot be", entity, value)
		case strings.HasPrefix(i.Type, "entity_unexpected_unit_") && strings.HasSuffix(i.Type, "_price"):
			p.detail = fmt.Sprintf("the price %s is per %v, which the energy dashboard does not take: it takes %s", entity, value, strings.Join(units, "; "))
		case strings.HasPrefix(i.Type, "entity_unexpected_unit_"):
			p.detail = fmt.Sprintf("%s is in %v, which the energy dashboard does not take for it: it takes %s", entity, value, strings.Join(units, "; "))
		case i.Type == "entity_unexpected_device_class":
			p.detail = fmt.Sprintf("%s has the device class %v, which the energy dashboard does not take for it", entity, value)
		case i.Type == "entity_unexpected_state_class":
			p.detail = fmt.Sprintf("%s has the state class %v, which the energy dashboard does not take for it", entity, value)
		case i.Type == "entity_state_class_measurement_no_last_reset":
			p.detail = entity + " is a measurement that never says when it went back to zero, so the energy dashboard cannot tell how much was used"
		case i.Type == "recorder_untracked":
			p.detail = "the recorder leaves " + entity + " out, so the energy dashboard has nothing of it"
		case i.Type == "entity_gas_price_unit_mismatch":
			p.detail = "the price " + entity + " is not per the unit its gas meter is in, so the cost of the gas is not worked out"
		case i.Type == "battery_from_grid_without_grid_import":
			p.detail = entity + " measures the battery charging from the grid, and no grid connection measures what comes from the grid"
		case i.Type == "battery_from_solar_without_solar":
			p.detail = entity + " measures the battery charging from solar panels, and there are none set up"
		case i.Type == "battery_to_grid_without_grid_export":
			p.detail = entity + " measures the battery sending to the grid, and no grid connection measures what goes back to it"
		default:
			p.detail = strings.TrimPrefix(fmt.Sprintf("%s: Home Assistant finds %s", entity, strings.ReplaceAll(i.Type, "_", " ")), ": ")
		}
		out = append(out, p)
	}

	return out
}

// energyRead is the energy dashboard's settings with the problems of each item, by list and place.
type energyRead struct {
	settings energySettings
	problems map[string][][]energyProblem
}

// energy reads the energy dashboard's settings and checks them, as the energy dashboard's settings page does.
func (r *registry) energy(ctx context.Context) (*energyRead, error) {
	var prefs map[string]any
	got, err := r.ha.Energy.GetPrefs(ctx)
	// a Home Assistant whose energy dashboard was never set up has nothing to answer
	if refused := new(client.CallError); errors.As(err, &refused) && refused.ErrName == "not_found" {
		err = nil
	} else if err == nil {
		err = json.Unmarshal(got.Answer, &prefs)
	}
	if err != nil {
		return nil, fmt.Errorf("reading the energy dashboard's settings: %w", err)
	}

	checked, err := r.ha.Energy.Validate(ctx)
	if err != nil {
		return nil, fmt.Errorf("checking the energy dashboard's settings: %w", err)
	}
	var issues map[string][][]energyIssue
	if raw, err := json.Marshal(checked.EnergyValidateResult); err != nil {
		return nil, err
	} else if err := json.Unmarshal(raw, &issues); err != nil {
		return nil, fmt.Errorf("reading what the energy dashboard's check found: %w", err)
	}

	read := &energyRead{problems: map[string][][]energyProblem{}}
	lists := read.settings.lists()
	for _, l := range energyLists {
		*lists[l.name] = []map[string]any{}
	}
	place := func(list string, item map[string]any, found []energyIssue) {
		var problems []energyProblem
		var said []string
		for _, i := range found {
			for _, p := range i.problems() {
				problems, said = append(problems, p), append(said, p.detail)
			}
		}
		if len(said) > 0 {
			item["issues"] = said
		}
		*lists[list] = append(*lists[list], item)
		read.problems[list] = append(read.problems[list], problems)
	}

	for n, source := range objects(prefs["energy_sources"]) {
		kind := fmt.Sprint(source["type"])
		delete(source, "type")
		if i := slices.IndexFunc(energyLists, func(l energyList) bool { return l.source == kind }); i >= 0 {
			place(energyLists[i].name, source, at(issues["energy_sources"], n))
		}
	}
	for _, l := range energyLists {
		if l.key != "" {
			for n, device := range objects(prefs[l.key]) {
				place(l.name, device, at(issues[l.key], n))
			}
		}
	}

	return read, nil
}

// objects is a list of records read from JSON, leaving out anything that is not one.
func objects(v any) []map[string]any {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if record, ok := item.(map[string]any); ok {
			out = append(out, record)
		}
	}

	return out
}

// at is the nth of a list, or the zero value when it is shorter.
func at[T any](list []T, n int) T {
	var zero T
	if n < len(list) {
		return list[n]
	}

	return zero
}

// energyMeter is the statistic an item of the energy dashboard's settings is known by: its meter, or its name when it has none.
func energyMeter(item map[string]any) string {
	for _, field := range []string{"stat_energy_from", "stat_energy_to", "stat_consumption", "stat_energy_from_grid", "stat_energy_from_solar", "stat_energy_to_home", "stat_energy_to_grid", "stat_rate"} {
		if v, ok := item[field].(string); ok && v != "" {
			return v
		}
	}

	return cmp.Or(text(item["name"]), "with no meter")
}

// energySame reports whether two items of the energy dashboard's settings say the same, a field that is null being the same as one left
// out.
func energySame(a, b map[string]any) bool {
	set := func(item map[string]any) string {
		kept := map[string]any{}
		for k, v := range item {
			if v != nil && k != "issues" {
				kept[k] = v
			}
		}
		text, _ := json.Marshal(kept)

		return string(text)
	}

	return set(a) == set(b)
}

func auditEnergy(ctx context.Context, r *registry, h *home, _ auditOptions) (*findings, error) {
	read, err := r.energy(ctx)
	// a Home Assistant that does not know the command does not run its energy dashboard
	if refused := new(client.CallError); errors.As(err, &refused) && refused.ErrName == "unknown_command" {
		return &findings{}, nil
	}
	if err != nil {
		return nil, err
	}

	f := &findings{}
	for _, l := range energyLists {
		for _, item := range read.problems[l.name] {
			f.checked++
			for _, p := range item {
				name := cmp.Or(p.entity, l.one)
				if s := h.state[homeassistant.EntityID(p.entity)]; s != nil {
					name = h.entityRow(s.EntityId).Name
				}
				f.add(p.severity, p.check, "energy", cmp.Or(p.entity, l.name), name, "", p.detail+"; it is in the energy dashboard's "+strings.ReplaceAll(l.name, "_", " "))
			}
		}
	}

	// a device plugged in under another is in that one's meter too, so a grid that counts both on their own counts it twice
	grid := map[string]bool{}
	for _, g := range read.settings.Grid {
		grid[text(g["stat_energy_from"])] = true
	}
	for _, d := range read.settings.Devices {
		meter, under := text(d["stat_consumption"]), text(d["included_in_stat"])
		if under == "" || !grid[meter] || !grid[under] {
			continue
		}

		name := meter
		if s := h.state[homeassistant.EntityID(meter)]; s != nil {
			name = h.entityRow(s.EntityId).Name
		}
		f.add(warning, "counted_twice", "energy", meter, name, "", fmt.Sprintf("%s is set as a device under %s, and both are grid connections, so what it uses is counted twice in what comes from the grid: take %s out of the grid", meter, under, meter))
	}

	if err := pluggedInto(ctx, r, h, read.settings, f); err != nil {
		return nil, err
	}

	return f, nil
}

func registerEnergyTools(r *registry) {
	add(r, readTool, &mcp.Tool{
		Name:        "energy_get",
		Description: "Read what the energy dashboard is set up with, as Settings > Dashboards > Energy shows it: the grid, solar panels, batteries, gas and water meters, the meter of the whole home, and the devices whose electricity, water and gas it shows, each with what Home Assistant finds wrong with it as issues. A list with nothing in it is left out.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, energySettings, error) {
		read, err := r.energy(ctx)
		if err != nil {
			return nil, energySettings{}, err
		}

		return nil, read.settings, nil
	})

	type updateIn struct {
		energySettings
		dryRunIn
	}
	type updateOut struct {
		Changed bool     `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
		energySettings
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "energy_update",
		Description: "Set up the energy dashboard, as Settings > Dashboards > Energy does. Each list given replaces the whole list, so read them with energy_get first and send every item of a list, the ones that stay as well; a list left out stays as it is, and [] empties it. Fields starting stat_ are statistic_ids, mostly the entity_ids of sensors. Answers the settings read back, with what Home Assistant finds wrong with each.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		given := map[string][]map[string]any{}
		for name, list := range in.lists() {
			if list != nil && *list != nil {
				given[name] = *list
			}
		}
		if len(given) == 0 {
			return nil, updateOut{}, errors.New("nothing was given to change: give the lists to replace")
		}

		for _, l := range energyLists {
			for _, item := range given[l.name] {
				for field := range item {
					if l.key != "" && !slices.Contains(deviceFields, field) && field != "issues" {
						return nil, updateOut{}, fmt.Errorf("a device in %s takes only stat_consumption, stat_rate, name and included_in_stat, not %s", l.name, field)
					}
				}
			}
		}

		read, err := r.energy(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		if err := r.energyKnown(ctx, given); err != nil {
			return nil, updateOut{}, err
		}

		done := &changes{dry: in.DryRun}
		now := read.settings.lists()
		for _, l := range energyLists {
			asked, ok := given[l.name]
			if !ok {
				continue
			}
			for _, item := range asked {
				delete(item, "issues")
				was := slices.IndexFunc(*now[l.name], func(old map[string]any) bool { return energyMeter(old) == energyMeter(item) })
				switch {
				case was < 0:
					done.did("added the %s %s", l.one, energyMeter(item))
				case !energySame((*now[l.name])[was], item):
					done.did("changed the %s %s", l.one, energyMeter(item))
				}
			}
			for _, old := range *now[l.name] {
				if !slices.ContainsFunc(asked, func(item map[string]any) bool { return energyMeter(item) == energyMeter(old) }) {
					done.did("removed the %s %s", l.one, energyMeter(old))
				}
			}
		}

		out := updateOut{energySettings: read.settings}
		if len(done.said) > 0 && !in.DryRun {
			if err := r.keep(ctx, "energy", "prefs", "energy"); err != nil {
				return nil, out, err
			}
			if err := r.saveEnergy(ctx, read.settings, given); err != nil {
				return nil, out, err
			}
			after, err := r.energy(ctx)
			if err != nil {
				return nil, out, err
			}
			out.energySettings = after.settings
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}

// energyKnown refuses a statistic or entity named in the energy dashboard's settings that Home Assistant does not have, as a name mistyped.
func (r *registry) energyKnown(ctx context.Context, given map[string][]map[string]any) error {
	h, err := r.home(ctx)
	if err != nil {
		return err
	}
	rows, err := r.statistics(ctx, h)
	if err != nil {
		return err
	}

	known := map[string]bool{}
	for _, s := range rows {
		known[s.Statistic] = true
	}
	for _, name := range slices.Sorted(maps.Keys(given)) {
		for _, item := range given[name] {
			for _, field := range slices.Sorted(maps.Keys(item)) {
				id, ok := item[field].(string)
				if !ok || id == "" || (!strings.HasPrefix(field, "stat_") && !strings.HasPrefix(field, "entity_")) {
					continue
				}
				if !known[id] && h.state[homeassistant.EntityID(id)] == nil {
					return fmt.Errorf("%s %s is %s, which is neither a statistic nor an entity Home Assistant has: statistic_list and entity_list list them", name, field, id)
				}
			}
		}
	}

	return nil
}

// saveEnergy saves the energy dashboard's settings with the lists given in place of those now.
func (r *registry) saveEnergy(ctx context.Context, now energySettings, given map[string][]map[string]any) error {
	send := map[string]any{}
	lists := now.lists()

	// the sources are one list in Home Assistant, so all of them are sent when any is given
	sources, anySource := []any{}, false
	for _, l := range energyLists {
		if l.source == "" {
			continue
		}
		items, ok := given[l.name]
		if ok {
			anySource = true
		} else {
			items = *lists[l.name]
		}
		for _, item := range items {
			source := maps.Clone(item)
			delete(source, "issues")
			source["type"] = l.source
			sources = append(sources, source)
		}
	}
	if anySource {
		send["energy_sources"] = sources
	}
	for _, l := range energyLists {
		if items, ok := given[l.name]; ok && l.key != "" {
			send[l.key] = items
		}
	}

	var fields homeassistant.EnergySavePrefsFields
	if raw, err := json.Marshal(send); err != nil {
		return err
	} else if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("a device of the energy dashboard has a field of the wrong kind: %w", err)
	}
	if _, err := r.ha.Energy.SavePrefs(ctx, fields); err != nil {
		return fmt.Errorf("saving the energy dashboard's settings: %w", err)
	}

	return nil
}
