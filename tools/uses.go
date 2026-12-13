package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// usesOut is what names one entity, so that renaming or removing it can be weighed first.
type usesOut struct {
	EntityID    string   `json:"entity_id"`
	Automations []string `json:"automations,omitempty" jsonschema:"the automations that name it, by entity_id"`
	Scripts     []string `json:"scripts,omitempty"     jsonschema:"the scripts that name it, by entity_id"`
	Scenes      []string `json:"scenes,omitempty"      jsonschema:"the scenes that name it, by entity_id"`
	Dashboards  []string `json:"dashboards,omitempty"  jsonschema:"the dashboards with a card or a view that names it, by url"`
	Energy      bool     `json:"energy,omitempty"      jsonschema:"the energy dashboard's settings name it"`
}

// used reports whether anything names it.
func (u *usesOut) used() bool {
	return len(u.Automations)+len(u.Scripts)+len(u.Scenes)+len(u.Dashboards) > 0 || u.Energy
}

// names is a test of whether some JSON names an entity: its entity_id with nothing of a longer one either side, as a card, a target or a
// template writes it.
func names(id homeassistant.EntityID) *regexp.Regexp {
	return regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(string(id)) + `($|[^A-Za-z0-9_])`)
}

// savedText is each saved dashboard as JSON, by url, and the energy dashboard's settings, read once to look through for many entities.
type savedText struct {
	boards map[string][]byte
	energy []byte
}

// saved reads every dashboard saved and the energy dashboard's settings.
func (r *registry) saved(ctx context.Context) (*savedText, error) {
	out := &savedText{boards: map[string][]byte{}}

	all, err := r.boards(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		config, saved, readErr := r.boardConfig(ctx, &all[i])
		if readErr != nil {
			return nil, readErr
		}
		if !saved {
			continue
		}
		if out.boards[all[i].UrlPath], err = json.Marshal(config); err != nil {
			return nil, err
		}
	}

	energy, err := r.energy(ctx)
	if err != nil {
		return nil, err
	}
	if out.energy, err = json.Marshal(energy.settings); err != nil {
		return nil, err
	}

	return out, nil
}

// usesOf is what names one entity: what Home Assistant's search finds, which knows automations, scripts and scenes wherever they are written,
// and the dashboards and energy settings looked through.
func (r *registry) usesOf(ctx context.Context, id homeassistant.EntityID, saved *savedText) (usesOut, error) {
	out := usesOut{EntityID: string(id)}

	related, err := r.ha.Search.Related(ctx, homeassistant.SearchRelatedFields{ItemType: "entity", ItemId: string(id)})
	if err != nil {
		return out, fmt.Errorf("finding what names %s: %w", id, err)
	}
	if a := related.Answer; a != nil {
		out.Automations, out.Scripts, out.Scenes = idTexts(a.Automation), idTexts(a.Script), idTexts(a.Scene)
	}

	test := names(id)
	for _, url := range slices.Sorted(maps.Keys(saved.boards)) {
		if test.Match(saved.boards[url]) {
			out.Dashboards = append(out.Dashboards, url)
		}
	}
	out.Energy = test.Match(saved.energy)

	return out, nil
}

// idTexts is entity_ids as text, in order, leaving out none.
func idTexts(ids []homeassistant.EntityID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, string(id))
	}
	slices.Sort(out)

	return slices.Compact(out)
}

func registerUseTools(r *registry) {
	type usesIn struct {
		Entities []string `json:"entities,omitempty" jsonschema:"entities to look for, by entity_id"`
		Devices  []string `json:"devices,omitempty"  jsonschema:"devices whose entities to look for, every one of them, by id or exact name, with the area in front of a name two share"`
	}
	type usesAnswer struct {
		Used   []usesOut `json:"used"   jsonschema:"each entity something names, with what does"`
		Unused []string  `json:"unused" jsonschema:"the entities asked for that nothing names"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "entity_used_by",
		Description: "Find what names entities before renaming or removing them: the automations, scripts and scenes Home Assistant's search finds, the dashboards with a card or view that names them, and the energy dashboard's settings. Renaming an entity_id changes none of these unless entity_update is given update_uses, so each would name one that is not there. Templates in helpers and groups are not looked through.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in usesIn) (*mcp.CallToolResult, usesAnswer, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, usesAnswer{}, err
		}

		var ids []homeassistant.EntityID
		if len(in.Entities) > 0 {
			entities, askErr := h.entitiesAsked(in.Entities)
			if askErr != nil {
				return nil, usesAnswer{}, askErr
			}
			for _, e := range entities {
				ids = append(ids, e.EntityId)
			}
		}
		if len(in.Devices) > 0 {
			devices, askErr := h.devicesAsked(in.Devices)
			if askErr != nil {
				return nil, usesAnswer{}, askErr
			}
			for _, e := range h.entities {
				if slices.ContainsFunc(devices, func(d *homeassistant.Device) bool { return d.Id == e.DeviceId }) && !slices.Contains(ids, e.EntityId) {
					ids = append(ids, e.EntityId)
				}
			}
		}
		if len(ids) == 0 {
			return nil, usesAnswer{}, errors.New("name the entities, by entity_id, or the devices whose entities to look for")
		}

		saved, err := r.saved(ctx)
		if err != nil {
			return nil, usesAnswer{}, err
		}

		out := usesAnswer{Used: []usesOut{}, Unused: []string{}}
		for _, id := range ids {
			uses, err := r.usesOf(ctx, id, saved)
			if err != nil {
				return nil, out, err
			}
			if uses.used() {
				out.Used = append(out.Used, uses)
			} else {
				out.Unused = append(out.Unused, string(id))
			}
		}

		return nil, out, nil
	})
}

// renaming is a rewrite of JSON that names each old entity_id by its new one, in one pass, so that one renamed to another's old entity_id is
// not renamed twice.
func renaming(renamed map[homeassistant.EntityID]homeassistant.EntityID) func([]byte) []byte {
	olds := make([]string, 0, len(renamed))
	for _, old := range slices.Sorted(maps.Keys(renamed)) {
		olds = append(olds, regexp.QuoteMeta(string(old)))
	}
	pattern := regexp.MustCompile(`[^A-Za-z0-9_](` + strings.Join(olds, "|") + `)[^A-Za-z0-9_]`)

	return func(in []byte) []byte {
		// a space either side stands for the start and the end, and the search goes on from the end of each entity_id, not the character
		// after it, which may be where the next one starts
		text := slices.Concat([]byte(" "), in, []byte(" "))
		var out []byte
		at := 0
		for from := 0; ; {
			found := pattern.FindSubmatchIndex(text[from:])
			if found == nil {
				break
			}
			start, end := from+found[2], from+found[3]
			out = append(append(out, text[at:start]...), renamed[homeassistant.EntityID(text[start:end])]...)
			at, from = end, end
		}
		out = append(out, text[at:]...)

		return out[1 : len(out)-1]
	}
}

// useChange is one thing that names an entity being renamed, to be changed to name the new entity_id: a thing of an undo kind, by its id
// there.
type useChange struct {
	kind, id, name, said string
}

// usesToRename is what names the entities being renamed and can be changed with them, and what names them and cannot, said in a sentence
// each.
func (r *registry) usesToRename(ctx context.Context, renamed map[homeassistant.EntityID]homeassistant.EntityID) (changes []useChange, left []string, err error) {
	saved, err := r.saved(ctx)
	if err != nil {
		return nil, nil, err
	}
	boards, err := r.boards(ctx)
	if err != nil {
		return nil, nil, err
	}

	seen := map[string]bool{}
	for _, old := range slices.Sorted(maps.Keys(renamed)) {
		uses, err := r.usesOf(ctx, old, saved)
		if err != nil {
			return nil, nil, err
		}

		for _, kind := range []*savedKind{automations, scripts, scenes} {
			for _, entity := range map[*savedKind][]string{automations: uses.Automations, scripts: uses.Scripts, scenes: uses.Scenes}[kind] {
				if seen[entity] {
					continue
				}
				seen[entity] = true

				s, err := r.findSaved(ctx, kind, entity)
				if err != nil {
					return nil, nil, err
				}
				if _, isEditable, err := r.configOf(ctx, s); err != nil {
					return nil, nil, err
				} else if !isEditable {
					left = append(left, entity+" is written in a YAML file, so only that file can change it")

					continue
				}
				changes = append(changes, useChange{kind: kind.domain, id: s.key, name: entity, said: "changed " + entity + " to name the new entity_ids"})
			}
		}

		for _, url := range uses.Dashboards {
			if seen["dashboard."+url] {
				continue
			}
			seen["dashboard."+url] = true

			i := slices.IndexFunc(boards, func(b board) bool { return b.UrlPath == url })
			if i >= 0 && boards[i].writable() != nil {
				left = append(left, boards[i].writable().Error())

				continue
			}
			changes = append(changes, useChange{kind: "dashboard", id: url, name: "dashboard." + url, said: "changed the dashboard " + url + " to name the new entity_ids"})
		}

		if uses.Energy && !seen["energy"] {
			seen["energy"] = true
			changes = append(changes, useChange{kind: "energy", id: "prefs", name: "energy", said: "changed the energy dashboard's settings to name the new entity_ids"})
		}
	}

	return changes, left, nil
}

// rewrite changes a thing of an undo kind by a rewrite of it as JSON, kept first so that the change can be undone.
func (r *registry) rewrite(ctx context.Context, u useChange, change func([]byte) []byte) error {
	kind := undoKinds[u.kind]
	now, err := kind.read(ctx, r, u.id)
	if err != nil {
		return fmt.Errorf("reading %s: %w", u.name, err)
	}
	if now == nil {
		return nil
	}

	changed := json.RawMessage(change(now))
	if bytes.Equal(changed, now) {
		return nil
	}
	if err := r.keep(ctx, u.kind, u.id, u.name); err != nil {
		return err
	}
	if err := kind.put(ctx, r, u.id, changed, now); err != nil {
		return fmt.Errorf("changing %s to name the new entity_ids: %w", u.name, err)
	}

	return nil
}
