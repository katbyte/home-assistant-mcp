//go:build acceptance

package homeassistant_test

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/pandorest/client"
)

// kept is one of the lists Home Assistant keeps and has the same five commands for: a kind of helper, the zones, the tags, the dashboards.
type kept struct {
	// list is the list's name as its commands start, and item what one of its items is called, which its id's field is named for
	list, item string
	// named is the field an item's name is in
	named string
	// whole is whether changing an item takes every field it was made with, and not only the ones to change: a helper is replaced, where a
	// zone, a tag, a person and a dashboard are changed
	whole bool
	// change is the field the test changes and what to
	change string
	to     any
	// make makes the suite's item and answers what Home Assistant said of it
	make func(ctx context.Context, ha *homeassistantclient.Client) (any, error)
}

// suiteItem is what every item the suite makes is called, so that one a run left behind is found and removed by the next.
const suiteItem = "Suite Kept Item"

// everyKept is every such list the suite can make an item of. An uploaded picture and a login for a cloud service take more than a command.
func everyKept() []kept {
	return []kept{
		{"input_boolean", "input_boolean", "name", true, "icon", "mdi:pencil", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.InputBoolean.Create(ctx, homeassistant.InputBooleanCreateFields{Name: suiteItem, Icon: "mdi:test-tube", Initial: new(true)})

			return res.Answer, err
		}},
		{"input_button", "input_button", "name", true, "icon", "mdi:pencil", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.InputButton.Create(ctx, homeassistant.InputButtonCreateFields{Name: suiteItem, Icon: "mdi:gesture-tap"})

			return res.Answer, err
		}},
		{"input_datetime", "input_datetime", "name", true, "icon", "mdi:pencil", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.InputDatetime.Create(ctx, homeassistant.InputDatetimeCreateFields{Name: suiteItem, Icon: "mdi:calendar", HasDate: new(true), HasTime: new(true), Initial: "2026-01-02 03:04:05"})

			return res.Answer, err
		}},
		// from 0, which is a lowest value and not one left out
		{"input_number", "input_number", "name", true, "icon", "mdi:pencil", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.InputNumber.Create(ctx, homeassistant.InputNumberCreateFields{Name: suiteItem, Icon: "mdi:gauge", Min: 0, Max: 10, Step: 0.5, Initial: new(2.5), Mode: "slider", UnitOfMeasurement: "W", DeviceClass: "power"})

			return res.Answer, err
		}},
		{"input_select", "input_select", "name", true, "icon", "mdi:pencil", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.InputSelect.Create(ctx, homeassistant.InputSelectCreateFields{Name: suiteItem, Icon: "mdi:format-list-bulleted", Options: []string{"one", "two"}, Initial: "two"})

			return res.Answer, err
		}},
		{"input_text", "input_text", "name", true, "icon", "mdi:pencil", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.InputText.Create(ctx, homeassistant.InputTextCreateFields{Name: suiteItem, Icon: "mdi:form-textbox", Min: 1, Max: 20, Initial: "hello", Pattern: "[a-z]+", Mode: "text", UnitOfMeasurement: "letters"})

			return res.Answer, err
		}},
		{"counter", "counter", "name", true, "icon", "mdi:pencil", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.Counter.Create(ctx, homeassistant.CounterCreateFields{Name: suiteItem, Icon: "mdi:counter", Initial: 4, Step: 2, Minimum: client.NullableOf(0), Maximum: client.NullableOf(10), Restore: new(false)})

			return res.Answer, err
		}},
		{"timer", "timer", "name", true, "icon", "mdi:pencil", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.Timer.Create(ctx, homeassistant.TimerCreateFields{Name: suiteItem, Icon: "mdi:timer", Duration: "00:05:00", Restore: new(true)})

			return res.Answer, err
		}},
		{"schedule", "schedule", "name", true, "icon", "mdi:pencil", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.Schedule.Create(ctx, homeassistant.ScheduleCreateFields{Name: suiteItem, Icon: "mdi:calendar-clock", Monday: []homeassistant.ScheduleTime{{From: "07:00:00", To: "09:00:00", Data: map[string]any{"mode": "comfort", "level": 2}}}, Tuesday: []homeassistant.ScheduleTime{{From: "07:00:00", To: "08:00:00"}}, Wednesday: []homeassistant.ScheduleTime{{From: "06:00:00", To: "07:00:00"}}, Thursday: []homeassistant.ScheduleTime{{From: "08:00:00", To: "09:00:00"}}, Friday: []homeassistant.ScheduleTime{{From: "17:00:00", To: "23:00:00"}}, Saturday: []homeassistant.ScheduleTime{{From: "09:00:00", To: "12:00:00"}}, Sunday: []homeassistant.ScheduleTime{{From: "22:00:00", To: "24:00:00"}}})

			return res.Answer, err
		}},
		// nowhere anyone lives: a point in the sea off west Africa
		{"zone", "zone", "name", false, "icon", "mdi:pencil", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.Zone.Create(ctx, homeassistant.ZoneCreateFields{Name: suiteItem, Latitude: 0, Longitude: 0, Radius: new(50.0)})

			return res.Answer, err
		}},
		{"tag", "tag", "name", false, "description", "changed by the suite", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.Tag.Create(ctx, homeassistant.TagCreateFields{Name: suiteItem, TagId: "suite-kept-tag"})

			return res.Answer, err
		}},
		{"person", "person", "name", false, "picture", "/local/suite-kept-item.png", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.Person.Create(ctx, homeassistant.PersonCreateFields{Name: suiteItem})

			return res.Answer, err
		}},
		{"lovelace/dashboards", "dashboard", "title", false, "icon", "mdi:pencil", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.LovelaceDashboards.Create(ctx, homeassistant.LovelaceDashboardsCreateFields{Title: suiteItem, UrlPath: "suite-kept", ShowInSidebar: new(false)})

			return res.Answer, err
		}},
		{"lovelace/resources", "resource", "url", false, "res_type", "js", func(ctx context.Context, ha *homeassistantclient.Client) (any, error) {
			res, err := ha.LovelaceResources.Create(ctx, homeassistant.LovelaceResourcesCreateFields{Url: "/local/suite-kept-item.js", ResType: "module"})

			return res.Answer, err
		}},
	}
}

// items are the items of a kept list as Home Assistant lists them. The people are listed in two halves, those made here and those written in
// its configuration file.
func (k kept) items(ctx context.Context, t *testing.T, conn *homeassistantws.Conn) []map[string]any {
	t.Helper()

	var answer json.RawMessage
	if err := conn.Call(ctx, k.list+"/list", nil, &answer); err != nil {
		t.Fatalf("%s: %v", k.list, err)
	}

	var rows []map[string]any
	if json.Unmarshal(answer, &rows) == nil {
		return rows
	}

	halves := said[map[string][]map[string]any](t, answer)

	return halves["storage"]
}

// mine reports whether an item is one the suite made.
func (k kept) mine(row map[string]any) bool {
	return textOf(row[k.named]) == suiteItem || strings.Contains(textOf(row[k.named]), "suite-kept-item")
}

// remove removes the suite's items from a kept list, one made by this run or left by one cut short.
func (k kept) remove(ctx context.Context, t *testing.T, conn *homeassistantws.Conn) {
	t.Helper()

	for _, row := range k.items(ctx, t, conn) {
		if !k.mine(row) {
			continue
		}
		if err := conn.Call(ctx, k.list+"/delete", []any{map[string]any{k.item + "_id": row["id"]}}, nil); err != nil {
			t.Errorf("removing the suite's %s: %v", k.item, err)
		}
	}
}

// keep makes the suite's item in every kept list, removed when the test ends, and answers each list's item as it was made.
func keep(t *testing.T, conn *homeassistantws.Conn, ha *homeassistantclient.Client) map[string]map[string]any {
	t.Helper()

	ctx := t.Context()
	after := ktenv.CleanupContext(t)

	made := map[string]map[string]any{}
	for _, k := range everyKept() {
		k.remove(ctx, t, conn)

		answer, err := k.make(ctx, ha)
		if err != nil {
			t.Fatalf("making a %s: %v", k.item, err)
		}
		t.Cleanup(func() { k.remove(after, t, conn) })

		made[k.list] = said[map[string]any](t, answer)
	}

	return made
}

// One item is made in every list Home Assistant keeps, found in the list, renamed, and removed.
func TestAnItemOfEveryKeptListIsMadeChangedAndRemoved(t *testing.T) {
	conn, ha := live(t)
	ctx := t.Context()
	made := keep(t, conn, ha)

	for _, k := range everyKept() {
		t.Run(k.list, func(t *testing.T) {
			id := textOf(made[k.list]["id"])
			if id == "" {
				t.Fatalf("made with no id: %v", made[k.list])
			}

			found := false
			for _, row := range k.items(ctx, t, conn) {
				found = found || row["id"] == id && k.mine(row)
			}
			if !found {
				t.Fatalf("the %s made is not in its list", k.item)
			}

			fields := map[string]any{}
			if k.whole {
				maps.Copy(fields, made[k.list])
				delete(fields, "id")
			}
			fields[k.item+"_id"], fields[k.change] = id, k.to

			var changed map[string]any
			if err := conn.Call(ctx, k.list+"/update", []any{fields}, &changed); err != nil {
				t.Fatalf("changing the %s: %v", k.item, err)
			}
			// a resource's kind is taken as res_type and answered as type
			back := k.change
			if k.item == "resource" {
				back = "type"
			}
			if changed[back] != k.to || changed[k.named] != made[k.list][k.named] {
				t.Errorf("changed to %v, want %s changed and the name kept", changed, k.change)
			}
		})
	}

	// a counter's lowest value of 0 is sent too, where one left out is no lowest value at all
	if counter := made["counter"]; counter["minimum"] != float64(0) || counter["maximum"] != float64(10) {
		t.Errorf("the counter was made as %v, want from 0 to 10", counter)
	}

	// what an input number was made with is what it holds: its lowest value is 0, and was sent
	number := made["input_number"]
	if number["min"] != float64(0) || number["max"] != float64(10) || number["step"] != 0.5 {
		t.Errorf("the number was made as %v, want from 0 to 10 in halves", number)
	}

	for _, k := range everyKept() {
		k.remove(ctx, t, conn)
		for _, row := range k.items(ctx, t, conn) {
			if k.mine(row) {
				t.Errorf("the suite's %s is still listed after it was removed", k.item)
			}
		}
	}
}
