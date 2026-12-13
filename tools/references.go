package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// What automations, scripts, scenes and dashboards name that Home Assistant does not have: an entity renamed or removed since, which the
// part naming it no longer reaches.

// entityDomains are the domains Home Assistant's entities come in, to know an entity_id from other text with a dot in it, beside the domains
// of the entities there are.
var entityDomains = []string{
	"ai_task", "alarm_control_panel", "assist_satellite", "automation", "binary_sensor", "button", "calendar", "camera", "climate", "conversation", "counter",
	"cover", "date", "datetime", "device_tracker", "event", "fan", "group", "humidifier", "image", "input_boolean", "input_button", "input_datetime",
	"input_number", "input_select", "input_text", "lawn_mower", "light", "lock", "media_player", "notify", "number", "person", "remote", "scene",
	"schedule", "script", "select", "sensor", "siren", "stt", "sun", "switch", "text", "time", "timer", "todo", "tts", "update", "vacuum", "valve",
	"wake_word", "water_heater", "weather", "zone",
}

// actionKeys are the keys whose value is an action to run, such as light.turn_on, and not an entity.
var actionKeys = []string{"action", "service", "perform_action"}

// mentions finds the entity_ids in text: a domain, a dot and a name, with nothing of a longer word before it. One after a slash is part of
// a path or an address, and one after a dot is a template's way to an attribute unless it follows states.
type mentions struct {
	pattern *regexp.Regexp
}

func newMentions(h *home) *mentions {
	domains := map[string]bool{}
	for _, d := range entityDomains {
		domains[d] = true
	}
	for _, id := range h.entityIDs() {
		domains[domainOf(id)] = true
	}

	return &mentions{pattern: regexp.MustCompile(`(?:^|[^A-Za-z0-9_])((?:` + strings.Join(slices.Sorted(maps.Keys(domains)), "|") + `)\.[a-z0-9_]+)`)}
}

// in is the entity_ids a text names.
func (n *mentions) in(text string) []string {
	all := n.pattern.FindAllStringSubmatchIndex(text, -1)
	out := make([]string, 0, len(all))
	for _, found := range all {
		start, end := found[2], found[3]
		if start > 0 {
			switch before := text[:start]; before[len(before)-1] {
			case '/':
				continue
			case '.':
				if !strings.HasSuffix(before, "states.") {
					continue
				}
			}
		}
		out = append(out, text[start:end])
	}

	return out
}

// within is the entity_ids a configuration read from JSON names, in its keys, values and templates, leaving out the actions it runs.
func (n *mentions) within(v any) []string {
	var out []string
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch v := v.(type) {
		case string:
			if !slices.Contains(actionKeys, key) {
				out = append(out, n.in(v)...)
			}
		case []any:
			for _, item := range v {
				walk(key, item)
			}
		case map[string]any:
			for k, item := range v {
				out = append(out, n.in(k)...)
				walk(k, item)
			}
		}
	}
	walk("", v)
	slices.Sort(out)

	return slices.Compact(out)
}

// missing is the entity_ids named that Home Assistant has neither a state nor a record of.
func (h *home) missing(named []string) []string {
	var out []string
	for _, id := range named {
		if h.state[homeassistant.EntityID(id)] == nil && h.registered[homeassistant.EntityID(id)] == nil {
			out = append(out, id)
		}
	}

	return out
}

func auditReferences(ctx context.Context, r *registry, h *home, _ auditOptions) (*findings, error) {
	f, names := &findings{}, newMentions(h)
	report := func(kind, id, name, area string, gone []string) {
		if len(gone) == 0 {
			return
		}
		f.add(warning, "entity_missing", kind, id, name, area, fmt.Sprintf("the %s %q names %s, which Home Assistant does not have, so the part that names %s does nothing: it was renamed or removed, and entity_list finds what %s now", kind, name, strings.Join(gone, ", "), them(len(gone)), whatIs(len(gone))))
	}

	for _, id := range h.entityIDs() {
		s := h.state[id]
		if s == nil {
			continue
		}
		row := h.entityRow(id)

		switch domainOf(id) {
		case "automation":
			got, err := r.ha.Automation.Config(ctx, homeassistant.AutomationConfigFields{EntityId: id})
			// one that did not load has nothing to read, and audit_automations says so
			if err != nil || got.Answer == nil {
				continue
			}
			f.checked++
			report("automation", string(id), row.Name, row.Area, h.missing(names.within(got.Answer.Config)))
		case "script":
			got, err := r.ha.Script.Config(ctx, homeassistant.ScriptConfigFields{EntityId: id})
			if err != nil || got.Answer == nil {
				continue
			}
			f.checked++
			report("script", string(id), row.Name, row.Area, h.missing(names.within(got.Answer.Config)))
		case "scene":
			// a scene says the entities it sets, wherever it is written
			f.checked++
			report("scene", string(id), row.Name, row.Area, h.missing(names.within(s.Attributes["entity_id"])))
		}
	}

	boards, err := r.boards(ctx)
	// a Home Assistant that does not know the command shows no dashboards
	if refused := new(client.CallError); errors.As(err, &refused) && refused.ErrName == "unknown_command" {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	for i := range boards {
		config, saved, err := r.boardConfig(ctx, &boards[i])
		if err != nil {
			return nil, err
		}
		// the Overview with nothing saved shows every entity there is
		if !saved {
			continue
		}
		f.checked++
		report("dashboard", boards[i].UrlPath, cmp.Or(boards[i].Title, boards[i].UrlPath), "", h.missing(names.within(config)))
	}

	return f, nil
}

// them is the word for what names a number of entities.
func them(n int) string {
	if n == 1 {
		return "it"
	}

	return "them"
}

// whatIs is a number of things and their verb, as what something now is.
func whatIs(n int) string {
	if n == 1 {
		return "it is"
	}

	return "they are"
}
