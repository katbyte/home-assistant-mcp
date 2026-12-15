package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
)

// Instructions are what a client is told on connecting, after what go-kt says of every server: the rules that hold between these tools,
// said once so that no tool's description has to.
var Instructions = []string{
	"Every list takes limit (100 unless given, 1000 at most) and offset, and answers total, offset and, while there is another page, the next_offset to pass back as offset.",
	"An entity is named by its entity_id (light.kitchen), a device by its id or its exact name, an area by its area_id or its exact name, and an integration by its domain (zha, mqtt).",
	"Times are RFC 3339 with their offset, in the home's time zone unless the server is set to another; a time given with no offset is taken to be in that zone. An entity's state is text as Home Assistant holds it: unavailable is a device that cannot be reached, unknown one that has not reported yet.",
}

const (
	// defaultLimit is a page of a list asked for with no limit.
	defaultLimit = 100
	// maxLimit caps a page: a limit of a million is one call reading a whole home into a client's context.
	maxLimit = 1000
)

// pageIn is how every list is paged: the same limit and offset whatever is listed.
type pageIn struct {
	Limit  int `json:"limit,omitempty"  jsonschema:"rows to return, default 100, at most 1000"`
	Offset int `json:"offset,omitempty" jsonschema:"rows to skip: a previous page's next_offset"`
}

// pageOut is what every list answers beside its rows: how many there are in all, where this page starts, and where the next one does.
type pageOut struct {
	Total      int `json:"total"                 jsonschema:"rows there are in all, of which this page is a slice"`
	Offset     int `json:"offset"                jsonschema:"where this page starts"`
	NextOffset int `json:"next_offset,omitempty" jsonschema:"pass back as offset for the next page; absent on the last"`
}

// pageRows is one page of a list held whole: at most limit rows from offset, and where they sit in the whole.
func pageRows[T any](all []T, in pageIn) ([]T, pageOut) {
	limit := in.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	limit, offset := min(limit, maxLimit), max(in.Offset, 0)

	from := min(offset, len(all))
	rows := all[from:min(from+limit, len(all))]

	out := pageOut{Total: len(all), Offset: offset}
	if len(rows) > 0 && offset+len(rows) < len(all) {
		out.NextOffset = offset + len(rows)
	}

	return rows, out
}

// clock tells the times an answer gives, all in one zone, and reads the times given to a tool with no offset in it. home is the home's own
// zone, which Home Assistant writes some times in without saying so.
type clock struct {
	zone, home *time.Location
}

// clock is what a call's answer tells its times by: the zone the options name, else the home's own, read from Home Assistant once. While it
// cannot be read, the home is taken to be in UTC.
func (r *registry) clock(ctx context.Context) clock {
	home := r.homeZone(ctx)
	if r.zone != nil {
		return clock{zone: r.zone, home: home}
	}

	return clock{zone: home, home: home}
}

// homeZone is the home's own time zone, read from Home Assistant the first time it is wanted and kept; UTC, and asked again next time, while
// it cannot be read.
func (r *registry) homeZone(ctx context.Context) *time.Location {
	r.homesZoneLock.Lock()
	defer r.homesZoneLock.Unlock()

	if r.homesZone != nil {
		return r.homesZone
	}
	if r.ha == nil {
		return time.UTC
	}

	config, err := r.ha.Core.GetConfig(ctx)
	if err != nil || config.Answer == nil || config.Answer.TimeZone == "" {
		return time.UTC
	}
	zone, err := time.LoadLocation(config.Answer.TimeZone)
	if err != nil {
		return time.UTC
	}
	r.homesZone = zone

	return zone
}

// stamp is a moment as an answer gives one: RFC 3339 to the second in the clock's zone, or "" for none.
func (c clock) stamp(at time.Time) string {
	if at.IsZero() || at.Unix() <= 0 {
		return ""
	}

	return at.In(c.zoneOr()).Format(time.RFC3339)
}

// zoneOr is the clock's zone, or UTC for a clock never set.
func (c clock) zoneOr() *time.Location {
	if c.zone == nil {
		return time.UTC
	}

	return c.zone
}

// homeOr is the home's zone, or UTC for a clock never set.
func (c clock) homeOr() *time.Location {
	if c.home == nil {
		return time.UTC
	}

	return c.home
}

// told is a time Home Assistant sent as text, as an answer gives one: one with an offset moved into the clock's zone, one without taken to be
// in the home's, as Home Assistant writes them. Text that is no time is given back as it is, and nothing as "".
func (c clock) told(sent string) string {
	if sent == "" {
		return ""
	}
	if at, err := time.Parse(time.RFC3339Nano, sent); err == nil {
		return c.stamp(at)
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999"} {
		if at, err := time.ParseInLocation(layout, sent, c.homeOr()); err == nil {
			return c.stamp(at)
		}
	}

	return sent
}

// read is a time given to a tool: RFC 3339, or a date and time with no offset, which is taken to be in the clock's zone.
func (c clock) read(given string) (time.Time, error) {
	if at, err := time.Parse(time.RFC3339Nano, given); err == nil {
		return at, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if at, err := time.ParseInLocation(layout, given, c.zoneOr()); err == nil {
			return at, nil
		}
	}

	return time.Time{}, fmt.Errorf("%q is not a time like 2026-12-11T08:00:00, with an offset such as -07:00 or without", given)
}

// text is a value Home Assistant sends as text or as nothing, as text: "" for nothing.
func text(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

// when is a date Home Assistant sent as a tool says it: to the second, in the clock's zone, and "" for none.
func (c clock) when(t homeassistant.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.In(c.zoneOr()).Format(time.RFC3339)
}

// has reports whether any of the texts holds the words asked for, whatever their case. Nothing asked for is held by everything.
func has(query string, texts ...string) bool {
	if query == "" {
		return true
	}

	query = strings.ToLower(query)
	for _, t := range texts {
		if strings.Contains(strings.ToLower(t), query) {
			return true
		}
	}

	return false
}

// same reports whether what was asked for is this value, whatever its case. Nothing asked for is anything.
func same(asked, value string) bool {
	return asked == "" || strings.EqualFold(asked, value)
}

// domainOf is the kind of thing an entity is, the part of its id before the dot: light for light.kitchen.
func domainOf(entity homeassistant.EntityID) string {
	domain, _, _ := strings.Cut(string(entity), ".")

	return domain
}

// sent is a time given to a tool as Home Assistant is sent it. One with no offset is in the clock's zone and Home Assistant takes it to be in the
// home's, so where the two differ it is sent with its offset. A date, or anything that is no time, is sent as given.
func (c clock) sent(given string) string {
	if c.zoneOr().String() == c.homeOr().String() {
		return given
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if at, err := time.ParseInLocation(layout, given, c.zoneOr()); err == nil {
			return at.Format(time.RFC3339)
		}
	}

	return given
}

// toldAll is data Home Assistant sent, such as an entity's attributes, with every time in it told as an answer gives one. Only what is read
// goes through it, never settings that could be saved back.
func (c clock) toldAll(v any) any {
	switch v := v.(type) {
	case string:
		return c.told(v)
	case map[string]any:
		return c.toldEach(v)
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = c.toldAll(x)
		}

		return out
	}

	return v
}

// toldEach is toldAll of a record, which stays one.
func (c clock) toldEach(record map[string]any) map[string]any {
	if record == nil {
		return nil
	}

	out := make(map[string]any, len(record))
	for k, v := range record {
		out[k] = c.toldAll(v)
	}

	return out
}
