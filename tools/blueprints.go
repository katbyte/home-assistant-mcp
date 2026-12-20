package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// blueprintDomains are the kinds of thing a blueprint makes.
var blueprintDomains = []string{"automation", "script"}

// inputRow is one thing a blueprint asks for.
type inputRow struct {
	Key         string `json:"key"                   jsonschema:"what use_blueprint's input names it by"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Default     any    `json:"default,omitempty"     jsonschema:"what it is when not given; an input with none must be given"`
	Selector    any    `json:"selector,omitempty"    jsonschema:"what kind of thing it takes, as the editor offers it: an entity of a domain, a number in a range, a device of an integration"`
}

// blueprintRow is one blueprint.
type blueprintRow struct {
	Domain      string                   `json:"domain"                jsonschema:"automation or script: what it makes"`
	Path        string                   `json:"path"                  jsonschema:"where it is kept under blueprints/<domain>/, as use_blueprint names it"`
	Name        string                   `json:"name"`
	Description string                   `json:"description,omitempty"`
	Author      string                   `json:"author,omitempty"`
	SourceURL   string                   `json:"source_url,omitempty"  jsonschema:"where it was imported from, to import it again for a newer version"`
	Inputs      []inputRow               `json:"inputs"`
	UsedBy      []homeassistant.EntityID `json:"used_by,omitempty"     jsonschema:"the automations or scripts made from it"`
}

// inputsOf is what a blueprint asks for, by key.
func inputsOf(m *homeassistant.BlueprintMetadata) []inputRow {
	rows := []inputRow{}
	if m == nil {
		return rows
	}
	for _, key := range slices.Sorted(maps.Keys(m.Input)) {
		in := m.Input[key]
		row := inputRow{Key: key, Name: in.Name, Description: in.Description, Default: in.Default}
		if in.Selector != nil {
			row.Selector = normal(in.Selector)
		}
		rows = append(rows, row)
	}

	return rows
}

// blueprints is every blueprint of the domains asked for, with what is made from each.
func (r *registry) blueprints(ctx context.Context, domains []string) ([]blueprintRow, error) {
	rows := []blueprintRow{}
	for _, domain := range domains {
		listed, err := r.ha.Blueprint.List(ctx, homeassistant.BlueprintListFields{Domain: domain})
		if err != nil {
			return nil, fmt.Errorf("reading the %s blueprints: %w", domain, err)
		}
		for _, path := range slices.Sorted(maps.Keys(listed.Answer)) {
			m := listed.Answer[path].Metadata
			row := blueprintRow{Domain: domain, Path: path, Inputs: inputsOf(m)}
			if m != nil {
				row.Name, row.Description, row.Author, row.SourceURL = m.Name, m.Description, m.Author, m.SourceUrl
			}
			kind := homeassistant.SearchRelatedFieldsItemType(domain + "_blueprint")
			related, err := r.ha.Search.Related(ctx, homeassistant.SearchRelatedFields{ItemType: kind, ItemId: path})
			if err != nil {
				return nil, fmt.Errorf("finding what is made from %s: %w", path, err)
			}
			if a := related.Answer; a != nil {
				row.UsedBy = slices.Sorted(slices.Values(slices.Concat(a.Automation, a.Script)))
			}
			rows = append(rows, row)
		}
	}

	return rows, nil
}

// domainsAsked is the blueprint domains a call asks for: the one it names, or both.
func domainsAsked(domain string) ([]string, error) {
	switch {
	case domain == "":
		return blueprintDomains, nil
	case slices.Contains(blueprintDomains, domain):
		return []string{domain}, nil
	}

	return nil, fmt.Errorf("a blueprint makes an automation or a script, not %s", domain)
}

func registerBlueprintTools(r *registry) {
	type listIn struct {
		Domain string `json:"domain,omitempty" jsonschema:"automation or script; both when not given"`
		mcpregistry.PageIn
	}
	type listOut struct {
		Blueprints []blueprintRow `json:"blueprints"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "blueprint_list",
		Description: "List the blueprints automations and scripts can be made from: each one's path, name, what it asks for (each input with what kind of thing it takes and its default), where it was imported from, and which automations or scripts are made from it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
		domains, err := domainsAsked(in.Domain)
		if err != nil {
			return nil, listOut{}, err
		}
		rows, err := r.blueprints(ctx, domains)
		if err != nil {
			return nil, listOut{}, err
		}

		var out listOut
		out.Blueprints, out.PageOut = mcpregistry.Page(rows, in.PageIn)

		return nil, out, nil
	})

	type importIn struct {
		URL     string `json:"url,omitempty"     jsonschema:"where to import it from: a GitHub file, a gist, a post on the community forum, or any address that serves the file"`
		YAML    string `json:"yaml,omitempty"    jsonschema:"or the blueprint itself, as text"`
		Domain  string `json:"domain,omitempty"  jsonschema:"with yaml, automation or script: what it makes"`
		Path    string `json:"path,omitempty"    jsonschema:"where to keep it under blueprints/<domain>/, e.g. me/motion_light.yaml; from a url, where its address suggests unless given"`
		Replace bool   `json:"replace,omitempty" jsonschema:"replace a blueprint kept at that path already, as importing a newer version of it does"`
		dryRunIn
	}
	type importOut struct {
		Changed  bool       `json:"changed"            jsonschema:"something was changed; with a dry run, something would be"`
		Changes  []string   `json:"changes"`
		Domain   string     `json:"domain"`
		Path     string     `json:"path"`
		Name     string     `json:"name,omitempty"`
		Inputs   []inputRow `json:"inputs,omitempty"`
		Exists   bool       `json:"exists,omitempty"   jsonschema:"a blueprint is kept at that path already"`
		Problems string     `json:"problems,omitempty" jsonschema:"what Home Assistant found wrong with it, which keeps it from being saved"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "blueprint_import",
		Description: "Import a blueprint from the web, or save one given as text, for automations or scripts to be made from. A dry run of a url fetches it and says what it asks for and whether it is sound, without saving it. A blueprint kept at the path already is replaced only when replace says so.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in importIn) (*mcp.CallToolResult, importOut, error) {
		if (in.URL == "") == (in.YAML == "") {
			return nil, importOut{}, errors.New("give the url to import from, or the blueprint as yaml: one of the two")
		}

		out := importOut{Domain: in.Domain, Path: in.Path}
		text := in.YAML
		if in.URL != "" {
			fetched, err := r.ha.Blueprint.Import(ctx, homeassistant.BlueprintImportFields{Url: in.URL})
			if err != nil {
				return nil, importOut{}, fmt.Errorf("fetching the blueprint from %s: %w", in.URL, err)
			}
			got := fetched.Answer
			if got == nil || got.Blueprint == nil || got.Blueprint.Metadata == nil {
				return nil, importOut{}, fmt.Errorf("%s did not answer a blueprint", in.URL)
			}
			m := got.Blueprint.Metadata
			out.Domain, out.Name, out.Inputs, text = cmp.Or(out.Domain, m.Domain), m.Name, inputsOf(m), got.RawData
			if in.Path == "" {
				out.Path, out.Exists = got.SuggestedFilename+".yaml", got.Exists
			}
			if got.ValidationErrors != nil {
				raw, _ := json.Marshal(got.ValidationErrors)
				out.Problems = string(raw)
			}
		}
		if _, err := domainsAsked(out.Domain); err != nil || out.Domain == "" {
			return nil, importOut{}, errors.New("say whether the blueprint makes an automation or a script, as domain")
		}
		if out.Path == "" {
			return nil, importOut{}, errors.New("say where to keep it, as path: me/motion_light.yaml")
		}

		kept, err := r.blueprints(ctx, []string{out.Domain})
		if err != nil {
			return nil, importOut{}, err
		}
		out.Exists = out.Exists || slices.ContainsFunc(kept, func(b blueprintRow) bool { return b.Path == out.Path })
		switch {
		case out.Problems != "":
			return nil, out, fmt.Errorf("the blueprint is unsound, so it was not saved: %s", out.Problems)
		case out.Exists && !in.Replace:
			return nil, out, fmt.Errorf("a blueprint is kept at %s already: say replace to replace it, or give another path", out.Path)
		}

		done := &changes{dry: in.DryRun}
		verb := map[bool]string{false: "saved", true: "replaced"}[out.Exists]
		done.did("%s the %s blueprint %s", verb, out.Domain, out.Path)
		out.Changes, out.Changed = done.list(), true
		if in.DryRun {
			return nil, out, nil
		}

		if _, err := r.ha.Blueprint.Save(ctx, homeassistant.BlueprintSaveFields{Domain: out.Domain, Path: out.Path, Yaml: text, SourceUrl: in.URL, AllowOverride: new(in.Replace)}); err != nil {
			return nil, importOut{}, fmt.Errorf("saving the blueprint: %w", err)
		}
		now, err := r.blueprints(ctx, []string{out.Domain})
		if err != nil {
			return nil, out, err
		}
		i := slices.IndexFunc(now, func(b blueprintRow) bool { return b.Path == out.Path })
		if i < 0 {
			return nil, out, fmt.Errorf("the blueprint was saved, and Home Assistant does not list it at %s", out.Path)
		}
		out.Name, out.Inputs = now[i].Name, now[i].Inputs

		return nil, out, nil
	})

	type deleteIn struct {
		Domain string   `json:"domain" jsonschema:"automation or script"`
		Paths  []string `json:"paths"  jsonschema:"the blueprints to remove, by their paths as blueprint_list gives them"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "blueprint_delete",
		Description: "Remove blueprints. One that an automation or a script is made from is refused, naming them: remove or change those first. Every one is checked before any is removed, so one that cannot be is an error and nothing changes.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		if in.Domain == "" || len(in.Paths) == 0 {
			return nil, out, errors.New("give the domain, automation or script, and the paths of the blueprints to remove")
		}
		domains, err := domainsAsked(in.Domain)
		if err != nil {
			return nil, out, err
		}
		kept, err := r.blueprints(ctx, domains)
		if err != nil {
			return nil, out, err
		}
		for _, path := range in.Paths {
			i := slices.IndexFunc(kept, func(b blueprintRow) bool { return b.Path == path })
			switch {
			case i < 0:
				return nil, out, fmt.Errorf("no %s blueprint is kept at %s: blueprint_list lists them", in.Domain, path)
			case len(kept[i].UsedBy) > 0:
				return nil, out, fmt.Errorf("%s is what %s %s made from: remove or change them first", path, joined(entityNames(kept[i].UsedBy)), are(len(kept[i].UsedBy)))
			}
		}

		done := &changes{dry: in.DryRun}
		for _, path := range in.Paths {
			if !done.did("removed the %s blueprint %s", in.Domain, path) {
				continue
			}
			if _, err := r.ha.Blueprint.Delete(ctx, homeassistant.BlueprintDeleteFields{Domain: in.Domain, Path: path}); err != nil {
				return nil, out, fmt.Errorf("removing %s: %w", path, err)
			}
		}
		out.Changes, out.Changed = done.list(), true

		return nil, out, nil
	})
}

// entityNames is entity ids as text.
func entityNames(ids []homeassistant.EntityID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, string(id))
	}

	return out
}
