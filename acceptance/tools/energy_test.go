//go:build acceptance

package tools_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
)

// energyLists are the lists of the energy dashboard's settings, as energy_get and energy_update name them.
var energyLists = []string{"grid", "solar", "battery", "gas", "water", "home", "devices", "water_devices", "gas_devices"}

// Journey: the energy dashboard is set up with a grid connection, measured by statistics kitchen_sink imports so that they are there on a
// machine just made, which takes no price, and a heater measured by its power, which Home Assistant's check finds wrong and audit_energy reports; solar panels are added beside the grid, saving what was read back changes nothing, and the devices are
// emptied. What the dashboard had before is put back.
func TestJourneyTheEnergyDashboardIsSetUp(t *testing.T) {
	before := call(t, "energy_get", nil)
	t.Cleanup(func() {
		back := map[string]any{}
		for _, list := range energyLists {
			back[list] = acctest.OrEmptyList(before[list])
		}
		call(t, "energy_update", back)
	})

	set := map[string]any{}
	for _, list := range energyLists {
		set[list] = []any{}
	}
	set["grid"] = []any{map[string]any{"stat_energy_from": "kitchen_sink:energy_consumption_mwh"}}
	set["devices"] = []any{map[string]any{"stat_consumption": "sensor.power_consumption", "name": "Tools suite heater"}}
	if made := call(t, "energy_update", set); !acctest.IsBool(made["changed"], true) {
		t.Fatalf("setting the energy dashboard up answered %v", made)
	}

	got := call(t, "energy_get", nil)
	grid, devices := acctest.Rows(t, got["grid"], "grid"), acctest.Rows(t, got["devices"], "devices")
	if len(grid) != 1 || grid[0]["stat_energy_from"] != "kitchen_sink:energy_consumption_mwh" || grid[0]["issues"] != nil {
		t.Errorf("the grid was read back as %v", grid)
	}
	if len(devices) != 1 || !slices.ContainsFunc(acctest.Texts(devices[0]["issues"]), func(said string) bool { return strings.Contains(said, "has the device class power") }) {
		t.Errorf("the heater was read back as %v", devices)
	}
	if !slices.ContainsFunc(findings(t, "audit_energy", nil)["entity_unexpected_device_class"], func(f map[string]any) bool { return f["id"] == "sensor.power_consumption" }) {
		t.Error("audit_energy did not find the heater measured by its power")
	}

	solar := call(t, "energy_update", map[string]any{"solar": []any{map[string]any{"stat_energy_from": "kitchen_sink:energy_consumption_kwh"}}})
	if said := strings.Join(acctest.Strs(t, solar["changes"], "changes"), "; "); said != "added the solar panels kitchen_sink:energy_consumption_kwh" || len(acctest.Rows(t, solar["grid"], "grid")) != 1 {
		t.Errorf("adding solar panels said %q and answered %v", said, solar)
	}

	if again := call(t, "energy_update", map[string]any{"grid": got["grid"], "devices": got["devices"]}); acctest.IsBool(again["changed"], true) {
		t.Errorf("saving what was read back answered %v", again)
	}

	emptied := call(t, "energy_update", map[string]any{"devices": []any{}})
	if said := strings.Join(acctest.Strs(t, emptied["changes"], "changes"), "; "); said != "removed the device sensor.power_consumption" || emptied["devices"] != nil {
		t.Errorf("emptying the devices said %q and answered %v", said, emptied)
	}
}
