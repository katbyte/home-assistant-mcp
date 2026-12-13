package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The categories the pages of automations, scripts, scenes and helpers sort their things into: each page has its own, and each thing is in
// at most one of its page's.

// categoryScope is a page whose things are put in categories: what Home Assistant calls it, and what one of its things and more are called.
type categoryScope struct{ scope, one, many string }

var categoryScopes = []categoryScope{{"automation", "automation", "automations"}, {"script", "script", "scripts"}, {"scene", "scene", "scenes"}, {"helpers", "helper", "helpers"}}

// category is one category, with the page it is on.
type category struct {
	homeassistant.Category
	scope string
}

func categoryID(c *category) string    { return c.CategoryId }
func categoryNamed(c *category) string { return c.Name }

// categoryOut is a category as the category tools answer it, with what is in it.
type categoryOut struct {
	CategoryID string   `json:"category_id"`
	Scope      string   `json:"scope"          jsonschema:"what it sorts: automation, script, scene or helpers"`
	Name       string   `json:"name"`
	Icon       string   `json:"icon,omitempty"`
	Entities   []string `json:"entities"       jsonschema:"what is in it, by entity_id"`
}

// scopesAsked are the pages asked for: every one when none is.
func scopesAsked(asked string) ([]categoryScope, error) {
	if asked == "" {
		return categoryScopes, nil
	}
	if i := slices.IndexFunc(categoryScopes, func(s categoryScope) bool { return s.scope == asked }); i >= 0 {
		return categoryScopes[i : i+1], nil
	}

	return nil, fmt.Errorf("categories are for automation, script, scene or helpers, not %s", asked)
}

// categories is every category of the pages asked for, page by page, each by name.
func (r *registry) categories(ctx context.Context, scope string) ([]category, error) {
	scopes, err := scopesAsked(scope)
	if err != nil {
		return nil, err
	}

	var out []category
	for _, s := range scopes {
		got, err := r.ha.ConfigCategoryRegistry.List(ctx, homeassistant.ConfigCategoryRegistryListFields{Scope: s.scope})
		if err != nil {
			return nil, fmt.Errorf("reading the categories of %s: %w", s.many, err)
		}

		listed := make([]category, 0, len(got.Answer))
		for _, c := range got.Answer {
			listed = append(listed, category{Category: c, scope: s.scope})
		}
		slices.SortFunc(listed, func(a, b category) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
		out = append(out, listed...)
	}

	return out, nil
}

// helperIntegrations are the integrations whose entities are helpers, as Settings > Devices & services > Helpers lists them: the toggles,
// counters and others made there, and integrations such as template and group.
func (r *registry) helperIntegrations(ctx context.Context) (map[string]bool, error) {
	got, err := r.ha.Manifest.List(ctx, homeassistant.ManifestListFields{})
	if err != nil {
		return nil, fmt.Errorf("reading which integrations are helpers: %w", err)
	}

	out := map[string]bool{}
	for i := range got.Answer {
		if m := &got.Answer[i]; m.IntegrationType == "helper" {
			out[m.Domain] = true
		}
	}
	for _, k := range r.helperKinds() {
		out[k.domain] = true
	}

	return out, nil
}

// scopeOf is the page an entity is sorted on, "" when it is on none.
func scopeOf(e *homeassistant.ConfigEntityRegistryListResultItem, helpers map[string]bool) string {
	switch domain := domainOf(e.EntityId); {
	case domain == "automation" || domain == "script" || domain == "scene":
		return domain
	case helpers[e.Platform]:
		return "helpers"
	}

	return ""
}

// in is the entity_ids in a category.
func (h *home) in(c *category) []string {
	out := []string{}
	for _, e := range h.entities {
		if text(e.Categories[c.scope]) == c.CategoryId {
			out = append(out, string(e.EntityId))
		}
	}
	slices.Sort(out)

	return out
}

func (h *home) categoryOut(c *category) categoryOut {
	return categoryOut{CategoryID: c.CategoryId, Scope: c.scope, Name: c.Name, Icon: c.Icon, Entities: h.in(c)}
}

// scopeNamed is the page Home Assistant calls scope.
func scopeNamed(scope string) categoryScope {
	return categoryScopes[slices.IndexFunc(categoryScopes, func(s categoryScope) bool { return s.scope == scope })]
}

// filed is the page an entity is sorted on and the category asked for it there, nil for none.
type filed struct {
	scope    string
	category *category
}

// filing is the category each entity is to be put in, on its own page, for entity_update: nothing when no category is asked for.
func (r *registry) filing(ctx context.Context, asked string, entities []*homeassistant.ConfigEntityRegistryListResultItem) (map[homeassistant.EntityID]filed, error) {
	out := map[homeassistant.EntityID]filed{}
	if asked == "" {
		return out, nil
	}
	helpers, err := r.helperIntegrations(ctx)
	if err != nil {
		return nil, err
	}
	cats, err := r.categories(ctx, "")
	if err != nil {
		return nil, err
	}

	for _, e := range entities {
		scope := scopeOf(e, helpers)
		if scope == "" {
			return nil, fmt.Errorf("%s is not an automation, script, scene or helper, which are what categories sort", e.EntityId)
		}

		f := filed{scope: scope}
		if !strings.EqualFold(asked, "none") {
			if f.category, err = pick("category", "category_list", slices.DeleteFunc(slices.Clone(cats), func(c category) bool { return c.scope != scope }), asked, categoryID, categoryNamed); err != nil {
				return nil, err
			}
		}
		out[e.EntityId] = f
	}

	return out, nil
}

func auditCategories(ctx context.Context, r *registry, h *home, _ auditOptions) (*findings, error) {
	cats, err := r.categories(ctx, "")
	if err != nil {
		return nil, err
	}
	helpers, err := r.helperIntegrations(ctx)
	if err != nil {
		return nil, err
	}

	f := &findings{checked: len(cats)}
	for i := range cats {
		if c := &cats[i]; len(h.in(c)) == 0 {
			f.add(notice, "empty", "category", c.CategoryId, c.Name, "", fmt.Sprintf("the category %s of %s has nothing in it", c.Name, scopeNamed(c.scope).many))
		}
	}

	// a page with categories set up and things in none of them is one finding with a count
	for _, s := range categoryScopes {
		set := 0
		for _, c := range cats {
			if c.scope == s.scope {
				set++
			}
		}
		if set == 0 {
			continue
		}

		total, none := 0, 0
		for _, e := range h.entities {
			if scopeOf(&e, helpers) != s.scope {
				continue
			}
			total++
			if text(e.Categories[s.scope]) == "" {
				none++
			}
		}
		if none > 0 {
			f.group(auditFinding{Severity: notice, Check: "in_no_category", Kind: "category", ID: s.scope, Name: s.many, Detail: fmt.Sprintf("%s are in no category, %d of %d, while %s set up for them", s.many, none, total, manyCategories(set))}, none, "")
		}
	}

	return f, nil
}

// manyCategories says how many categories there are, as "1 category is" or "3 categories are".
func manyCategories(n int) string {
	if n == 1 {
		return "1 category is"
	}

	return fmt.Sprintf("%d categories are", n)
}

func registerCategoryTools(r *registry) {
	type listIn struct {
		Scope string `json:"scope,omitempty" jsonschema:"automation, script, scene or helpers; every one unless given"`
		Query string `json:"query,omitempty" jsonschema:"only categories whose name has this"`
	}
	type listOut struct {
		Categories []categoryOut `json:"categories" jsonschema:"automation's first, then script's, scene's and helpers', each by name"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "category_list",
		Description: "List the categories the pages of automations, scripts, scenes and helpers sort their things into, each page its own, with what is in each.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, listOut{}, err
		}
		cats, err := r.categories(ctx, in.Scope)
		if err != nil {
			return nil, listOut{}, err
		}

		out := listOut{Categories: []categoryOut{}}
		for i := range cats {
			if has(in.Query, cats[i].Name) {
				out.Categories = append(out.Categories, h.categoryOut(&cats[i]))
			}
		}

		return nil, out, nil
	})

	type createIn struct {
		Scope string `json:"scope"          jsonschema:"what it sorts: automation, script, scene or helpers"`
		Name  string `json:"name"`
		Icon  string `json:"icon,omitempty" jsonschema:"an icon such as mdi:lightbulb"`
		dryRunIn
	}
	type createOut struct {
		Changed  bool         `json:"changed"            jsonschema:"something was changed; with a dry run, something would be"`
		Changes  []string     `json:"changes"`
		Category *categoryOut `json:"category,omitempty" jsonschema:"the category as Home Assistant made it; absent with a dry run"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "category_create",
		Description: "Make a category for automations, scripts, scenes or helpers, as the category picker on their page does: its name and icon.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, createOut, error) {
		if in.Scope == "" {
			return nil, createOut{}, errors.New("say what it sorts: automation, script, scene or helpers")
		}
		cats, err := r.categories(ctx, in.Scope)
		if err != nil {
			return nil, createOut{}, err
		}
		if err := nameTaken("category", cats, in.Name, categoryID, categoryNamed, ""); err != nil {
			return nil, createOut{}, err
		}

		fields := homeassistant.ConfigCategoryRegistryCreateFields{Scope: in.Scope, Name: strings.TrimSpace(in.Name)}
		if in.Icon != "" {
			fields.Icon = client.NullableOf(in.Icon)
		}

		done := &changes{dry: in.DryRun}
		out := createOut{Changed: true}
		if done.did("made the category %s for %s", fields.Name, scopeNamed(in.Scope).many) {
			made, err := r.ha.ConfigCategoryRegistry.Create(ctx, fields)
			if err != nil {
				return nil, out, fmt.Errorf("making the category %s: %w", fields.Name, err)
			}
			if made.Answer == nil {
				return nil, out, errors.New("no answer came of the category made")
			}
			r.madeListed(ctx, "category", in.Scope+"/"+made.Answer.CategoryId, made.Answer.Name)
			out.Category = &categoryOut{CategoryID: made.Answer.CategoryId, Scope: in.Scope, Name: made.Answer.Name, Icon: made.Answer.Icon, Entities: []string{}}
		}
		out.Changes = done.list()

		return nil, out, nil
	})

	type updateIn struct {
		Category string `json:"category"        jsonschema:"the category to change, by name or category_id"`
		Scope    string `json:"scope,omitempty" jsonschema:"automation, script, scene or helpers, for a name more than one page has"`
		Name     string `json:"name,omitempty"  jsonschema:"a new name"`
		Icon     string `json:"icon,omitempty"  jsonschema:"an icon such as mdi:lightbulb; none for none"`
		dryRunIn
	}
	type updateOut struct {
		Changed  bool        `json:"changed"  jsonschema:"something was changed; with a dry run, something would be"`
		Changes  []string    `json:"changes"`
		Category categoryOut `json:"category" jsonschema:"the category read back afterwards; with a dry run, as it is now"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "category_update",
		Description: "Rename a category of automations, scripts, scenes or helpers, or change its icon. What is in it stays. Answers the category read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		if in.Name == "" && in.Icon == "" {
			return nil, updateOut{}, errors.New("nothing was given to change")
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		cats, err := r.categories(ctx, in.Scope)
		if err != nil {
			return nil, updateOut{}, err
		}
		c, err := pick("category", "category_list", cats, in.Category, categoryID, categoryNamed)
		if err != nil {
			return nil, updateOut{}, err
		}

		fields := homeassistant.ConfigCategoryRegistryUpdateFields{CategoryId: c.CategoryId, Scope: c.scope}
		var said []string
		if in.Name != "" && in.Name != c.Name {
			same := slices.DeleteFunc(slices.Clone(cats), func(o category) bool { return o.scope != c.scope })
			if err := nameTaken("category", same, in.Name, categoryID, categoryNamed, c.CategoryId); err != nil {
				return nil, updateOut{}, err
			}
			fields.Name, said = in.Name, append(said, fmt.Sprintf("renamed it %q", in.Name))
		}
		fields.Icon = cleared(in.Icon, c.Icon, "icon", &said)

		done := &changes{dry: in.DryRun}
		out := updateOut{Category: h.categoryOut(c)}
		if len(said) > 0 && done.did("%s of %s: %s", c.Name, scopeNamed(c.scope).many, strings.Join(said, ", ")) {
			if err := r.keepListed(ctx, "category", c.scope+"/"+c.CategoryId, c.Name); err != nil {
				return nil, out, err
			}
			got, err := r.ha.ConfigCategoryRegistry.Update(ctx, fields)
			if err != nil {
				return nil, out, fmt.Errorf("changing the category %s: %w", c.Name, err)
			}
			if got.Answer != nil {
				out.Category = h.categoryOut(&category{Category: *got.Answer, scope: c.scope})
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type deleteIn struct {
		Categories []string `json:"categories"      jsonschema:"the categories to remove, by name or category_id"`
		Scope      string   `json:"scope,omitempty" jsonschema:"automation, script, scene or helpers, for a name more than one page has"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "category_delete",
		Description: "Remove categories of automations, scripts, scenes or helpers. What was in one is left in none.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		cats, err := r.categories(ctx, in.Scope)
		if err != nil {
			return nil, out, err
		}
		gone, err := picks("category", "category_list", cats, in.Categories, categoryID, categoryNamed)
		if err != nil {
			return nil, out, err
		}

		done := &changes{dry: in.DryRun}
		for _, c := range gone {
			if !done.did("removed the category %s of %s, which %s", c.Name, scopeNamed(c.scope).many, held(len(h.in(c)), scopeNamed(c.scope))) {
				continue
			}
			if err := r.keepListed(ctx, "category", c.scope+"/"+c.CategoryId, c.Name); err != nil {
				return nil, out, err
			}
			if _, err := r.ha.ConfigCategoryRegistry.Delete(ctx, homeassistant.ConfigCategoryRegistryDeleteFields{CategoryId: c.CategoryId, Scope: c.scope}); err != nil {
				return nil, out, fmt.Errorf("removing the category %s: %w", c.Name, err)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}

// held says what a category of a page had in it, as "had nothing in it" or "3 automations were in".
func held(n int, s categoryScope) string {
	switch n {
	case 0:
		return "had nothing in it"
	case 1:
		return "1 " + s.one + " was in"
	}

	return many(n, s.one, s.many) + " were in"
}
