package tools

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// Severities of what an audit finds, the gravest first: critical is something that has stopped working, warning what is going wrong or
// will, notice what is worth knowing and harms nothing yet.
const (
	critical = "critical"
	warning  = "warning"
	notice   = "notice"
)

var severities = []string{critical, warning, notice}

// auditFinding is one thing an audit found. An audit reports and does not judge what to do: the detail says what it means and which tool
// looks closer.
type auditFinding struct {
	Audit    string `json:"audit,omitempty" jsonschema:"the audit that found it, in audit_all's answer"`
	Severity string `json:"severity"        jsonschema:"critical: it has stopped working; warning: it is going wrong or will; notice: worth knowing, harming nothing yet"`
	Check    string `json:"check"           jsonschema:"what was found, as one word that by_check counts"`
	Kind     string `json:"kind"            jsonschema:"what it is about: integration, repair, entity, device, backup or machine"`
	ID       string `json:"id"              jsonschema:"which one, as the tool that describes it takes it: an entity_id, a device's id, an integration's entry_id, a repair's issue_id, a backup's id; backups for a finding about them all"`
	Name     string `json:"name"            jsonschema:"what it is shown as"`
	Area     string `json:"area,omitempty"  jsonschema:"the area it is in"`
	Detail   string `json:"detail"          jsonschema:"the same in a sentence, with what it means and what to look at next"`
	Count    int    `json:"count,omitempty" jsonschema:"how many devices or entities this one finding stands for, when they share its cause: an integration that is not working, or a device that cannot be reached"`

	// coveredBy is the finding of another audit that already says this one, as kind/id/check, for audit_all to give only that one
	coveredBy string
}

// auditOut is what every audit answers: what it found, the gravest first, counted by check, and how much it looked at.
type auditOut struct {
	Findings []auditFinding `json:"findings"`
	ByCheck  map[string]int `json:"by_check" jsonschema:"how many findings there are of each check, on this page or not"`
	Checked  int            `json:"checked"  jsonschema:"how many things the audit looked at: no findings beside nothing checked says there was nothing to look at, not that all is well"`
	mcpregistry.PageOut
}

// findings collects what an audit finds, and answers it paged.
type findings struct {
	all     []auditFinding
	checked int
}

func (f *findings) add(severity, check, kind, id, name, area, detail string) {
	f.all = append(f.all, auditFinding{Severity: severity, Check: check, Kind: kind, ID: id, Name: name, Area: area, Detail: detail})
}

// group adds one finding for count devices or entities with one cause, in place of one each, naming the finding that says the cause.
func (f *findings) group(found auditFinding, count int, coveredBy string) {
	found.Count, found.coveredBy = count, coveredBy
	f.all = append(f.all, found)
}

// key is what a finding is about and what it found, as a grouped finding's coveredBy names it.
func key(kind, id, check string) string {
	return kind + "/" + id + "/" + check
}

// entryCheck is what audit_integrations finds of a setup, with how grave it is; "" for one that works, or is only not loaded.
func entryCheck(e *homeassistant.ConfigEntry) (check, severity string) {
	switch {
	case e.DisabledBy != "":
		return "disabled", notice
	case e.State == homeassistant.ConfigEntryStateSetupRetry:
		return "retrying", warning
	case e.State == homeassistant.ConfigEntryStateSetupError || e.State == homeassistant.ConfigEntryStateMigrationError || e.State == homeassistant.ConfigEntryStateFailedUnload:
		return "failed", critical
	}

	return "", ""
}

// coveredBy is the key of audit_integrations' finding about a setup, "" when it has none.
func coveredBy(e *homeassistant.ConfigEntry) string {
	if check, _ := entryCheck(e); check != "" {
		return key("integration", string(e.EntryId), check)
	}

	return ""
}

// why is why a setup that is not loaded does not work, in a few words.
func why(e *homeassistant.ConfigEntry) string {
	switch check, _ := entryCheck(e); check {
	case "disabled":
		return "it is disabled"
	case "retrying":
		return "it has not set up and Home Assistant keeps trying"
	case "failed":
		return "it failed to set up"
	}

	return "it is " + strings.ReplaceAll(string(e.State), "_", " ")
}

// many is a number of things, as "1 device" or "9 devices".
func many(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}

	return strconv.Itoa(n) + " " + more
}

// answer is what was found, the gravest first and then by what it is about, one page of it, counted by check.
func (f *findings) answer(in mcpregistry.PageIn) auditOut {
	slices.SortStableFunc(f.all, func(a, b auditFinding) int {
		return cmp.Or(cmp.Compare(slices.Index(severities, a.Severity), slices.Index(severities, b.Severity)), cmp.Compare(a.Check, b.Check), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})

	out := auditOut{ByCheck: map[string]int{}, Checked: f.checked}
	for _, found := range f.all {
		out.ByCheck[found.Check]++
	}
	out.Findings, out.PageOut = mcpregistry.Page(f.all, in)

	return out
}

// auditOptions are the thresholds the audits take, the same in audit_all as in the audit each belongs to.
type auditOptions struct {
	BatteryBelow    int `json:"battery_below,omitempty"     jsonschema:"audit_batteries: report a battery under this many percent, default 20"`
	BackupOlderThan int `json:"backup_older_than,omitempty" jsonschema:"audit_backups: report the newest backup when it is older than this many days, default 7"`
}

// audit is one audit: what it is called, what it says of itself, and what it finds in a home already read.
type audit struct {
	name, description string
	run               func(ctx context.Context, r *registry, h *home, o auditOptions) (*findings, error)
}

// audits is every audit there is, in the order audit_all runs them.
var audits = []audit{
	{"audit_integrations", "Find integrations that are not working: ones that failed to set up (setup_error, migration_error: critical), ones still retrying (setup_retry: warning), and ones that are disabled (notice). Each finding gives Home Assistant's own reason where it gave one, and how many devices and entities do not work because of it. integration_list shows them all.", auditIntegrations},
	{"audit_repairs", "Report every repair Home Assistant has raised and nobody has ignored, rated as it rates them (critical, error as warning, warning as notice), with whether it offers to fix it itself and the release in which what it warns of stops working. repair_list gives them in full.", auditRepairs},
	{"audit_entities", "Find entities that are not reporting: ones whose state is unavailable (warning: the device cannot be reached) or unknown (notice: nothing reported yet), and ones Home Assistant keeps a record of that are enabled and have no state at all (notice: what provided them is gone). Disabled entities are left out. Unavailable entities with one cause are one finding with a count: about the integration when it is not working, about the device when none of its entities report. entity_get describes one.", auditEntities},
	{"audit_devices", "Find devices that need a look: ones whose every entity is unavailable (warning: the device is unreachable), ones with no entities at all (notice: likely left behind), ones that are disabled, and ones put in no area. Things that are not physical devices are left out of the area check. Devices that are unreachable or disabled because their integration is not working are one finding about it, with a count. device_get describes one.", auditDevices},
	{"audit_batteries", "Find batteries running low: every entity of device class battery measured in percent under battery_below (20 unless given; under 5 is critical), and every battery sensor that only says low or not and says low. A battery that is unavailable is audit_entities' to report.", auditBatteries},
	{"audit_updates", "Find updates that are waiting: every update entity that says a newer version is out than the one installed (notice), with both versions. One being installed says so. A skipped version is not reported, as Home Assistant no longer offers it. entity_get gives the release notes' address.", auditUpdates},
	{"audit_esphome", "Find ESPHome devices that need a look: ones that cannot be reached (offline: warning), ones Home Assistant talks to without encryption (unencrypted: warning), and ones with newer firmware waiting (firmware_behind: notice), and, where the ESPHome app is used, online ones it has no configuration for, which cannot be updated from Home Assistant (not_in_app: notice).", auditESPHome},
	{"audit_zigbee", "Find Zigbee devices on the network ZHA runs that need a look: ones not heard from for longer than ZHA waits, so it counts them as gone (quiet: warning), ones whose last message was heard weakly, which are likely to drop messages (weak_signal: notice), and a radio ZHA ran on before, left behind (old_radio: notice). A Home Assistant that does not run ZHA has nothing to find.", auditZigbee},
	{"audit_machine", "Check the Home Assistant OS machine: its disk under a tenth free (disk_low: notice), worn past nine tenths of its life (disk_worn: warning), no internet (no_internet: warning), a clock not kept right (clock: notice), and weak Wi-Fi (weak_wifi: notice). A disk under 2 GB free, network storage that fails and a system the Supervisor calls unhealthy are repairs, which audit_repairs reports. A Home Assistant with no Supervisor has nothing to find.", auditMachine},
	{"audit_automations", "Find automations that do not run: ones that did not load because their configuration is wrong (broken: warning), ones turned off (off: notice), and ones that are on and have never been triggered (never_ran: notice). entity_get says when one last ran.", auditAutomations},
	{"audit_references", "Find automations, scripts, scenes and dashboards that name an entity Home Assistant does not have (entity_missing: warning): one renamed or removed since, which that part no longer reaches. Templates are looked through too; helpers and groups are not.", auditReferences},
	{"audit_backups", "Check the backups: none at all (warning), the newest older than backup_older_than days (7 unless given: warning), one that did not finish everywhere it was sent (incomplete: warning), a location that could not be read (warning), an automatic backup that did not complete (warning), and no automatic backup scheduled (notice). A Home Assistant that does not run its backup integration is one finding saying so.", auditBackups},
	{"audit_names", "Find names that get in the way: a device or an integration's setup with no name (no_name), and a name of a device, entity, area, floor or integration that starts or ends with a space or has two together (spaces), all notices. Each says whether the name came from the integration or from whoever named it.", auditNames},
	{"audit_statistics", "Find long-term statistics Home Assistant has stopped keeping or cannot keep, as Developer tools > Statistics does: a sensor whose unit changed to one its statistics cannot be converted to, that lost its state class or changed how its mean is worked out (warning), and statistics of a sensor that is gone or no longer recorded (notice). Each says how it is put right.", auditStatistics},
	{"audit_energy", "Find what the energy dashboard cannot use, as its settings page does: a meter or price that is not there, unavailable (notice), not a number, below zero, in a unit, device class or state class it does not take, or left out by the recorder, and a battery measured to or from a grid or solar panels that are not set up (warning). Also finds a plug that looks plugged into another, from their power over three days, and is not set under it (plugged_into: notice).", auditEnergy},
	{"audit_categories", "Find categories of automations, scripts, scenes or helpers with nothing in them, and, on a page with categories set up, how many of its things are in none, as one finding with a count. All notices.", auditCategories},
}

func registerAudits(r *registry) {
	type in struct {
		auditOptions
		mcpregistry.PageIn
	}

	for _, a := range audits {
		add(r, readTool, &mcp.Tool{Name: a.name, Description: a.description + " Changes nothing."}, func(ctx context.Context, _ *mcp.CallToolRequest, in in) (*mcp.CallToolResult, auditOut, error) {
			h, err := r.home(ctx)
			if err != nil {
				return nil, auditOut{}, err
			}
			found, err := a.run(ctx, r, h, in.auditOptions)
			if err != nil {
				return nil, auditOut{}, err
			}

			return nil, found.answer(in.PageIn), nil
		})
	}

	type allOut struct {
		auditOut
		ByAudit map[string]int `json:"by_audit" jsonschema:"how many findings each audit had; an audit with none is there with 0"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "audit_all",
		Description: "Run every audit and answer what they found as one list, the gravest first, each finding naming its audit: integrations that are not working, open repairs, entities that are not reporting, devices that are unreachable, left behind or in no area, batteries running low, updates waiting, ESPHome devices offline, unencrypted or behind, Zigbee devices gone quiet or heard weakly and old radios left behind, a Home Assistant OS machine whose disk is filling or worn or that is off the internet, automations that do not run, automations, scripts, scenes and dashboards naming entities that are not there, backups that are missing, old or failing, names that are blank or have stray spaces, statistics no longer kept, energy settings the energy dashboard cannot use, and empty categories. What fails for one cause is one finding: an integration that is not working stands for its devices and entities, and a device that cannot be reached for its entities. by_audit and by_check count the findings. The place to start when asked what is wrong with a home. Changes nothing.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in in) (*mcp.CallToolResult, allOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, allOut{}, err
		}

		ran, said := make([]*findings, len(audits)), map[string]bool{}
		for i, a := range audits {
			found, err := a.run(ctx, r, h, in.auditOptions)
			if err != nil {
				return nil, allOut{}, fmt.Errorf("%s: %w", a.name, err)
			}

			ran[i] = found
			for _, f := range found.all {
				said[key(f.Kind, f.ID, f.Check)] = true
			}
		}

		// a finding that groups what another audit's finding already gives the cause of is left out, so one cause is one finding
		all, by := &findings{}, map[string]int{}
		for i, a := range audits {
			by[a.name] = 0
			for _, f := range ran[i].all {
				if said[f.coveredBy] {
					continue
				}

				f.Audit = a.name
				all.all = append(all.all, f)
				by[a.name]++
			}
			all.checked += ran[i].checked
		}

		return nil, allOut{auditOut: all.answer(in.PageIn), ByAudit: by}, nil
	})
}

func auditIntegrations(_ context.Context, _ *registry, h *home, _ auditOptions) (*findings, error) {
	f := &findings{checked: len(h.entries)}
	devices, entities := h.perEntry()
	for i := range h.entries {
		e := &h.entries[i]
		reason := ""
		if said := reasonOf(e); said != "" {
			reason = ": " + said
		}

		// what it brought, none of which works while it does not
		brought := ""
		if devices[e.EntryId]+entities[e.EntryId] > 0 {
			brought = "its " + many(devices[e.EntryId], "device", "devices") + " and " + many(entities[e.EntryId], "entity", "entities")
		}

		check, severity := entryCheck(e)
		switch check {
		case "disabled":
			f.add(severity, check, "integration", string(e.EntryId), e.Title, "", fmt.Sprintf("the %s integration %q is disabled by %s, so %s are not there", e.Domain, e.Title, e.DisabledBy, cmp.Or(brought, "its devices and entities")))
		case "retrying":
			f.add(severity, check, "integration", string(e.EntryId), e.Title, "", fmt.Sprintf("the %s integration %q has not set up and Home Assistant keeps trying%s; what it talks to may be off or unreachable%s", e.Domain, e.Title, reason, until(brought, "it sets up")))
		case "failed":
			f.add(severity, check, "integration", string(e.EntryId), e.Title, "", fmt.Sprintf("the %s integration %q is in state %s%s; it will not work until that is put right, and log_list may say more%s", e.Domain, e.Title, e.State, reason, until(brought, "then")))
		}
	}

	return f, nil
}

// until is what does not work until a setup does, as "; until then its 2 devices and 9 entities are unavailable", "" for nothing.
func until(brought, when string) string {
	if brought == "" {
		return ""
	}

	return "; until " + when + ", " + brought + " are unavailable"
}

func auditRepairs(ctx context.Context, r *registry, _ *home, _ auditOptions) (*findings, error) {
	repairs, err := r.repairs(ctx)
	if err != nil {
		return nil, err
	}

	f := &findings{checked: len(repairs)}
	rated := map[string]string{"critical": critical, "error": warning, "warning": notice}
	for _, repair := range repairs {
		if repair.Ignored {
			continue
		}

		detail := fmt.Sprintf("%s raised the repair %s, which Home Assistant rates %s", repair.Domain, repair.Key, repair.Severity)
		if about := repair.about(); about != "" {
			detail += ", about " + about
		}
		if repair.BreaksIn != "" {
			detail += "; what it warns of stops working in " + repair.BreaksIn
		}
		if repair.Fixable {
			detail += "; Home Assistant offers to fix it from Settings, Repairs"
		}
		found := auditFinding{Severity: cmp.Or(rated[repair.Severity], notice), Check: "repair", Kind: "repair", ID: repair.IssueID, Name: repair.Key, Detail: detail}

		// a sensor raises each problem with its statistics as a repair too, which audit_statistics says with how to put it right
		if statistic, ok := strings.CutPrefix(repair.IssueID, repair.Key+"_"); ok && repair.Domain == "sensor" {
			found.coveredBy = key("statistic", statistic, repair.Key)
		}
		f.all = append(f.all, found)
	}

	return f, nil
}

func auditEntities(_ context.Context, _ *registry, h *home, _ auditOptions) (*findings, error) {
	f := &findings{}
	unreachable := h.unreachable()

	// an entity that is unavailable because its integration is not working, or its device cannot be reached, is counted under that
	byEntry, byDevice := map[homeassistant.ConfigEntryID]int{}, map[homeassistant.DeviceID]int{}
	for _, id := range h.entityIDs() {
		row := h.entityRow(id)
		if row.DisabledBy != "" {
			continue
		}
		f.checked++

		switch row.State {
		case "unavailable":
			e := h.registered[id]
			switch {
			case e != nil && h.stopped(e.ConfigEntryId) != nil:
				byEntry[e.ConfigEntryId]++
			case unreachable[row.DeviceID] > 0:
				byDevice[row.DeviceID]++
			default:
				f.add(warning, "unavailable", "entity", string(id), row.Name, row.Area, fmt.Sprintf("%s is unavailable: its %s cannot be reached, or what provides it has stopped", id, cmp.Or(quoted("device", row.Device), "integration "+row.Integration)))
			}
		case "unknown":
			f.add(notice, "unknown", "entity", string(id), row.Name, row.Area, string(id)+" has not reported a state since Home Assistant started; for a button or a scene that is how it always is")
		case "":
			f.add(notice, "no_state", "entity", string(id), row.Name, row.Area, fmt.Sprintf("Home Assistant keeps a record of %s from the %s integration, and nothing provides it any more: it is likely left behind", id, row.Integration))
		}
	}

	for i := range h.entries {
		e := &h.entries[i]
		if n := byEntry[e.EntryId]; n > 0 {
			detail := fmt.Sprintf("%s from the %s integration %q %s unavailable because %s: audit_integrations says why, and entity_list with integration %s and state unavailable lists them", many(n, "entity", "entities"), e.Domain, e.Title, are(n), why(e), e.Domain)
			f.group(auditFinding{Severity: warning, Check: "unavailable", Kind: "integration", ID: string(e.EntryId), Name: e.Title, Detail: detail}, n, coveredBy(e))
		}
	}
	for i := range h.devices {
		d := &h.devices[i]
		if n := byDevice[d.Id]; n > 0 {
			detail := fmt.Sprintf("%s of the device %q is unavailable: it is off, out of range or out of battery, and device_get lists them", everyEntity(n), deviceName(d))
			f.group(auditFinding{Severity: warning, Check: "unavailable", Kind: "device", ID: string(d.Id), Name: deviceName(d), Area: h.areaName(d.AreaId), Detail: detail}, n, key("device", string(d.Id), "unreachable"))
		}
	}

	return f, nil
}

// everyEntity is all of a device's enabled entities, as "the one enabled entity" or "every one of the 2 enabled entities".
func everyEntity(n int) string {
	if n == 1 {
		return "the one enabled entity"
	}

	return fmt.Sprintf("every one of the %d enabled entities", n)
}

// are is the verb for a number of things.
func are(n int) string {
	if n == 1 {
		return "is"
	}

	return "are"
}

// quoted is a thing's kind and its name in quotes, "" when it has no name.
func quoted(kind, name string) string {
	if name == "" {
		return ""
	}

	return kind + " " + strconv.Quote(name)
}

func auditDevices(_ context.Context, _ *registry, h *home, _ auditOptions) (*findings, error) {
	f := &findings{checked: len(h.devices)}
	count, unreachable := h.entitiesByDevice(), h.unreachable()

	// a device disabled with its integration, or that cannot be reached because its integration is not working, is counted under that
	disabled, stopped := map[homeassistant.ConfigEntryID]int{}, map[homeassistant.ConfigEntryID]int{}
	for i := range h.devices {
		d := &h.devices[i]
		name, area := deviceName(d), h.areaName(d.AreaId)
		entry := h.stopped(d.PrimaryConfigEntry)

		switch {
		case d.DisabledBy == "config_entry" && entry != nil:
			disabled[d.PrimaryConfigEntry]++

			continue
		case d.DisabledBy != "":
			f.add(notice, "disabled", "device", string(d.Id), name, area, fmt.Sprintf("the device %q is disabled by %s, and its entities with it", name, d.DisabledBy))

			continue
		case count[d.Id] == 0 && d.EntryType == homeassistant.DeviceEntryTypeService && h.entry[d.PrimaryConfigEntry] != nil:
			// a service, as a hub or a bridge, stands for its integration and has no entities of its own
		case count[d.Id] == 0:
			f.add(notice, "no_entities", "device", string(d.Id), name, area, fmt.Sprintf("the device %q from %s has no entities: it does nothing in Home Assistant, and is likely left behind", name, cmp.Or(h.integrationOf(d), "no integration")))
		case unreachable[d.Id] > 0 && entry != nil:
			stopped[d.PrimaryConfigEntry]++
		case unreachable[d.Id] > 0:
			f.add(warning, "unreachable", "device", string(d.Id), name, area, fmt.Sprintf("%s of the device %q is unavailable: it is off, out of range or out of battery", everyEntity(unreachable[d.Id]), name))
		}

		if area == "" && d.EntryType != homeassistant.DeviceEntryTypeService {
			f.add(notice, "no_area", "device", string(d.Id), name, "", fmt.Sprintf("the device %q is in no area, so it is left out of anything done by area", name))
		}
	}

	for i := range h.entries {
		e := &h.entries[i]
		if n := disabled[e.EntryId]; n > 0 {
			detail := fmt.Sprintf("%s from the %s integration %q %s disabled with it, and their entities with them", many(n, "device", "devices"), e.Domain, e.Title, are(n))
			f.group(auditFinding{Severity: notice, Check: "disabled", Kind: "integration", ID: string(e.EntryId), Name: e.Title, Detail: detail}, n, coveredBy(e))
		}
		if n := stopped[e.EntryId]; n > 0 {
			detail := fmt.Sprintf("%s from the %s integration %q cannot be reached because %s: audit_integrations says why, and device_list with integration %s lists them", many(n, "device", "devices"), e.Domain, e.Title, why(e), e.Domain)
			f.group(auditFinding{Severity: warning, Check: "unreachable", Kind: "integration", ID: string(e.EntryId), Name: e.Title, Detail: detail}, n, coveredBy(e))
		}
	}

	return f, nil
}

func auditNames(_ context.Context, _ *registry, h *home, _ auditOptions) (*findings, error) {
	f := &findings{checked: len(h.entries) + len(h.devices) + len(h.entities) + len(h.areas) + len(h.floors)}

	for i := range h.entries {
		e := &h.entries[i]
		if strings.TrimSpace(e.Title) == "" {
			f.add(notice, "no_name", "integration", string(e.EntryId), e.Title, "", fmt.Sprintf("a setup of the %s integration has no title, so nothing tells it apart in Home Assistant's settings", e.Domain))
		} else if wrong := spacing(e.Title); wrong != "" {
			f.add(notice, "spaces", "integration", string(e.EntryId), e.Title, "", fmt.Sprintf("the title %q of the %s integration %s", e.Title, e.Domain, wrong))
		}
	}

	for i := range h.devices {
		d := &h.devices[i]
		name, area, from := deviceName(d), h.areaName(d.AreaId), cmp.Or(h.integrationOf(d), "no integration")
		if strings.TrimSpace(name) == "" {
			f.add(notice, "no_name", "device", string(d.Id), name, area, fmt.Sprintf("a device from %s%s has no name, so nothing tells it apart in a list; give it one in Home Assistant", from, known(d)))
		} else if wrong := spacing(name); wrong != "" {
			f.add(notice, "spaces", "device", string(d.Id), name, area, fmt.Sprintf("the name %q of a device %s; %s", name, wrong, rename(d.NameByUser == "", from)))
		}
	}

	for i := range h.entities {
		e := &h.entities[i]
		if wrong := spacing(cmp.Or(e.Name, e.OriginalName)); wrong != "" {
			row := h.entityRow(e.EntityId)
			f.add(notice, "spaces", "entity", string(e.EntityId), row.Name, row.Area, fmt.Sprintf("the name %q of %s %s; %s", cmp.Or(e.Name, e.OriginalName), e.EntityId, wrong, rename(e.Name == "", e.Platform)))
		}
	}

	for i := range h.areas {
		if a := &h.areas[i]; spacing(a.Name) != "" {
			f.add(notice, "spaces", "area", string(a.AreaId), a.Name, "", fmt.Sprintf("the name %q of an area %s; rename it in Home Assistant", a.Name, spacing(a.Name)))
		}
	}
	for i := range h.floors {
		if fl := &h.floors[i]; spacing(fl.Name) != "" {
			f.add(notice, "spaces", "floor", string(fl.FloorId), fl.Name, "", fmt.Sprintf("the name %q of a floor %s; rename it in Home Assistant", fl.Name, spacing(fl.Name)))
		}
	}

	return f, nil
}

// spacing is what is wrong with the spaces in a name, "" when nothing is: a space at either end, or two together. Each shows in a list, and
// a voice assistant or a search asked for the name as it is said may not find it.
func spacing(name string) string {
	switch {
	case strings.TrimLeftFunc(name, unicode.IsSpace) != name:
		return "starts with a space"
	case strings.TrimRightFunc(name, unicode.IsSpace) != name:
		return "ends with a space"
	case strings.Contains(name, "  "):
		return "has two spaces together"
	}

	return ""
}

// rename says how to put a name right: one its owner gave is renamed, and one that came from the integration is replaced with one of their own.
func rename(fromIntegration bool, integration string) string {
	if fromIntegration {
		return "it came that way from " + integration + ", so give it a name of its own in Home Assistant"
	}

	return "rename it in Home Assistant"
}

// known is what tells a device with no name apart, as " (Acme P1)" or " (mac 00:11:22:33:44:55)": its maker and model, or its first connection.
func known(d *homeassistant.Device) string {
	if what := strings.TrimSpace(d.Manufacturer + " " + d.Model); what != "" {
		return " (" + what + ")"
	}
	for _, c := range d.Connections {
		if len(c) == 2 {
			return fmt.Sprintf(" (%s %s)", c[0], c[1])
		}
	}

	return ""
}

func auditBatteries(_ context.Context, _ *registry, h *home, o auditOptions) (*findings, error) {
	below := o.BatteryBelow
	if below <= 0 {
		below = 20
	}

	f := &findings{}
	for _, id := range h.entityIDs() {
		row := h.entityRow(id)
		if row.DeviceClass != "battery" || row.DisabledBy != "" {
			continue
		}
		f.checked++
		of := cmp.Or(quoted("the device", row.Device), string(id))

		switch {
		case domainOf(id) == "binary_sensor":
			if row.State == "on" {
				f.add(warning, "low", "entity", string(id), row.Name, row.Area, "the battery of "+of+" says it is low")
			}
		case row.Unit == "%":
			level, err := strconv.ParseFloat(strings.TrimSpace(row.State), 64)
			if err != nil || level >= float64(below) {
				continue
			}

			severity := warning
			if level < 5 {
				severity = critical
			}
			f.add(severity, "low", "entity", string(id), row.Name, row.Area, fmt.Sprintf("the battery of %s is at %s%%, under %d%%", of, row.State, below))
		}
	}

	return f, nil
}

func auditUpdates(_ context.Context, _ *registry, h *home, _ auditOptions) (*findings, error) {
	f := &findings{}
	for _, id := range h.entityIDs() {
		s := h.state[id]
		if domainOf(id) != "update" || s == nil {
			continue
		}
		f.checked++
		if s.State != "on" {
			continue
		}

		row := h.entityRow(id)
		detail := fmt.Sprintf("an update of %s is waiting: %s is installed and %s is out", cmp.Or(text(s.Attributes["title"]), quoted("the device", row.Device), row.Name), cmp.Or(text(s.Attributes["installed_version"]), "an unknown version"), cmp.Or(text(s.Attributes["latest_version"]), "a newer one"))
		if installing, _ := s.Attributes["in_progress"].(bool); installing { //nolint:revive // unchecked-type-assertion: anything but true is not installing
			detail += "; it is being installed now"
		}
		f.add(notice, "waiting", "entity", string(id), row.Name, row.Area, detail)
	}

	return f, nil
}

func auditAutomations(_ context.Context, _ *registry, h *home, _ auditOptions) (*findings, error) {
	f := &findings{}
	for _, id := range h.entityIDs() {
		s := h.state[id]
		if domainOf(id) != "automation" || s == nil {
			continue
		}
		f.checked++
		row := h.entityRow(id)

		switch {
		case s.State == "unavailable":
			f.add(warning, "broken", "entity", string(id), row.Name, row.Area, fmt.Sprintf("the automation %q did not load, so it never runs: Home Assistant does not take something in its configuration, and repair_list or log_list says what", row.Name))
		case s.State == "off":
			f.add(notice, "off", "entity", string(id), row.Name, row.Area, fmt.Sprintf("the automation %q is turned off, so nothing triggers it", row.Name))
		case text(s.Attributes["last_triggered"]) == "":
			f.add(notice, "never_ran", "entity", string(id), row.Name, row.Area, fmt.Sprintf("the automation %q is on and has never been triggered: what it waits for may never happen", row.Name))
		}
	}

	return f, nil
}

// allBackups is what a finding about the backups as a whole, and not one of them, is about.
const allBackups = "backups"

func auditBackups(ctx context.Context, r *registry, _ *home, o auditOptions) (*findings, error) {
	f := &findings{}

	info, err := r.ha.Backup.Info(ctx)
	// a Home Assistant that does not know the command does not run what makes backups
	if client.IsRefusedCall(err, "unknown_command") {
		f.add(notice, "not_set_up", "backup", allBackups, allBackups, "", "Home Assistant does not run its backup integration, so it makes no backups and has none to list")

		return f, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the backups: %w", err)
	}
	if info.Answer == nil {
		return f, nil
	}

	days := o.BackupOlderThan
	if days <= 0 {
		days = 7
	}
	f.checked = len(info.Answer.Backups)
	c := r.clock(ctx)

	for _, location := range slices.Sorted(maps.Keys(info.Answer.AgentErrors)) {
		f.add(warning, "location_failed", "backup", location, location, "", fmt.Sprintf("the backup location %s could not be read, so the backups it holds are not counted here: %s", location, text(info.Answer.AgentErrors[location])))
	}

	var newest *homeassistant.BackupInfoResultBackupsItem
	for i := range info.Answer.Backups {
		b := &info.Answer.Backups[i]
		if newest == nil || b.Date.After(newest.Date.Time) {
			newest = b
		}
		if failed := len(b.FailedAgentIds) + len(b.FailedAddons) + len(b.FailedFolders); failed > 0 {
			f.add(warning, "incomplete", "backup", b.BackupId, b.Name, "", fmt.Sprintf("the backup %q of %s is not whole: %d of the places it was sent to or the things it was to hold failed", b.Name, c.when(b.Date), failed))
		}
	}

	switch {
	case newest == nil:
		f.add(warning, "none", "backup", allBackups, allBackups, "", "Home Assistant has no backup: nothing can be put back if its disk fails or an update goes wrong")
	case time.Since(newest.Date.Time) > time.Duration(days)*24*time.Hour:
		f.add(warning, "old", "backup", newest.BackupId, newest.Name, "", fmt.Sprintf("the newest backup, %q, is from %s, more than %d days ago", newest.Name, c.when(newest.Date), days))
	}

	attempted, completed := text(info.Answer.LastAttemptedAutomaticBackup), text(info.Answer.LastCompletedAutomaticBackup)
	if attempted != "" && attempted != completed && !before(attempted, completed) {
		f.add(warning, "last_failed", "backup", allBackups, allBackups, "", fmt.Sprintf("the automatic backup tried at %s did not complete; the last one that did was at %s", c.told(attempted), cmp.Or(c.told(completed), "no time at all")))
	}
	if info.Answer.NextAutomaticBackup == nil {
		f.add(notice, "not_scheduled", "backup", allBackups, allBackups, "", "no automatic backup is scheduled, so one is only made when someone asks for it")
	}

	return f, nil
}

// before reports whether one moment is before another, each as Home Assistant writes it. One that cannot be read is before nothing.
func before(a, b string) bool {
	first, err := time.Parse(time.RFC3339Nano, a)
	if err != nil {
		return false
	}
	second, err := time.Parse(time.RFC3339Nano, b)

	return err == nil && first.Before(second)
}
