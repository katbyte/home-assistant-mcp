package tools

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// dryRunIn is what every tool that changes something takes beside what it changes: a dry run, which changes nothing and says what would be.
type dryRunIn struct {
	DryRun bool `json:"dry_run,omitempty" jsonschema:"change nothing, and answer with what would be"`
}

// changes is what one call changed, or would have, said a line at a time.
type changes struct {
	dry  bool
	said []string
}

// did records one change, and reports whether it is to be made: with a dry run it is said and not made.
func (c *changes) did(format string, args ...any) bool {
	text := fmt.Sprintf(format, args...)
	if c.dry {
		// "ran" and "took" are the words said first here that "would have" takes another form of
		for past, after := range map[string]string{"ran ": "run ", "took ": "taken "} {
			if rest, found := strings.CutPrefix(text, past); found {
				text = after + rest
			}
		}
		text = "would have " + text
	}
	c.said = append(c.said, text)

	return !c.dry
}

// list is what was said, [] for nothing.
func (c *changes) list() []string {
	if c.said == nil {
		return []string{}
	}

	return c.said
}

// partsChanged names the top-level parts of a record that differ between two versions of it, in order: alias, triggers, actions.
func partsChanged(before, after map[string]any) []string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(union(before, after))) {
		if !reflect.DeepEqual(normal(before[name]), normal(after[name])) {
			parts = append(parts, name)
		}
	}

	return parts
}

// union is every key either record has.
func union(a, b map[string]any) map[string]any {
	out := maps.Clone(a)
	if out == nil {
		out = map[string]any{}
	}
	maps.Copy(out, b)

	return out
}

// normal is a value as JSON would carry it, so that a 1 sent and a 1.0 read back are the same.
func normal(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if json.Unmarshal(raw, &out) != nil {
		return v
	}

	return out
}

// joined is a list said in words: a, b and c.
func joined(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	default:
		return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
	}
}
