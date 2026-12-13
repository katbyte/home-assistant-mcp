package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// A device heard this badly is one whose messages are likely to be lost: link quality runs from 0 to 255 and signal strength is in dBm, and
// radios differ in how they rate the first, so either one low is enough.
const (
	weakLQI  = 50
	weakRSSI = -80
)

// errNoZHA is a Home Assistant that does not run ZHA, whose commands it has never heard of.
var errNoZHA = errors.New("this Home Assistant does not run ZHA, Home Assistant's own Zigbee integration: integration_add with zha sets it up on a Zigbee radio. Devices from Zigbee2MQTT come over MQTT, and device_list finds them")

// zigbeeRow is one Zigbee device as zigbee_list gives it.
type zigbeeRow struct {
	ID           homeassistant.DeviceID `json:"id,omitempty"           jsonschema:"the device, as device_get takes it"`
	Name         string                 `json:"name"`
	Area         string                 `json:"area,omitempty"`
	Address      string                 `json:"address"                jsonschema:"its Zigbee address, which never changes"`
	Manufacturer string                 `json:"manufacturer,omitempty"`
	Model        string                 `json:"model,omitempty"`
	Role         string                 `json:"role"                   jsonschema:"coordinator: the radio itself; router: passes messages on for the devices near it, as most on mains do; end_device: talks only through a router or the coordinator, as most on battery do"`
	Power        string                 `json:"power"                  jsonschema:"mains, or battery for any device that does not say it is on mains"`
	LQI          *int                   `json:"lqi,omitempty"          jsonschema:"how well its last message was heard, 0 to 255, from the router or coordinator it came through; under 50 is weak"`
	RSSI         *int                   `json:"rssi,omitempty"         jsonschema:"how strong its last message was, in dBm; under -80 is weak"`
	LastSeen     string                 `json:"last_seen,omitempty"    jsonschema:"when it was last heard from, in the Home Assistant machine's own time"`
	Available    bool                   `json:"available"              jsonschema:"it has been heard from lately enough: ZHA counts one as gone after quiet_after_mains or quiet_after_battery seconds"`
	Quirk        string                 `json:"quirk,omitempty"        jsonschema:"the fix ZHA applies to a device that does not follow the Zigbee standard, when it applies one"`
}

// zigbeeNetwork is what zigbee_get gives.
type zigbeeNetwork struct {
	EntryID           homeassistant.ConfigEntryID `json:"entry_id"                jsonschema:"ZHA's setup, as integration_list and integration_reload take it"`
	Radio             string                      `json:"radio"                   jsonschema:"the kind of radio, as ZHA names it: ezsp for Silicon Labs, znp for Texas Instruments, deconz, zigate, xbee or ziggurat"`
	Path              string                      `json:"path"                    jsonschema:"where ZHA reaches the radio: a serial port, or socket:// and an address for one on the network"`
	Coordinator       string                      `json:"coordinator,omitempty"   jsonschema:"the radio's Zigbee address"`
	Model             string                      `json:"model,omitempty"`
	Manufacturer      string                      `json:"manufacturer,omitempty"`
	Firmware          string                      `json:"firmware,omitempty"      jsonschema:"the radio's firmware, as it says"`
	Channel           int                         `json:"channel"                 jsonschema:"the Zigbee channel, 11 to 26; 15, 20 and 25 sit between the busiest Wi-Fi channels"`
	PanID             string                      `json:"pan_id"                  jsonschema:"the network's short id"`
	ExtendedPanID     string                      `json:"extended_pan_id"         jsonschema:"the network's long id"`
	Devices           int                         `json:"devices"                 jsonschema:"how many devices are on the network, the coordinator left out"`
	Unavailable       int                         `json:"unavailable"             jsonschema:"how many of them ZHA counts as gone"`
	Routers           int                         `json:"routers"                 jsonschema:"how many of them pass messages on for others"`
	QuietAfterMains   int                         `json:"quiet_after_mains"       jsonschema:"seconds ZHA waits to hear from a device on mains before it counts it as gone"`
	QuietAfterBattery int                         `json:"quiet_after_battery"     jsonschema:"seconds ZHA waits to hear from a device on battery before it counts it as gone"`
	Backups           int                         `json:"backups"                 jsonschema:"how many backups of the network ZHA keeps, which it makes on its own"`
	NewestBackup      string                      `json:"newest_backup,omitempty" jsonschema:"when the newest was made"`
}

func registerZigbeeTools(r *registry) {
	add(r, readTool, &mcp.Tool{
		Name:        "zigbee_get",
		Description: "Describe the Zigbee network ZHA runs: the radio, where it is reached and its firmware, the channel and the network's ids, how many devices are on it and how many ZHA counts as gone, how long it waits before it does, and its backups. The network's keys are never given.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, zigbeeNetwork, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, zigbeeNetwork{}, err
		}
		z, err := r.zigbee(ctx, h)
		if err != nil {
			return nil, zigbeeNetwork{}, err
		}

		return nil, z.network, nil
	})

	type in struct {
		Query string `json:"query,omitempty" jsonschema:"only devices with this in their name, whatever its case"`
		Area  string `json:"area,omitempty"  jsonschema:"only devices in this area, by its name or area_id; none for devices in no area"`
		pageIn
	}
	type out struct {
		Devices []zigbeeRow `json:"devices"`
		pageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "zigbee_list",
		Description: "List the devices on the Zigbee network ZHA runs: what each is, whether it passes messages on for others, mains or battery, how well its last message was heard, when it was last heard from and whether ZHA counts it as gone. The coordinator, the radio itself, comes first; the rest are sorted by name.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in in) (*mcp.CallToolResult, out, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, out{}, err
		}
		z, err := r.zigbee(ctx, h)
		if err != nil {
			return nil, out{}, err
		}

		rows := []zigbeeRow{}
		for _, row := range z.devices {
			areaID := ""
			if d := h.device[row.ID]; d != nil {
				areaID = string(d.AreaId)
			}
			if has(in.Query, row.Name) && inArea(in.Area, areaID, row.Area) {
				rows = append(rows, row)
			}
		}

		var o out
		o.Devices, o.pageOut = pageRows(rows, in.pageIn)

		return nil, o, nil
	})
}

// zigbee is what ZHA says of its network and the devices on it.
type zigbee struct {
	network zigbeeNetwork
	devices []zigbeeRow
}

// zigbee reads ZHA's network, its settings and its devices; errNoZHA when it does not run.
func (r *registry) zigbee(ctx context.Context, h *home) (*zigbee, error) {
	devices, err := r.ha.Zha.Devices(ctx)
	if refused := new(client.CallError); errors.As(err, &refused) && refused.ErrName == "unknown_command" {
		return nil, errNoZHA
	}
	if err != nil {
		return nil, fmt.Errorf("reading ZHA's devices: %w", err)
	}
	settings, err := r.ha.ZhaNetwork.Settings(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading ZHA's network: %w", err)
	}
	options, err := r.ha.Zha.Configuration(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading ZHA's settings: %w", err)
	}
	backups, err := r.ha.ZhaNetworkBackups.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading ZHA's backups: %w", err)
	}

	z := &zigbee{}
	n := &z.network
	for _, e := range h.entries {
		if e.Domain == "zha" && e.State == homeassistant.ConfigEntryStateLoaded {
			n.EntryID = e.EntryId
		}
	}

	// the network's keys are in what ZHA answers, and are never read from it
	if s := settings.ZhaNetworkSettingsResult; s != nil {
		n.Radio = s.RadioType
		if s.Device != nil {
			n.Path = s.Device.Path
		}
		if s.Settings != nil && s.Settings.NodeInfo != nil {
			node := s.Settings.NodeInfo
			n.Coordinator, n.Model, n.Manufacturer, n.Firmware = node.Ieee, node.Model, node.Manufacturer, node.Version
		}
		if s.Settings != nil && s.Settings.NetworkInfo != nil {
			net := s.Settings.NetworkInfo
			n.Channel, n.PanID, n.ExtendedPanID = net.Channel, net.PanId, net.ExtendedPanId
		}
	}
	if o := options.ZhaConfigurationResult; o != nil && o.Data != nil && o.Data.ZhaOptions != nil {
		n.QuietAfterMains, n.QuietAfterBattery = o.Data.ZhaOptions.ConsiderUnavailableMains, o.Data.ZhaOptions.ConsiderUnavailableBattery
	}
	n.Backups = len(backups.Answer)
	var newest time.Time
	for _, b := range backups.Answer {
		if b.BackupTime.After(newest) {
			newest = b.BackupTime.Time
		}
	}
	if !newest.IsZero() {
		n.NewestBackup = newest.Format(time.RFC3339)
	}

	for _, d := range devices.Answer {
		row := zigbeeRow{ID: d.DeviceRegId, Name: d.Name, Address: d.Ieee, Manufacturer: d.Manufacturer, Model: d.Model, LastSeen: d.LastSeen, Available: d.Available, LQI: d.Lqi, RSSI: d.Rssi}
		row.Role, row.Power = roleOf(d.DeviceType), "battery"
		// ZHA says "Battery or Unknown" of every device that does not say it is on mains, and waits for it as for one on battery
		if d.PowerSource == "Mains" {
			row.Power = "mains"
		}
		if d.QuirkApplied {
			row.Quirk = d.QuirkClass
		}
		if reg := h.device[d.DeviceRegId]; reg != nil {
			row.Name, row.Area = deviceName(reg), h.areaName(reg.AreaId)
		}
		z.devices = append(z.devices, row)

		if row.Role == "coordinator" {
			continue
		}
		n.Devices++
		if !row.Available {
			n.Unavailable++
		}
		if row.Role == "router" {
			n.Routers++
		}
	}
	slices.SortFunc(z.devices, func(a, b zigbeeRow) int {
		return cmp.Or(-cmp.Compare(boolInt(a.Role == "coordinator"), boolInt(b.Role == "coordinator")), cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Address, b.Address))
	})

	return z, nil
}

// roleOf is a device's part in the network, as zigbee_list gives it, from ZHA's word for it.
func roleOf(deviceType string) string {
	switch deviceType {
	case "Coordinator":
		return "coordinator"
	case "Router":
		return "router"
	case "EndDevice":
		return "end_device"
	}

	return strings.ToLower(deviceType)
}

func boolInt(b bool) int {
	if b {
		return 1
	}

	return 0
}

// quietAfter is how long ZHA waits to hear from a device before it counts it as gone, said as people say it.
func quietAfter(seconds int) string {
	d := time.Duration(seconds) * time.Second
	switch {
	case d%time.Hour == 0:
		return many(int(d/time.Hour), "hour", "hours")
	case d%time.Minute == 0:
		return many(int(d/time.Minute), "minute", "minutes")
	}

	return many(seconds, "second", "seconds")
}

func auditZigbee(ctx context.Context, r *registry, h *home, _ auditOptions) (*findings, error) {
	z, err := r.zigbee(ctx, h)
	if errors.Is(err, errNoZHA) {
		return &findings{}, nil
	}
	if err != nil {
		return nil, err
	}

	f := &findings{checked: z.network.Devices}
	for _, d := range z.devices {
		if d.Role == "coordinator" {
			continue
		}

		if !d.Available {
			wait := quietAfter(z.network.QuietAfterMains)
			why := "it is off, unplugged, or out of reach of the network"
			if d.Power == "battery" {
				wait, why = quietAfter(z.network.QuietAfterBattery), "its battery may be flat, or it is out of reach of the network"
			}
			detail := fmt.Sprintf("the Zigbee device %q has not been heard from since %s, longer than the %s ZHA waits for a device on %s: %s", d.Name, cmp.Or(d.LastSeen, "it joined"), wait, d.Power, why)
			// audit_devices says the same of a device whose every entity is unavailable
			f.all = append(f.all, auditFinding{Severity: warning, Check: "quiet", Kind: "device", ID: string(d.ID), Name: d.Name, Area: d.Area, Detail: detail, coveredBy: key("device", string(d.ID), "unreachable")})

			continue
		}

		if weak(d) {
			f.add(notice, "weak_signal", "device", string(d.ID), d.Name, d.Area, fmt.Sprintf("the Zigbee device %q was last heard weakly (%s), so its messages may be lost: a router nearer to it, such as any Zigbee plug or bulb on mains, gives it a better path", d.Name, heard(d)))
		}
	}

	return f, nil
}

// weak is whether a device's last message was heard badly.
func weak(d zigbeeRow) bool {
	return (d.LQI != nil && *d.LQI < weakLQI) || (d.RSSI != nil && *d.RSSI < weakRSSI)
}

// heard is how well a device's last message was heard, as "link quality 35, signal -89 dBm".
func heard(d zigbeeRow) string {
	var said []string
	if d.LQI != nil {
		said = append(said, fmt.Sprintf("link quality %d of 255", *d.LQI))
	}
	if d.RSSI != nil {
		said = append(said, fmt.Sprintf("signal %d dBm", *d.RSSI))
	}

	return strings.Join(said, ", ")
}
