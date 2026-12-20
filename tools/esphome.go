package tools

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// esphomeRow is one ESPHome device as esphome_list gives it.
type esphomeRow struct {
	ID            homeassistant.DeviceID      `json:"id"                        jsonschema:"the device, as device_get takes it"`
	Name          string                      `json:"name"`
	Area          string                      `json:"area,omitempty"`
	EntryID       homeassistant.ConfigEntryID `json:"entry_id"                  jsonschema:"its setup, as integration_list and integration_reload take it"`
	Model         string                      `json:"model,omitempty"           jsonschema:"the board it is built for, or its project's model"`
	Online        bool                        `json:"online"                    jsonschema:"Home Assistant can reach it"`
	Firmware      string                      `json:"firmware,omitempty"        jsonschema:"the ESPHome version it runs"`
	Project       string                      `json:"project_version,omitempty" jsonschema:"for a device built from a project, the project's version"`
	Built         string                      `json:"built,omitempty"           jsonschema:"when its firmware was built"`
	UpdateEntity  homeassistant.EntityID      `json:"update_entity,omitempty"   jsonschema:"its firmware update, which update_install takes to build and install the newest firmware; absent when it has none turned on"`
	Latest        string                      `json:"latest_version,omitempty"  jsonschema:"the ESPHome version the ESPHome app builds now"`
	UpdateWaiting bool                        `json:"update_waiting"            jsonschema:"newer firmware is waiting for it"`
	InApp         *bool                       `json:"in_app,omitempty"          jsonschema:"the ESPHome app has a configuration for it, so its firmware can be built and installed from Home Assistant; absent while it is offline, when Home Assistant cannot tell"`
	Encrypted     *bool                       `json:"encrypted,omitempty"       jsonschema:"Home Assistant talks to it with an encryption key; absent when Home Assistant would not say, as it tells only an administrator"`
}

func registerESPHomeTools(r *registry) {
	type in struct {
		Query string `json:"query,omitempty" jsonschema:"only devices with this in their name, whatever its case"`
		Area  string `json:"area,omitempty"  jsonschema:"only devices in this area, by its name or area_id; none for devices in no area"`
		mcpregistry.PageIn
	}
	type out struct {
		Devices []esphomeRow `json:"devices"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "esphome_list",
		Description: "List the ESPHome devices: whether each is online, the ESPHome version it runs and when it was built, whether newer firmware is waiting and the update that installs it, whether the ESPHome app has a configuration for it, and whether Home Assistant talks to it with an encryption key. The key itself is never given. Disabled devices are left out. Sorted by name.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in in) (*mcp.CallToolResult, out, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, out{}, err
		}
		all, err := esphomeDevices(ctx, r, h)
		if err != nil {
			return nil, out{}, err
		}

		rows := []esphomeRow{}
		for _, row := range all {
			if has(in.Query, row.Name) && inArea(in.Area, string(h.device[row.ID].AreaId), row.Area) {
				rows = append(rows, row)
			}
		}

		var o out
		o.Devices, o.PageOut = mcpregistry.Page(rows, in.PageIn)

		return nil, o, nil
	})
}

// esphomeDevices is every ESPHome device that is not disabled, sorted by name. A part of a device that it reports as a device of its own is
// left out, as it shares the device's firmware and connection.
func esphomeDevices(ctx context.Context, r *registry, h *home) ([]esphomeRow, error) {
	unreachable, updates := h.unreachable(), h.firmwareUpdates()

	rows := []esphomeRow{}
	for i := range h.devices {
		d := &h.devices[i]
		if h.integrationOf(d) != "esphome" || d.DisabledBy != "" {
			continue
		}
		if via := h.device[d.ViaDeviceId]; via != nil && via.PrimaryConfigEntry == d.PrimaryConfigEntry {
			continue
		}

		row := esphomeRow{ID: d.Id, Name: deviceName(d), Area: h.areaName(d.AreaId), EntryID: d.PrimaryConfigEntry, Model: d.Model}
		row.Online = h.stopped(d.PrimaryConfigEntry) == nil && unreachable[d.Id] == 0
		row.Firmware, row.Project, row.Built = firmwareOf(d.SwVersion)
		row.Built = h.clock.built(row.Built)

		if id, ok := updates[d.Id]; ok {
			row.UpdateEntity = id
			if s := h.state[id]; s != nil {
				row.Latest, row.UpdateWaiting = text(s.Attributes["latest_version"]), s.State == "on"
			}
		}

		// Home Assistant makes the app's update only for a device the app has a configuration for, once it can reach the device
		if row.Online {
			s := h.state[row.UpdateEntity]
			inApp := s != nil && s.State != "unavailable" && fromApp(s)
			row.InApp = &inApp
		}

		on, known, err := r.encrypted(ctx, d.PrimaryConfigEntry)
		if err != nil {
			return nil, err
		}
		if known {
			row.Encrypted = &on
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b esphomeRow) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})

	return rows, nil
}

// firmwareOf is the ESPHome version a device runs, its project's version and when it was built, from what it says it runs: "2025.11.2 (Dec
// 1 2025, 10:00:00)", or for a device built from a project "1.4.0 (ESPHome 2025.11.2)", which gives no build time.
func firmwareOf(said string) (esphome, project, built string) {
	version, rest, _ := strings.Cut(said, " (")
	rest = strings.TrimSuffix(rest, ")")
	if esphome, ok := strings.CutPrefix(rest, "ESPHome "); ok {
		return esphome, version, ""
	}

	return version, "", rest
}

// built is when a firmware says it was built, as an answer gives a time. ESPHome writes it with its offset, or before 2026 with none, which is
// taken to be the home's zone, where the ESPHome app builds it. Text that is no time is given back as it is.
func (c clock) built(said string) string {
	if at, err := time.Parse("2006-01-02 15:04:05 -0700", said); err == nil {
		return c.stamp(at)
	}
	if at, err := time.ParseInLocation("Jan _2 2006, 15:04:05", said, c.homeOr()); err == nil {
		return c.stamp(at)
	}

	return said
}

// firmwareUpdates is each ESPHome device's firmware update, by the device's id: the one from the ESPHome app, titled ESPHome, over an update
// the device's own firmware may offer.
func (h *home) firmwareUpdates() map[homeassistant.DeviceID]homeassistant.EntityID {
	out := map[homeassistant.DeviceID]homeassistant.EntityID{}
	for _, e := range h.entities {
		if e.Platform != "esphome" || domainOf(e.EntityId) != "update" || e.DisabledBy != "" || e.DeviceId == "" {
			continue
		}

		if taken, ok := out[e.DeviceId]; ok && fromApp(h.state[taken]) {
			continue
		}
		out[e.DeviceId] = e.EntityId
	}

	return out
}

// fromApp is whether an update is the ESPHome app's, which builds and installs a device's firmware.
func fromApp(s *homeassistant.State) bool {
	return s != nil && text(s.Attributes["title"]) == "ESPHome"
}

// encrypted is whether Home Assistant holds an encryption key for an ESPHome setup, and so talks to its device encrypted. known is false when
// Home Assistant would not say, which it tells only an administrator. The key is read and dropped here, and never answered.
func (r *registry) encrypted(ctx context.Context, entry homeassistant.ConfigEntryID) (on, known bool, err error) {
	got, err := r.ha.Esphome.GetEncryptionKey(ctx, homeassistant.EsphomeGetEncryptionKeyFields{EntryId: entry})
	if client.IsRefusedCall(err) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("reading whether the ESPHome setup %s is encrypted: %w", entry, err)
	}

	if !got.Answered() {
		return false, false, nil
	}

	return got.EncryptionKey != "", true, nil
}

func auditESPHome(ctx context.Context, r *registry, h *home, _ auditOptions) (*findings, error) {
	devices, err := esphomeDevices(ctx, r, h)
	if err != nil {
		return nil, err
	}

	// the ESPHome the app builds, when it has a configuration for any device: one it has none for cannot catch up from Home Assistant
	builds := ""
	for _, d := range devices {
		if d.InApp != nil && *d.InApp {
			builds = cmp.Or(builds, d.Latest)
		}
	}

	f := &findings{checked: len(devices)}
	for _, d := range devices {
		if !d.Online {
			// audit_devices says the same, or audit_integrations when its setup is not working
			found := auditFinding{Severity: warning, Check: "offline", Kind: "device", ID: string(d.ID), Name: d.Name, Area: d.Area, Detail: fmt.Sprintf("the ESPHome device %q cannot be reached: it is off, unplugged or off the network, and its firmware cannot be updated until it is back", d.Name)}
			found.coveredBy = key("device", string(d.ID), "unreachable")
			if e := h.stopped(d.EntryID); e != nil {
				found.coveredBy = coveredBy(e)
			}
			f.all = append(f.all, found)
		}

		if d.UpdateWaiting {
			// audit_updates says the same of the update
			detail := fmt.Sprintf("the ESPHome device %q runs ESPHome %s and the ESPHome app builds %s: update_install with %s builds and installs it", d.Name, cmp.Or(d.Firmware, "an unknown version"), cmp.Or(d.Latest, "a newer one"), d.UpdateEntity)
			f.all = append(f.all, auditFinding{Severity: notice, Check: "firmware_behind", Kind: "device", ID: string(d.ID), Name: d.Name, Area: d.Area, Detail: detail, coveredBy: key("entity", string(d.UpdateEntity), "waiting")})
		}

		if d.InApp != nil && !*d.InApp && builds != "" {
			f.add(notice, "not_in_app", "device", string(d.ID), d.Name, d.Area, fmt.Sprintf("the ESPHome app has no configuration for the ESPHome device %q, so its firmware cannot be built or installed from Home Assistant: it runs ESPHome %s and the app builds %s. It was flashed from somewhere else, or its configuration goes by another name", d.Name, cmp.Or(d.Firmware, "an unknown version"), builds))
		}

		if d.Encrypted != nil && !*d.Encrypted {
			f.add(warning, "unencrypted", "device", string(d.ID), d.Name, d.Area, fmt.Sprintf("Home Assistant talks to the ESPHome device %q without encryption, so anything on the network can listen in and control it: give it an encryption key in its configuration, and Home Assistant asks for the key", d.Name))
		}
	}

	return f, nil
}
