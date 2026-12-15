package tools

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// planning is the stand-in server with a shopping list that takes only summaries, a list of chores that takes everything, a calendar that
// takes events and one that does not, which keep what the tools do to them as Home Assistant would.
type planning struct {
	*homeassistanttest.Home

	mu     sync.Mutex
	items  map[string][]map[string]any
	events []map[string]any
	made   int
}

func planned(t *testing.T) *planning {
	t.Helper()

	p := &planning{Home: lived(t), items: map[string][]map[string]any{
		"todo.shopping_list": {{"uid": "s1", "summary": "Milk", "status": "needs_action"}, {"uid": "s2", "summary": "Bread", "status": "completed"}},
		"todo.chores":        {{"uid": "c1", "summary": "Bins", "status": "needs_action", "due": "2026-12-24", "description": "green one"}},
	}, events: []map[string]any{
		{"uid": "e1", "summary": "Dentist", "start": map[string]any{"dateTime": "2026-12-15T09:00:00+00:00"}, "end": map[string]any{"dateTime": "2026-12-15T10:00:00+00:00"}, "location": "Main St", "description": "", "recurrence_id": nil, "rrule": nil},
		{"uid": "e2", "summary": "Gym", "start": map[string]any{"dateTime": "2026-12-16T07:00:00+00:00"}, "end": map[string]any{"dateTime": "2026-12-16T08:00:00+00:00"}, "recurrence_id": "20261216T070000", "rrule": "FREQ=WEEKLY", "description": "", "location": ""},
		{"uid": "e2", "summary": "Gym", "start": map[string]any{"dateTime": "2026-12-23T07:00:00+00:00"}, "end": map[string]any{"dateTime": "2026-12-23T08:00:00+00:00"}, "recurrence_id": "20261223T070000", "rrule": "FREQ=WEEKLY", "description": "", "location": ""},
	}}
	p.Handle("get_states", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		p.mu.Lock()
		defer p.mu.Unlock()

		open := func(list string) string {
			n := 0
			for _, item := range p.items[list] {
				if item["status"] == "needs_action" {
					n++
				}
			}

			return strconv.Itoa(n)
		}

		return []map[string]any{
			{"entity_id": "todo.shopping_list", "state": open("todo.shopping_list"), "attributes": map[string]any{"friendly_name": "Shopping list", "supported_features": 15}},
			{"entity_id": "todo.chores", "state": open("todo.chores"), "attributes": map[string]any{"friendly_name": "Chores", "supported_features": 127}},
			{"entity_id": "calendar.family", "state": "off", "attributes": map[string]any{"friendly_name": "Family", "supported_features": 7, "message": "Dentist", "start_time": "2026-12-15 09:00:00"}},
			{"entity_id": "calendar.holidays", "state": "on", "attributes": map[string]any{"friendly_name": "Holidays"}},
			{"entity_id": "light.hall", "state": "off", "attributes": map[string]any{"friendly_name": "Hall"}},
		}, nil
	})
	p.Handle("call_service", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)
		list := fmt.Sprint(objectOf(asked["target"])["entity_id"])
		data := objectOf(asked["service_data"])

		p.mu.Lock()
		defer p.mu.Unlock()
		items := p.items[list]
		switch asked["service"] {
		case "get_items":
			return map[string]any{"context": map[string]any{"id": "c"}, "response": map[string]any{list: map[string]any{"items": slices.Clone(items)}}}, nil
		case "add_item":
			item := map[string]any{"uid": fmt.Sprintf("n%d", len(items)+1), "summary": data["item"], "status": "needs_action"}
			for field, to := range map[string]string{"due_date": "due", "due_datetime": "due", "description": "description"} {
				if v, ok := data[field]; ok {
					item[to] = v
				}
			}
			p.items[list] = append(items, item)
		case "update_item":
			for _, item := range items {
				if item["uid"] != data["item"] {
					continue
				}
				for field, to := range map[string]string{"rename": "summary", "status": "status", "due_date": "due", "due_datetime": "due", "description": "description"} {
					if v, ok := data[field]; ok && v == nil {
						delete(item, to)
					} else if ok {
						item[to] = v
					}
				}
			}
		case "remove_item":
			gone := acctest.Texts(data["item"])
			p.items[list] = slices.DeleteFunc(items, func(item map[string]any) bool { return slices.Contains(gone, fmt.Sprint(item["uid"])) })
		}

		return map[string]any{"context": map[string]any{"id": "c"}}, nil
	})
	p.Handle("todo/item/move", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)
		list := fmt.Sprint(asked["entity_id"])

		p.mu.Lock()
		defer p.mu.Unlock()
		items := p.items[list]
		at := slices.IndexFunc(items, func(item map[string]any) bool { return item["uid"] == asked["uid"] })
		moving := items[at]
		items = slices.Delete(items, at, at+1)
		after := slices.IndexFunc(items, func(item map[string]any) bool { return item["uid"] == asked["previous_uid"] })
		p.items[list] = slices.Insert(items, after+1, moving)

		return nil, nil
	})

	p.WebHandleUnder("GET", "/api/calendars/", func(rest string, _ json.RawMessage) (int, any) {
		p.mu.Lock()
		defer p.mu.Unlock()

		if rest != "calendar.family" {
			return 200, []any{}
		}
		out := make([]map[string]any, 0, len(p.events))
		for _, e := range p.events {
			out = append(out, maps.Clone(e))
		}

		return 200, out
	})
	when := func(at string) map[string]any {
		if len(at) == len("2006-01-02") {
			return map[string]any{"date": at}
		}

		if len(at) == len("2006-01-02T15:04:05") {
			at += "+00:00"
		}

		return map[string]any{"dateTime": at}
	}
	p.Handle("calendar/event/create", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		event := objectOf(recordOf(sent)["event"])

		p.mu.Lock()
		defer p.mu.Unlock()
		p.made++
		p.events = append(p.events, map[string]any{"uid": fmt.Sprintf("new%d", p.made), "summary": event["summary"], "start": when(fmt.Sprint(event["dtstart"])), "end": when(fmt.Sprint(event["dtend"])), "location": event["location"], "description": event["description"], "rrule": event["rrule"]})

		return nil, nil
	})
	p.Handle("calendar/event/update", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)
		event := objectOf(asked["event"])

		p.mu.Lock()
		defer p.mu.Unlock()
		for _, e := range p.events {
			if e["uid"] == asked["uid"] && (asked["recurrence_id"] == nil || e["recurrence_id"] == asked["recurrence_id"]) {
				e["summary"], e["start"], e["end"], e["location"], e["description"] = event["summary"], when(fmt.Sprint(event["dtstart"])), when(fmt.Sprint(event["dtend"])), event["location"], event["description"]
			}
		}

		return nil, nil
	})
	p.Handle("calendar/event/delete", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)

		p.mu.Lock()
		defer p.mu.Unlock()
		p.events = slices.DeleteFunc(p.events, func(e map[string]any) bool {
			return e["uid"] == asked["uid"] && (asked["recurrence_id"] == nil || e["recurrence_id"] == asked["recurrence_id"])
		})

		return nil, nil
	})

	return p
}

// summaries is a to-do answer's items as summary and whether each is done, in order, such as "Milk, Bread done".
func summaries(t *testing.T, answer map[string]any) string {
	t.Helper()

	items := acctest.Rows(t, answer["items"], "items")
	said := make([]string, 0, len(items))
	for _, item := range items {
		summary := fmt.Sprint(item["summary"])
		if acctest.IsBool(item["done"], true) {
			summary += " done"
		}
		said = append(said, summary)
	}

	return strings.Join(said, ", ")
}

// todoSent is what each to-do action of a kind was sent with, in order.
func todoSent(home *homeassistanttest.Home, action string) []map[string]any {
	var sent []map[string]any
	for _, fields := range home.Sent("call_service") {
		if asked := recordOf(fields); asked["service"] == action {
			sent = append(sent, objectOf(asked["service_data"]))
		}
	}

	return sent
}

func TestToDoListsAreListedAndRead(t *testing.T) {
	t.Parallel()

	s := session(t, planned(t).Home)

	lists := acctest.Rows(t, s.Call(t, "todo_list", nil)["lists"], "lists")
	if len(lists) != 2 || lists[0]["name"] != "Chores" || lists[1]["list"] != "todo.shopping_list" || lists[1]["open"] != 1.0 {
		t.Fatalf("the to-do lists are %v", lists)
	}
	if can := acctest.Texts(lists[0]["can"]); !slices.Equal(can, []string{"add", "remove", "change", "move", "due dates", "due times", "descriptions"}) {
		t.Errorf("the chores let %v be done", can)
	}

	got := s.Call(t, "todo_get", map[string]any{"list": "Shopping list"})
	if summaries(t, got) != "Milk, Bread done" {
		t.Errorf("the shopping list holds %s", summaries(t, got))
	}
	if open := s.Call(t, "todo_get", map[string]any{"list": "todo.shopping_list", "status": "open"}); summaries(t, open) != "Milk" {
		t.Errorf("the items not yet done are %s", summaries(t, open))
	}
	chores := acctest.Rows(t, s.Call(t, "todo_get", map[string]any{"list": "chores"})["items"], "items")
	if chores[0]["due"] != "2026-12-24" || chores[0]["description"] != "green one" || chores[0]["place"] != 1.0 {
		t.Errorf("the bins are read as %v", chores[0])
	}
	if said := s.CallErr(t, "todo_get", map[string]any{"list": "Hall"}); !strings.Contains(said, "todo_list lists them") {
		t.Errorf("a light read as a to-do list: %s", said)
	}
}

func TestToDoItemsAreAddedChangedMovedAndRemoved(t *testing.T) {
	t.Parallel()

	home := planned(t)
	s := session(t, home.Home)

	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"todo_item_add", map[string]any{"list": "Shopping list", "summary": "Eggs", "due": "2026-12-24"}, "the to-do list Shopping list does not take due dates"},
		{"todo_item_add", map[string]any{"list": "Shopping list", "summary": "Eggs", "description": "free range"}, "does not take descriptions"},
		{"todo_item_add", map[string]any{"list": "Shopping list", "summary": " "}, "an item needs a summary"},
		{"todo_item_update", map[string]any{"list": "Shopping list", "item": "Cheese", "done": true}, "todo_get lists them"},
		{"todo_item_move", map[string]any{"list": "Shopping list", "item": "Milk", "position": 9}, "the item can go from place 1 to 2 of Shopping list"},
		{"todo_item_remove", map[string]any{"list": "Shopping list"}, "name the items to remove, or ask for the ones done"},
	} {
		if said := s.CallErr(t, c.tool, c.args); !strings.Contains(said, c.want) {
			t.Errorf("%s %v: %s, want %q", c.tool, c.args, said, c.want)
		}
	}

	dry := s.Call(t, "todo_item_add", map[string]any{"list": "Shopping list", "summary": "Eggs", "dry_run": true})
	if changesSaid(t, dry) != `would have added "Eggs" to Shopping list` || summaries(t, dry) != "Milk, Bread done" || len(todoSent(home.Home, "add_item")) != 0 {
		t.Errorf("a dry run answered %v, and added %v", dry, todoSent(home.Home, "add_item"))
	}
	added := s.Call(t, "todo_item_add", map[string]any{"list": "Shopping list", "summary": "Eggs"})
	if changesSaid(t, added) != `added "Eggs" to Shopping list` || summaries(t, added) != "Milk, Bread done, Eggs" {
		t.Errorf("adding eggs answered %v", added)
	}

	updated := s.Call(t, "todo_item_update", map[string]any{"list": "Shopping list", "item": "Milk", "summary": "Oat milk", "done": true})
	if changesSaid(t, updated) != `changed "Milk" on Shopping list: renamed it "Oat milk" and ticked it off` || summaries(t, updated) != "Oat milk done, Bread done, Eggs" {
		t.Errorf("ticking the milk off answered %v", updated)
	}
	if again := s.Call(t, "todo_item_update", map[string]any{"list": "Shopping list", "item": "s1", "done": true}); acctest.IsBool(again["changed"], true) {
		t.Errorf("ticking it off again answered %v", again)
	}

	moved := s.Call(t, "todo_item_move", map[string]any{"list": "Shopping list", "item": "Eggs", "position": 1})
	if changesSaid(t, moved) != `moved "Eggs" to place 1 of Shopping list` || summaries(t, moved) != "Eggs, Oat milk done, Bread done" {
		t.Errorf("moving the eggs first answered %v", moved)
	}
	if after := sentLast(t, home.Home, "todo/item/move"); after["previous_uid"] != nil {
		t.Errorf("moving to the top was sent as %v", after)
	}
	s.Call(t, "todo_item_move", map[string]any{"list": "Shopping list", "item": "Eggs", "position": 3})
	if after := sentLast(t, home.Home, "todo/item/move"); after["previous_uid"] != "s2" {
		t.Errorf("moving to the end was sent as %v", after)
	}

	cleared := s.Call(t, "todo_item_remove", map[string]any{"list": "Shopping list", "done": true})
	if changesSaid(t, cleared) != `removed "Oat milk" from Shopping list, which was done; removed "Bread" from Shopping list, which was done` || summaries(t, cleared) != "Eggs" {
		t.Errorf("clearing what was done answered %v", cleared)
	}

	chores := s.Call(t, "todo_item_update", map[string]any{"list": "Chores", "item": "Bins", "due": "2026-12-31T18:00:00", "description": ""})
	if changesSaid(t, chores) != `changed "Bins" on Chores: set it due 2026-12-31T18:00:00 and cleared its description` {
		t.Errorf("changing the bins answered %v", chores)
	}
	if sent := todoSent(home.Home, "update_item"); len(sent) != 2 || sent[1]["due_datetime"] != "2026-12-31T18:00:00" || sent[1]["description"] != nil || !slices.Contains(slices.Collect(maps.Keys(sent[1])), "description") {
		t.Errorf("changing the bins was sent as %v", sent)
	}
	if again := s.Call(t, "todo_item_update", map[string]any{"list": "Chores", "item": "Bins", "due": "2026-12-31T18:00:00"}); acctest.IsBool(again["changed"], true) {
		t.Errorf("setting the same due time again answered %v", again)
	}
	undue := s.Call(t, "todo_item_update", map[string]any{"list": "Chores", "item": "Bins", "due": "none"})
	if bins := acctest.Rows(t, undue["items"], "items")[0]; changesSaid(t, undue) != `changed "Bins" on Chores: cleared when it is due` || bins["due"] != nil {
		t.Errorf("clearing when the bins are due answered %v", undue)
	}
}

func TestCalendarsAreListedAndRead(t *testing.T) {
	t.Parallel()

	s := session(t, planned(t).Home)

	rows := acctest.Rows(t, s.Call(t, "calendar_list", nil)["calendars"], "calendars")
	if len(rows) != 2 || rows[0]["name"] != "Family" || rows[0]["next"] != "Dentist 2026-12-15T09:00:00Z" || !slices.Equal(acctest.Texts(rows[0]["can"]), []string{"make", "change", "remove"}) {
		t.Fatalf("the calendars are %v", rows)
	}
	if rows[1]["can"] != nil || !acctest.IsBool(rows[1]["on"], true) {
		t.Errorf("the holidays are listed as %v", rows[1])
	}

	got := s.Call(t, "calendar_get", map[string]any{"calendar": "Family", "start": "2026-12-14T00:00:00Z", "end": "2026-12-31T00:00:00Z"})
	events := acctest.Rows(t, got["events"], "events")
	if len(events) != 3 || events[0]["start"] != "2026-12-15T09:00:00Z" || events[0]["location"] != "Main St" || events[0]["recurrence_id"] != nil || events[2]["recurrence_id"] != "20261223T070000" || events[2]["repeats"] != "FREQ=WEEKLY" {
		t.Errorf("the family's events are %v", events)
	}
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"calendar": "Family", "start": "tomorrow"}, "is not a time like"},
		{map[string]any{"calendar": "Family", "start": "2026-12-14T00:00:00Z", "end": "2026-12-13T00:00:00Z"}, "start has to be before end"},
		{map[string]any{"calendar": "Work"}, "calendar_list lists them"},
	} {
		if said := s.CallErr(t, "calendar_get", c.args); !strings.Contains(said, c.want) {
			t.Errorf("%v: %s, want %q", c.args, said, c.want)
		}
	}
}

func TestCalendarEventsAreMadeChangedAndRemoved(t *testing.T) {
	t.Parallel()

	home := planned(t)
	s := session(t, home.Home)

	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"calendar_event_create", map[string]any{"calendar": "Holidays", "summary": "Trip", "start": "2026-12-24", "end": "2026-12-27"}, "the calendar Holidays does not let events be made"},
		{"calendar_event_create", map[string]any{"calendar": "Family", "summary": "Trip", "start": "2026-12-24"}, "an event needs a summary, a start and an end"},
		{"calendar_event_create", map[string]any{"calendar": "Family", "summary": "Trip", "start": "Christmas", "end": "2026-12-27"}, `start "Christmas" is not a date like 2026-12-24`},
		{"calendar_event_update", map[string]any{"calendar": "Family", "event": "e9", "summary": "x"}, "the calendar Family has no event e9"},
		{"calendar_event_update", map[string]any{"calendar": "Family", "event": "e2", "summary": "Swim"}, `"Gym" repeats: give recurrence_id for one time of it`},
		{"calendar_event_delete", map[string]any{"calendar": "Holidays", "event": "e1"}, "does not let events be removed"},
	} {
		if said := s.CallErr(t, c.tool, c.args); !strings.Contains(said, c.want) {
			t.Errorf("%s %v: %s, want %q", c.tool, c.args, said, c.want)
		}
	}

	if dry := s.Call(t, "calendar_event_create", map[string]any{"calendar": "Family", "summary": "Trip", "start": "2026-12-24", "end": "2026-12-27", "dry_run": true}); dry["event"] != nil || len(home.Sent("calendar/event/create")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}
	made := s.Call(t, "calendar_event_create", map[string]any{"calendar": "Family", "summary": "Trip", "start": "2026-12-24", "end": "2026-12-27", "location": "Coast"})
	if event := objectOf(made["event"]); changesSaid(t, made) != `made the event "Trip" on Family, from 2026-12-24 to 2026-12-27` || event["event"] != "new1" || event["start"] != "2026-12-24" || event["location"] != "Coast" {
		t.Errorf("making a trip answered %v", made)
	}
	if sent := objectOf(sentLast(t, home.Home, "calendar/event/create")["event"]); sent["dtstart"] != "2026-12-24" || sent["rrule"] != nil {
		t.Errorf("the trip was sent as %v", sent)
	}

	moved := s.Call(t, "calendar_event_update", map[string]any{"calendar": "Family", "event": "e1", "start": "2026-12-15T11:00:00", "end": "2026-12-15T12:00:00"})
	if event := objectOf(moved["event"]); changesSaid(t, moved) != `changed the start and end of the event "Dentist" on Family` || event["start"] != "2026-12-15T11:00:00Z" || event["location"] != "Main St" {
		t.Errorf("moving the dentist answered %v", moved)
	}
	if again := s.Call(t, "calendar_event_update", map[string]any{"calendar": "Family", "event": "e1", "start": "2026-12-15T11:00:00Z", "end": "2026-12-15T12:00:00"}); acctest.IsBool(again["changed"], true) {
		t.Errorf("moving it to the same time again answered %v", again)
	}

	once := s.Call(t, "calendar_event_update", map[string]any{"calendar": "Family", "event": "e2", "recurrence_id": "20261223T070000", "location": "Pool"})
	if event := objectOf(once["event"]); changesSaid(t, once) != `changed the place of the time 20261223T070000 of the event "Gym" on Family` || event["recurrence_id"] != "20261223T070000" || event["location"] != "Pool" {
		t.Errorf("changing one time of the gym answered %v", once)
	}
	if sent := sentLast(t, home.Home, "calendar/event/update"); sent["recurrence_id"] != "20261223T070000" || sent["recurrence_range"] != nil || objectOf(sent["event"])["rrule"] != nil {
		t.Errorf("one time of the gym was sent as %v", sent)
	}
	s.Call(t, "calendar_event_update", map[string]any{"calendar": "Family", "event": "e2", "recurrence_id": "20261223T070000", "and_later": true, "summary": "Swim"})
	if sent := sentLast(t, home.Home, "calendar/event/update"); sent["recurrence_range"] != "THISANDFUTURE" || objectOf(sent["event"])["rrule"] != "FREQ=WEEKLY" {
		t.Errorf("the gym from then on was sent as %v", sent)
	}

	gone := s.Call(t, "calendar_event_delete", map[string]any{"calendar": "Family", "event": "e2", "recurrence_id": "20261216T070000"})
	if changesSaid(t, gone) != `removed the time 20261216T070000 of the event "Gym" from Family` || gone["event"] != nil {
		t.Errorf("removing one time of the gym answered %v", gone)
	}
	whole := s.Call(t, "calendar_event_delete", map[string]any{"calendar": "Family", "event": "e1"})
	if changesSaid(t, whole) != `removed the event "Dentist" from Family` {
		t.Errorf("removing the dentist answered %v", whole)
	}
	left := acctest.Rows(t, s.Call(t, "calendar_get", map[string]any{"calendar": "Family"})["events"], "events")
	if len(left) != 2 || left[0]["summary"] != "Swim" || left[1]["summary"] != "Trip" {
		t.Errorf("the family's events left are %v", left)
	}
}
