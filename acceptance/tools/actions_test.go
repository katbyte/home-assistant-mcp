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
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// Journey: two toggles are made, one put in a room on a floor and the other given a label; actions are refused what they cannot be, then run
// on the floor, the room and the label, each acting only on what it reaches; one that answers answers, and one that takes no target runs.
func TestJourneyAnActionRunsOnWhatItsTargetReaches(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	floorName, roomName, labelName := "Tools Suite Action Floor "+run, "Tools Suite Action Room "+run, "Tools Suite Action Tag "+run

	floor := acctest.Object(t, call(t, "floor_create", map[string]any{"name": floorName})["floor"], "floor")
	removing(t, "config/floor_registry/delete", "floor_id", acctest.Str(floor["floor_id"]))
	room := acctest.Object(t, call(t, "area_create", map[string]any{"name": roomName, "floor": floorName})["area"], "area")
	removing(t, "config/area_registry/delete", "area_id", acctest.Str(room["area_id"]))
	label := acctest.Object(t, call(t, "label_create", map[string]any{"name": labelName})["label"], "label")
	removing(t, "config/label_registry/delete", "label_id", acctest.Str(label["label_id"]))

	toggles := make([]string, 0, 2)
	for _, which := range []string{"Roomed", "Labelled"} {
		made := acctest.Object(t, call(t, "helper_create", map[string]any{"kind": "toggle", "name": "Tools Suite Action " + which + " " + run})["helper"], "helper")
		toggles = append(toggles, acctest.Str(made["entity_id"]))
	}
	t.Cleanup(func() { tidyHelpers(t) })
	roomed, labelled := toggles[0], toggles[1]
	call(t, "entity_update", map[string]any{"entities": []any{roomed}, "area": roomName})
	call(t, "entity_update", map[string]any{"entities": []any{labelled}, "add_labels": []any{labelName}})

	listed := acctest.Rows(t, call(t, "service_list", map[string]any{"domain": "input_boolean"})["actions"], "actions")
	if i := slices.IndexFunc(listed, func(a map[string]any) bool { return a["action"] == "input_boolean.toggle" }); i < 0 || !slices.Equal(acctest.Texts(listed[i]["target"]), []string{"input_boolean"}) || acctest.Str(listed[i]["name"]) == "" {
		t.Errorf("the toggles' actions are listed as %v", listed)
	}

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "input_boolean.flip"}, "there is no action input_boolean.flip: service_list lists them"},
		{map[string]any{"action": "homeassistant.stop"}, "homeassistant.stop is not run"},
		{map[string]any{"action": "input_number.set_value", "target": map[string]any{"entities": []any{roomed}}}, "input_number.set_value needs value in its data"},
		{map[string]any{"action": "input_boolean.turn_on", "target": map[string]any{"areas": []any{"Tools Suite Nowhere " + run}}}, "no area"},
		{map[string]any{"action": "light.turn_on", "target": map[string]any{"labels": []any{labelName}}}, "the target reaches nothing light.turn_on acts on that is available now, so it was not run"},
	} {
		if said := refused(t, "service_call", c.args); !strings.Contains(said, c.want) {
			t.Errorf("%v was refused with %q, want %q", c.args, said, c.want)
		}
	}

	stateOf := func(entity string) string { return stateNow(t, homeassistant.EntityID(entity)).State }
	byFloor := map[string]any{"action": "input_boolean.turn_on", "target": map[string]any{"floors": []any{floorName}}}
	dry := call(t, "service_call", union(byFloor, map[string]any{"dry_run": true}))
	if acted := acctest.Rows(t, dry["acts_on"], "acts_on"); changesOf(dry) != "would have run input_boolean.turn_on on "+roomed || len(acted) != 1 || acted[0]["state"] != "off" || stateOf(roomed) != "off" {
		t.Errorf("a dry run on the floor answered %v", dry)
	}
	if on := call(t, "service_call", byFloor); changesOf(on) != "ran input_boolean.turn_on on "+roomed || acctest.Rows(t, on["acts_on"], "acts_on")[0]["state"] != "on" || stateOf(labelled) != "off" {
		t.Errorf("turning on what is on the floor answered %v", on)
	}

	// the room and the label together reach both, and toggling flips each
	flipped := call(t, "service_call", map[string]any{"action": "input_boolean.toggle", "target": map[string]any{"areas": []any{roomName}, "labels": []any{labelName}}})
	both := []string{roomed, labelled}
	slices.Sort(both)
	if changesOf(flipped) != "ran input_boolean.toggle on "+both[0]+" and "+both[1] || stateOf(roomed) != "off" || stateOf(labelled) != "on" {
		t.Errorf("toggling the room and the label answered %v", flipped)
	}
	for _, row := range acctest.Rows(t, flipped["acts_on"], "acts_on") {
		if want := map[string]string{roomed: "off", labelled: "on"}[acctest.Str(row["entity_id"])]; row["state"] != want {
			t.Errorf("%s reads back as %v after the toggle, want %s", row["entity_id"], row["state"], want)
		}
	}

	// one that answers, and one that takes no target
	forecast := call(t, "service_call", map[string]any{"action": "weather.get_forecasts", "target": map[string]any{"entities": []any{"weather.demo_weather_north"}}, "data": map[string]any{"type": "daily"}})
	if answered := acctest.Object(t, forecast["response"], "response")["weather.demo_weather_north"]; len(acctest.Rows(t, acctest.Object(t, answered, "north")["forecast"], "forecast")) == 0 {
		t.Errorf("the forecast answered %v", forecast)
	}
	note := "tools_suite_action_" + run
	t.Cleanup(func() {
		_, _ = ha.Core.CallService(ktenv.CleanupContext(t), homeassistant.CallServiceFields{Domain: "persistent_notification", Service: "dismiss", ServiceData: map[string]any{"notification_id": note}})
	})
	if told := call(t, "service_call", map[string]any{"action": "persistent_notification.create", "data": map[string]any{"message": "made by the tools suite", "notification_id": note}}); changesOf(told) != "ran persistent_notification.create" || len(acctest.Rows(t, told["acts_on"], "acts_on")) != 0 {
		t.Errorf("a notification answered %v", told)
	}
	if gone := call(t, "service_call", map[string]any{"action": "persistent_notification.dismiss", "data": map[string]any{"notification_id": note}}); !acctest.IsBool(gone["changed"], true) {
		t.Errorf("dismissing the notification answered %v", gone)
	}
}
