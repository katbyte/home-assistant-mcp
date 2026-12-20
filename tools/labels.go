package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// labelColors are the colors of the app's theme a label may be, beside one written as #rrggbb.
var labelColors = []string{
	"primary", "accent", "disabled", "red", "pink", "purple", "deep-purple", "indigo", "blue", "light-blue", "cyan", "teal", "green", "light-green", "lime",
	"yellow", "amber", "orange", "deep-orange", "brown", "light-grey", "grey", "dark-grey", "blue-grey", "black", "white",
}

// hexColor is a color written as #rrggbb.
var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// colorFor refuses a color a label cannot be.
func colorFor(color string) error {
	if slices.Contains(labelColors, color) || hexColor.MatchString(color) {
		return nil
	}

	return fmt.Errorf("a label cannot be %q: give #rrggbb or one of %s", color, strings.Join(labelColors, ", "))
}

func labelID(l *homeassistant.Label) string    { return string(l.LabelId) }
func labelNamed(l *homeassistant.Label) string { return l.Name }

// labelOut is a label as the label tools answer it, with how much it is on.
type labelOut struct {
	LabelID     homeassistant.LabelID `json:"label_id"`
	Name        string                `json:"name"`
	Color       string                `json:"color,omitempty"`
	Icon        string                `json:"icon,omitempty"`
	Description string                `json:"description,omitempty"`
	Devices     int                   `json:"devices"               jsonschema:"how many devices it is on"`
	Entities    int                   `json:"entities"              jsonschema:"how many entities it is on, automations and scripts among them"`
	Areas       int                   `json:"areas"                 jsonschema:"how many areas it is on"`
}

func (h *home) labelOut(l *homeassistant.Label) labelOut {
	out := labelOut{LabelID: l.LabelId, Name: l.Name, Color: l.Color, Icon: l.Icon, Description: l.Description}
	for _, d := range h.devices {
		if slices.Contains(d.Labels, l.LabelId) {
			out.Devices++
		}
	}
	for _, e := range h.entities {
		if slices.Contains(e.Labels, l.LabelId) {
			out.Entities++
		}
	}
	for _, a := range h.areas {
		if slices.Contains(a.Labels, l.LabelId) {
			out.Areas++
		}
	}

	return out
}

// on says what a label is on, as "2 devices, 1 entity and 0 areas".
func (o labelOut) on() string {
	return many(o.Devices, "device", "devices") + ", " + many(o.Entities, "entity", "entities") + " and " + many(o.Areas, "area", "areas")
}

// labels is every label Home Assistant has.
func (r *registry) labels(ctx context.Context) ([]homeassistant.Label, error) {
	got, err := r.ha.ConfigLabelRegistry.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the labels: %w", err)
	}

	return got.Answer, nil
}

// cleared is a text field a label tool was given, as what is sent: none clears it, "" leaves it as it is.
func cleared(asked, now, what string, said *[]string) client.Nullable[string] {
	switch {
	case strings.EqualFold(asked, "none"):
		if now != "" {
			*said = append(*said, "took its "+what+" away")

			return client.Null[string]()
		}
	case asked != "" && asked != now:
		*said = append(*said, fmt.Sprintf("made its %s %q", what, asked))

		return client.NullableOf(asked)
	}

	return client.Nullable[string]{}
}

func registerLabelTools(r *registry) {
	type listOut struct {
		Labels []labelOut `json:"labels" jsonschema:"sorted by name"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "label_list",
		Description: "List the labels: each one's color, icon and description, and how many devices, entities and areas it is on. Sorted by name.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpregistry.PageIn) (*mcp.CallToolResult, listOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, listOut{}, err
		}
		labels, err := r.labels(ctx)
		if err != nil {
			return nil, listOut{}, err
		}

		rows := make([]labelOut, 0, len(labels))
		for i := range labels {
			rows = append(rows, h.labelOut(&labels[i]))
		}
		slices.SortFunc(rows, func(a, b labelOut) int {
			return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.LabelID, b.LabelID))
		})

		var out listOut
		out.Labels, out.PageOut = mcpregistry.Page(rows, in)

		return nil, out, nil
	})

	type createIn struct {
		Name        string `json:"name"`
		Color       string `json:"color,omitempty"       jsonschema:"#rrggbb, or a color of the app's theme: red, pink, purple, indigo, blue, cyan, teal, green, lime, yellow, amber, orange, brown, grey and more"`
		Icon        string `json:"icon,omitempty"        jsonschema:"an icon such as mdi:tag"`
		Description string `json:"description,omitempty"`
		dryRunIn
	}
	type createOut struct {
		Changed bool      `json:"changed"         jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string  `json:"changes"`
		Label   *labelOut `json:"label,omitempty" jsonschema:"the label as Home Assistant made it; absent with a dry run"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "label_create",
		Description: "Make a label, as Settings > Labels does: its name, color, icon and description. area_update puts it on an area; devices and entities are labelled from their own settings.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, createOut, error) {
		labels, err := r.labels(ctx)
		if err != nil {
			return nil, createOut{}, err
		}
		if err := nameTaken("label", labels, in.Name, labelID, labelNamed, ""); err != nil {
			return nil, createOut{}, err
		}

		fields := homeassistant.ConfigLabelRegistryCreateFields{Name: strings.TrimSpace(in.Name)}
		if in.Color != "" {
			if err := colorFor(in.Color); err != nil {
				return nil, createOut{}, err
			}
			fields.Color = client.NullableOf(in.Color)
		}
		if in.Icon != "" {
			fields.Icon = client.NullableOf(in.Icon)
		}
		if in.Description != "" {
			fields.Description = client.NullableOf(in.Description)
		}

		done := &changes{dry: in.DryRun}
		out := createOut{Changed: true}
		if done.did("made the label %s", fields.Name) {
			made, err := r.ha.ConfigLabelRegistry.Create(ctx, fields)
			if err != nil {
				return nil, out, fmt.Errorf("making the label %s: %w", fields.Name, err)
			}
			if made.Answer == nil {
				return nil, out, errors.New("no answer came of the label made")
			}
			r.madeListed(ctx, "label", string(made.Answer.LabelId), made.Answer.Name)
			out.Label = &labelOut{LabelID: made.Answer.LabelId, Name: made.Answer.Name, Color: made.Answer.Color, Icon: made.Answer.Icon, Description: made.Answer.Description}
		}
		out.Changes = done.list()

		return nil, out, nil
	})

	type updateIn struct {
		Label       string `json:"label"                 jsonschema:"the label to change, by name or label_id"`
		Name        string `json:"name,omitempty"        jsonschema:"a new name"`
		Color       string `json:"color,omitempty"       jsonschema:"#rrggbb, or a color of the app's theme such as red, blue or green; none for none"`
		Icon        string `json:"icon,omitempty"        jsonschema:"an icon such as mdi:tag; none for none"`
		Description string `json:"description,omitempty" jsonschema:"what it is for; none for none"`
		dryRunIn
	}
	type updateOut struct {
		Changed bool     `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
		Label   labelOut `json:"label"   jsonschema:"the label read back afterwards; with a dry run, as it is now"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "label_update",
		Description: "Change a label: rename it, or change its color, icon or description. What it is on keeps it. Answers the label read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		if in.Name == "" && in.Color == "" && in.Icon == "" && in.Description == "" {
			return nil, updateOut{}, errors.New("nothing was given to change")
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		labels, err := r.labels(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		l, err := pick("label", "label_list", labels, in.Label, labelID, labelNamed)
		if err != nil {
			return nil, updateOut{}, err
		}

		fields := homeassistant.ConfigLabelRegistryUpdateFields{LabelId: l.LabelId}
		var said []string
		if in.Name != "" && in.Name != l.Name {
			if err := nameTaken("label", labels, in.Name, labelID, labelNamed, string(l.LabelId)); err != nil {
				return nil, updateOut{}, err
			}
			fields.Name, said = in.Name, append(said, fmt.Sprintf("renamed it %q", in.Name))
		}
		if in.Color != "" && !strings.EqualFold(in.Color, "none") {
			if err := colorFor(in.Color); err != nil {
				return nil, updateOut{}, err
			}
		}
		fields.Color = cleared(in.Color, l.Color, "color", &said)
		fields.Icon = cleared(in.Icon, l.Icon, "icon", &said)
		fields.Description = cleared(in.Description, l.Description, "description", &said)

		done := &changes{dry: in.DryRun}
		out := updateOut{Label: h.labelOut(l)}
		if len(said) > 0 && done.didTo(l.Name, said) {
			if err := r.keepListed(ctx, "label", string(l.LabelId), l.Name); err != nil {
				return nil, out, err
			}
			got, err := r.ha.ConfigLabelRegistry.Update(ctx, fields)
			if err != nil {
				return nil, out, fmt.Errorf("changing the label %s: %w", l.Name, err)
			}
			if got.Answer != nil {
				out.Label = h.labelOut(got.Answer)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type deleteIn struct {
		Labels []string `json:"labels" jsonschema:"the labels to remove, by name or label_id"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "label_delete",
		Description: "Remove labels, and take them off everything they are on: devices, entities, areas, automations and scripts.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		labels, err := r.labels(ctx)
		if err != nil {
			return nil, out, err
		}
		gone, err := picks("label", "label_list", labels, in.Labels, labelID, labelNamed)
		if err != nil {
			return nil, out, err
		}

		done := &changes{dry: in.DryRun}
		for _, l := range gone {
			if !done.did("removed the label %s, which was on %s", l.Name, h.labelOut(l).on()) {
				continue
			}
			if err := r.keepListed(ctx, "label", string(l.LabelId), l.Name); err != nil {
				return nil, out, err
			}
			if _, err := r.ha.ConfigLabelRegistry.Delete(ctx, homeassistant.ConfigLabelRegistryDeleteFields{LabelId: l.LabelId}); err != nil {
				return nil, out, fmt.Errorf("removing the label %s: %w", l.Name, err)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}
