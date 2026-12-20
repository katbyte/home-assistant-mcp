package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// backupsSet is the toolset that lists, makes and restores backups. A restore puts an older home back over the one there is, so all does not
// bring backup_restore: it is there only when asked for by name, and with deletes on.
const backupsSet = "backups"

const (
	// backupWait is how long backup_create waits for a backup to be made: one of a large home's history takes minutes.
	backupWait = 10 * time.Minute
	// restoreWait is how long backup_restore waits for Home Assistant to come back: on Home Assistant OS the Supervisor unpacks the backup
	// while it is away.
	restoreWait = 15 * time.Minute
)

// backupRow is a backup as the backup tools answer it.
type backupRow struct {
	BackupID      string   `json:"backup_id"`
	Name          string   `json:"name"`
	Date          string   `json:"date"`
	HomeAssistant string   `json:"home_assistant,omitempty" jsonschema:"the release of Home Assistant whose settings it holds; absent when it holds none"`
	Database      bool     `json:"database"                 jsonschema:"the history is in it"`
	Apps          []string `json:"apps,omitempty"           jsonschema:"the apps (add-ons) it holds, by slug, on Home Assistant OS"`
	Folders       []string `json:"folders,omitempty"        jsonschema:"the folders it holds, on Home Assistant OS"`
	Automatic     bool     `json:"automatic,omitempty"      jsonschema:"the automatic backups made it"`
	Size          int      `json:"size"                     jsonschema:"in bytes"`
	Places        []string `json:"places"                   jsonschema:"where it is kept, by agent_id"`
	Protected     bool     `json:"protected"                jsonschema:"it is encrypted with a password"`
	Failed        []string `json:"failed,omitempty"         jsonschema:"places it was meant for and did not reach"`
}

func backupOf(b *homeassistant.BackupInfoResultBackupsItem, c clock) backupRow {
	row := backupRow{BackupID: b.BackupId, Name: b.Name, Date: c.when(b.Date), Database: b.DatabaseIncluded, Folders: b.Folders, Automatic: b.WithAutomaticSettings != nil && *b.WithAutomaticSettings}
	if b.HomeassistantIncluded {
		row.HomeAssistant = cmp.Or(b.HomeassistantVersion, "unknown")
	}
	for _, app := range b.Addons {
		row.Apps = append(row.Apps, app.Slug)
	}
	for place, kept := range b.Agents {
		row.Places, row.Size, row.Protected = append(row.Places, place), max(row.Size, kept.Size), row.Protected || kept.Protected
	}
	slices.Sort(row.Places)
	for _, failed := range b.FailedAgentIds {
		row.Failed = append(row.Failed, text(failed))
	}

	return row
}

func backupID(b *homeassistant.BackupInfoResultBackupsItem) string   { return b.BackupId }
func backupName(b *homeassistant.BackupInfoResultBackupsItem) string { return b.Name }

// backups is what Home Assistant says of its backups: each one, newest first, and what it last did with them.
func (r *registry) backups(ctx context.Context) (*homeassistant.BackupInfoResult, error) {
	info, err := r.ha.Backup.Info(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the backups: %w", err)
	}
	if info.Answer == nil {
		return nil, errors.New("reading the backups: Home Assistant answered nothing")
	}
	slices.SortFunc(info.Answer.Backups, func(a, b homeassistant.BackupInfoResultBackupsItem) int { return b.Date.Compare(a.Date.Time) })

	return info.Answer, nil
}

func registerBackupTools(r *registry) {
	type listIn struct {
		Query string `json:"query,omitempty" jsonschema:"only backups whose name has this"`
		mcpregistry.PageIn
	}
	type listOut struct {
		Backups []backupRow `json:"backups" jsonschema:"newest first"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "backup_list",
		Description: "List the backups, newest first, as Settings > System > Backups does: when each was made, what it holds, where it is kept, and whether it is encrypted.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
		info, err := r.backups(ctx)
		if err != nil {
			return nil, listOut{}, err
		}
		var rows []backupRow
		for i := range info.Backups {
			if b := &info.Backups[i]; has(in.Query, b.Name) {
				rows = append(rows, backupOf(b, r.clock(ctx)))
			}
		}
		out := listOut{}
		out.Backups, out.PageOut = mcpregistry.Page(rows, in.PageIn)

		return nil, out, nil
	})

	type backupIn struct {
		Name            string   `json:"name,omitempty"             jsonschema:"what to call it; Home Assistant names it by the date unless given"`
		WithoutDatabase bool     `json:"without_database,omitempty" jsonschema:"leave out the history, which is most of a backup's size"`
		Password        string   `json:"password,omitempty"         jsonschema:"encrypt it with this password, which is never said back"`
		Places          []string `json:"places,omitempty"           jsonschema:"where to keep it, by agent_id as backup.local; on Home Assistant's own disk unless given"`
		dryRunIn
	}
	type backupOut struct {
		Changed bool       `json:"changed"          jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string   `json:"changes"`
		Backup  *backupRow `json:"backup,omitempty" jsonschema:"the backup made, read back; absent with a dry run or when it was not finished in time"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "backup_create",
		Description: "Make a backup of Home Assistant's configuration and history now, as Settings > System > Backups does, and wait up to ten minutes for it to finish. Apps (add-ons) are left out. Answers the backup made.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in backupIn) (*mcp.CallToolResult, backupOut, error) {
		agents, err := r.ha.BackupAgents.Info(ctx)
		if err != nil {
			return nil, backupOut{}, fmt.Errorf("reading where backups are kept: %w", err)
		}
		var known []string
		for _, a := range agents.Answer.Agents {
			known = append(known, a.AgentId)
		}
		places := in.Places
		if len(places) == 0 {
			if i := slices.IndexFunc(known, func(id string) bool { return strings.HasSuffix(id, ".local") }); i >= 0 {
				places = []string{known[i]}
			}
		}
		if len(places) == 0 {
			return nil, backupOut{}, fmt.Errorf("no place backups are kept is on Home Assistant's own disk: give places, one or more of %s", joined(known))
		}
		for _, place := range places {
			if !slices.Contains(known, place) {
				return nil, backupOut{}, fmt.Errorf("%s is not a place Home Assistant keeps backups: it is one of %s", place, joined(known))
			}
		}

		fields := homeassistant.BackupGenerateFields{AgentIds: places, IncludeHomeassistant: new(true), IncludeDatabase: new(!in.WithoutDatabase)}
		what := "a backup"
		if in.Name != "" {
			fields.Name, what = client.NullableOf(in.Name), fmt.Sprintf("the backup %q", in.Name)
		}
		if in.Password != "" {
			fields.Password = client.NullableOf(in.Password)
		}

		done := &changes{dry: in.DryRun}
		out := backupOut{Changed: true}
		if done.did("made %s, kept on %s", what, joined(places)) {
			before, err := r.backups(ctx)
			if err != nil {
				return nil, out, err
			}
			had := map[string]bool{}
			for _, b := range before.Backups {
				had[b.BackupId] = true
			}
			if _, err := r.ha.Backup.Generate(ctx, fields); err != nil {
				return nil, out, fmt.Errorf("making a backup: %w", err)
			}

			for start := time.Now(); time.Since(start) < backupWait && out.Backup == nil; {
				select {
				case <-ctx.Done():
					return nil, out, ctx.Err()
				case <-time.After(time.Second):
				}
				now, err := r.backups(ctx)
				if err != nil {
					return nil, out, err
				}
				if ev := now.LastActionEvent; ev != nil && ev.State == "failed" && now.State == "idle" {
					return nil, out, fmt.Errorf("the backup was not made: %s", cmp.Or(ev.Reason, ev.Stage, "no reason was given"))
				}
				for i := range now.Backups {
					if b := &now.Backups[i]; !had[b.BackupId] && now.State == "idle" {
						made := backupOf(b, r.clock(ctx))
						out.Backup = &made
					}
				}
			}
			if out.Backup == nil {
				done.said = append(done.said, "it was not finished after "+backupWait.String())
			}
		}
		out.Changes = done.list()

		return nil, out, nil
	})

	type restoreIn struct {
		Backup          string   `json:"backup"                     jsonschema:"the backup, by its backup_id or name, as backup_list lists them"`
		Place           string   `json:"place,omitempty"            jsonschema:"where to restore it from, by agent_id, when it is kept in more than one; Home Assistant's own disk unless given"`
		Password        string   `json:"password,omitempty"         jsonschema:"the password it is encrypted with, which is never said back"`
		WithoutDatabase bool     `json:"without_database,omitempty" jsonschema:"keep the history as it is now, rather than going back to the backup's"`
		Apps            []string `json:"apps,omitempty"             jsonschema:"on Home Assistant OS, the apps (add-ons) it holds to restore too, by slug or name"`
		Folders         []string `json:"folders,omitempty"          jsonschema:"on Home Assistant OS, the folders it holds to restore too, as share or media"`
		dryRunIn
	}
	type restoreOut struct {
		Changed bool      `json:"changed"        jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string  `json:"changes"`
		Note    string    `json:"note,omitempty" jsonschema:"what the backup holds that is left as it is"`
		Back    bool      `json:"back"           jsonschema:"Home Assistant answered again, running, after the restore; false with a dry run"`
		Away    string    `json:"away,omitempty" jsonschema:"how long it was gone, as 41s"`
		Backup  backupRow `json:"backup"         jsonschema:"the backup restored"`
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "backup_restore",
		Description: "Restore a backup, as Settings > System > Backups does: Home Assistant's settings go back to how they were when it was made, and its history too unless kept, so whatever changed since is lost. On Home Assistant OS, the apps (add-ons) and folders it holds too, when asked. Home Assistant restarts to do it; this waits up to fifteen minutes for it to come back. Loaded only when asked for by name.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in restoreIn) (*mcp.CallToolResult, restoreOut, error) {
		info, err := r.backups(ctx)
		if err != nil {
			return nil, restoreOut{}, err
		}
		b, err := pick("backup", "backup_list", info.Backups, in.Backup, backupID, backupName)
		if err != nil {
			return nil, restoreOut{}, err
		}
		row := backupOf(b, r.clock(ctx))
		out := restoreOut{Backup: row}

		if len(row.Places) == 0 {
			return nil, out, fmt.Errorf("the backup %q is kept nowhere Home Assistant can reach", b.Name)
		}
		place := in.Place
		if place == "" {
			place = row.Places[0]
			if i := slices.IndexFunc(row.Places, func(id string) bool { return strings.HasSuffix(id, ".local") }); i >= 0 {
				place = row.Places[i]
			}
		}
		kept, ok := b.Agents[place]
		switch {
		case !ok:
			return nil, out, fmt.Errorf("the backup %q is not kept on %s: it is kept on %s", b.Name, place, joined(row.Places))
		case kept.Protected && in.Password == "":
			return nil, out, fmt.Errorf("the backup %q is encrypted: give its password", b.Name)
		}

		fields := homeassistant.BackupRestoreFields{BackupId: b.BackupId, AgentId: place, RestoreHomeassistant: new(b.HomeassistantIncluded), RestoreDatabase: new(b.DatabaseIncluded && !in.WithoutDatabase)}
		if kept.Protected {
			fields.Password = in.Password
		}
		var restored, left []string
		if b.HomeassistantIncluded {
			restored = append(restored, "Home Assistant's settings")
		}
		if *fields.RestoreDatabase {
			restored = append(restored, "its history")
		} else if b.DatabaseIncluded {
			left = append(left, "the history, as asked")
		}

		var names []string
		for _, asked := range in.Apps {
			app, err := pick("app the backup holds", "backup_list", b.Addons, asked, func(a *homeassistant.BackupInfoResultBackupsItemAddonsItem) string { return a.Slug }, func(a *homeassistant.BackupInfoResultBackupsItemAddonsItem) string { return a.Name })
			if err != nil {
				return nil, out, err
			}
			if !slices.Contains(fields.RestoreAddons, app.Slug) {
				fields.RestoreAddons, names = append(fields.RestoreAddons, app.Slug), append(names, app.Name)
			}
		}
		if len(names) > 0 {
			restored = append(restored, plural("the app", names))
		}
		var skipped []string
		for _, app := range b.Addons {
			if !slices.Contains(fields.RestoreAddons, app.Slug) {
				skipped = append(skipped, app.Slug)
			}
		}
		if len(skipped) > 0 {
			left = append(left, plural("the app", skipped)+", which apps restores")
		}
		for _, folder := range in.Folders {
			if !slices.Contains(b.Folders, folder) {
				return nil, out, fmt.Errorf("the backup %q holds no folder %s: it holds %s", b.Name, folder, cmp.Or(joined(b.Folders), "none"))
			}
		}
		if fields.RestoreFolders = slices.Compact(slices.Sorted(slices.Values(in.Folders))); len(fields.RestoreFolders) > 0 {
			restored = append(restored, plural("the folder", fields.RestoreFolders))
		}
		if skipped = slices.DeleteFunc(slices.Clone(b.Folders), func(f string) bool { return slices.Contains(fields.RestoreFolders, f) }); len(skipped) > 0 {
			left = append(left, plural("the folder", skipped)+", which folders restores")
		}
		if len(restored) == 0 {
			return nil, out, fmt.Errorf("the backup %q holds no settings of Home Assistant: name the apps or folders of it to restore", b.Name)
		}
		if len(left) > 0 {
			out.Note = "left as they are: " + strings.Join(left, "; ")
		}

		done := &changes{dry: in.DryRun}
		did := done.did("restored %s from the backup %q made %s, kept on %s", joined(restored), b.Name, row.Date, place)
		done.did("restarted Home Assistant to finish it, losing whatever changed since the backup was made")
		if did {
			if err := r.settled(ctx, appRunWait); err != nil {
				return nil, out, err
			}
			if _, err := r.ha.Backup.Restore(ctx, fields); err != nil && !errors.Is(err, homeassistantws.ErrLost) {
				return nil, out, fmt.Errorf("restoring the backup %q: %w", b.Name, err)
			}

			back, took := r.restarted(ctx, restoreWait)
			out.Away = took.Round(time.Second).String()
			if back == nil {
				done.said = append(done.said, "it was not back after "+out.Away)
			} else {
				out.Back = true
				now, err := r.backups(ctx)
				if err != nil {
					return nil, out, err
				}
				if ev := now.LastActionEvent; ev != nil && ev.ManagerState == "restore_backup" && ev.State == "failed" {
					return nil, out, fmt.Errorf("the restore failed, Home Assistant says now it is back: %s", cmp.Or(ev.Reason, ev.Stage, "no reason was given"))
				}
			}
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})
}
