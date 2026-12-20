package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// overview is the url of the dashboard Home Assistant opens first, which it makes itself until cards are saved for it.
const overview = "lovelace"

// board is a dashboard as the tools find it: its settings, and whether it is the Overview before it is a dashboard of its own.
type board struct {
	homeassistant.LovelaceDashboard
	// standIn is the Overview with no settings of its own: it is reached with no url, and its title and icon are Home Assistant's
	standIn bool
}

func boardURL(b *board) string   { return b.UrlPath }
func boardTitle(b *board) string { return b.Title }

// url is the board as the dashboard commands name it: the Overview with no settings of its own by no url at all.
func (b *board) url() client.Nullable[string] {
	if b.standIn {
		return client.Nullable[string]{}
	}

	return client.NullableOf(b.UrlPath)
}

// writable refuses a dashboard kept in a YAML file, which Home Assistant only reads.
func (b *board) writable() error {
	if b.Mode == "yaml" {
		return fmt.Errorf("the dashboard %s is kept in a YAML file, so it is changed there and not here", b.Title)
	}

	return nil
}

// boards is every dashboard, the Overview first and the rest by title.
func (r *registry) boards(ctx context.Context) ([]board, error) {
	got, err := r.ha.LovelaceDashboards.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the dashboards: %w", err)
	}

	out := make([]board, 0, len(got.Answer)+1)
	if !slices.ContainsFunc(got.Answer, func(d homeassistant.LovelaceDashboard) bool { return d.UrlPath == overview }) {
		out = append(out, board{UrlPath: overview, Title: "Overview", Icon: "mdi:view-dashboard", Mode: "storage", ShowInSidebar: true, standIn: true})
	}
	for _, d := range got.Answer {
		out = append(out, board{LovelaceDashboard: d})
	}
	slices.SortStableFunc(out, func(a, b board) int {
		return cmp.Or(cmp.Compare(boolRank(b.UrlPath == overview), boolRank(a.UrlPath == overview)), cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)))
	})

	return out, nil
}

// boolRank is 1 for true, to sort by.
func boolRank(b bool) int {
	if b {
		return 1
	}

	return 0
}

// findBoard is the dashboard asked for by its url or its title.
func (r *registry) findBoard(ctx context.Context, asked string) (*board, error) {
	all, err := r.boards(ctx)
	if err != nil {
		return nil, err
	}

	return pick("dashboard", "dashboard_list", all, strings.Trim(asked, "/"), boardURL, boardTitle)
}

// boardConfig is what is saved for a dashboard, its views and cards, and whether anything is: nothing is while Home Assistant makes it.
func (r *registry) boardConfig(ctx context.Context, b *board) (config map[string]any, saved bool, err error) {
	got, err := r.ha.Lovelace.Config(ctx, homeassistant.LovelaceConfigFields{UrlPath: b.url()})
	if client.IsRefusedCall(err, "config_not_found") {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("reading the dashboard %s: %w", b.Title, err)
	}

	if config, err = asRecord(got.Answer); err != nil {
		return nil, false, err
	}

	return config, true, nil
}

// saveBoard replaces what is saved for a dashboard.
func (r *registry) saveBoard(ctx context.Context, b *board, config map[string]any) error {
	if err := r.keepBoard(ctx, b.UrlPath); err != nil {
		return err
	}
	if _, err := r.ha.LovelaceConfig.Save(ctx, homeassistant.LovelaceConfigSaveFields{Config: config, UrlPath: b.url()}); err != nil {
		return fmt.Errorf("saving the dashboard %s: %w", b.Title, err)
	}

	return nil
}

// viewOut is one view of a dashboard, in short.
type viewOut struct {
	View     int    `json:"view"               jsonschema:"its number, counting from 1, which the card tools take"`
	Title    string `json:"title,omitempty"`
	Path     string `json:"path,omitempty"     jsonschema:"where it opens under the dashboard's url, which the card tools also take"`
	Kind     string `json:"kind"               jsonschema:"how it lays out its cards: masonry, sections, panel or sidebar; or strategy, when one makes them"`
	Sections int    `json:"sections,omitempty" jsonschema:"how many sections a sections view has"`
	Cards    int    `json:"cards"`
}

// cardOut is one card of a dashboard, in short, with where it is as the card tools take it.
type cardOut struct {
	View    int    `json:"view"`
	Section int    `json:"section,omitempty" jsonschema:"in a sections view, which section, counting from 1"`
	Card    int    `json:"card"              jsonschema:"its place, counting from 1"`
	Type    string `json:"type"`
	Shows   string `json:"shows,omitempty"   jsonschema:"its title, or the entity it shows"`
}

// dashboardOut is a dashboard as the dashboard tools answer it.
type dashboardOut struct {
	URL       string    `json:"url"               jsonschema:"what it is asked for by, and where it opens; lovelace is the Overview"`
	Title     string    `json:"title"`
	Icon      string    `json:"icon,omitempty"`
	Sidebar   bool      `json:"sidebar"           jsonschema:"shown in the sidebar"`
	AdminOnly bool      `json:"admin_only"        jsonschema:"only administrators see it"`
	YAML      bool      `json:"yaml,omitempty"    jsonschema:"kept in a YAML file, so the tools only read it"`
	MadeBy    string    `json:"made_by,omitempty" jsonschema:"what makes its cards while none are saved: Home Assistant, or a strategy such as map"`
	Views     []viewOut `json:"views"`
}

// boardRow is a dashboard and what is saved for it, in short.
func boardRow(b *board, config map[string]any, saved bool) dashboardOut {
	out := dashboardOut{URL: b.UrlPath, Title: b.Title, Icon: b.Icon, Sidebar: b.ShowInSidebar, AdminOnly: b.RequireAdmin, YAML: b.Mode == "yaml", Views: []viewOut{}}
	switch strategy := anyRecord(config["strategy"]); {
	case !saved:
		out.MadeBy = "Home Assistant"
	case strategy != nil:
		out.MadeBy = text(strategy["type"])
	}

	for i, v := range viewsOf(config) {
		row := viewOut{View: i + 1, Title: text(v["title"]), Path: text(v["path"]), Kind: viewKind(v), Cards: len(cardsOf(v))}
		if sections, ok := v["sections"].([]any); ok {
			row.Sections = len(sections)
		}
		out.Views = append(out.Views, row)
	}

	return out
}

// viewsOf is a dashboard's views, each as a record; one that is not a record is skipped, as the app skips it.
func viewsOf(config map[string]any) []map[string]any {
	list := anyList(config["views"])
	out := make([]map[string]any, 0, len(list))
	for _, v := range list {
		if view, ok := v.(map[string]any); ok {
			out = append(out, view)
		}
	}

	return out
}

// viewKind is how a view lays out its cards.
func viewKind(v map[string]any) string {
	if _, ok := v["strategy"]; ok {
		return "strategy"
	}

	return cmp.Or(text(v["type"]), "masonry")
}

// cardsOf is every card in a view, its sections' in order.
func cardsOf(v map[string]any) []any {
	cards := anyList(v["cards"])
	sections := anyList(v["sections"])
	for _, s := range sections {
		if section, ok := s.(map[string]any); ok {
			more := anyList(section["cards"])
			cards = append(slices.Clone(cards), more...)
		}
	}

	return cards
}

// shows is what a card is about, in a word: its title, or the entity it shows.
func shows(card any) string {
	c := anyRecord(card)
	for _, key := range []string{"title", "name", "heading", "entity"} {
		if s, ok := c[key].(string); ok && s != "" {
			return s
		}
	}
	if entities, ok := c["entities"].([]any); ok && len(entities) > 0 {
		if s, ok := entities[0].(string); ok {
			return s
		}
		if e, ok := entities[0].(map[string]any); ok {
			return text(e["entity"])
		}
	}

	return ""
}

// cardRows is every card of the views asked for by number, or of every view for none, in short.
func cardRows(config map[string]any, views ...int) []cardOut {
	out := []cardOut{}
	for i, v := range viewsOf(config) {
		if len(views) > 0 && !slices.Contains(views, i+1) {
			continue
		}

		row := func(section int, cards []any) {
			for n, c := range cards {
				card := anyRecord(c)
				out = append(out, cardOut{View: i + 1, Section: section, Card: n + 1, Type: text(card["type"]), Shows: shows(c)})
			}
		}
		row(0, anyList(v["cards"]))
		sections := anyList(v["sections"])
		for s, one := range sections {
			section := anyRecord(one)
			cards := anyList(section["cards"])
			row(s+1, cards)
		}
	}

	return out
}

// viewName is a view as an answer names it: its title, its path, or its number.
func viewName(i int, v map[string]any) string {
	return "the view " + cmp.Or(text(v["title"]), text(v["path"]), strconv.Itoa(i+1))
}

// errMadeByHomeAssistant is a change asked of a dashboard with no views saved.
func errMadeByHomeAssistant(b *board) error {
	return fmt.Errorf("the dashboard %s is made by Home Assistant, so it has no views to change: dashboard_save takes it over with views of its own", b.Title)
}

// viewAt is the view asked for by its path, its number counting from 1, or its title, and where it is in the list.
func viewAt(b *board, config map[string]any, saved bool, asked string) (at int, view map[string]any, err error) {
	views := viewsOf(config)
	if !saved || config["strategy"] != nil {
		return 0, nil, errMadeByHomeAssistant(b)
	}

	if i := slices.IndexFunc(views, func(v map[string]any) bool { return text(v["path"]) == asked }); i >= 0 {
		return i, views[i], nil
	}
	if n, err := strconv.Atoi(asked); err == nil && n >= 1 && n <= len(views) {
		return n - 1, views[n-1], nil
	}
	if i := slices.IndexFunc(views, func(v map[string]any) bool { return strings.EqualFold(text(v["title"]), asked) }); i >= 0 {
		return i, views[i], nil
	}

	return 0, nil, fmt.Errorf("no view of %s has the path, number or title %q: dashboard_get lists them", b.Title, asked)
}

// place is one list of cards in a dashboard: a view's own, or one section's in a sections view.
type place struct {
	// holder is the view or the section the cards are under, in the dashboard's config, so a change to it is a change to the config
	holder  map[string]any
	view    int
	section int
	name    string
}

func (p place) cards() []any {
	return anyList(p.holder["cards"])
}

func (p place) set(cards []any) { p.holder["cards"] = cards }

// cardPlace is the list of cards asked for: a view, and in a sections view one of its sections, counting from 1.
func cardPlace(b *board, config map[string]any, saved bool, view string, section int) (place, error) {
	i, v, err := viewAt(b, config, saved, view)
	if err != nil {
		return place{}, err
	}

	name := viewName(i, v)
	sections := anyList(v["sections"])
	switch {
	case v["strategy"] != nil:
		return place{}, fmt.Errorf("a strategy makes the cards of %s, so it has none to change", name)
	case viewKind(v) == "sections" && section == 0:
		return place{}, fmt.Errorf("%s is laid out in sections: say which, counting from 1; it has %d", name, len(sections))
	case viewKind(v) != "sections" && section != 0:
		return place{}, fmt.Errorf("%s has no sections: leave section out", name)
	case section == 0:
		return place{holder: v, view: i + 1, name: name}, nil
	case section < 1 || section > len(sections):
		return place{}, fmt.Errorf("%s has %d sections, counting from 1", name, len(sections))
	}

	held, ok := sections[section-1].(map[string]any)
	if !ok {
		return place{}, fmt.Errorf("section %d of %s is not one the tools can change", section, name)
	}

	return place{holder: held, view: i + 1, section: section, name: fmt.Sprintf("section %d of %s", section, name)}, nil
}

// cardAt refuses a card number that is not in a list of cards.
func cardAt(p place, n int) error {
	if n < 1 || n > len(p.cards()) {
		return fmt.Errorf("%s has %d cards, counting from 1, so it has no card %d", p.name, len(p.cards()), n)
	}

	return nil
}

// cardChecked refuses a card with no type, which the app cannot draw.
func cardChecked(card map[string]any) error {
	if len(card) == 0 {
		return errors.New("give the card, as the app's card editor shows it in YAML: its type and what it shows")
	}
	if text(card["type"]) == "" {
		return errors.New("a card needs its type, such as tile, entities, markdown or heading")
	}

	return nil
}

// typeOf is a card's type, for an answer.
func typeOf(card any) string {
	c := anyRecord(card)

	return cmp.Or(text(c["type"]), "untyped")
}

// aCard is a card's type as a card, with a or an before it: "a tile card", "an entities card".
func aCard(card any) string {
	kind := typeOf(card)
	if strings.ContainsRune("aeiou", rune(kind[0])) {
		return "an " + kind + " card"
	}

	return "a " + kind + " card"
}

// boardChanges says how one dashboard's config differs from another: views added, changed and removed, and its other parts changed.
func boardChanges(b *board, before map[string]any, saved bool, after map[string]any) []string {
	if !saved {
		return []string{fmt.Sprintf("took over %s from Home Assistant, with %s", b.Title, many(len(viewsOf(after)), "view", "views"))}
	}

	// what tells a view apart from one save to the next: its path, else its title, else its place, which also tells a second of one name
	keys := func(views []map[string]any) []string {
		out := make([]string, len(views))
		seen := map[string]bool{}
		for i, v := range views {
			k := cmp.Or(text(v["path"]), text(v["title"]))
			if k == "" || seen[k] {
				k += "#" + strconv.Itoa(i)
			}
			seen[k], out[i] = true, k
		}

		return out
	}

	var out []string
	olds, news := viewsOf(before), viewsOf(after)
	was := map[string]map[string]any{}
	for i, k := range keys(olds) {
		was[k] = olds[i]
	}

	kept := map[string]bool{}
	for i, k := range keys(news) {
		old, found := was[k]
		kept[k] = found
		switch {
		case !found:
			out = append(out, fmt.Sprintf("added %s to %s", viewName(i, news[i]), b.Title))
		case !reflect.DeepEqual(normal(old), normal(news[i])):
			out = append(out, fmt.Sprintf("changed %s on %s", viewName(i, news[i]), b.Title))
		}
	}
	for i, k := range keys(olds) {
		if !kept[k] {
			out = append(out, fmt.Sprintf("removed %s from %s", viewName(i, olds[i]), b.Title))
		}
	}

	rest := func(config map[string]any) map[string]any {
		out := maps.Clone(config)
		delete(out, "views")

		return out
	}
	if parts := partsChanged(rest(before), rest(after)); len(parts) > 0 {
		out = append(out, fmt.Sprintf("changed the %s of %s", joined(parts), b.Title))
	}
	if len(out) == 0 && !reflect.DeepEqual(normal(before), normal(after)) {
		out = append(out, "put the views of "+b.Title+" in another order")
	}

	return out
}

// urlShape is what Home Assistant takes as a dashboard's url: lower case words joined by hyphens, with at least one hyphen.
var urlShape = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)+$`)

// urlFor is the url a dashboard is given from its title, as the app suggests one.
func urlFor(title string) string {
	words := strings.FieldsFunc(strings.ToLower(title), func(c rune) bool { return (c < 'a' || c > 'z') && (c < '0' || c > '9') })
	url := strings.Join(words, "-")
	if !strings.Contains(url, "-") {
		url = "dashboard-" + cmp.Or(url, "new")
	}

	return url
}

func registerDashboardTools(r *registry) {
	registerDashboardReadTools(r)
	registerDashboardWriteTools(r)
	registerCardTools(r)
}

func registerDashboardReadTools(r *registry) {
	type listOut struct {
		Dashboards []dashboardOut `json:"dashboards" jsonschema:"the Overview first, then the rest by title"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "dashboard_list",
		Description: "List the dashboards, as Settings > Dashboards does: each one's url, title, icon, whether it is in the sidebar and for administrators only, and its views with how many cards each has. A dashboard with no views saved is made by Home Assistant, or by a strategy such as map. dashboard_get reads one's cards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpregistry.PageIn) (*mcp.CallToolResult, listOut, error) {
		all, err := r.boards(ctx)
		if err != nil {
			return nil, listOut{}, err
		}

		var out listOut
		page, paged := mcpregistry.Page(all, in)
		out.Dashboards, out.PageOut = make([]dashboardOut, 0, len(page)), paged
		for i := range page {
			config, saved, err := r.boardConfig(ctx, &page[i])
			if err != nil {
				return nil, listOut{}, err
			}
			out.Dashboards = append(out.Dashboards, boardRow(&page[i], config, saved))
		}

		return nil, out, nil
	})

	type getIn struct {
		Dashboard string `json:"dashboard"      jsonschema:"the dashboard, by its url or title; lovelace is the Overview"`
		View      string `json:"view,omitempty" jsonschema:"one view only, by its path, number counting from 1, or title; leave out for all of it"`
	}
	type getOut struct {
		Dashboard dashboardOut   `json:"dashboard"`
		Config    map[string]any `json:"config,omitempty" jsonschema:"what is saved, as the app's raw configuration editor shows it: the whole dashboard, or the view asked for; absent while Home Assistant makes it"`
		Cards     []cardOut      `json:"cards"            jsonschema:"each card and where it is, as the card tools take it"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "dashboard_get",
		Description: "Read a dashboard's views and cards as saved, as its raw configuration editor shows them, or one view's, with a list of where each card is, as the card tools take it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
		b, err := r.findBoard(ctx, in.Dashboard)
		if err != nil {
			return nil, getOut{}, err
		}
		config, saved, err := r.boardConfig(ctx, b)
		if err != nil {
			return nil, getOut{}, err
		}

		out := getOut{Dashboard: boardRow(b, config, saved), Config: config, Cards: cardRows(config)}
		if in.View != "" {
			i, v, err := viewAt(b, config, saved, in.View)
			if err != nil {
				return nil, getOut{}, err
			}
			out.Config, out.Cards = v, cardRows(config, i+1)
		}

		return nil, out, nil
	})
}

// boardOut is what a tool that changes a dashboard's settings or views answers.
type boardOut struct {
	Changed   bool         `json:"changed"   jsonschema:"something was changed; with a dry run, something would be"`
	Changes   []string     `json:"changes"`
	Dashboard dashboardOut `json:"dashboard" jsonschema:"the dashboard read back afterwards; with a dry run, as it is now"`
	undoOut
}

// boardBack is a dashboard and its views read back.
func (r *registry) boardBack(ctx context.Context, url string) (dashboardOut, error) {
	b, err := r.findBoard(ctx, url)
	if err != nil {
		return dashboardOut{}, err
	}
	config, saved, err := r.boardConfig(ctx, b)
	if err != nil {
		return dashboardOut{}, err
	}

	return boardRow(b, config, saved), nil
}

func registerDashboardWriteTools(r *registry) {
	type createIn struct {
		Title     string `json:"title"`
		URL       string `json:"url,omitempty"        jsonschema:"where it opens: lower case words joined by hyphens, such as dashboard-kitchen; made from the title unless given"`
		Icon      string `json:"icon,omitempty"       jsonschema:"an icon such as mdi:fridge"`
		Sidebar   *bool  `json:"sidebar,omitempty"    jsonschema:"show it in the sidebar; true unless given"`
		AdminOnly bool   `json:"admin_only,omitempty" jsonschema:"only administrators see it"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "dashboard_create",
		Description: "Make a dashboard, as Settings > Dashboards > Add dashboard does: its title, url, icon, whether it is in the sidebar and for administrators only. Home Assistant makes its cards until some are saved with dashboard_save.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, boardOut, error) {
		title := strings.TrimSpace(in.Title)
		if title == "" {
			return nil, boardOut{}, errors.New("give the dashboard a title")
		}
		url := cmp.Or(strings.Trim(in.URL, "/"), urlFor(title))
		if !urlShape.MatchString(url) {
			return nil, boardOut{}, fmt.Errorf("a dashboard's url is lower case words joined by hyphens, with at least one, such as dashboard-kitchen, not %q", url)
		}
		all, err := r.boards(ctx)
		if err != nil {
			return nil, boardOut{}, err
		}
		if slices.ContainsFunc(all, func(b board) bool { return b.UrlPath == url }) {
			return nil, boardOut{}, fmt.Errorf("the dashboard url %s is taken: give another", url)
		}

		fields := homeassistant.LovelaceDashboardsCreateFields{Title: title, UrlPath: url, Icon: in.Icon, Mode: homeassistant.LovelaceDashboardsCreateFieldsModeStorage, ShowInSidebar: new(in.Sidebar == nil || *in.Sidebar), RequireAdmin: new(in.AdminOnly)}
		done := &changes{dry: in.DryRun}
		out := boardOut{Changed: true, Dashboard: dashboardOut{URL: url, Title: title, Icon: in.Icon, Sidebar: *fields.ShowInSidebar, AdminOnly: in.AdminOnly, MadeBy: "Home Assistant", Views: []viewOut{}}}
		if done.did("made the dashboard %s at /%s", title, url) {
			if err := r.keepBoard(ctx, url); err != nil {
				return nil, out, err
			}
			if _, err := r.ha.LovelaceDashboards.Create(ctx, fields); err != nil {
				return nil, out, fmt.Errorf("making the dashboard %s: %w", title, err)
			}
			if out.Dashboard, err = r.boardBack(ctx, url); err != nil {
				return nil, out, err
			}
		}
		out.Changes = done.list()

		return nil, out, nil
	})

	type updateIn struct {
		Dashboard string `json:"dashboard"            jsonschema:"the dashboard, by its url or title"`
		Title     string `json:"title,omitempty"      jsonschema:"a new title"`
		Icon      string `json:"icon,omitempty"       jsonschema:"an icon such as mdi:fridge"`
		Sidebar   *bool  `json:"sidebar,omitempty"    jsonschema:"true to show it in the sidebar, false to hide it there"`
		AdminOnly *bool  `json:"admin_only,omitempty" jsonschema:"true for administrators only, false for everyone"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "dashboard_update",
		Description: "Change a dashboard's settings: its title, icon, whether it is in the sidebar and for administrators only. Its url stays. Answers the dashboard read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, boardOut, error) {
		if in.Title == "" && in.Icon == "" && in.Sidebar == nil && in.AdminOnly == nil {
			return nil, boardOut{}, errors.New("nothing was given to change: title, icon, sidebar or admin_only")
		}
		b, err := r.findBoard(ctx, in.Dashboard)
		if err != nil {
			return nil, boardOut{}, err
		}
		if err := b.writable(); err != nil {
			return nil, boardOut{}, err
		}
		if b.standIn {
			return nil, boardOut{}, errors.New("the Overview's title and icon are Home Assistant's own until it is saved as a dashboard of its own, which happens when Home Assistant restarts after its cards are saved")
		}

		fields := homeassistant.LovelaceDashboardsUpdateFields{DashboardId: b.Id}
		var said []string
		if in.Title != "" && in.Title != b.Title {
			fields.Title, said = in.Title, append(said, fmt.Sprintf("renamed it %q", in.Title))
		}
		if in.Icon != "" && in.Icon != b.Icon {
			fields.Icon, said = client.NullableOf(in.Icon), append(said, "gave it the icon "+in.Icon)
		}
		if in.Sidebar != nil && *in.Sidebar != b.ShowInSidebar {
			fields.ShowInSidebar, said = in.Sidebar, append(said, map[bool]string{true: "showed it in the sidebar", false: "hid it from the sidebar"}[*in.Sidebar])
		}
		if in.AdminOnly != nil && *in.AdminOnly != b.RequireAdmin {
			fields.RequireAdmin, said = in.AdminOnly, append(said, map[bool]string{true: "kept it for administrators", false: "showed it to everyone"}[*in.AdminOnly])
		}

		done := &changes{dry: in.DryRun}
		var out boardOut
		if len(said) > 0 && done.didTo(b.Title, said) {
			if err := r.keepBoard(ctx, b.UrlPath); err != nil {
				return nil, out, err
			}
			if _, err := r.ha.LovelaceDashboards.Update(ctx, fields); err != nil {
				return nil, out, fmt.Errorf("changing the dashboard %s: %w", b.Title, err)
			}
		}
		if out.Dashboard, err = r.boardBack(ctx, b.UrlPath); err != nil {
			return nil, out, err
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type saveIn struct {
		Dashboard string         `json:"dashboard"          jsonschema:"the dashboard, by its url or title; lovelace is the Overview"`
		View      string         `json:"view,omitempty"     jsonschema:"replace this view only, by its path, number counting from 1, or title; leave out to replace the whole dashboard"`
		NewView   bool           `json:"new_view,omitempty" jsonschema:"add config as a new view at the end, in place of replacing one"`
		Config    map[string]any `json:"config"             jsonschema:"the whole dashboard, as dashboard_get gives it, with its views; or one view, with view or new_view"`
		dryRunIn
	}
	type saveOut struct {
		Changed   bool         `json:"changed"   jsonschema:"something was changed; with a dry run, something would be"`
		Changes   []string     `json:"changes"`
		Dashboard dashboardOut `json:"dashboard" jsonschema:"the dashboard read back afterwards; with a dry run, as it is now"`
		Cards     []cardOut    `json:"cards"     jsonschema:"each card and where it is, read back afterwards"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "dashboard_save",
		Description: "Replace a dashboard's views and cards, as its raw configuration editor does, or replace or add one view. Saving one Home Assistant makes takes it over, as Take control does in the app. Read it with dashboard_get first; the card tools change one card at a time.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in saveIn) (*mcp.CallToolResult, saveOut, error) {
		if len(in.Config) == 0 {
			return nil, saveOut{}, errNoConfig
		}
		if in.View != "" && in.NewView {
			return nil, saveOut{}, errors.New("give view to replace one, or new_view to add one, not both")
		}
		b, err := r.findBoard(ctx, in.Dashboard)
		if err != nil {
			return nil, saveOut{}, err
		}
		if err := b.writable(); err != nil {
			return nil, saveOut{}, err
		}
		before, saved, err := r.boardConfig(ctx, b)
		if err != nil {
			return nil, saveOut{}, err
		}

		after := in.Config
		var lines []string
		switch {
		case in.View != "":
			var i int
			var v map[string]any
			if i, v, err = viewAt(b, before, saved, in.View); err != nil {
				return nil, saveOut{}, err
			}
			after = maps.Clone(before)
			views := anyList(before["views"])
			after["views"] = slices.Concat(views[:i], []any{in.Config}, views[i+1:])
			if !reflect.DeepEqual(normal(v), normal(in.Config)) {
				lines = []string{fmt.Sprintf("changed %s on %s", viewName(i, v), b.Title)}
			}
		case in.NewView:
			if !saved || before["strategy"] != nil {
				return nil, saveOut{}, errMadeByHomeAssistant(b)
			}
			after = maps.Clone(before)
			views := anyList(before["views"])
			after["views"] = append(slices.Clone(views), in.Config)
			lines = []string{fmt.Sprintf("added %s to %s", viewName(len(views), in.Config), b.Title)}
		default:
			if _, ok := after["views"].([]any); !ok && after["strategy"] == nil {
				return nil, saveOut{}, errors.New("a dashboard is its views, a list, or a strategy that makes them: to save one view, name it with view, or add it with new_view")
			}
			lines = boardChanges(b, before, saved, after)
		}

		done := &changes{dry: in.DryRun}
		write := false
		for _, line := range lines {
			write = done.did("%s", line)
		}
		if write {
			if err := r.saveBoard(ctx, b, after); err != nil {
				return nil, saveOut{}, err
			}
		}

		config, saved, err := r.boardConfig(ctx, b)
		if err != nil {
			return nil, saveOut{}, err
		}
		out := saveOut{Changed: len(done.said) > 0, Changes: done.list(), Dashboard: boardRow(b, config, saved), Cards: cardRows(config)}

		return nil, out, nil
	})

	type deleteIn struct {
		Dashboards []string `json:"dashboards" jsonschema:"the dashboards to remove, by url or title; lovelace, the Overview, goes back to the one Home Assistant makes"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "dashboard_delete",
		Description: "Remove dashboards, with their views and cards. The Overview cannot be removed: its saved cards are, and Home Assistant makes it itself again.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		all, err := r.boards(ctx)
		if err != nil {
			return nil, out, err
		}
		gone, err := picks("dashboard", "dashboard_list", all, in.Dashboards, boardURL, boardTitle)
		if err != nil {
			return nil, out, err
		}
		for _, b := range gone {
			if err := b.writable(); err != nil {
				return nil, out, err
			}
			if b.standIn {
				if _, saved, err := r.boardConfig(ctx, b); err != nil || !saved {
					return nil, out, cmp.Or(err, errors.New("the Overview is already made by Home Assistant, so there is nothing of it to remove"))
				}
			}
		}

		done := &changes{dry: in.DryRun}
		for _, b := range gone {
			if b.standIn {
				if done.did("removed the cards saved for the Overview, which Home Assistant makes itself again") {
					if err := r.keepBoard(ctx, b.UrlPath); err != nil {
						return nil, out, err
					}
					if _, err := r.ha.LovelaceConfig.Delete(ctx, homeassistant.LovelaceConfigDeleteFields{}); err != nil {
						return nil, out, fmt.Errorf("removing the Overview's cards: %w", err)
					}
				}

				continue
			}
			if done.did("removed the dashboard %s at /%s", b.Title, b.UrlPath) {
				if err := r.keepBoard(ctx, b.UrlPath); err != nil {
					return nil, out, err
				}
				if _, err := r.ha.LovelaceDashboards.Delete(ctx, homeassistant.LovelaceDashboardsDeleteFields{DashboardId: b.Id}); err != nil {
					return nil, out, fmt.Errorf("removing the dashboard %s: %w", b.Title, err)
				}
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}

// cardsOut is what a tool that changes cards answers.
type cardsOut struct {
	Changed bool             `json:"changed"           jsonschema:"something was changed; with a dry run, something would be"`
	Changes []string         `json:"changes"`
	Cards   []cardOut        `json:"cards"             jsonschema:"the cards of each view changed and where they are, read back afterwards; with a dry run, as they are now"`
	Removed []map[string]any `json:"removed,omitempty" jsonschema:"each card removed, as it was, to add back with dashboard_card_add"`
	undoOut
}

// cardsIn is where a card tool works: a dashboard, one of its views, and in a sections view one of its sections.
type cardsIn struct {
	Dashboard string `json:"dashboard"         jsonschema:"the dashboard, by its url or title; lovelace is the Overview"`
	View      string `json:"view"              jsonschema:"the view, by its path, number counting from 1, or title"`
	Section   int    `json:"section,omitempty" jsonschema:"in a sections view, which section, counting from 1"`
}

// editCards reads a dashboard, lets change alter its config, saves it unless it is a dry run or nothing changed, and answers the cards of the
// views touched, read back.
func (r *registry) editCards(ctx context.Context, where cardsIn, dry bool, change func(b *board, config map[string]any, saved bool, done *changes) ([]int, error)) (cardsOut, error) {
	b, err := r.findBoard(ctx, where.Dashboard)
	if err != nil {
		return cardsOut{}, err
	}
	if err := b.writable(); err != nil {
		return cardsOut{}, err
	}
	config, saved, err := r.boardConfig(ctx, b)
	if err != nil {
		return cardsOut{}, err
	}

	done := &changes{dry: dry}
	views, err := change(b, config, saved, done)
	if err != nil {
		return cardsOut{}, err
	}
	if !dry && len(done.said) > 0 {
		if err := r.saveBoard(ctx, b, config); err != nil {
			return cardsOut{}, err
		}
	}

	back, _, err := r.boardConfig(ctx, b)
	if err != nil {
		return cardsOut{}, err
	}

	return cardsOut{Changed: len(done.said) > 0, Changes: done.list(), Cards: cardRows(back, views...)}, nil
}

func registerCardTools(r *registry) {
	type addIn struct {
		cardsIn
		Position int            `json:"position,omitempty" jsonschema:"where it goes, counting from 1; at the end unless given"`
		Card     map[string]any `json:"card"               jsonschema:"the card, as the app's card editor shows it in YAML: its type, such as tile, entities or markdown, and what it shows"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "dashboard_card_add",
		Description: "Add a card to a view of a dashboard, or to one section of a sections view, at the end or at a place. Answers that view's cards read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in addIn) (*mcp.CallToolResult, cardsOut, error) {
		if err := cardChecked(in.Card); err != nil {
			return nil, cardsOut{}, err
		}

		out, err := r.editCards(ctx, in.cardsIn, in.DryRun, func(b *board, config map[string]any, saved bool, done *changes) ([]int, error) {
			p, err := cardPlace(b, config, saved, in.View, in.Section)
			if err != nil {
				return nil, err
			}
			cards := p.cards()
			at := cmp.Or(in.Position, len(cards)+1)
			if at < 1 || at > len(cards)+1 {
				return nil, fmt.Errorf("%s has %d cards, so a new one goes from 1 to %d", p.name, len(cards), len(cards)+1)
			}

			done.did("added %s to %s on %s, as card %d", aCard(in.Card), p.name, b.Title, at)
			p.set(slices.Insert(slices.Clone(cards), at-1, any(in.Card)))

			return []int{p.view}, nil
		})

		return nil, out, err
	})

	type updateIn struct {
		cardsIn
		Card   int            `json:"card"   jsonschema:"the card to change, by its place counting from 1, as dashboard_get lists it"`
		Config map[string]any `json:"config" jsonschema:"the whole card, as dashboard_get gives it; it replaces the card"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "dashboard_card_update",
		Description: "Replace one card of a dashboard with a whole new config of it, as the card editor's YAML does. Read it with dashboard_get first. Answers that view's cards read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, cardsOut, error) {
		if err := cardChecked(in.Config); err != nil {
			return nil, cardsOut{}, err
		}

		out, err := r.editCards(ctx, in.cardsIn, in.DryRun, func(b *board, config map[string]any, saved bool, done *changes) ([]int, error) {
			p, err := cardPlace(b, config, saved, in.View, in.Section)
			if err != nil {
				return nil, err
			}
			if err := cardAt(p, in.Card); err != nil {
				return nil, err
			}

			cards := slices.Clone(p.cards())
			if !reflect.DeepEqual(normal(cards[in.Card-1]), normal(in.Config)) {
				done.did("changed card %d of %s on %s, %s", in.Card, p.name, b.Title, aCard(in.Config))
				cards[in.Card-1] = in.Config
				p.set(cards)
			}

			return []int{p.view}, nil
		})

		return nil, out, err
	})

	type moveIn struct {
		cardsIn
		Card      int    `json:"card"                 jsonschema:"the card to move, by its place counting from 1"`
		ToView    string `json:"to_view,omitempty"    jsonschema:"the view to move it to, by path, number or title; the same view unless given"`
		ToSection int    `json:"to_section,omitempty" jsonschema:"in a sections view, the section to move it to; the same section when it stays in its view"`
		Position  int    `json:"position,omitempty"   jsonschema:"where it goes there, counting from 1; at the end unless given"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "dashboard_card_move",
		Description: "Move one card of a dashboard to another place: within its view or section, to another section, or to another view of the same dashboard. Answers the cards of the views touched, read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in moveIn) (*mcp.CallToolResult, cardsOut, error) {
		out, err := r.editCards(ctx, in.cardsIn, in.DryRun, func(b *board, config map[string]any, saved bool, done *changes) ([]int, error) {
			from, err := cardPlace(b, config, saved, in.View, in.Section)
			if err != nil {
				return nil, err
			}
			if err := cardAt(from, in.Card); err != nil {
				return nil, err
			}

			toView, toSection := cmp.Or(in.ToView, in.View), in.ToSection
			if in.ToView == "" && toSection == 0 {
				toSection = in.Section
			}
			to, err := cardPlace(b, config, saved, toView, toSection)
			if err != nil {
				return nil, err
			}

			// taken out first, so a place in its own list counts as the app's drag and drop does
			card := from.cards()[in.Card-1]
			from.set(slices.Delete(slices.Clone(from.cards()), in.Card-1, in.Card))
			cards := to.cards()
			at := cmp.Or(in.Position, len(cards)+1)
			if at < 1 || at > len(cards)+1 {
				return nil, fmt.Errorf("the card can go from place 1 to %d of %s", len(cards)+1, to.name)
			}
			if from.view == to.view && from.section == to.section && at == in.Card {
				return []int{from.view}, nil
			}

			done.did("moved card %d of %s to place %d of %s on %s, %s", in.Card, from.name, at, to.name, b.Title, aCard(card))
			to.set(slices.Insert(slices.Clone(to.cards()), at-1, card))

			return slices.Compact([]int{from.view, to.view}), nil
		})

		return nil, out, err
	})

	type removeIn struct {
		cardsIn
		Cards []int `json:"cards" jsonschema:"the cards to remove, by their places counting from 1, as dashboard_get lists them"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "dashboard_card_remove",
		Description: "Remove cards from a view of a dashboard, or from one section of a sections view. Answers each card removed as it was, to add back with dashboard_card_add, and that view's cards read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in removeIn) (*mcp.CallToolResult, cardsOut, error) {
		if len(in.Cards) == 0 {
			return nil, cardsOut{}, errors.New("name the cards to remove, by their places counting from 1")
		}

		var removed []map[string]any
		out, err := r.editCards(ctx, in.cardsIn, in.DryRun, func(b *board, config map[string]any, saved bool, done *changes) ([]int, error) {
			p, err := cardPlace(b, config, saved, in.View, in.Section)
			if err != nil {
				return nil, err
			}
			asked := slices.Compact(slices.Sorted(slices.Values(in.Cards)))
			for _, n := range asked {
				if err := cardAt(p, n); err != nil {
					return nil, err
				}
			}

			cards := slices.Clone(p.cards())
			for _, n := range asked {
				card := anyRecord(cards[n-1])
				removed = append(removed, card)
				done.did("removed card %d of %s on %s, %s", n, p.name, b.Title, aCard(card))
			}
			slices.Reverse(asked)
			for _, n := range asked {
				cards = slices.Delete(cards, n-1, n)
			}
			p.set(cards)

			return []int{p.view}, nil
		})
		out.Removed = removed

		return nil, out, err
	})
}
