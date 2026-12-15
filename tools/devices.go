package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// devicesAsked is every device asked for by id or exact name, each once, in the order asked.
func (h *home) devicesAsked(asked []string) ([]*homeassistant.Device, error) {
	if len(asked) == 0 {
		return nil, errors.New("name the devices, by id or exact name")
	}

	var out []*homeassistant.Device
	for _, one := range asked {
		d, err := h.findDevice(one)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}

	return out, nil
}

// labelsAsked is the labels asked for by id or exact name, each one Home Assistant has.
func (r *registry) labelsAsked(ctx context.Context, asked []string) ([]homeassistant.LabelID, error) {
	if len(asked) == 0 {
		return nil, nil
	}

	labels, err := r.ha.ConfigLabelRegistry.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the labels: %w", err)
	}

	out := make([]homeassistant.LabelID, 0, len(asked))
	for _, one := range asked {
		i := slices.IndexFunc(labels.Answer, func(l homeassistant.Label) bool { return string(l.LabelId) == one || strings.EqualFold(l.Name, one) })
		if i < 0 {
			return nil, fmt.Errorf("no label has the id or the name %q", one)
		}
		out = append(out, labels.Answer[i].LabelId)
	}

	return out, nil
}

// relabelled is a list of labels with some added and some taken away, sorted, and the ones that were added and taken away in fact.
func relabelled(have, add, remove []homeassistant.LabelID) (now []homeassistant.LabelID, added, removed []string) {
	for _, l := range have {
		if slices.Contains(remove, l) {
			removed = append(removed, string(l))

			continue
		}
		now = append(now, l)
	}
	for _, l := range add {
		if !slices.Contains(now, l) && !slices.Contains(remove, l) {
			now, added = append(now, l), append(added, string(l))
		}
	}
	slices.Sort(now)

	return now, added, removed
}

// saidLabels says labels added and taken away, "" for none.
func saidLabels(added, removed []string) string {
	var said []string
	if len(added) > 0 {
		said = append(said, "labelled "+joined(added))
	}
	if len(removed) > 0 {
		said = append(said, "took the labels "+joined(removed)+" off")
	}

	return strings.Join(said, " and ")
}

// onlyOne refuses a change that names one thing, such as a name, asked of several.
func onlyOne(count int, what string, given bool) error {
	if given && count > 1 {
		return fmt.Errorf("%s is given to one at a time: name one only", what)
	}

	return nil
}

// enabledBy is what disabled_by is set to for enabled or not: nothing for enabled, the user for disabled.
func enabledBy(enabled bool) client.Nullable[homeassistant.ConfigBy] {
	if enabled {
		return client.Null[homeassistant.ConfigBy]()
	}

	return client.NullableOf(homeassistant.ConfigByUser)
}

func registerDeviceWriteTools(r *registry) {
	type updateIn struct {
		Devices      []string `json:"devices"                 jsonschema:"the devices to change, by id or exact name, with the area in front of a name two share: one, or several to move, label, enable or disable together"`
		Name         string   `json:"name,omitempty"          jsonschema:"a new name, for one device"`
		ResetName    bool     `json:"reset_name,omitempty"    jsonschema:"go back to the name the device came with"`
		Area         string   `json:"area,omitempty"          jsonschema:"the area to move them to, by name or area_id, or none for no area; their entities follow, unless one has an area of its own"`
		AddLabels    []string `json:"add_labels,omitempty"    jsonschema:"labels to put on them, by id or name"`
		RemoveLabels []string `json:"remove_labels,omitempty" jsonschema:"labels to take off them, by id or name"`
		Enabled      *bool    `json:"enabled,omitempty"       jsonschema:"false disables them and every entity they have, as the app does; true enables them again"`
		dryRunIn
	}
	type updateOut struct {
		Changed bool        `json:"changed"        jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string    `json:"changes"`
		Devices []deviceRow `json:"devices"        jsonschema:"each device read back afterwards; with a dry run, as it is now"`
		Note    string      `json:"note,omitempty"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "device_update",
		Description: "Change devices as the device page in the app does: rename one, move them to an area, put labels on or take them off, or disable or enable them. Answers each device read back afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		if in.Name == "" && !in.ResetName && in.Area == "" && len(in.AddLabels) == 0 && len(in.RemoveLabels) == 0 && in.Enabled == nil {
			return nil, updateOut{}, errors.New("nothing was given to change: name, reset_name, area, add_labels, remove_labels or enabled")
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		devices, err := h.devicesAsked(in.Devices)
		if err != nil {
			return nil, updateOut{}, err
		}
		if err := onlyOne(len(devices), "a name", in.Name != "" || in.ResetName); err != nil {
			return nil, updateOut{}, err
		}

		var area *homeassistant.Area
		if in.Area != "" && !strings.EqualFold(in.Area, "none") {
			if area, err = h.findArea(in.Area); err != nil {
				return nil, updateOut{}, err
			}
		}
		add, err := r.labelsAsked(ctx, in.AddLabels)
		if err != nil {
			return nil, updateOut{}, err
		}
		remove, err := r.labelsAsked(ctx, in.RemoveLabels)
		if err != nil {
			return nil, updateOut{}, err
		}

		done := &changes{dry: in.DryRun}
		var sends []homeassistant.ConfigDeviceRegistryUpdateFields
		for _, d := range devices {
			fields := homeassistant.ConfigDeviceRegistryUpdateFields{DeviceId: d.Id}
			name := deviceName(d)
			var said []string
			switch {
			case in.ResetName && d.NameByUser != "":
				fields.NameByUser = client.Null[string]()
				said = append(said, fmt.Sprintf("named it %q again", d.Name))
			case in.Name != "" && in.Name != name:
				fields.NameByUser = client.NullableOf(in.Name)
				said = append(said, fmt.Sprintf("renamed it %q", in.Name))
			}
			switch {
			case area != nil && d.AreaId != area.AreaId:
				fields.AreaId = client.NullableOf(area.AreaId)
				said = append(said, "moved it to "+area.Name)
			case strings.EqualFold(in.Area, "none") && d.AreaId != "":
				fields.AreaId = client.Null[homeassistant.AreaID]()
				said = append(said, "took it out of "+h.areaName(d.AreaId))
			}
			if labels, added, removed := relabelled(d.Labels, add, remove); len(added)+len(removed) > 0 {
				if labels == nil {
					labels = []homeassistant.LabelID{}
				}
				fields.Labels = labels
				said = append(said, saidLabels(added, removed))
			}
			if in.Enabled != nil && (d.DisabledBy == "") != *in.Enabled {
				fields.DisabledBy = enabledBy(*in.Enabled)
				said = append(said, map[bool]string{true: "enabled it", false: "disabled it"}[*in.Enabled])
			}
			if len(said) == 0 {
				continue
			}
			done.didTo(fmt.Sprintf("%s (%s)", name, d.Id), said)
			sends = append(sends, fields)
		}

		out := updateOut{Changed: len(done.said) > 0, Changes: done.list()}
		if in.Enabled != nil && out.Changed {
			out.Note = "an integration sets up or stops a device's entities when it reloads, which Home Assistant does by itself about 30 seconds later"
		}
		if !in.DryRun {
			for _, fields := range sends {
				if err := r.keepDevice(ctx, h.device[fields.DeviceId]); err != nil {
					return nil, out, err
				}
				if _, err := r.ha.ConfigDeviceRegistry.Update(ctx, fields); err != nil {
					return nil, out, fmt.Errorf("changing the device %s: %w", fields.DeviceId, err)
				}
			}
			if h, err = r.home(ctx); err != nil {
				return nil, out, err
			}
		}

		counts := h.entitiesByDevice()
		for _, d := range devices {
			if now := h.device[d.Id]; now != nil {
				out.Devices = append(out.Devices, h.deviceRow(now, counts[d.Id]))
			}
		}

		return nil, out, nil
	})

	type deleteIn struct {
		Devices []string `json:"devices" jsonschema:"the devices to remove, by id or exact name, with the area in front of a name two share"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "device_delete",
		Description: "Remove devices from Home Assistant with all their entities, as Delete on the device page does. Only an integration that lets a device go allows it, which most do only for one that is gone; one that does not is an error naming it, and nothing is removed. A device still there may come back the next time its integration finds it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		devices, err := h.devicesAsked(in.Devices)
		if err != nil {
			return nil, out, err
		}
		for _, d := range devices {
			entry := h.entry[d.PrimaryConfigEntry]
			switch {
			case entry == nil:
				return nil, out, fmt.Errorf("%s belongs to no integration Home Assistant has, so none can let it go", deviceName(d))
			case !entry.SupportsRemoveDevice && entry.Domain == "zha":
				return nil, out, fmt.Errorf("ZHA does not let a device be removed here, so %s was not, nor any other: zigbee_remove takes a Zigbee device off the network", deviceName(d))
			case !entry.SupportsRemoveDevice:
				return nil, out, fmt.Errorf("the %s integration does not let a device be removed, so %s was not, nor any other: disable it with device_update, or remove it in %s", entry.Domain, deviceName(d), entry.Domain)
			}
		}

		done := &changes{dry: in.DryRun}
		for _, d := range devices {
			if !done.did("removed %s (%s) and its %d entities", deviceName(d), d.Id, h.entitiesByDevice()[d.Id]) {
				continue
			}
			if _, err := r.ha.ConfigDeviceRegistry.Remove(ctx, homeassistant.ConfigDeviceRegistryRemoveFields{DeviceId: d.Id}); err != nil {
				return nil, out, fmt.Errorf("removing %s: %w", deviceName(d), err)
			}
		}
		out.Changes, out.Changed = done.list(), len(done.said) > 0

		return nil, out, nil
	})
}
