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

// setUpLocal sets up one of Home Assistant's own local integrations with the answers its one form asks for, and removes it when the test
// ends.
func setUpLocal(t *testing.T, integration string, answers map[string]any) {
	t.Helper()

	web := webAPI(t)
	flow := acctest.Str(acctest.Object(t, call(t, "integration_add", map[string]any{"integration": integration})["step"], "step")["flow_id"])
	t.Cleanup(func() { _, _ = web.Config.DeleteConfigConfigEntriesFlowByFlowId(ktenv.CleanupContext(t), flow) })

	done := acctest.Object(t, call(t, "integration_flow", map[string]any{"flow_id": flow, "answers": answers})["step"], "step")
	setup := acctest.Object(t, done["setup"], "setup")
	entry := acctest.Str(setup["entry_id"])
	t.Cleanup(func() { _, _ = web.Config.DeleteConfigConfigEntriesEntryByEntryId(ktenv.CleanupContext(t), entry) })
	if setup["state"] != "loaded" {
		t.Fatalf("%s was set up as %v", integration, setup)
	}
}

// itemsSaid is a to-do answer's items as summary and whether each is done, in order, such as "Milk, Bread done".
func itemsSaid(t *testing.T, got map[string]any) string {
	t.Helper()

	items := acctest.Rows(t, got["items"], "items")
	said := make([]string, 0, len(items))
	for _, item := range items {
		summary := acctest.Str(item["summary"])
		if acctest.IsBool(item["done"], true) {
			summary += " done"
		}
		said = append(said, summary)
	}

	return strings.Join(said, ", ")
}

// Journey: a to-do list of the suite's own is made, and items added to it with when they are due and a description, renamed, ticked off,
// moved, cleared of when they are due, and removed one by one and all those done at once.
func TestJourneyToDoItemsAreAddedChangedMovedAndRemoved(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	name := "Tools Suite Chores " + run
	setUpLocal(t, "local_todo", map[string]any{"todo_list_name": name})

	lists := acctest.Rows(t, call(t, "todo_list", map[string]any{"query": name})["lists"], "lists")
	if len(lists) != 1 || lists[0]["open"] != 0.0 || !slices.Equal(acctest.Texts(lists[0]["can"]), []string{"add", "remove", "change", "move", "due dates", "due times", "descriptions"}) {
		t.Fatalf("the suite's to-do list is %v", lists)
	}
	list := homeassistant.EntityID(acctest.Str(lists[0]["list"]))

	if dry := call(t, "todo_item_add", map[string]any{"list": name, "summary": "Bins", "dry_run": true}); changesOf(dry) != `would have added "Bins" to `+name || itemsSaid(t, call(t, "todo_get", map[string]any{"list": name})) != "" {
		t.Errorf("a dry run answered %v", dry)
	}
	bins := call(t, "todo_item_add", map[string]any{"list": name, "summary": "Bins", "due": "2026-12-24", "description": "the green one"})
	if item := acctest.Rows(t, bins["items"], "items")[0]; changesOf(bins) != `added "Bins" to `+name || item["due"] != "2026-12-24" || item["description"] != "the green one" || item["place"] != 1.0 {
		t.Errorf("adding the bins answered %v", bins)
	}
	gutters := call(t, "todo_item_add", map[string]any{"list": string(list), "summary": "Gutters", "due": "2026-12-24T18:30:00"})
	if item := acctest.Rows(t, gutters["items"], "items")[1]; !strings.HasPrefix(acctest.Str(item["due"]), "2026-12-24T18:30:00") {
		t.Errorf("adding the gutters answered %v", gutters)
	}
	call(t, "todo_item_add", map[string]any{"list": name, "summary": "Milk"})
	stateSoon(t, list, "3")

	ticked := call(t, "todo_item_update", map[string]any{"list": name, "item": "Milk", "summary": "Oat milk", "done": true})
	if changesOf(ticked) != `changed "Milk" on `+name+`: renamed it "Oat milk" and ticked it off` || itemsSaid(t, ticked) != "Bins, Gutters, Oat milk done" {
		t.Errorf("ticking the milk off answered %v", ticked)
	}
	for _, again := range []map[string]any{{"item": "Oat milk", "done": true}, {"item": "Gutters", "due": "2026-12-24T18:30:00"}} {
		again["list"] = name
		if got := call(t, "todo_item_update", again); !acctest.IsBool(got["changed"], false) {
			t.Errorf("changing an item to what it is answered %v", got)
		}
	}

	moved := call(t, "todo_item_move", map[string]any{"list": name, "item": "Oat milk", "position": 1})
	if changesOf(moved) != `moved "Oat milk" to place 1 of `+name || itemsSaid(t, moved) != "Oat milk done, Bins, Gutters" {
		t.Errorf("moving the milk first answered %v", moved)
	}
	if moved := call(t, "todo_item_move", map[string]any{"list": name, "item": "Bins", "position": 3}); itemsSaid(t, moved) != "Oat milk done, Gutters, Bins" {
		t.Errorf("moving the bins last answered %v", moved)
	}

	cleared := call(t, "todo_item_update", map[string]any{"list": name, "item": "Bins", "due": "none", "description": ""})
	if item := acctest.Rows(t, cleared["items"], "items")[2]; changesOf(cleared) != `changed "Bins" on `+name+`: cleared when it is due and cleared its description` || item["due"] != nil || item["description"] != nil {
		t.Errorf("clearing the bins answered %v", cleared)
	}

	if said := refused(t, "todo_item_remove", map[string]any{"list": name, "items": []any{"Cheese"}}); !strings.Contains(said, "todo_get lists them") {
		t.Errorf("removing an item that is not there: %s", said)
	}
	if done := call(t, "todo_item_remove", map[string]any{"list": name, "done": true}); changesOf(done) != `removed "Oat milk" from `+name+`, which was done` || itemsSaid(t, done) != "Gutters, Bins" {
		t.Errorf("removing what is done answered %v", done)
	}
	if gone := call(t, "todo_item_remove", map[string]any{"list": name, "items": []any{"Gutters"}}); itemsSaid(t, gone) != "Bins" {
		t.Errorf("removing the gutters answered %v", gone)
	}
	stateSoon(t, list, "1")
	if open := call(t, "todo_get", map[string]any{"list": name, "status": "done"}); itemsSaid(t, open) != "" {
		t.Errorf("the items done are %s", itemsSaid(t, open))
	}
}

// eventsSaid is a calendar's events from one moment to another as summary and start, in order, such as "Dentist 2027-01-12T09:00".
func eventsSaid(t *testing.T, calendar, from, to string) (said []string, events []map[string]any) {
	t.Helper()

	events = acctest.Rows(t, call(t, "calendar_get", map[string]any{"calendar": calendar, "start": from, "end": to})["events"], "events")
	for _, e := range events {
		start := acctest.Str(e["start"])
		said = append(said, acctest.Str(e["summary"])+" "+start[:min(len(start), len("2006-01-02T15:04"))])
	}

	return said, events
}

// Journey: a calendar of the suite's own is made, and events made in it all day, for an hour and every week; moved, one time of the weekly
// one changed, it and the later ones moved to the evening, one time removed and the whole of it removed.
func TestJourneyCalendarEventsAreMadeChangedAndRemoved(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	name := "Tools Suite Calendar " + run
	setUpLocal(t, "local_calendar", map[string]any{"calendar_name": name})

	rows := acctest.Rows(t, call(t, "calendar_list", nil)["calendars"], "calendars")
	at := slices.IndexFunc(rows, func(c map[string]any) bool { return c["name"] == name })
	if at < 0 || !slices.Equal(acctest.Texts(rows[at]["can"]), []string{"make", "change", "remove"}) {
		t.Fatalf("the suite's calendar is not listed as one that can be changed: %v", rows)
	}

	// a month on, so the weeks after are all to come, and in the home's time zone, so the times read back as they were sent
	first := time.Now().AddDate(0, 1, 0)
	day := func(n int) string { return first.AddDate(0, 0, n).Format(time.DateOnly) }
	from, to := day(-1)+"T00:00:00Z", day(30)+"T00:00:00Z"

	if dry := call(t, "calendar_event_create", map[string]any{"calendar": name, "summary": "Dentist", "start": day(0) + "T09:00:00", "end": day(0) + "T10:00:00", "dry_run": true}); dry["event"] != nil {
		t.Errorf("a dry run answered %v", dry)
	}
	if said, _ := eventsSaid(t, name, from, to); len(said) != 0 {
		t.Fatalf("after a dry run the calendar holds %v", said)
	}

	dentist := call(t, "calendar_event_create", map[string]any{"calendar": name, "summary": "Dentist", "start": day(0) + "T09:00:00", "end": day(0) + "T10:00:00", "location": "Main St"})
	made := acctest.Object(t, dentist["event"], "event")
	if changesOf(dentist) != `made the event "Dentist" on `+name+`, from `+day(0)+`T09:00:00 to `+day(0)+`T10:00:00` || made["location"] != "Main St" || made["event"] == nil {
		t.Errorf("making the dentist answered %v", dentist)
	}
	holiday := acctest.Object(t, call(t, "calendar_event_create", map[string]any{"calendar": name, "summary": "Holiday", "start": day(10), "end": day(13)})["event"], "event")
	if holiday["start"] != day(10) || holiday["end"] != day(13) {
		t.Errorf("the holiday was made as %v", holiday)
	}
	gym := acctest.Object(t, call(t, "calendar_event_create", map[string]any{"calendar": name, "summary": "Gym", "start": day(1) + "T07:00:00", "end": day(1) + "T08:00:00", "repeats": "FREQ=WEEKLY"})["event"], "event")
	if gym["repeats"] != "FREQ=WEEKLY" || gym["recurrence_id"] == nil {
		t.Errorf("the gym was made as %v", gym)
	}

	said, events := eventsSaid(t, name, from, to)
	want := []string{"Dentist " + day(0) + "T09:00", "Gym " + day(1) + "T07:00", "Gym " + day(8) + "T07:00", "Holiday " + day(10), "Gym " + day(15) + "T07:00", "Gym " + day(22) + "T07:00", "Gym " + day(29) + "T07:00"}
	if !slices.Equal(said, want) {
		t.Fatalf("the calendar holds %v, want %v", said, want)
	}
	times := map[string]string{}
	for _, e := range events {
		times[acctest.Str(e["start"])[:len(time.DateOnly)]] = acctest.Str(e["recurrence_id"])
	}

	moved := call(t, "calendar_event_update", map[string]any{"calendar": name, "event": made["event"], "start": day(0) + "T11:00:00", "end": day(0) + "T12:00:00"})
	if event := acctest.Object(t, moved["event"], "event"); changesOf(moved) != `changed the start and end of the event "Dentist" on `+name || !strings.HasPrefix(acctest.Str(event["start"]), day(0)+"T11:00:00") || event["location"] != "Main St" {
		t.Errorf("moving the dentist answered %v", moved)
	}
	if again := call(t, "calendar_event_update", map[string]any{"calendar": name, "event": made["event"], "start": day(0) + "T11:00:00", "end": day(0) + "T12:00:00"}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("moving it to where it is answered %v", again)
	}

	if said := refused(t, "calendar_event_update", map[string]any{"calendar": name, "event": gym["event"], "summary": "Swim"}); !strings.Contains(said, `"Gym" repeats: give recurrence_id`) {
		t.Errorf("changing a weekly event with no time of it: %s", said)
	}
	once := call(t, "calendar_event_update", map[string]any{"calendar": name, "event": gym["event"], "recurrence_id": times[day(8)], "location": "Pool"})
	if event := acctest.Object(t, once["event"], "event"); event["location"] != "Pool" || event["recurrence_id"] != times[day(8)] {
		t.Errorf("changing one time of the gym answered %v", once)
	}
	later := call(t, "calendar_event_update", map[string]any{"calendar": name, "event": gym["event"], "recurrence_id": times[day(15)], "and_later": true, "summary": "Evening gym", "start": day(15) + "T18:00:00", "end": day(15) + "T19:00:00"})
	if changesOf(later) != `changed the summary, start and end of the time `+times[day(15)]+` and every later time of the event "Gym" on `+name || acctest.Object(t, later["event"], "event")["summary"] != "Evening gym" {
		t.Errorf("moving the gym to the evening from then on answered %v", later)
	}
	want = []string{"Dentist " + day(0) + "T11:00", "Gym " + day(1) + "T07:00", "Gym " + day(8) + "T07:00", "Holiday " + day(10), "Evening gym " + day(15) + "T18:00", "Evening gym " + day(22) + "T18:00", "Evening gym " + day(29) + "T18:00"}
	if said, _ := eventsSaid(t, name, from, to); !slices.Equal(said, want) {
		t.Fatalf("after moving the gym the calendar holds %v, want %v", said, want)
	}

	_, events = eventsSaid(t, name, from, to)
	evening := events[slices.IndexFunc(events, func(e map[string]any) bool { return strings.HasPrefix(acctest.Str(e["start"]), day(22)) })]
	if gone := call(t, "calendar_event_delete", map[string]any{"calendar": name, "event": evening["event"], "recurrence_id": evening["recurrence_id"]}); changesOf(gone) != `removed the time `+acctest.Str(evening["recurrence_id"])+` of the event "Evening gym" from `+name {
		t.Errorf("removing one evening answered %v", gone)
	}
	want = slices.DeleteFunc(want, func(s string) bool { return s == "Evening gym "+day(22)+"T18:00" })
	if said, _ := eventsSaid(t, name, from, to); !slices.Equal(said, want) {
		t.Fatalf("after removing one evening the calendar holds %v, want %v", said, want)
	}

	for _, event := range []any{gym["event"], holiday["event"]} {
		call(t, "calendar_event_delete", map[string]any{"calendar": name, "event": event})
	}
	if said, _ := eventsSaid(t, name, from, to); !slices.Equal(said, []string{"Dentist " + day(0) + "T11:00"}) {
		t.Errorf("after removing the gym and the holiday the calendar holds %v", said)
	}
	if said := refused(t, "calendar_event_delete", map[string]any{"calendar": name, "event": holiday["event"]}); !strings.Contains(said, "calendar_get lists them") {
		t.Errorf("removing an event already removed: %s", said)
	}
}
