//go:build acceptance

package homeassistant_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/pandorest/client"
)

// said is an answer as plain JSON values, whatever type the client holds it as.
func said[T any](t *testing.T, answer any) T {
	t.Helper()

	data, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}

	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("an answer of %s is not what was expected: %v", data, err)
	}

	return out
}

// textOf is a value that is text, "" when it is anything else.
func textOf(v any) string {
	s, _ := v.(string) //nolint:revive // unchecked-type-assertion: anything but text is "", which is what a caller is told

	return s
}

// leftovers removes what an earlier run that was cut short made and never removed: every area, label and floor named as this suite names
// them. A run that ends on its own removes its own.
func leftovers(t *testing.T, conn *homeassistantws.Conn) {
	t.Helper()

	for _, kind := range []string{"area", "label", "floor"} {
		var rows []map[string]any
		if err := conn.Call(t.Context(), "config/"+kind+"_registry/list", nil, &rows); err != nil {
			t.Fatal(err)
		}

		for _, r := range rows {
			if strings.HasPrefix(textOf(r["name"]), "Suite ") {
				if err := conn.Call(t.Context(), "config/"+kind+"_registry/delete", []any{map[string]any{kind + "_id": r[kind+"_id"]}}, nil); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

// A floor, a label and an area are made, changed, listed and removed, and a device and one of its entities are put in the area and taken
// out again.
func TestTheRegistriesAreWrittenAndReadBack(t *testing.T) {
	conn, ha := live(t)
	ctx := t.Context()
	// the test's own context is over by the time what it made is removed
	after := ktenv.CleanupContext(t)
	leftovers(t, conn)

	made, err := ha.ConfigFloorRegistry.Create(ctx, homeassistant.ConfigFloorRegistryCreateFields{Name: "Suite Floor", Level: client.NullableOf(0), Icon: client.NullableOf("mdi:home-floor-0"), Aliases: []any{"downstairs of the suite"}})
	if err != nil {
		t.Fatal(err)
	}
	floor := made.Answer.FloorId
	// level 0 is the ground floor, and is sent: a floor made without it has no level at all
	if made.Answer.Level == nil || *made.Answer.Level != 0 {
		t.Errorf("a floor made at level 0 is at %v, want 0", made.Answer.Level)
	}
	t.Cleanup(func() {
		_, _ = ha.ConfigFloorRegistry.Delete(after, homeassistant.ConfigFloorRegistryDeleteFields{FloorId: floor})
	})

	labelled, err := ha.ConfigLabelRegistry.Create(ctx, homeassistant.ConfigLabelRegistryCreateFields{Name: "Suite Label", Color: client.NullableOf("red"), Icon: client.NullableOf("mdi:tag"), Description: client.NullableOf("made by the SDK suite")})
	if err != nil {
		t.Fatal(err)
	}
	label := labelled.Answer.LabelId
	t.Cleanup(func() {
		_, _ = ha.ConfigLabelRegistry.Delete(after, homeassistant.ConfigLabelRegistryDeleteFields{LabelId: label})
	})

	placed, err := ha.ConfigAreaRegistry.Create(ctx, homeassistant.ConfigAreaRegistryCreateFields{Name: "Suite Area", FloorId: floor, Labels: []homeassistant.LabelID{label}, Icon: "mdi:sofa", Aliases: []any{"the suite's room"}})
	if err != nil {
		t.Fatal(err)
	}
	area := placed.Answer.AreaId
	t.Cleanup(func() {
		_, _ = ha.ConfigAreaRegistry.Delete(after, homeassistant.ConfigAreaRegistryDeleteFields{AreaId: area})
	})
	if floor == "" || label == "" || area == "" {
		t.Fatalf("made the floor %q, the label %q and the area %q, want an id for each", floor, label, area)
	}

	if _, err := ha.ConfigAreaRegistry.Update(ctx, homeassistant.ConfigAreaRegistryUpdateFields{AreaId: area, Name: "Suite Area Renamed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ha.ConfigFloorRegistry.Update(ctx, homeassistant.ConfigFloorRegistryUpdateFields{FloorId: floor, Level: client.NullableOf(3)}); err != nil {
		t.Fatal(err)
	}
	if _, err := ha.ConfigLabelRegistry.Update(ctx, homeassistant.ConfigLabelRegistryUpdateFields{LabelId: label, Color: client.NullableOf("blue")}); err != nil {
		t.Fatal(err)
	}

	// a category is made, renamed with an icon, and removed
	category, err := ha.ConfigCategoryRegistry.Create(ctx, homeassistant.ConfigCategoryRegistryCreateFields{Scope: "automation", Name: "Suite Category"})
	if err != nil {
		t.Fatal(err)
	}
	categoryID := textOf(said[map[string]any](t, category.Answer)["category_id"])
	t.Cleanup(func() {
		_ = conn.Call(after, "config/category_registry/delete", []any{map[string]any{"scope": "automation", "category_id": categoryID}}, nil)
	})

	renamed, err := ha.ConfigCategoryRegistry.Update(ctx, homeassistant.ConfigCategoryRegistryUpdateFields{Scope: "automation", CategoryId: categoryID, Name: "Suite Category Renamed", Icon: client.NullableOf("mdi:tag")})
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, renamed.Answer); got["name"] != "Suite Category Renamed" || got["icon"] != "mdi:tag" || got["category_id"] != categoryID {
		t.Errorf("the category reads back as %v", got)
	}

	areas, err := ha.ConfigAreaRegistry.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(areas.Answer, func(a homeassistant.Area) bool { return a.AreaId == area }); i < 0 || areas.Answer[i].Name != "Suite Area Renamed" || areas.Answer[i].FloorId != floor || !slices.Equal(areas.Answer[i].Labels, []homeassistant.LabelID{label}) {
		t.Errorf("the area is not listed renamed, on its floor and labelled: %+v", areas.Answer)
	}

	floors, err := ha.ConfigFloorRegistry.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(floors.Answer, func(f homeassistant.Floor) bool { return f.FloorId == floor }); i < 0 || floors.Answer[i].Level == nil || *floors.Answer[i].Level != 3 {
		t.Errorf("the floor is not listed at level 3: %+v", floors.Answer)
	}

	labels, err := ha.ConfigLabelRegistry.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(labels.Answer, func(l homeassistant.Label) bool { return l.LabelId == label }); i < 0 || labels.Answer[i].Color != "blue" {
		t.Errorf("the label is not listed in blue: %+v", labels.Answer)
	}

	// a device with entities of its own: the first an entity names
	entities, err := ha.ConfigEntityRegistry.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var device homeassistant.DeviceID
	var entity homeassistant.EntityID
	for _, e := range entities.Answer {
		if e.DeviceId != "" && e.Platform == "kitchen_sink" {
			device, entity = e.DeviceId, e.EntityId

			break
		}
	}
	if device == "" {
		t.Fatal("the Home Assistant has no kitchen_sink entity with a device: was it started by .scripts/testenv.sh?")
	}

	// a field is cleared by sending it as null, and a list by sending it empty
	clearedDevice := homeassistant.ConfigDeviceRegistryUpdateFields{DeviceId: device, AreaId: client.Null[homeassistant.AreaID](), NameByUser: client.Null[string](), Labels: []homeassistant.LabelID{}}
	clearedEntity := homeassistant.ConfigEntityRegistryUpdateFields{EntityId: entity, AreaId: client.Null[homeassistant.AreaID](), Name: client.Null[string](), Icon: client.Null[string](), HiddenBy: client.Null[homeassistant.ConfigBy](), Labels: []homeassistant.LabelID{}, Aliases: []*string{}}
	t.Cleanup(func() {
		// left with its own name as its one alias, as it started
		restored := clearedEntity
		restored.Aliases = []*string{nil}
		_, _ = ha.ConfigDeviceRegistry.Update(after, clearedDevice)
		_, _ = ha.ConfigEntityRegistry.Update(after, restored)
	})

	if _, err := ha.ConfigDeviceRegistry.Update(ctx, homeassistant.ConfigDeviceRegistryUpdateFields{DeviceId: device, AreaId: client.NullableOf(area), NameByUser: client.NullableOf("Suite Device"), Labels: []homeassistant.LabelID{label}}); err != nil {
		t.Fatal(err)
	}
	devices, err := ha.ConfigDeviceRegistry.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(devices.Answer, func(d homeassistant.Device) bool { return d.Id == device }); i < 0 || devices.Answer[i].AreaId != area || devices.Answer[i].NameByUser != "Suite Device" {
		t.Errorf("the device is not listed in the area under its new name: %+v", devices.Answer)
	}

	if _, err := ha.ConfigEntityRegistry.Update(ctx, homeassistant.ConfigEntityRegistryUpdateFields{EntityId: entity, AreaId: client.NullableOf(area), Name: client.NullableOf("Suite Entity"), Icon: client.NullableOf("mdi:test-tube"), HiddenBy: client.NullableOf(homeassistant.ConfigBy("user")), Labels: []homeassistant.LabelID{label}, Aliases: []*string{nil, new("the suite's entity")}}); err != nil {
		t.Fatal(err)
	}
	one, err := ha.ConfigEntityRegistry.Get(ctx, homeassistant.ConfigEntityRegistryGetFields{EntityId: entity})
	if err != nil {
		t.Fatal(err)
	}
	if got := one.Answer; got == nil || got.AreaId != area || got.Name != "Suite Entity" || got.HiddenBy != "user" || !slices.Equal(got.Labels, []homeassistant.LabelID{label}) {
		t.Errorf("the entity reads back as %+v", got)
	}

	// an alias with no text is the entity's own name, sent and read back as null
	if got := one.Answer.Aliases; len(got) != 2 || got[0] != nil || got[1] == nil || *got[1] != "the suite's entity" {
		t.Errorf("the entity's aliases read back as %v, want its own name and then the one given", got)
	}

	// listed once more while it is changed, so the lists are seen with these fields set, and searched for from the entity and from its area, so
	// each search is seen naming the other
	if _, err := ha.ConfigEntityRegistry.List(ctx); err != nil {
		t.Fatal(err)
	}
	shown, err := ha.ConfigEntityRegistry.ListForDisplay(ctx, homeassistant.ConfigEntityRegistryListForDisplayFields{})
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(shown.Answer.Entities, func(e homeassistant.ConfigEntityRegistryListForDisplayResultEntitiesItem) bool { return e.Ei == entity }); i < 0 || shown.Answer.Entities[i].Ai != area || shown.Answer.Entities[i].Ic != "mdi:test-tube" || !shown.Answer.Entities[i].Hb || !slices.Equal(shown.Answer.Entities[i].Lb, []homeassistant.LabelID{label}) {
		t.Errorf("the entity is not shown in its area, with its icon and label, hidden: %+v", shown.Answer.Entities)
	}

	fromEntity, err := ha.Search.Related(ctx, homeassistant.SearchRelatedFields{ItemType: homeassistant.SearchRelatedFieldsItemTypeEntity, ItemId: string(entity)})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fromEntity.Answer.Area, area) || !slices.Contains(fromEntity.Answer.Device, device) {
		t.Errorf("a search from the entity finds %+v, want its area and device", fromEntity.Answer)
	}
	fromArea, err := ha.Search.Related(ctx, homeassistant.SearchRelatedFields{ItemType: homeassistant.SearchRelatedFieldsItemTypeArea, ItemId: string(area)})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fromArea.Answer.Entity, entity) || !slices.Contains(fromArea.Answer.Floor, floor) {
		t.Errorf("a search from the area finds %+v, want the entity in it and its floor", fromArea.Answer)
	}

	// and cleared again: a field left out would have kept what it held, so each one read back empty was sent as null
	if _, err := ha.ConfigDeviceRegistry.Update(ctx, clearedDevice); err != nil {
		t.Fatal(err)
	}
	if devices, err = ha.ConfigDeviceRegistry.List(ctx); err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(devices.Answer, func(d homeassistant.Device) bool { return d.Id == device }); i < 0 || devices.Answer[i].AreaId != "" || devices.Answer[i].NameByUser != "" || len(devices.Answer[i].Labels) != 0 {
		t.Errorf("the device was not cleared: %+v", devices.Answer)
	}

	if _, err := ha.ConfigEntityRegistry.Update(ctx, clearedEntity); err != nil {
		t.Fatal(err)
	}
	if one, err = ha.ConfigEntityRegistry.Get(ctx, homeassistant.ConfigEntityRegistryGetFields{EntityId: entity}); err != nil {
		t.Fatal(err)
	}
	if got := one.Answer; got == nil || got.AreaId != "" || got.Name != "" || got.Icon != "" || got.HiddenBy != "" || len(got.Labels) != 0 || len(got.Aliases) != 0 {
		t.Errorf("the entity was not cleared: %+v", got)
	}
}
