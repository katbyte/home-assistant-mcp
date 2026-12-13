package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// How plugs plugged into others are told apart. A plug's power is read as five-minute averages over the last three days, which Home Assistant
// keeps for ten. A jump is a change from one five minutes to the next of a watt or more, and well past how much either plug usually changes
// (jumpOverOwn, jumpOverOther). A plug under another needs enoughJumps of them, most of which (matchedShare) the other repeats the same way by
// between half and three times as much, as two plugs can measure the same load differently. It may draw more in under one in a hundred.
const (
	pluggedLookBack = 3 * 24 * time.Hour
	fiveMinutes     = int64(5 * 60)
	jumpWatts       = 1.0
	jumpOverOwn     = 10.0
	jumpOverOther   = 5.0
	enoughJumps     = 10
	matchedShare    = 0.75
	everOver        = 0.01
)

// powerOf is one device's power sensor, its five-minute averages by when each began, and how much it usually changes from one to the next.
type powerOf struct {
	device  *homeassistant.Device
	entity  homeassistant.EntityID
	watts   map[int64]float64
	average float64
	wiggle  float64
}

// pluggedInto finds devices that look plugged into another's plug: each time one's power jumps, the other's jumps the same way at the same
// moment, and the other never draws less. A device already set under that one in the energy dashboard is left out. One that draws the same
// all day has no jumps to tell by, so cannot be found.
func pluggedInto(ctx context.Context, r *registry, h *home, settings energySettings, f *findings) error {
	plugs := h.powerSensors()
	f.checked += len(plugs)
	if len(plugs) < 2 {
		return nil
	}

	ids := make([]string, 0, len(plugs))
	for _, p := range plugs {
		ids = append(ids, string(p.entity))
	}
	now := time.Now()
	got, err := r.ha.Recorder.StatisticsDuringPeriod(ctx, homeassistant.RecorderStatisticsDuringPeriodFields{StartTime: homeassistant.Time{Time: now.Add(-pluggedLookBack)}, EndTime: homeassistant.Time{Time: now}, Period: "5minute", StatisticIds: ids, Types: []string{"mean"}, Units: &homeassistant.DuringPeriodFieldsUnits{Power: "W"}})
	// a Home Assistant that does not know the command keeps no statistics
	if refused := new(client.CallError); errors.As(err, &refused) && refused.ErrName == "unknown_command" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the power of %s: %w", many(len(ids), "plug", "plugs"), err)
	}

	for _, p := range plugs {
		values := got.Answer[string(p.entity)]
		p.watts = make(map[int64]float64, len(values))
		for _, v := range values {
			p.watts[v.Start.Unix()] = v.Mean
			p.average += v.Mean / float64(len(values))
		}
		p.wiggle = wiggle(p.watts)
	}

	set := h.setUnder(settings)
	for _, down := range plugs {
		// the nearest plug it is under, as one under two in a row is under both
		var up *powerOf
		var jumps, matched int
		for _, maybe := range plugs {
			if maybe == down {
				continue
			}
			if n, m, ok := under(down, maybe); ok && (up == nil || maybe.average < up.average) {
				up, jumps, matched = maybe, n, m
			}
		}
		if up == nil || set[down.device.Id] == up.device.Id {
			continue
		}

		lower, upper := h.areaAndName(down.device), h.areaAndName(up.device)
		detail := fmt.Sprintf("each time the power through %s jumps, %s jumps the same way at the same moment (%d of its %d jumps in three days), and %s never draws less: %s looks plugged into %s. If it is, set it as a device under %s in the energy dashboard, so what it uses is not counted twice", lower, upper, matched, jumps, upper, lower, upper, upper)
		f.add(notice, "plugged_into", "device", string(down.device.Id), deviceName(down.device), h.areaName(down.device.AreaId), detail)
	}

	return nil
}

// under is whether down's power looks to go through up's plug: how many times down's jumped, how many of those up's jumped the same way at
// the same moment, and whether that is enough, with up never drawing less.
func under(down, up *powerOf) (jumps, matched int, ok bool) {
	least := max(jumpWatts, jumpOverOwn*down.wiggle, jumpOverOther*up.wiggle)

	both, over := 0, 0
	for at, w := range down.watts {
		other, ok := up.watts[at]
		if !ok {
			continue
		}
		both++
		if w > other+max(2, 0.05*w) {
			over++
		}

		// a jump is from one five minutes to the very next, read from both plugs
		before, had := down.watts[at-fiveMinutes]
		otherBefore, otherHad := up.watts[at-fiveMinutes]
		jumped, followed := w-before, other-otherBefore
		if !had || !otherHad || abs(jumped) < least {
			continue
		}
		jumps++
		if jumped*followed > 0 && abs(followed) >= abs(jumped)/2 && abs(followed) <= 3*abs(jumped) {
			matched++
		}
	}

	return jumps, matched, jumps >= enoughJumps && float64(matched) >= matchedShare*float64(jumps) && float64(over) < everOver*float64(both)
}

// wiggle is how much a plug's power usually changes from one five minutes to the next: the middle of all its changes.
func wiggle(watts map[int64]float64) float64 {
	var changes []float64
	for at, w := range watts {
		if before, ok := watts[at-fiveMinutes]; ok {
			changes = append(changes, abs(w-before))
		}
	}
	if len(changes) == 0 {
		return 0
	}
	slices.Sort(changes)

	return changes[len(changes)/2]
}

func abs(x float64) float64 {
	return max(x, -x)
}

// powerSensors is each device's power sensor, measured in watts or kilowatts and kept as statistics: the first by entity_id of a device with
// several.
func (h *home) powerSensors() []*powerOf {
	var out []*powerOf
	seen := map[homeassistant.DeviceID]bool{}
	for _, id := range h.entityIDs() {
		e, s := h.registered[id], h.state[id]
		if e == nil || s == nil || e.DeviceId == "" || e.DisabledBy != "" || seen[e.DeviceId] || domainOf(id) != "sensor" {
			continue
		}
		if text(s.Attributes["device_class"]) != "power" || text(s.Attributes["state_class"]) != "measurement" || !slices.Contains([]string{"W", "kW"}, text(s.Attributes["unit_of_measurement"])) {
			continue
		}

		if d := h.device[e.DeviceId]; d != nil {
			seen[e.DeviceId] = true
			out = append(out, &powerOf{device: d, entity: id})
		}
	}

	return out
}

// setUnder is the device each device in the energy dashboard is set under, by the devices of their meters.
func (h *home) setUnder(settings energySettings) map[homeassistant.DeviceID]homeassistant.DeviceID {
	deviceOf := func(meter string) homeassistant.DeviceID {
		if e := h.registered[homeassistant.EntityID(meter)]; e != nil {
			return e.DeviceId
		}

		return ""
	}

	out := map[homeassistant.DeviceID]homeassistant.DeviceID{}
	for _, d := range settings.Devices {
		if down, up := deviceOf(text(d["stat_consumption"])), deviceOf(text(d["included_in_stat"])); down != "" && up != "" {
			out[down] = up
		}
	}

	return out
}
