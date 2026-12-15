package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The calendars, as the app's Calendar page has them: their events read over a stretch of time, and made, changed and removed in the ones
// that let them be.

// What a calendar says it lets be done to its events, as the bits of its supported_features.
const (
	calendarMakes   = 1
	calendarRemoves = 2
	calendarChanges = 4
)

const (
	// calendarAhead is how far calendar_get looks unless told: a week from now
	calendarAhead = 7 * 24 * time.Hour
	// calendarBack and calendarOnward are how far an event is looked for by its uid
	calendarBack, calendarOnward = 365 * 24 * time.Hour, 2 * 365 * 24 * time.Hour
)

// calendarRow is a calendar as the calendar tools list it.
type calendarRow struct {
	Calendar homeassistant.EntityID `json:"calendar"       jsonschema:"its entity_id, which the other calendar tools take beside its name"`
	Name     string                 `json:"name"`
	On       bool                   `json:"on"             jsonschema:"an event is on now"`
	Next     string                 `json:"next,omitempty" jsonschema:"the event on now, or the next one, and when it starts"`
	Can      []string               `json:"can,omitempty"  jsonschema:"what it lets be done to its events: make, change and remove"`
	bits     int
}

func calendarID(c *calendarRow) string   { return string(c.Calendar) }
func calendarName(c *calendarRow) string { return c.Name }

// eventRow is one event, or one time of a repeating one, as the calendar tools answer it.
type eventRow struct {
	Event       string `json:"event"                   jsonschema:"its uid, which calendar_event_update and calendar_event_delete take"`
	Recurrence  string `json:"recurrence_id,omitempty" jsonschema:"for one time of a repeating event, which time it is"`
	Summary     string `json:"summary"`
	Start       string `json:"start"                   jsonschema:"a date for an all-day event, else a date and time"`
	End         string `json:"end"`
	Description string `json:"description,omitempty"`
	Location    string `json:"location,omitempty"`
	Repeats     string `json:"repeats,omitempty"       jsonschema:"how it repeats, as a rule such as FREQ=WEEKLY;BYDAY=MO"`
}

// eventTime is a start or an end as Home Assistant's web API gives it: a date for an all-day event, else a date and time, in the clock's zone.
func eventTime(at map[string]homeassistantweb.Time, times clock) string {
	if t, ok := at["dateTime"]; ok {
		return cmp.Or(t.UnreadDate(), times.stamp(t.Time))
	}
	if t, ok := at["date"]; ok {
		return cmp.Or(t.UnreadDate(), t.Format(time.DateOnly))
	}

	return ""
}

func (r *registry) calendars(ctx context.Context) ([]calendarRow, error) {
	states, err := r.ha.Core.GetStates(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the states: %w", err)
	}
	var rows []calendarRow
	times := r.clock(ctx)
	for i := range states.Answer {
		s := &states.Answer[i]
		if domainOf(s.EntityId) != "calendar" {
			continue
		}
		c := calendarRow{Calendar: s.EntityId, Name: text(s.Attributes["friendly_name"]), On: s.State == "on", bits: features(s)}
		if next := text(s.Attributes["message"]); next != "" {
			c.Next = strings.TrimSpace(next + " " + times.told(text(s.Attributes["start_time"])))
		}
		for _, can := range []struct {
			bit  int
			word string
		}{{calendarMakes, "make"}, {calendarChanges, "change"}, {calendarRemoves, "remove"}} {
			if c.bits&can.bit != 0 {
				c.Can = append(c.Can, can.word)
			}
		}
		rows = append(rows, c)
	}
	slices.SortFunc(rows, func(a, b calendarRow) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })

	return rows, nil
}

// calendarAsked is the calendar asked for, by entity_id or name, which has to let what is asked be done.
func (r *registry) calendarAsked(ctx context.Context, asked string, needs int, doing string) (*calendarRow, error) {
	rows, err := r.calendars(ctx)
	if err != nil {
		return nil, err
	}
	c, err := pick("calendar", "calendar_list", rows, asked, calendarID, calendarName)
	if err != nil {
		return nil, err
	}
	if needs != 0 && c.bits&needs == 0 {
		return nil, fmt.Errorf("the calendar %s does not let events be %s", c.Name, doing)
	}

	return c, nil
}

// events is a calendar's events from one moment to another, each time of a repeating one apart, in order.
func (r *registry) events(ctx context.Context, c *calendarRow, from, to time.Time) ([]eventRow, error) {
	got, err := r.web.Calendars.GetCalendarsByEntityId(ctx, string(c.Calendar), homeassistantweb.GetCalendarsByEntityIdOptions{Start: from.UTC().Format(time.RFC3339), End: to.UTC().Format(time.RFC3339)})
	if err != nil {
		return nil, fmt.Errorf("reading the events of %s: %w", c.Name, err)
	}
	rows, times := []eventRow{}, r.clock(ctx)
	for _, e := range got.Answer {
		rows = append(rows, eventRow{Event: text(e.Uid), Recurrence: text(e.RecurrenceId), Summary: e.Summary, Start: eventTime(e.Start, times), End: eventTime(e.End, times), Description: e.Description, Location: e.Location, Repeats: text(e.Rrule)})
	}

	return rows, nil
}

// eventAsked is the event asked for by its uid, and for one time of a repeating one its recurrence_id, looked for a year back and two on.
func (r *registry) eventAsked(ctx context.Context, c *calendarRow, uid, recurrence string) (*eventRow, error) {
	now := time.Now()
	all, err := r.events(ctx, c, now.Add(-calendarBack), now.Add(calendarOnward))
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Event == uid && (recurrence == "" || all[i].Recurrence == recurrence) {
			return &all[i], nil
		}
	}

	return nil, fmt.Errorf("the calendar %s has no event %s from a year back to two years on: calendar_get lists them", c.Name, uid)
}

// eventStarting is the event starting at start that is the one wanted, looked for the day either side, or nil: what was made or changed, read
// back.
func (r *registry) eventStarting(ctx context.Context, c *calendarRow, start string, wanted func(*eventRow) bool) (*eventRow, error) {
	at, ok := moment(start)
	if !ok {
		return nil, nil
	}
	around, err := r.events(ctx, c, at.Add(-24*time.Hour), at.Add(48*time.Hour))
	if err != nil {
		return nil, err
	}
	for i := range around {
		if sameMoment(around[i].Start, start) && wanted(&around[i]) {
			return &around[i], nil
		}
	}

	return nil, nil
}

// eventChanged is what a tool that changes an event answers.
type eventChanged struct {
	Changed bool      `json:"changed"         jsonschema:"something was changed; with a dry run, something would be"`
	Changes []string  `json:"changes"`
	Event   *eventRow `json:"event,omitempty" jsonschema:"the event read back afterwards; with a dry run, as it is now; absent once removed"`
	undoOut
}

// eventIn is what an event is made of, as calendar_event_create and calendar_event_update take it.
type eventIn struct {
	Summary     string `json:"summary,omitempty"     jsonschema:"what it is called"`
	Start       string `json:"start,omitempty"       jsonschema:"a date as 2026-12-24 for an all-day event, else a date and time as 2026-12-24T18:00:00"`
	End         string `json:"end,omitempty"         jsonschema:"the same kind as start: the day after the last for an all-day event"`
	Description string `json:"description,omitempty"`
	Location    string `json:"location,omitempty"`
	Repeats     string `json:"repeats,omitempty"     jsonschema:"how it repeats, as a rule such as FREQ=WEEKLY;BYDAY=MO; none for not at all"`
}

// moment is a start or an end as a moment, to look for an event around: midnight, UTC, for a date alone.
func moment(at string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", time.DateOnly} {
		if t, err := time.Parse(layout, at); err == nil {
			return t, true
		}
	}

	return time.Time{}, false
}

// sameMoment reports whether two times are the same however each is written: one written without a zone is in the home's, and is the same as
// one that reads the same apart from its zone.
func sameMoment(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) <= len(time.DateOnly) || len(b) <= len(time.DateOnly) {
		return false
	}
	ta, errA := time.Parse(time.RFC3339, a)
	tb, errB := time.Parse(time.RFC3339, b)
	if errA == nil && errB == nil {
		return ta.Equal(tb)
	}
	if len(a) > len(b) {
		a, b = b, a
	}

	return strings.HasPrefix(b, a)
}

func registerCalendarTools(r *registry) {
	type listOut struct {
		Calendars []calendarRow `json:"calendars"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "calendar_list",
		Description: "List the calendars, as the app's Calendar page does: each one's name, the event on now or next, and whether it lets events be made, changed and removed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, listOut, error) {
		rows, err := r.calendars(ctx)
		if err != nil {
			return nil, listOut{}, err
		}

		if rows == nil {
			rows = []calendarRow{}
		}

		return nil, listOut{Calendars: rows}, nil
	})

	type getIn struct {
		Calendar string `json:"calendar"        jsonschema:"the calendar, by entity_id or name"`
		Start    string `json:"start,omitempty" jsonschema:"from when, as 2026-12-11T08:00:00; now unless given"`
		End      string `json:"end,omitempty"   jsonschema:"to when; a week after start unless given"`
	}
	type getOut struct {
		Calendar calendarRow `json:"calendar"`
		Events   []eventRow  `json:"events"   jsonschema:"in order, each time of a repeating event apart"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "calendar_get",
		Description: "Read a calendar's events over a stretch of time, a week from now unless told, as its page does: each one's summary, start and end, description, place and how it repeats.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
		from, times := time.Now(), r.clock(ctx)
		if in.Start != "" {
			var err error
			if from, err = times.read(in.Start); err != nil {
				return nil, getOut{}, fmt.Errorf("start %w", err)
			}
		}
		to := from.Add(calendarAhead)
		if in.End != "" {
			var err error
			if to, err = times.read(in.End); err != nil {
				return nil, getOut{}, fmt.Errorf("end %w", err)
			}
		}
		if !from.Before(to) {
			return nil, getOut{}, errors.New("start has to be before end")
		}
		c, err := r.calendarAsked(ctx, in.Calendar, 0, "")
		if err != nil {
			return nil, getOut{}, err
		}
		events, err := r.events(ctx, c, from, to)
		if err != nil {
			return nil, getOut{}, err
		}

		return nil, getOut{Calendar: *c, Events: events}, nil
	})

	type createIn struct {
		Calendar string `json:"calendar" jsonschema:"the calendar, by entity_id or name"`
		eventIn
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "calendar_event_create",
		Description: "Make an event in a calendar, as its Add event dialog does: all day or from one time to another, once or repeating. Answers the event read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, eventChanged, error) {
		if in.Summary == "" || in.Start == "" || in.End == "" {
			return nil, eventChanged{}, errors.New("an event needs a summary, a start and an end")
		}
		c, err := r.calendarAsked(ctx, in.Calendar, calendarMakes, "made")
		if err != nil {
			return nil, eventChanged{}, err
		}
		if _, ok := moment(in.Start); !ok {
			return nil, eventChanged{}, fmt.Errorf("start %q is not a date like 2026-12-24 or a time like 2026-12-24T18:00:00", in.Start)
		}

		times := r.clock(ctx)
		event := &homeassistant.FieldsEvent{Summary: in.Summary, Dtstart: times.sent(in.Start), Dtend: times.sent(in.End), Description: in.Description, Location: in.Location}
		if in.Repeats != "" && in.Repeats != "none" {
			event.Rrule = in.Repeats
		}
		out := eventChanged{Changes: []string{}}
		done := &changes{dry: in.DryRun}
		if done.did("made the event %q on %s, from %s to %s", in.Summary, c.Name, in.Start, in.End) {
			if _, err := r.ha.CalendarEvent.Create(ctx, homeassistant.CalendarEventCreateFields{EntityId: c.Calendar, Event: event}); err != nil {
				return nil, out, fmt.Errorf("making the event %q: %w", in.Summary, err)
			}
			// a new event's uid is not answered, so it is found again by its summary and start
			if out.Event, err = r.eventStarting(ctx, c, in.Start, func(e *eventRow) bool { return e.Summary == in.Summary }); err != nil {
				return nil, out, err
			}
			if out.Event != nil {
				r.madeEvent(ctx, c.Calendar, out.Event)
			}
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})

	type updateIn struct {
		Calendar   string `json:"calendar"                jsonschema:"the calendar, by entity_id or name"`
		Event      string `json:"event"                   jsonschema:"the event, by its uid as calendar_get gives it"`
		Recurrence string `json:"recurrence_id,omitempty" jsonschema:"for one time of a repeating event, which time, as calendar_get gives it"`
		AndLater   bool   `json:"and_later,omitempty"     jsonschema:"with recurrence_id, change that time and every later one"`
		eventIn
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "calendar_event_update",
		Description: "Change an event, as its dialog does: its summary, times, description, place or how it repeats. The rest is kept. For a repeating event, one time of it, that time and the later ones, or the whole of it. Answers the event read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, eventChanged, error) {
		c, err := r.calendarAsked(ctx, in.Calendar, calendarChanges, "changed")
		if err != nil {
			return nil, eventChanged{}, err
		}
		was, err := r.eventAsked(ctx, c, in.Event, in.Recurrence)
		if err != nil {
			return nil, eventChanged{}, err
		}
		out := eventChanged{Event: was}
		if was.Repeats != "" && in.Recurrence == "" && (in.Start == "" || in.End == "") {
			return nil, out, fmt.Errorf("%q repeats: give recurrence_id for one time of it, as calendar_get lists them, or a start and an end for the whole of it", was.Summary)
		}

		times := r.clock(ctx)
		event := &homeassistant.FieldsEvent{Summary: cmp.Or(in.Summary, was.Summary), Dtstart: cmp.Or(times.sent(in.Start), was.Start), Dtend: cmp.Or(times.sent(in.End), was.End), Description: cmp.Or(in.Description, was.Description), Location: cmp.Or(in.Location, was.Location)}
		// one time of a repeating event is sent with no rule, and the whole of it, or a time and the later ones, with it
		if repeats := cmp.Or(in.Repeats, was.Repeats); repeats != "none" && repeats != "" && (in.Recurrence == "" || in.AndLater) {
			event.Rrule = repeats
		}
		var said []string
		for _, part := range []struct{ name, was, now string }{{"summary", was.Summary, event.Summary}, {"start", was.Start, event.Dtstart}, {"end", was.End, event.Dtend}, {"description", was.Description, event.Description}, {"place", was.Location, event.Location}} {
			if part.name == "start" || part.name == "end" {
				if !sameMoment(part.was, part.now) {
					said = append(said, part.name)
				}
			} else if part.was != part.now {
				said = append(said, part.name)
			}
		}
		if in.Repeats != "" && in.Repeats != was.Repeats && (in.Repeats != "none" || was.Repeats != "") {
			said = append(said, "how it repeats")
		}

		done := &changes{dry: in.DryRun}
		which := "the event"
		switch {
		case in.Recurrence != "" && in.AndLater:
			which = "the time " + in.Recurrence + " and every later time of the event"
		case in.Recurrence != "":
			which = "the time " + in.Recurrence + " of the event"
		}
		if len(said) > 0 && done.did("changed the %s of %s %q on %s", joined(said), which, was.Summary, c.Name) {
			fields := homeassistant.CalendarEventUpdateFields{EntityId: c.Calendar, Uid: was.Event, Event: event}
			if in.Recurrence != "" {
				fields.RecurrenceId = client.NullableOf(in.Recurrence)
				if in.AndLater {
					fields.RecurrenceRange = "THISANDFUTURE"
				}
			}
			// a time and every later one of a repeating event are many, which are not kept
			if !in.AndLater {
				if err := r.keepEvent(ctx, c.Calendar, was, in.Recurrence); err != nil {
					return nil, out, err
				}
			}
			if _, err := r.ha.CalendarEvent.Update(ctx, fields); err != nil {
				return nil, out, fmt.Errorf("changing the event %q: %w", was.Summary, err)
			}
			// what was changed keeps its uid, and starts where it was sent to
			if out.Event, err = r.eventStarting(ctx, c, event.Dtstart, func(e *eventRow) bool { return e.Event == was.Event }); err != nil {
				return nil, out, err
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type deleteIn struct {
		Calendar   string `json:"calendar"                jsonschema:"the calendar, by entity_id or name"`
		Event      string `json:"event"                   jsonschema:"the event, by its uid as calendar_get gives it"`
		Recurrence string `json:"recurrence_id,omitempty" jsonschema:"for one time of a repeating event, which time, as calendar_get gives it; the whole of it unless given"`
		AndLater   bool   `json:"and_later,omitempty"     jsonschema:"with recurrence_id, remove that time and every later one"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "calendar_event_delete",
		Description: "Remove an event from a calendar, as its dialog's Delete does: for a repeating event, one time of it, that time and the later ones, or the whole of it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, eventChanged, error) {
		c, err := r.calendarAsked(ctx, in.Calendar, calendarRemoves, "removed")
		if err != nil {
			return nil, eventChanged{}, err
		}
		was, err := r.eventAsked(ctx, c, in.Event, in.Recurrence)
		if err != nil {
			return nil, eventChanged{}, err
		}
		out := eventChanged{Event: was}

		done := &changes{dry: in.DryRun}
		what := fmt.Sprintf("the event %q", was.Summary)
		switch {
		case in.Recurrence != "" && in.AndLater:
			what = fmt.Sprintf("the time %s and every later time of the event %q", in.Recurrence, was.Summary)
		case in.Recurrence != "":
			what = fmt.Sprintf("the time %s of the event %q", in.Recurrence, was.Summary)
		}
		if done.did("removed %s from %s", what, c.Name) {
			fields := homeassistant.CalendarEventDeleteFields{EntityId: c.Calendar, Uid: was.Event}
			if in.Recurrence != "" {
				fields.RecurrenceId = client.NullableOf(in.Recurrence)
				if in.AndLater {
					fields.RecurrenceRange = "THISANDFUTURE"
				}
			}
			// one time of a repeating event removed cannot be put back, so it is not kept
			if in.Recurrence == "" {
				if err := r.keepEvent(ctx, c.Calendar, was, ""); err != nil {
					return nil, out, err
				}
			}
			if _, err := r.ha.CalendarEvent.Delete(ctx, fields); err != nil {
				return nil, out, fmt.Errorf("removing %s: %w", what, err)
			}
			out.Event = nil
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})
}
