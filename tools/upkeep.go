package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// What an update entity says it can do, as the bits of its supported_features.
const (
	updateInstalls     = 1
	updateTakesVersion = 2
	updateBacksUpFirst = 8
)

// updateOut is an update entity as the update tools answer it: what it updates, what is installed and what is out.
type updateOut struct {
	Update     homeassistant.EntityID `json:"update"`
	Title      string                 `json:"title,omitempty"      jsonschema:"what it updates"`
	Installed  string                 `json:"installed,omitempty"  jsonschema:"the version installed"`
	Latest     string                 `json:"latest,omitempty"     jsonschema:"the newest version out"`
	Skipped    string                 `json:"skipped,omitempty"    jsonschema:"a version chosen not to install, which is not offered"`
	Waiting    bool                   `json:"waiting"              jsonschema:"a newer version is out and not skipped"`
	Installing bool                   `json:"installing,omitempty" jsonschema:"it is being installed now"`
}

func updateOf(s *homeassistant.State) updateOut {
	installing := isTrue(s.Attributes["in_progress"])
	if _, counting := s.Attributes["update_percentage"].(float64); counting {
		installing = true
	}

	return updateOut{
		Update: s.EntityId, Title: cmp.Or(text(s.Attributes["title"]), text(s.Attributes["friendly_name"])), Installed: text(s.Attributes["installed_version"]),
		Latest: text(s.Attributes["latest_version"]), Skipped: text(s.Attributes["skipped_version"]), Waiting: s.State == "on", Installing: installing,
	}
}

// said is an update as a change names it: AdGuard Home (update.adguard).
func (u updateOut) said() string { return fmt.Sprintf("%s (%s)", u.Title, u.Update) }

// stateOf is one entity's state now.
func (r *registry) stateOf(ctx context.Context, entity homeassistant.EntityID) (*homeassistant.State, error) {
	states, err := r.ha.Core.GetStates(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the states: %w", err)
	}
	if i := slices.IndexFunc(states.Answer, func(s homeassistant.State) bool { return s.EntityId == entity }); i >= 0 {
		return &states.Answer[i], nil
	}

	return nil, nil
}

// installWait is how long update_install waits, once Home Assistant says an install is done, for the update to report the new version: a
// device such as an ESPHome one restarts with its new firmware first. installPoll is how often it looks.
const (
	installWait = 2 * time.Minute
	installPoll = time.Second
)

// reported is the update read until it says the version wanted is installed, or until installWait is up.
func (r *registry) reported(ctx context.Context, asked, want string) (*homeassistant.State, error) {
	start := time.Now()
	for {
		s, err := r.updateAsked(ctx, asked)
		if err != nil {
			return nil, err
		}
		if u := updateOf(s); u.Installed == want && !u.Installing || time.Since(start) > installWait {
			return s, nil
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(installPoll):
		}
	}
}

// updateAsked is the update entity asked for, by its entity_id.
func (r *registry) updateAsked(ctx context.Context, asked string) (*homeassistant.State, error) {
	if domainOf(homeassistant.EntityID(asked)) != "update" {
		return nil, fmt.Errorf("%s is not an update: entity_list with domain update lists them", asked)
	}
	s, err := r.stateOf(ctx, homeassistant.EntityID(asked))
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, fmt.Errorf("there is no update %s: entity_list with domain update lists them", asked)
	}

	return s, nil
}

// features are the bits of what an entity says it can do.
func features(s *homeassistant.State) int {
	n, ok := s.Attributes["supported_features"].(float64)
	if !ok {
		return 0
	}

	return int(n)
}

func registerUpkeepTools(r *registry) {
	type installIn struct {
		Update  string `json:"update"            jsonschema:"the update entity, as update.zigbee_firmware"`
		Version string `json:"version,omitempty" jsonschema:"a version other than the newest, where the update offers one"`
		Backup  bool   `json:"backup,omitempty"  jsonschema:"back up first, where the update offers to"`
		dryRunIn
	}
	type updateAnswer struct {
		Changed bool      `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string  `json:"changes"`
		Update  updateOut `json:"update"  jsonschema:"the update read back afterwards; with a dry run, as it is now"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "update_install",
		Description: "Install an update, as Settings > Updates does: the newest version, or one asked for, with a backup first where it offers one. Waits for it to finish. An update of Home Assistant itself restarts it. Answers the update read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in installIn) (*mcp.CallToolResult, updateAnswer, error) {
		s, err := r.updateAsked(ctx, in.Update)
		if err != nil {
			return nil, updateAnswer{}, err
		}
		u, can := updateOf(s), features(s)
		out := updateAnswer{Update: u}
		switch {
		case can&updateInstalls == 0:
			return nil, out, fmt.Errorf("%s cannot be installed from Home Assistant: its maker installs it", u.said())
		case in.Version != "" && can&updateTakesVersion == 0:
			return nil, out, fmt.Errorf("%s installs only the newest version, %s", u.said(), u.Latest)
		case in.Backup && can&updateBacksUpFirst == 0:
			return nil, out, fmt.Errorf("%s does not offer to back up first", u.said())
		case u.Installing:
			return nil, out, fmt.Errorf("%s is being installed already", u.said())
		case in.Version == "" && u.Installed == u.Latest:
			return nil, out, fmt.Errorf("%s is up to date at %s, so nothing was installed", u.said(), u.Installed)
		}

		data := map[string]any{}
		if in.Version != "" {
			data["version"] = in.Version
		}
		if in.Backup {
			data["backup"] = true
		}

		done := &changes{dry: in.DryRun}
		if done.did("installed %s of %s, which was at %s", cmp.Or(in.Version, u.Latest), u.said(), u.Installed) {
			_, err := r.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "update", Service: "install", ServiceData: data, Target: &homeassistant.FieldsTarget{EntityId: u.Update}})
			switch {
			case errors.Is(err, homeassistantws.ErrLost):
				done.said = append(done.said, "Home Assistant went away to finish it, as an update of itself does")
			case err != nil:
				return nil, out, fmt.Errorf("installing %s: %w", u.said(), err)
			default:
				want := cmp.Or(in.Version, u.Latest)
				if s, err = r.reported(ctx, in.Update, want); err != nil {
					return nil, out, err
				}
				out.Update = updateOf(s)
				if out.Update.Installed != want {
					done.said = append(done.said, fmt.Sprintf("it still says %s after %s: a device restarts with its new firmware first, so read it again in a minute", cmp.Or(out.Update.Installed, "no version"), installWait))
				}
			}
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})

	type skipIn struct {
		Update string `json:"update"          jsonschema:"the update entity, as update.zigbee_firmware"`
		Clear  bool   `json:"clear,omitempty" jsonschema:"stop skipping, so the version skipped is offered again"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "update_skip",
		Description: "Skip the newest version of an update, as Settings > Updates does, so it is not offered until a newer one is out; or stop skipping it. Answers the update read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in skipIn) (*mcp.CallToolResult, updateAnswer, error) {
		s, err := r.updateAsked(ctx, in.Update)
		if err != nil {
			return nil, updateAnswer{}, err
		}
		u := updateOf(s)
		out := updateAnswer{Update: u}

		done := &changes{dry: in.DryRun}
		service, did := "skip", false
		switch {
		case in.Clear && u.Skipped != "":
			service, did = "clear_skipped", done.did("offered %s of %s again", u.Skipped, u.said())
		case in.Clear:
		case u.Skipped == u.Latest && u.Skipped != "":
		case u.Installed == u.Latest:
			return nil, out, fmt.Errorf("%s is up to date at %s, so there is nothing to skip", u.said(), u.Installed)
		default:
			did = done.did("skipped %s of %s", u.Latest, u.said())
		}
		if did {
			if _, err := r.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "update", Service: service, Target: &homeassistant.FieldsTarget{EntityId: u.Update}}); err != nil {
				return nil, out, fmt.Errorf("skipping %s: %w", u.said(), err)
			}
			if s, err = r.updateAsked(ctx, in.Update); err != nil {
				return nil, out, err
			}
			out.Update = updateOf(s)
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type ignoreIn struct {
		Repair string `json:"repair"           jsonschema:"the repair, by its issue_id as repair_list gives it"`
		Domain string `json:"domain,omitempty" jsonschema:"the integration that raised it, where two raised one by the same issue_id"`
		Undo   bool   `json:"undo,omitempty"   jsonschema:"stop ignoring it, so it is listed again"`
		dryRunIn
	}
	type ignoreOut struct {
		Changed bool      `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string  `json:"changes"`
		Repair  repairRow `json:"repair"  jsonschema:"the repair read back afterwards; with a dry run, as it is now"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "repair_ignore",
		Description: "Ignore a repair, as its Ignore button on Settings > Repairs does, so it is no longer listed unless ignored ones are asked for; or stop ignoring it. Answers the repair read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ignoreIn) (*mcp.CallToolResult, ignoreOut, error) {
		find := func() (repairRow, error) {
			rows, err := r.repairs(ctx)
			if err != nil {
				return repairRow{}, err
			}
			var found []repairRow
			for _, row := range rows {
				if row.IssueID == in.Repair && same(in.Domain, row.Domain) {
					found = append(found, row)
				}
			}
			switch len(found) {
			case 0:
				return repairRow{}, fmt.Errorf("no repair goes by %q: repair_list lists them, the ignored ones when asked", in.Repair)
			case 1:
				return found[0], nil
			default:
				domains := make([]string, 0, len(found))
				for _, row := range found {
					domains = append(domains, row.Domain)
				}

				return repairRow{}, fmt.Errorf("%d repairs go by %q: give the domain that raised it, %s", len(found), in.Repair, joined(domains))
			}
		}
		row, err := find()
		if err != nil {
			return nil, ignoreOut{}, err
		}

		done := &changes{dry: in.DryRun}
		out := ignoreOut{Repair: row}
		did := false
		switch {
		case in.Undo && row.Ignored:
			did = done.did("stopped ignoring the repair %s that %s raised", row.IssueID, row.Domain)
		case !in.Undo && !row.Ignored:
			did = done.did("ignored the repair %s that %s raised", row.IssueID, row.Domain)
		}
		if did {
			if _, err := r.ha.Repairs.IgnoreIssue(ctx, homeassistant.RepairsIgnoreIssueFields{Domain: row.Domain, IssueId: row.IssueID, Ignore: !in.Undo}); err != nil {
				return nil, out, fmt.Errorf("ignoring the repair %s: %w", row.IssueID, err)
			}
			if out.Repair, err = find(); err != nil {
				return nil, out, err
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}
