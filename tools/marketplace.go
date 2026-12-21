package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
)

// The Marketplace, which took the place of HACS in 2026.11: what other people publish for Home Assistant on GitHub, as integrations, dashboard
// cards, templates and themes, listed, read, installed and removed, and repositories of one's own added to the list.

const (
	// marketWait is how long an install, which downloads from GitHub, is given
	marketWait = 5 * time.Minute
	// readmeMost is the most of a readme answered, in bytes: some run to a book, and no text in an answer is longer than answerLength
	readmeMost = 15000
)

// errNoMarketplace is what the tools say on a Home Assistant without the Marketplace.
var errNoMarketplace = errors.New("this Home Assistant has no Marketplace set up: it comes with 2026.11 and later, and is added under Settings > Devices & services")

// marketRow is one repository as the Marketplace lists it.
type marketRow struct {
	Repository       string `json:"repository"                  jsonschema:"its name on GitHub, as owner/name"`
	Name             string `json:"name"`
	Category         string `json:"category"                    jsonschema:"integration, plugin (a dashboard card or other resource), template or theme"`
	Description      string `json:"description,omitempty"`
	Installed        bool   `json:"installed"`
	InstalledVersion string `json:"installed_version,omitempty"`
	AvailableVersion string `json:"available_version,omitempty" jsonschema:"the newest version, or commit, there is"`
	UpdateWaiting    bool   `json:"update_waiting,omitempty"    jsonschema:"a newer version than the installed one is out"`
	RestartNeeded    bool   `json:"restart_needed,omitempty"    jsonschema:"Home Assistant has to restart before what was installed or removed takes effect"`
	CannotInstall    bool   `json:"cannot_install,omitempty"    jsonschema:"it asks for a newer Home Assistant than this one"`
	Custom           bool   `json:"custom,omitempty"            jsonschema:"added by hand, not from the Marketplace's own list"`
	Dropped          string `json:"removed_from_list,omitempty" jsonschema:"why the Marketplace took it off its list, when it has: it stays installed, but gets no more updates"`
	New              bool   `json:"new,omitempty"               jsonschema:"new to the list since it was last looked at"`
	Domain           string `json:"domain,omitempty"            jsonschema:"for an integration, the domain it sets up"`
	Stars            int    `json:"stars"`
	Downloads        int    `json:"downloads,omitempty"`
	Updated          string `json:"updated,omitempty"           jsonschema:"when it last changed on GitHub"`

	// id is what the Marketplace calls it by; the rest is what the list knows of it beyond what a row says
	id      string
	topics  []string
	authors []string
	needs   string
	folder  string
	setUp   bool
}

func marketID(m *marketRow) string   { return m.id }
func marketName(m *marketRow) string { return m.Name }

// marketState is how the Marketplace itself is.
type marketState struct {
	Version         string `json:"version,omitempty"`
	Stage           string `json:"stage"                    jsonschema:"setup, startup, waiting or running"`
	Busy            bool   `json:"busy,omitempty"           jsonschema:"it is installing or reading something now"`
	GithubConnected bool   `json:"github_connected"         jsonschema:"a GitHub account is connected, which adding a repository needs and which lets it ask GitHub more often"`
	WarningAccepted bool   `json:"warning_accepted"         jsonschema:"this user has accepted its first-run warning, which installing needs"`
	Disabled        string `json:"disabled,omitempty"       jsonschema:"why it is stopped, when it is: rate_limit, removed or invalid_token"`
	DashboardMode   string `json:"dashboard_mode,omitempty" jsonschema:"storage when it can add an installed card to the dashboards' resources itself, yaml when that is done by hand"`
}

// marketRefused turns a refusal from the Marketplace into its own words, and one from a Home Assistant without it into errNoMarketplace.
func marketRefused(err error) error {
	refused := client.CallErrorOf(err)
	if refused == nil {
		return err
	}
	if client.IsRefusedCall(err, "unknown_command", "not_loaded") {
		return errNoMarketplace
	}

	return errors.New(cmp.Or(refused.Message, refused.Error()))
}

// market reads how the Marketplace is.
func (r *registry) market(ctx context.Context) (marketState, error) {
	got, err := r.ha.Marketplace.Info(ctx)
	if err != nil {
		return marketState{}, marketRefused(err)
	}
	info, err := got.Record()
	if err != nil {
		return marketState{}, err
	}
	state := marketState{Version: info.Version, Stage: info.Stage, Busy: info.HasPendingTasks, GithubConnected: info.GithubConnected, WarningAccepted: info.WarningAccepted, DashboardMode: info.LovelaceMode}
	if reason, stopped := info.DisabledReason.(string); stopped {
		state.Disabled = reason
	}

	return state, nil
}

// marketRowOf is a repository as the tools answer it.
func (r *registry) marketRowOf(ctx context.Context, m homeassistant.MarketplaceRepositoriesListResultItem) marketRow {
	row := marketRow{Repository: m.FullName, Name: cmp.Or(m.Name, m.FullName), Category: m.Category, Description: m.Description, Installed: m.Installed, AvailableVersion: m.AvailableVersion, UpdateWaiting: m.PendingUpgrade, RestartNeeded: m.Status == "pending-restart", CannotInstall: !m.CanInstall, Custom: m.Custom, New: m.New, Domain: m.Domain, Stars: m.Stars, Downloads: m.Downloads, id: m.Id, topics: m.Topics, folder: m.LocalPath, setUp: m.Category == "integration" && m.ConfigFlow}
	if m.Installed {
		row.InstalledVersion = m.InstalledVersion
	}
	if oldest, asks := m.Homeassistant.(string); asks {
		row.needs = oldest
	}
	for _, a := range m.Authors {
		if name, named := a.(string); named {
			row.authors = append(row.authors, name)
		}
	}
	if !m.LastUpdated.IsZero() {
		row.Updated = r.clock(ctx).stamp(m.LastUpdated.Time)
	}

	return row
}

// marketRows is every repository the Marketplace lists, the installed first and then the most starred.
func (r *registry) marketRows(ctx context.Context) ([]marketRow, error) {
	got, err := r.ha.MarketplaceRepositories.List(ctx, homeassistant.MarketplaceRepositoriesListFields{})
	if err != nil {
		return nil, marketRefused(err)
	}

	rows := make([]marketRow, 0, len(got.Answer))
	for _, m := range got.Answer {
		rows = append(rows, r.marketRowOf(ctx, m))
	}

	dropped, err := r.ha.MarketplaceRepositories.Removed(ctx)
	if err != nil {
		return nil, marketRefused(err)
	}
	why := map[string]string{}
	for _, d := range dropped.Answer {
		why[strings.ToLower(d.Repository)] = cmp.Or(d.Reason, "no reason given")
	}
	for i := range rows {
		rows[i].Dropped = why[strings.ToLower(rows[i].Repository)]
	}

	slices.SortFunc(rows, func(a, b marketRow) int {
		if a.Installed != b.Installed {
			if a.Installed {
				return -1
			}

			return 1
		}

		return cmp.Or(cmp.Compare(b.Stars, a.Stars), cmp.Compare(strings.ToLower(a.Repository), strings.ToLower(b.Repository)))
	})

	return rows, nil
}

// marketPick is the repository asked for, by its owner/name on GitHub, its address there, the Marketplace's id for it, or its name when only
// one has that name.
func marketPick(rows []marketRow, asked string) (*marketRow, error) {
	full := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(asked), "https://"), "github.com/"), "/"), ".git")
	if at := slices.IndexFunc(rows, func(m marketRow) bool { return strings.EqualFold(m.Repository, full) }); at >= 0 {
		return &rows[at], nil
	}

	return pick("Marketplace repository", "marketplace_list", rows, asked, marketID, marketName)
}

// marketNow is a repository read again after a change, or nil when the Marketplace no longer lists it.
func (r *registry) marketNow(ctx context.Context, id string) (*marketRow, error) {
	rows, err := r.marketRows(ctx)
	if err != nil {
		return nil, err
	}
	if at := slices.IndexFunc(rows, func(m marketRow) bool { return m.id == id }); at >= 0 {
		return &rows[at], nil
	}

	return nil, nil
}

// installedAs reports whether the Marketplace lists a repository at the version asked for: a release by its own name, and a branch or a commit
// by the commit it was at.
func installedAs(listed, asked string) bool {
	switch {
	case listed == asked:
		return true
	case !isCommit(listed):
		return false
	case isCommit(asked):
		return strings.HasPrefix(asked, listed) || strings.HasPrefix(listed, asked)
	}

	return true
}

// isCommit reports whether a version is a git commit, as the Marketplace lists a branch's: 7 to 40 lower-case hex digits.
func isCommit(version string) bool {
	return len(version) >= 7 && len(version) <= 40 && strings.Trim(version, "0123456789abcdef") == ""
}

// warned reports that the Marketplace's first-run warning stands accepted, accepting it when told to; otherwise it says what to do.
func (r *registry) warned(ctx context.Context, state marketState, accept bool, done *changes) error {
	if state.WarningAccepted {
		return nil
	}
	if !accept {
		return errors.New("the Marketplace's first-run warning has not been accepted for this user, and it installs nothing until it is: what it installs is other people's code from GitHub, which is not part of Home Assistant. Pass accept_warning to accept it")
	}
	if done.did("accepted the Marketplace's first-run warning") {
		if _, err := r.ha.MarketplaceWarning.Accept(ctx); err != nil {
			return fmt.Errorf("accepting the Marketplace's warning: %w", marketRefused(err))
		}
	}

	return nil
}

// restartSaid is the sentence a change ends with when Home Assistant has to restart for it.
const restartSaid = "Home Assistant has to restart before this takes effect"

func registerMarketplaceTools(r *registry) {
	categories := []string{"integration", "plugin", "template", "theme"}

	type listIn struct {
		Query     string `json:"query,omitempty"     jsonschema:"only repositories whose name, owner, description, domain or topics have this"`
		Category  string `json:"category,omitempty"  jsonschema:"integration, plugin (a dashboard card or other resource), template or theme"`
		Installed bool   `json:"installed,omitempty" jsonschema:"only what is installed"`
		mcpregistry.PageIn
	}
	type listOut struct {
		Marketplace  marketState `json:"marketplace"  jsonschema:"how the Marketplace itself is"`
		Repositories []marketRow `json:"repositories" jsonschema:"the installed first, then the most starred"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "marketplace_list",
		Description: "List what the Marketplace offers and what of it is installed, as Settings > Marketplace does: integrations, dashboard cards, templates and themes other people publish on GitHub, each with its version and whether an update waits. Says too how the Marketplace itself is.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
		if in.Category != "" && !slices.Contains(categories, in.Category) {
			return nil, listOut{}, fmt.Errorf("category is one of %s, not %s", strings.Join(categories, ", "), in.Category)
		}
		state, err := r.market(ctx)
		if err != nil {
			return nil, listOut{}, err
		}
		rows, err := r.marketRows(ctx)
		if err != nil {
			return nil, listOut{}, err
		}

		kept := make([]marketRow, 0, len(rows))
		for _, m := range rows {
			if (in.Category == "" || m.Category == in.Category) && (!in.Installed || m.Installed) && has(in.Query, m.Repository, m.Name, m.Description, m.Domain, strings.Join(m.topics, " ")) {
				kept = append(kept, m)
			}
		}
		out := listOut{Marketplace: state}
		out.Repositories, out.PageOut = mcpregistry.Page(kept, in.PageIn)

		return nil, out, nil
	})

	type getIn struct {
		Repository string `json:"repository"       jsonschema:"the repository, by its owner/name on GitHub or its name"`
		Readme     bool   `json:"readme,omitempty" jsonschema:"answer its readme too, which says what it does and how to set it up"`
	}
	type getOut struct {
		marketRow
		Authors         []string `json:"authors,omitempty"`
		Topics          []string `json:"topics,omitempty"`
		NeedsVersion    string   `json:"needs_version,omitempty"     jsonschema:"the oldest Home Assistant it runs on"`
		Versions        []string `json:"versions,omitempty"          jsonschema:"the versions that can be installed, newest first"`
		DefaultBranch   string   `json:"default_branch,omitempty"`
		Following       string   `json:"following,omitempty"         jsonschema:"the version it is held at, when it is not following the newest"`
		Betas           bool     `json:"betas,omitempty"             jsonschema:"beta versions count as updates"`
		OpenIssues      int      `json:"open_issues,omitempty"`
		ReplacesBuiltIn bool     `json:"replaces_built_in,omitempty" jsonschema:"it takes the place of an integration that comes with Home Assistant"`
		SetUpInApp      bool     `json:"set_up_in_app,omitempty"     jsonschema:"for an integration: it is added under Settings > Devices & services once installed"`
		InstalledAt     string   `json:"installed_at,omitempty"      jsonschema:"the folder it is installed in"`
		Update          string   `json:"update,omitempty"            jsonschema:"the update entity that says when a new version is out"`
		Readme          string   `json:"readme,omitempty"`
		ReadmeCut       bool     `json:"readme_cut,omitempty"        jsonschema:"the readme was longer than is answered"`
		LeftOut         string   `json:"left_out,omitempty"          jsonschema:"what is not answered and why, when this server only reads"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "marketplace_get",
		Description: "Read one Marketplace repository: what it is, who wrote it, the Home Assistant it needs, and with --enable-write the versions that can be installed, whether it replaces a built-in integration, and with readme its own description of itself. Those make Home Assistant ask GitHub and take the repository's new mark off, so a server that only reads leaves them out and says so.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
		rows, err := r.marketRows(ctx)
		if err != nil {
			return nil, getOut{}, err
		}
		m, err := marketPick(rows, in.Repository)
		if err != nil {
			return nil, getOut{}, err
		}

		out := getOut{marketRow: *m, Authors: m.authors, Topics: m.topics, NeedsVersion: m.needs, SetUpInApp: m.setUp}
		if m.Installed {
			out.InstalledAt = m.folder
		}

		got, err := r.ha.MarketplaceRepository.Info(ctx, homeassistant.MarketplaceRepositoryInfoFields{RepositoryId: m.id})
		if errors.Is(err, homeassistantws.ErrOnlyReads) {
			out.LeftOut = "its versions, open issues, update entity, readme and whether it replaces a built-in integration: reading those makes Home Assistant ask GitHub and takes the repository's new mark off, which this server does only with --enable-write"

			return nil, out, nil
		}
		if err != nil {
			return nil, getOut{}, fmt.Errorf("reading %s: %w", m.Repository, marketRefused(err))
		}
		var info struct {
			homeassistant.MarketplaceRepositoriesListResultItem
			Readme          string   `json:"additional_info"`
			Betas           bool     `json:"beta"`
			DefaultBranch   string   `json:"default_branch"`
			Issues          int      `json:"issues"`
			Releases        []string `json:"releases"`
			ReplacesBuiltIn bool     `json:"replaces_built_in"`
			SelectedTag     string   `json:"selected_tag"`
			UpdateEntity    string   `json:"update_entity_id"`
		}
		if err := json.Unmarshal(got.Answer, &info); err != nil {
			return nil, getOut{}, fmt.Errorf("reading %s: %w", m.Repository, err)
		}

		// what it just read from GitHub is newer than what the list had
		now := r.marketRowOf(ctx, info.MarketplaceRepositoriesListResultItem)
		out = getOut{marketRow: now, Authors: now.authors, Topics: now.topics, NeedsVersion: now.needs, SetUpInApp: now.setUp, Versions: info.Releases, DefaultBranch: info.DefaultBranch, Following: info.SelectedTag, Betas: info.Betas, OpenIssues: info.Issues, ReplacesBuiltIn: info.ReplacesBuiltIn, Update: info.UpdateEntity}
		if now.Installed {
			out.InstalledAt = now.folder
		}
		if in.Readme {
			out.Readme = info.Readme
			if len(out.Readme) > readmeMost {
				out.Readme, out.ReadmeCut = strings.ToValidUTF8(out.Readme[:readmeMost], ""), true
			}
		}

		return nil, out, nil
	})

	type changedOut struct {
		Changed    bool      `json:"changed"    jsonschema:"something was changed; with a dry run, something would be"`
		Changes    []string  `json:"changes"`
		Repository marketRow `json:"repository" jsonschema:"the repository read back afterwards; with a dry run, as it is now"`
	}

	type installIn struct {
		Repository     string `json:"repository"                 jsonschema:"the repository, by its owner/name on GitHub or its name"`
		Version        string `json:"version,omitempty"          jsonschema:"the version to install, as marketplace_get lists them; the newest unless given"`
		ReplaceBuiltIn bool   `json:"replace_built_in,omitempty" jsonschema:"install it though it takes the place of an integration that comes with Home Assistant"`
		AcceptWarning  bool   `json:"accept_warning,omitempty"   jsonschema:"accept the Marketplace's first-run warning for this user, when it has not been: what it installs is other people's code from GitHub"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "marketplace_install",
		Description: "Install a Marketplace repository, or another version of one that is installed, which is also how one is updated: Home Assistant downloads it from GitHub. An integration needs a restart afterwards and is then set up like any other; a dashboard card is added to the dashboards' resources. Answers the repository read back, and whether a restart is needed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in installIn) (*mcp.CallToolResult, changedOut, error) {
		state, err := r.market(ctx)
		if err != nil {
			return nil, changedOut{}, err
		}
		rows, err := r.marketRows(ctx)
		if err != nil {
			return nil, changedOut{}, err
		}
		m, err := marketPick(rows, in.Repository)
		if err != nil {
			return nil, changedOut{}, err
		}
		out := changedOut{Repository: *m, Changes: []string{}}
		if state.Disabled != "" {
			return nil, out, fmt.Errorf("the Marketplace is stopped (%s), so it installs nothing now", state.Disabled)
		}
		if m.CannotInstall {
			return nil, out, fmt.Errorf("%s asks for a newer Home Assistant than this one: marketplace_get says which", m.Repository)
		}
		if m.Installed && !m.UpdateWaiting && (in.Version == "" || in.Version == m.InstalledVersion) {
			return nil, out, nil
		}

		done := &changes{dry: in.DryRun}
		if err := r.warned(ctx, state, in.AcceptWarning, done); err != nil {
			return nil, out, err
		}
		want := cmp.Or(in.Version, m.AvailableVersion)
		said := fmt.Sprintf("installed %s of %s", cmp.Or(want, "the newest"), m.Repository)
		if m.Installed {
			said += ", which was at " + cmp.Or(m.InstalledVersion, "an unknown version")
		}
		if done.did("%s", said) {
			long, cancel := context.WithTimeout(ctx, marketWait)
			defer cancel()

			fields := homeassistant.MarketplaceRepositoryInstallFields{Repository: m.id}
			if in.Version != "" {
				fields.Version = in.Version
			}
			if in.ReplaceBuiltIn {
				fields.ConfirmReplaceBuiltIn = new(true)
			}
			if _, err := r.ha.MarketplaceRepository.Install(long, fields); err != nil {
				return nil, out, fmt.Errorf("installing %s: %w", m.Repository, marketRefused(err))
			}

			now, err := r.marketNow(ctx, m.id)
			if err != nil {
				return nil, out, err
			}
			if now == nil || !now.Installed {
				return nil, out, fmt.Errorf("the Marketplace took the install, and does not list %s as installed", m.Repository)
			}
			if in.Version != "" && !installedAs(now.InstalledVersion, in.Version) {
				return nil, out, fmt.Errorf("the Marketplace took the install, and lists %s at %s, not %s", m.Repository, now.InstalledVersion, in.Version)
			}
			if in.Version != "" && now.InstalledVersion != in.Version && !isCommit(in.Version) {
				done.said = append(done.said, fmt.Sprintf("%s is at %s", in.Version, now.InstalledVersion))
			}
			out.Repository = *now
			if now.RestartNeeded {
				done.said = append(done.said, restartSaid)
			}
		} else if m.Category == "integration" {
			done.said = append(done.said, "Home Assistant would have to restart before it takes effect")
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})

	type addIn struct {
		Repository    string `json:"repository"               jsonschema:"the repository on GitHub, as owner/name or its address"`
		Category      string `json:"category,omitempty"       jsonschema:"what it holds: integration, plugin, template or theme; worked out from the repository unless given, which works when it holds one kind"`
		AcceptWarning bool   `json:"accept_warning,omitempty" jsonschema:"accept the Marketplace's first-run warning for this user, when it has not been: what it installs is other people's code from GitHub"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "marketplace_repository_add",
		Description: "Add a GitHub repository of one's own choosing to the Marketplace's list, as its Custom repositories does, so that it can be installed and kept up to date like the rest. It needs a GitHub account connected to the Marketplace. Answers the repository as it is now listed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in addIn) (*mcp.CallToolResult, changedOut, error) {
		if in.Category != "" && !slices.Contains(categories, in.Category) {
			return nil, changedOut{}, fmt.Errorf("category is one of %s, not %s", strings.Join(categories, ", "), in.Category)
		}
		state, err := r.market(ctx)
		if err != nil {
			return nil, changedOut{}, err
		}
		rows, err := r.marketRows(ctx)
		if err != nil {
			return nil, changedOut{}, err
		}
		if m, err := marketPick(rows, in.Repository); err == nil {
			return nil, changedOut{Repository: *m, Changes: []string{}}, nil
		}
		out := changedOut{Changes: []string{}}
		if !state.GithubConnected {
			return nil, out, errors.New("no GitHub account is connected to the Marketplace, which adding a repository needs: connect one under Settings > Marketplace")
		}

		done := &changes{dry: in.DryRun}
		if err := r.warned(ctx, state, in.AcceptWarning, done); err != nil {
			return nil, out, err
		}
		category := in.Category
		if category == "" && (state.WarningAccepted || !in.DryRun) {
			got, err := r.ha.MarketplaceRepositories.Detect(ctx, homeassistant.MarketplaceRepositoriesDetectFields{Repository: in.Repository})
			if err != nil {
				return nil, out, fmt.Errorf("looking at %s: %w", in.Repository, marketRefused(err))
			}
			var found struct {
				Categories []string `json:"categories"`
			}
			if err := json.Unmarshal(got.Answer, &found); err != nil {
				return nil, out, fmt.Errorf("looking at %s: %w", in.Repository, err)
			}
			switch len(found.Categories) {
			case 0:
				return nil, out, fmt.Errorf("%s holds nothing the Marketplace can install", in.Repository)
			case 1:
				category = found.Categories[0]
			default:
				return nil, out, fmt.Errorf("%s holds more than one kind (%s): say which with category", in.Repository, strings.Join(found.Categories, ", "))
			}
		}

		if done.did("added %s to the Marketplace as %s", in.Repository, withArticle(cmp.Or(category, "repository"))) {
			if _, err := r.ha.MarketplaceRepositories.Add(ctx, homeassistant.MarketplaceRepositoriesAddFields{Repository: in.Repository, Category: category}); err != nil {
				return nil, out, fmt.Errorf("adding %s: %w", in.Repository, marketRefused(err))
			}

			rows, err := r.marketRows(ctx)
			if err != nil {
				return nil, out, err
			}
			m, err := marketPick(rows, in.Repository)
			if err != nil {
				return nil, out, fmt.Errorf("the Marketplace took %s, and does not list it", in.Repository)
			}
			out.Repository = *m
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})

	type goneIn struct {
		Repositories []string `json:"repositories" jsonschema:"the repositories, each by its owner/name on GitHub or its name"`
		dryRunIn
	}
	type goneOut struct {
		Changed bool     `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
	}
	// gone finds every repository asked for before anything is removed.
	gone := func(ctx context.Context, asked []string) ([]*marketRow, error) {
		if len(asked) == 0 {
			return nil, errors.New("give the repositories")
		}
		rows, err := r.marketRows(ctx)
		if err != nil {
			return nil, err
		}

		found := make([]*marketRow, 0, len(asked))
		for _, a := range asked {
			m, err := marketPick(rows, a)
			if err != nil {
				return nil, err
			}
			if !slices.Contains(found, m) {
				found = append(found, m)
			}
		}

		return found, nil
	}

	add(r, deleteTool, &mcp.Tool{
		Name:        "marketplace_uninstall",
		Description: "Uninstall Marketplace repositories, as their Uninstall does: their files are removed, and a dashboard card is taken out of the dashboards' resources. An integration that is still set up is refused until its setup is removed, and needs a restart afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in goneIn) (*mcp.CallToolResult, goneOut, error) {
		out := goneOut{Changes: []string{}}
		found, err := gone(ctx, in.Repositories)
		if err != nil {
			return nil, out, err
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		for _, m := range found {
			if !m.Installed {
				return nil, out, fmt.Errorf("%s is not installed", m.Repository)
			}
			if m.Category == "integration" && m.Domain != "" && slices.ContainsFunc(h.entries, func(e homeassistant.ConfigEntry) bool { return e.Domain == m.Domain }) {
				return nil, out, fmt.Errorf("%s is still set up as the integration %s, and without its files that setup would fail to load: remove the setup first", m.Repository, m.Domain)
			}
		}

		done := &changes{dry: in.DryRun}
		for _, m := range found {
			if !done.did("uninstalled %s, which was at %s", m.Repository, cmp.Or(m.InstalledVersion, "an unknown version")) {
				continue
			}
			if _, err := r.ha.MarketplaceRepository.Uninstall(ctx, homeassistant.MarketplaceRepositoryUninstallFields{Repository: m.id}); err != nil {
				return nil, out, fmt.Errorf("uninstalling %s: %w", m.Repository, marketRefused(err))
			}

			now, err := r.marketNow(ctx, m.id)
			if err != nil {
				return nil, out, err
			}
			if now != nil && now.Installed {
				return nil, out, fmt.Errorf("the Marketplace took the uninstall, and still lists %s as installed", m.Repository)
			}
			if now != nil && now.RestartNeeded {
				done.said = append(done.said, restartSaid)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	add(r, deleteTool, &mcp.Tool{
		Name:        "marketplace_repository_remove",
		Description: "Take repositories that were added by hand off the Marketplace's list, as its Custom repositories does. One that is installed is refused until it is uninstalled, and one from the Marketplace's own list cannot be taken off it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in goneIn) (*mcp.CallToolResult, goneOut, error) {
		out := goneOut{Changes: []string{}}
		found, err := gone(ctx, in.Repositories)
		if err != nil {
			return nil, out, err
		}
		for _, m := range found {
			if !m.Custom {
				return nil, out, fmt.Errorf("%s is on the Marketplace's own list, not added by hand, so it cannot be taken off", m.Repository)
			}
			if m.Installed {
				return nil, out, fmt.Errorf("%s is installed: uninstall it first, or its files would stay and run without updates", m.Repository)
			}
		}

		done := &changes{dry: in.DryRun}
		for _, m := range found {
			if !done.did("took %s off the Marketplace's list", m.Repository) {
				continue
			}
			if _, err := r.ha.MarketplaceRepositories.Remove(ctx, homeassistant.MarketplaceRepositoriesRemoveFields{Repository: m.id}); err != nil {
				return nil, out, fmt.Errorf("taking %s off the list: %w", m.Repository, marketRefused(err))
			}

			now, err := r.marketNow(ctx, m.id)
			if err != nil {
				return nil, out, err
			}
			if now != nil {
				return nil, out, fmt.Errorf("the Marketplace took the removal, and still lists %s", m.Repository)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}

// withArticle is a word with a or an in front.
func withArticle(word string) string {
	if strings.ContainsRune("aeiou", rune(word[0])) {
		return "an " + word
	}

	return "a " + word
}
