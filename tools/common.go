package tools

import (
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
	"Times are RFC 3339 in UTC. An entity's state is text as Home Assistant holds it: unavailable is a device that cannot be reached, unknown one that has not reported yet.",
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

// stamp is a moment as an answer gives one: RFC 3339 in UTC to the second, or "" for none.
func stamp(at time.Time) string {
	if at.IsZero() || at.Unix() <= 0 {
		return ""
	}

	return at.UTC().Format(time.RFC3339)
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

// when is a date as a tool says it: to the second, in UTC, and "" for none.
func when(t homeassistant.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format(time.RFC3339)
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
