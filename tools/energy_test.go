package tools

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// metered is the stand-in server with an energy dashboard set up with a grid connection and a heater measured by its power, which
// Home Assistant's check finds wrong, keeping what is saved as Home Assistant would.
type metered struct {
	*homeassistanttest.Home

	mu    sync.Mutex
	prefs map[string]any
}

func meters(t *testing.T) *metered {
	t.Helper()

	m := &metered{Home: lived(t), prefs: map[string]any{
		"energy_sources":     []any{map[string]any{"type": "grid", "stat_energy_from": "sensor.meter", "stat_energy_to": nil, "stat_cost": nil, "number_energy_price": 0.3}},
		"device_consumption": []any{map[string]any{"stat_consumption": "sensor.heater_power", "name": "Heater"}},
	}}
	m.Answer("get_states", []map[string]any{
		{"entity_id": "sensor.meter", "state": "41.5", "attributes": map[string]any{"friendly_name": "Meter", "unit_of_measurement": "kWh"}},
		{"entity_id": "sensor.heater_power", "state": "900", "attributes": map[string]any{"friendly_name": "Heater power", "unit_of_measurement": "W"}},
		{"entity_id": "sensor.solar", "state": "3", "attributes": map[string]any{"friendly_name": "Solar", "unit_of_measurement": "kWh"}},
	})
	m.Answer("recorder/list_statistic_ids", []map[string]any{{"statistic_id": "kitchen_sink:solar", "source": "kitchen_sink", "has_sum": true}})

	m.Handle("energy/get_prefs", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		m.mu.Lock()
		defer m.mu.Unlock()

		return m.prefs, nil
	})
	// the check finds the heater wrong wherever it is, and nothing else
	m.Handle("energy/validate", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		m.mu.Lock()
		defer m.mu.Unlock()

		out := map[string]any{}
		for _, key := range []string{"energy_sources", "device_consumption", "device_consumption_water", "device_consumption_gas"} {
			found := []any{}
			for _, item := range objects(m.prefs[key]) {
				issues := []any{}
				if item["stat_consumption"] == "sensor.heater_power" {
					issues = append(issues, map[string]any{"type": "entity_unexpected_device_class", "affected_entities": []any{[]any{"sensor.heater_power", "power"}}, "translation_placeholders": nil})
				}
				found = append(found, issues)
			}
			out[key] = found
		}

		return out, nil
	})
	m.Handle("energy/save_prefs", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		m.mu.Lock()
		defer m.mu.Unlock()
		maps.Copy(m.prefs, recordOf(sent))

		return m.prefs, nil
	})

	return m
}

func TestTheEnergyDashboardIsReadAndAudited(t *testing.T) {
	t.Parallel()

	s := session(t, meters(t).Home)

	got := s.Call(t, "energy_get", map[string]any{})
	grid, devices := acctest.Rows(t, got["grid"], "grid"), acctest.Rows(t, got["devices"], "devices")
	if len(grid) != 1 || grid[0]["stat_energy_from"] != "sensor.meter" || grid[0]["type"] != nil || grid[0]["issues"] != nil {
		t.Errorf("the grid was read as %v", grid)
	}
	if said := strings.Join(acctest.Strs(t, devices[0]["issues"], "issues"), "; "); said != "sensor.heater_power has the device class power, which the energy dashboard does not take for it" {
		t.Errorf("the heater's issue was said as %q", said)
	}
	if got["solar"] != nil {
		t.Errorf("an empty list was answered: %v", got["solar"])
	}

	found := acctest.Rows(t, s.Call(t, "audit_energy", map[string]any{})["findings"], "findings")
	if len(found) != 1 || found[0]["id"] != "sensor.heater_power" || found[0]["name"] != "Heater power" || !strings.HasSuffix(fmt.Sprint(found[0]["detail"]), "; it is in the energy dashboard's devices") {
		t.Errorf("audit_energy found %v", found)
	}

	never := lived(t)
	never.Refuse("energy/get_prefs", "not_found", "No prefs")
	never.Answer("energy/validate", map[string]any{"energy_sources": []any{}, "device_consumption": []any{}, "device_consumption_water": []any{}, "device_consumption_gas": []any{}})
	if empty := session(t, never).Call(t, "energy_get", map[string]any{}); len(empty) != 0 {
		t.Errorf("an energy dashboard never set up was read as %v", empty)
	}
}

func TestADeviceUnderAnotherCountedTwiceInTheGridIsFound(t *testing.T) {
	t.Parallel()

	// the grid is the sum of three plugs, and the lamp's is plugged in under the desk's, and the fan's is under the desk's too and not
	// counted in the grid on its own
	m := meters(t)
	m.prefs = map[string]any{
		"energy_sources": []any{
			map[string]any{"type": "grid", "stat_energy_from": "sensor.desk_energy", "number_energy_price": 0.1},
			map[string]any{"type": "grid", "stat_energy_from": "sensor.lamp_energy", "number_energy_price": 0.1},
			map[string]any{"type": "grid", "stat_energy_from": "sensor.tv_energy", "number_energy_price": 0.1},
		},
		"device_consumption": []any{
			map[string]any{"stat_consumption": "sensor.desk_energy"},
			map[string]any{"stat_consumption": "sensor.lamp_energy", "included_in_stat": "sensor.desk_energy"},
			map[string]any{"stat_consumption": "sensor.fan_energy", "included_in_stat": "sensor.desk_energy"},
			map[string]any{"stat_consumption": "sensor.tv_energy"},
		},
	}
	m.Answer("get_states", []map[string]any{{"entity_id": "sensor.lamp_energy", "state": "1", "attributes": map[string]any{"friendly_name": "Lamp energy"}}})

	found := acctest.Rows(t, session(t, m.Home).Call(t, "audit_energy", map[string]any{})["findings"], "findings")
	want := "sensor.lamp_energy is set as a device under sensor.desk_energy, and both are grid connections, so what it uses is counted twice in what comes from the grid: take sensor.lamp_energy out of the grid"
	if len(found) != 1 || found[0]["check"] != "counted_twice" || found[0]["name"] != "Lamp energy" || found[0]["detail"] != want {
		t.Errorf("audit_energy found %v", found)
	}
}

func TestTheEnergyDashboardIsSetUp(t *testing.T) {
	t.Parallel()

	home := meters(t)
	s := session(t, home.Home)

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "nothing was given to change"},
		{map[string]any{"solar": []any{map[string]any{"stat_energy_from": "sensor.nope"}}}, "solar stat_energy_from is sensor.nope, which is neither a statistic nor an entity"},
		{map[string]any{"devices": []any{map[string]any{"stat_consumption": "sensor.meter", "colour": "red"}}}, "a device in devices takes only stat_consumption, stat_rate, name and included_in_stat, not colour"},
	} {
		if said := s.CallErr(t, "energy_update", c.args); !strings.Contains(said, c.want) {
			t.Errorf("energy_update %v: %s, want %q", c.args, said, c.want)
		}
	}

	solar := []any{map[string]any{"stat_energy_from": "kitchen_sink:solar"}, map[string]any{"stat_energy_from": "sensor.solar", "name": "Roof"}}
	dry := s.Call(t, "energy_update", map[string]any{"solar": solar, "dry_run": true})
	if changesSaid(t, dry) != "would have added the solar panels kitchen_sink:solar; would have added the solar panels sensor.solar" || len(home.Sent("energy/save_prefs")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}

	added := s.Call(t, "energy_update", map[string]any{"solar": solar})
	sent := sentLast(t, home.Home, "energy/save_prefs")
	sources := objects(sent["energy_sources"])
	if len(sources) != 3 || sources[0]["type"] != "grid" || sources[0]["number_energy_price"] != 0.3 || sources[2]["type"] != "solar" || sources[2]["name"] != "Roof" || sent["device_consumption"] != nil {
		t.Errorf("adding solar panels was sent as %v", sent)
	}
	if len(acctest.Rows(t, added["solar"], "solar")) != 2 || len(acctest.Rows(t, added["grid"], "grid")) != 1 {
		t.Errorf("adding solar panels answered %v", added)
	}

	// what is answered goes back as it came, its issues and nulls with it, and changes nothing
	got := s.Call(t, "energy_get", map[string]any{})
	if again := s.Call(t, "energy_update", map[string]any{"grid": got["grid"], "devices": got["devices"]}); acctest.IsBool(again["changed"], true) || len(home.Sent("energy/save_prefs")) != 1 {
		t.Errorf("saving what was read answered %v", again)
	}

	cleared := s.Call(t, "energy_update", map[string]any{"devices": []any{}})
	if changesSaid(t, cleared) != "removed the device sensor.heater_power" || cleared["devices"] != nil {
		t.Errorf("removing the heater answered %v", cleared)
	}
	if sent := sentLast(t, home.Home, "energy/save_prefs"); sent["energy_sources"] != nil || len(objects(sent["device_consumption"])) != 0 || sent["device_consumption"] == nil {
		t.Errorf("removing the heater was sent as %v", sent)
	}
}

func TestAPlugPluggedIntoAnotherIsFoundByItsPower(t *testing.T) {
	t.Parallel()

	// the desk is plugged into the shelves, and so is the fan, which the energy dashboard already sets under it; the router is plugged into the
	// storage, which measures it as more than it is; the lamp is on its own, and the heater draws the same all day, so nothing can tell where
	// it is plugged in
	m := meters(t)
	m.prefs = map[string]any{"device_consumption": []any{
		map[string]any{"stat_consumption": "sensor.shelves_energy"},
		map[string]any{"stat_consumption": "sensor.fan_energy", "included_in_stat": "sensor.shelves_energy"},
	}}
	plugs := []string{"shelves", "desk", "fan", "lamp", "heater", "router", "storage"}
	devices, entities, states := make([]map[string]any, 0, len(plugs)), make([]map[string]any, 0, 2*len(plugs)), make([]map[string]any, 0, 2*len(plugs))
	for _, plug := range plugs {
		devices = append(devices, map[string]any{"id": "d-" + plug, "name": plug + " plug", "area_id": "kitchen", "primary_config_entry": "e-mqtt", "config_entries": []string{"e-mqtt"}})
		for _, measures := range []string{"power", "energy"} {
			id := "sensor." + plug + "_" + measures
			entities = append(entities, map[string]any{"entity_id": id, "device_id": "d-" + plug, "platform": "mqtt", "config_entry_id": "e-mqtt", "unique_id": id})
			states = append(states, map[string]any{"entity_id": id, "state": "1", "attributes": map[string]any{"device_class": measures, "state_class": "measurement", "unit_of_measurement": map[string]string{"power": "W", "energy": "kWh"}[measures]}})
		}
	}
	m.Answer("config/device_registry/list", devices)
	m.Answer("config/entity_registry/list", entities)
	m.Answer("get_states", states)

	// three days of five-minute averages: the desk switches between 60 and 110 W every 35 minutes, the fan between 20 and 35 every 25, the
	// lamp between 10 and 50 every 65, and the shelves draw 150, or 180 every other 55 minutes, besides the desk and the fan; the router
	// wavers around 29 W, 3 more every other 45 minutes, and the storage draws 65 besides 1.7 times the router
	watts := map[string][]float64{}
	for i := range 864 {
		desk, fan, lamp, router := 60+50*float64(i/7%2), 20+15*float64(i/5%2), 10+40*float64(i/13%2), 29+3*float64(i/9%2)+0.1*float64(i%2)
		watts["sensor.router_power"] = append(watts["sensor.router_power"], router)
		watts["sensor.storage_power"] = append(watts["sensor.storage_power"], 65+1.7*router)
		watts["sensor.desk_power"] = append(watts["sensor.desk_power"], desk)
		watts["sensor.fan_power"] = append(watts["sensor.fan_power"], fan)
		watts["sensor.lamp_power"] = append(watts["sensor.lamp_power"], lamp)
		watts["sensor.heater_power"] = append(watts["sensor.heater_power"], 900)
		watts["sensor.shelves_power"] = append(watts["sensor.shelves_power"], 150+30*float64(i/11%2)+desk+fan)
	}
	from := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	m.Handle("recorder/statistics_during_period", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		out := map[string]any{}
		for id, all := range watts {
			values := make([]map[string]any, 0, len(all))
			for i, w := range all {
				at := from.Add(time.Duration(i) * 5 * time.Minute)
				values = append(values, map[string]any{"start": at.UnixMilli(), "end": at.Add(5 * time.Minute).UnixMilli(), "mean": w})
			}
			out[id] = values
		}

		return out, nil
	})

	var found []map[string]any
	for _, f := range acctest.Rows(t, session(t, m.Home).Call(t, "audit_energy", map[string]any{})["findings"], "findings") {
		if f["check"] == "plugged_into" {
			found = append(found, f)
		}
	}
	slices.SortFunc(found, func(a, b map[string]any) int { return strings.Compare(acctest.Str(a["id"]), acctest.Str(b["id"])) })
	if len(found) != 2 || !strings.Contains(acctest.Str(found[0]["detail"]), "Kitchen desk plug looks plugged into Kitchen shelves plug") || !strings.Contains(acctest.Str(found[1]["detail"]), "Kitchen router plug looks plugged into Kitchen storage plug") {
		t.Errorf("audit_energy found %v, want the desk plugged into the shelves and the router into the storage", found)
	}
}
