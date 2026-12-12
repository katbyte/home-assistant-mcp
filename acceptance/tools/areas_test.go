//go:build acceptance

package tools_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
)

// removing has what a test made removed when it ends, by the command that removes it and the field it is named by, for a test that stops
// before it removes it itself; one already gone is refused, which is ignored.
func removing(t *testing.T, command, field, id string) {
	t.Helper()

	t.Cleanup(func() { _ = planting.Call(ktenv.CleanupContext(t), command, []any{map[string]any{field: id}}, nil) })
}

// Journey: a floor, a label and an area on that floor are made, the area given a sensor for its temperature and a device in it; the area
// is changed, the label removed from everything it was on, then the area and the floor, leaving the device in no area. A dry run comes first
// each time something is made or removed, and changes nothing.
func TestJourneyAnAreaIsLaidOutChangedAndRemoved(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	floorName, labelName, areaName := "Tools Suite Floor "+run, "Tools Suite Tag "+run, "Tools Suite Den "+run

	madeFloor := call(t, "floor_create", map[string]any{"name": floorName, "level": 7, "icon": "mdi:home-floor-3"})
	floor := acctest.Object(t, madeFloor["floor"], "floor")
	removing(t, "config/floor_registry/delete", "floor_id", acctest.Str(floor["floor_id"]))
	if floor["name"] != floorName || acctest.Num(t, floor["level"], "level") != 7 || acctest.Num(t, floor["areas"], "areas") != 0 {
		t.Fatalf("making the floor answered %v", madeFloor)
	}
	raised := call(t, "floor_update", map[string]any{"floor": floorName, "level": 8, "aliases": []any{"the top"}})
	if floor := acctest.Object(t, raised["floor"], "floor"); acctest.Num(t, floor["level"], "level") != 8 || !slices.Equal(acctest.Texts(floor["aliases"]), []string{"the top"}) {
		t.Errorf("raising the floor answered %v", raised)
	}

	if said := refused(t, "label_create", map[string]any{"name": labelName, "color": "tartan"}); !strings.Contains(said, "#rrggbb") {
		t.Errorf("a label in a color there is not: %s", said)
	}
	label := acctest.Object(t, call(t, "label_create", map[string]any{"name": labelName, "color": "indigo", "description": "made by the tools suite"})["label"], "label")
	removing(t, "config/label_registry/delete", "label_id", acctest.Str(label["label_id"]))
	recolored := call(t, "label_update", map[string]any{"label": labelName, "color": "teal", "icon": "mdi:tag", "description": "none"})
	if got := acctest.Object(t, recolored["label"], "label"); got["color"] != "teal" || got["icon"] != "mdi:tag" || got["description"] != nil {
		t.Errorf("recoloring the label answered %v", recolored)
	}

	// a dry run makes nothing; a sensor that says no temperature, and a name taken but for case and spaces, are refused
	if dry := call(t, "area_create", map[string]any{"name": areaName, "dry_run": true}); changesOf(dry) != "would have made the area "+areaName || dry["area"] != nil {
		t.Errorf("a dry run of making the area answered %v", dry)
	}
	if listed := everyRow(t, "area_list", "areas", nil); slices.ContainsFunc(listed, func(a map[string]any) bool { return a["name"] == areaName }) {
		t.Fatal("a dry run made the area")
	}
	thermometer := string(testenv.Thermometer.Entity("temperature"))
	if said := refused(t, "area_create", map[string]any{"name": areaName, "temperature": string(testenv.Thermometer.Entity("battery"))}); !strings.Contains(said, "not a temperature sensor") {
		t.Errorf("a battery as an area's thermometer: %s", said)
	}

	madeArea := call(t, "area_create", map[string]any{"name": areaName, "floor": floorName, "labels": []any{labelName}, "temperature": thermometer, "aliases": []any{"the den"}})
	area := acctest.Object(t, madeArea["area"], "area")
	areaID := acctest.Str(area["area_id"])
	removing(t, "config/area_registry/delete", "area_id", areaID)
	if area["floor"] != floorName || area["temperature"] != thermometer || !slices.Equal(acctest.Texts(area["labels"]), []string{acctest.Str(label["label_id"])}) || !slices.Equal(acctest.Texts(area["aliases"]), []string{"the den"}) {
		t.Fatalf("making the area answered %v", madeArea)
	}
	if said := refused(t, "area_create", map[string]any{"name": strings.ToUpper(strings.ReplaceAll(areaName, " ", ""))}); !strings.Contains(said, "the same name") {
		t.Errorf("an area named as one there is: %s", said)
	}

	// the floor and the label count it
	floors := everyRow(t, "floor_list", "floors", nil)
	if i := slices.IndexFunc(floors, func(f map[string]any) bool { return f["name"] == floorName }); i < 0 || acctest.Num(t, floors[i]["areas"], "areas") != 1 {
		t.Errorf("the floor is listed as %v", floors)
	}
	labels := everyRow(t, "label_list", "labels", nil)
	if i := slices.IndexFunc(labels, func(l map[string]any) bool { return l["name"] == labelName }); i < 0 || acctest.Num(t, labels[i]["areas"], "areas") != 1 || labels[i]["color"] != "teal" {
		t.Errorf("the label is listed as %v", labels)
	}

	// changed, then changed to the same, which changes nothing
	changed := call(t, "area_update", map[string]any{"area": areaName, "name": areaName + " Snug", "icon": "mdi:sofa", "aliases": []any{"the snug", "the den"}, "temperature": "none"})
	area = acctest.Object(t, changed["area"], "area")
	if area["name"] != areaName+" Snug" || area["icon"] != "mdi:sofa" || area["temperature"] != nil || !slices.Equal(acctest.Texts(area["aliases"]), []string{"the den", "the snug"}) {
		t.Errorf("changing the area answered %v", changed)
	}
	if again := call(t, "area_update", map[string]any{"area": areaID, "icon": "mdi:sofa", "aliases": []any{"the den", "the snug"}}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("changing the area to what it is answered %v", again)
	}

	// a device in it, left in no area once it is removed
	_, device := room(t)
	if err := planting.Call(t.Context(), "config/device_registry/update", []any{map[string]any{"device_id": device, "area_id": areaID}}, nil); err != nil {
		t.Fatal(err)
	}

	// the label is taken off everything it is on
	if gone := call(t, "label_delete", map[string]any{"labels": []any{labelName}}); changesOf(gone) != "removed the label "+labelName+", which was on 0 devices, 0 entities and 1 area" {
		t.Errorf("removing the label answered %v", gone)
	}
	if still := call(t, "area_update", map[string]any{"area": areaID, "icon": "mdi:sofa"}); len(acctest.Texts(acctest.Object(t, still["area"], "area")["labels"])) != 0 {
		t.Errorf("the area keeps the removed label: %v", still)
	}

	if dry := call(t, "area_delete", map[string]any{"areas": []any{areaID}, "dry_run": true}); changesOf(dry) != "would have removed the area "+areaName+" Snug and left 1 device and 0 entities in no area" {
		t.Errorf("a dry run of removing the area answered %v", dry)
	}
	call(t, "area_delete", map[string]any{"areas": []any{areaID}})
	if got := call(t, "device_get", map[string]any{"device": device}); got["area"] != nil {
		t.Errorf("the device in the removed area is in %v", got["area"])
	}
	if gone := call(t, "floor_delete", map[string]any{"floors": []any{floorName}}); changesOf(gone) != "removed the floor "+floorName+" and left 0 areas on no floor" {
		t.Errorf("removing the floor answered %v", gone)
	}
	if said := refused(t, "floor_update", map[string]any{"floor": floorName, "level": 1}); !strings.Contains(said, "floor_list") {
		t.Errorf("changing a removed floor: %s", said)
	}
}

// Journey: a zone is made, listed without where it is, moved, resized and removed.
func TestJourneyAZoneIsMadeMovedAndRemoved(t *testing.T) {
	name := "Tools Suite Zone " + strconv.FormatInt(time.Now().UnixMilli(), 36)

	if said := refused(t, "zone_create", map[string]any{"name": name, "latitude": 91, "longitude": 0}); !strings.Contains(said, "latitude is from -90 to 90") {
		t.Errorf("a zone off the map: %s", said)
	}
	made := call(t, "zone_create", map[string]any{"name": name, "latitude": 1.5, "longitude": 2.5, "radius": 50, "passive": true, "icon": "mdi:briefcase"})
	zone := acctest.Object(t, made["zone"], "zone")
	removing(t, "zone/delete", "zone_id", acctest.Str(zone["id"]))
	if zone["name"] != name || acctest.Num(t, zone["radius"], "radius") != 50 || !acctest.IsBool(zone["passive"], true) {
		t.Fatalf("making the zone answered %v", made)
	}

	zones := everyRow(t, "zone_list", "zones", nil)
	i := slices.IndexFunc(zones, func(z map[string]any) bool { return z["name"] == name })
	if i < 0 {
		t.Fatalf("the zone is not listed: %v", zones)
	}
	for field := range zones[i] {
		if strings.Contains(field, "itude") {
			t.Errorf("a zone is listed with where it is: %v", zones[i])
		}
	}

	moved := call(t, "zone_update", map[string]any{"zone": name, "latitude": 1.6, "longitude": 2.6, "radius": 75, "passive": false})
	if changesOf(moved) != name+": moved it, made it reach 75 m, made it show who is in it" || acctest.Num(t, acctest.Object(t, moved["zone"], "zone")["radius"], "radius") != 75 {
		t.Errorf("moving the zone answered %v", moved)
	}
	var listed []map[string]any
	if err := planting.Call(t.Context(), "zone/list", nil, &listed); err != nil {
		t.Fatal(err)
	}
	if j := slices.IndexFunc(listed, func(z map[string]any) bool { return z["name"] == name }); j < 0 || listed[j]["latitude"] != 1.6 || listed[j]["longitude"] != 2.6 {
		t.Errorf("Home Assistant holds the moved zone as %v", listed)
	}

	if gone := call(t, "zone_delete", map[string]any{"zones": []any{name}}); changesOf(gone) != "removed the zone "+name {
		t.Errorf("removing the zone answered %v", gone)
	}
	if said := refused(t, "zone_update", map[string]any{"zone": name, "radius": 10}); !strings.Contains(said, "zone_list") {
		t.Errorf("changing a removed zone: %s", said)
	}
}
