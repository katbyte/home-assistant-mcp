package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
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
// errNoZigbeeDevice is a device asked for by a name no Zigbee device has.
var errNoZigbeeDevice = errors.New("no Zigbee device is called")

var errNoZHA = errors.New("this Home Assistant does not run ZHA, Home Assistant's own Zigbee integration: integration_add with zha sets it up on a Zigbee radio. Devices from Zigbee2MQTT come over MQTT, and device_list finds them")

// zigbeeRow is one Zigbee device as zigbee_list gives it.
type zigbeeRow struct {
	ID           homeassistant.DeviceID `json:"id,omitempty"           jsonschema:"the device, as device_get takes it"`
	Name         string                 `json:"name"`
	Area         string                 `json:"area,omitempty"`
	Address      string                 `json:"address"                jsonschema:"its Zigbee address, which never changes"`
	Manufacturer string                 `json:"manufacturer,omitempty"`
	Model        string                 `json:"model,omitempty"`
	Role         string                 `json:"role"                   jsonschema:"coordinator: the radio itself; old_coordinator: a radio ZHA ran on before, left behind; router: passes messages on for the devices near it, as most on mains do; end_device: talks only through a router or the coordinator, as most on battery do"`
	Power        string                 `json:"power"                  jsonschema:"mains, or battery for any device that does not say it is on mains"`
	LQI          *int                   `json:"lqi,omitempty"          jsonschema:"how well the radio heard its last message, 0 to 255; under 50 is weak. For a device that reaches the network through a router, this is the router's link, and through_lqi its own"`
	RSSI         *int                   `json:"rssi,omitempty"         jsonschema:"how strong its last message was as the radio heard it, in dBm; under -80 is weak"`
	Through      string                 `json:"through,omitempty"      jsonschema:"for a device that does not pass messages on: the router or coordinator it reaches the network through, as that one last told ZHA"`
	ThroughLQI   *int                   `json:"through_lqi,omitempty"  jsonschema:"how well that router or coordinator hears it, 0 to 255; under 50 is weak"`
	Connected    int                    `json:"connected,omitempty"    jsonschema:"for a router or the coordinator: how many devices reach the network through it"`
	LastSeen     string                 `json:"last_seen,omitempty"    jsonschema:"when it was last heard from"`
	Available    bool                   `json:"available"              jsonschema:"it has been heard from lately enough: ZHA counts one as gone after quiet_after_mains or quiet_after_battery seconds"`
	Quirk        string                 `json:"quirk,omitempty"        jsonschema:"the fix ZHA applies to a device that does not follow the Zigbee standard, when it applies one"`

	// throughAt is the address of what it reaches the network through
	throughAt string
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
	Mapped            bool                        `json:"mapped"                  jsonschema:"ZHA has asked the routers who they hear since it started, which it does four hours after it starts and every four hours after, or at zigbee_scan. Until it has, no device says what it reaches the network through"`
}

// zigbeeLink is a device another one hears, or is heard by, as zigbee_links gives it.
type zigbeeLink struct {
	Name      string                 `json:"name,omitempty"      jsonschema:"absent for a device ZHA does not know"`
	ID        homeassistant.DeviceID `json:"id,omitempty"`
	Address   string                 `json:"address"`
	Role      string                 `json:"role"                jsonschema:"coordinator, router or end_device, as zigbee_list says"`
	Available *bool                  `json:"available,omitempty" jsonschema:"whether ZHA counts it as heard from lately; absent for a device ZHA does not know"`
	Link      string                 `json:"link"                jsonschema:"through: the device reaches the network through it; connected: it reaches the network through the device; was_through and was_connected: so it was before; neighbour: they hear each other"`
	Hears     *int                   `json:"hears,omitempty"     jsonschema:"how well the device hears it, 0 to 255, as the device said; under 50 is weak"`
	Heard     *int                   `json:"heard,omitempty"     jsonschema:"how well it hears the device, 0 to 255, as it said; under 50 is weak"`
}

// A link's kinds, from the device asked about, by what the two devices told ZHA of each other.
const (
	linkThrough      = "through"
	linkConnected    = "connected"
	linkWasThrough   = "was_through"
	linkWasConnected = "was_connected"
	linkNeighbour    = "neighbour"
)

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
		mcpregistry.PageIn
	}
	type out struct {
		Devices []zigbeeRow `json:"devices"`
		mcpregistry.PageOut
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
		o.Devices, o.PageOut = mcpregistry.Page(rows, in.PageIn)

		return nil, o, nil
	})

	type linksIn struct {
		Device string `json:"device" jsonschema:"the Zigbee device, by its name as zigbee_list shows it, its id, or its Zigbee address"`
	}
	type linksOut struct {
		Device zigbeeRow    `json:"device"`
		Links  []zigbeeLink `json:"links"  jsonschema:"what it reaches the network through first, then what reaches the network through it, then the rest by how well they are heard"`
		Mapped bool         `json:"mapped" jsonschema:"ZHA has asked the routers who they hear since it started; until it has, there are no links"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "zigbee_links",
		Description: "Show how one Zigbee device is linked to the rest of the network: the router or coordinator it reaches the network through, the devices that reach it through it, and each device it hears or is heard by and how well, as the routers last told ZHA. ZHA asks them four hours after it starts and every four hours after; zigbee_scan has it ask now.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in linksIn) (*mcp.CallToolResult, linksOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, linksOut{}, err
		}
		z, err := r.zigbee(ctx, h)
		if err != nil {
			return nil, linksOut{}, err
		}
		d, err := z.find(in.Device)
		if err != nil {
			return nil, linksOut{}, err
		}

		return nil, linksOut{Device: *d, Links: z.linksOf(d), Mapped: z.network.Mapped}, nil
	})

	type scanOut struct {
		Asked int    `json:"asked" jsonschema:"how many routers ZHA asks, the coordinator among them"`
		Takes string `json:"takes" jsonschema:"about how long it takes"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "zigbee_scan",
		Description: "Have ZHA ask every router on the Zigbee network, the coordinator among them, who it hears and how well, now rather than at its next look every four hours: after a device is paired or moved, to see what it reaches the network through. It answers once ZHA has started, with about how long it takes; zigbee_list and zigbee_links show what was found after that.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, scanOut, error) {
		h, err := r.home(ctx)
		if err != nil {
			return nil, scanOut{}, err
		}
		z, err := r.zigbee(ctx, h)
		if err != nil {
			return nil, scanOut{}, err
		}

		// ZHA starts the scan and never answers, so the asking is given a moment to be refused and then counts as sent
		asking, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err = r.ha.ZhaTopology.Update(asking)
		cancel()
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return nil, scanOut{}, fmt.Errorf("asking ZHA to look at the network: %w", err)
		}

		asked := z.network.Routers + 1

		return nil, scanOut{Asked: asked, Takes: about(time.Duration(asked) * secondsARouter * time.Second)}, nil
	})

	type attributesIn struct {
		Device  string `json:"device"            jsonschema:"the device, by name as zigbee_list shows it, id or Zigbee address"`
		Cluster string `json:"cluster,omitempty" jsonschema:"only this cluster, by name such as power or occupancy, or number such as 0x0001"`
	}
	type attributesOut struct {
		Device   string          `json:"device"`
		LastSeen string          `json:"last_seen,omitempty" jsonschema:"when ZHA last heard from it; the values are as they were then or before"`
		Clusters []zigbeeCluster `json:"clusters"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "zigbee_attributes",
		Description: "A Zigbee device's settings and readings as ZHA last heard them, cluster by cluster, such as a motion sensor's sensitivity or a battery's voltage, as Manage Zigbee device shows them. Read from what ZHA keeps, so a sleeping device is never woken, and a value may be old.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in attributesIn) (*mcp.CallToolResult, attributesOut, error) {
		out := attributesOut{Clusters: []zigbeeCluster{}}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		z, err := r.zigbee(ctx, h)
		if err != nil {
			return nil, out, err
		}
		d, err := z.find(in.Device)
		if err != nil {
			return nil, out, err
		}
		reg := h.device[d.ID]
		if reg == nil {
			return nil, out, fmt.Errorf("%q is not in Home Assistant's devices, so ZHA has nothing kept of it", d.Name)
		}

		got, err := r.web.Diagnostics.GetDiagnosticsByDTypeByDIdBySubTypeBySubId(ctx, "config_entry", string(reg.PrimaryConfigEntry), "device", string(d.ID))
		if err != nil {
			return nil, out, fmt.Errorf("reading what ZHA keeps of %q: %w", d.Name, err)
		}
		raw, err := json.Marshal(got.Data)
		if err != nil {
			return nil, out, err
		}
		var kept zigbeeKept
		if err := json.Unmarshal(raw, &kept); err != nil {
			return nil, out, fmt.Errorf("reading what ZHA keeps of %q: %w", d.Name, err)
		}

		out.Device, out.LastSeen, out.Clusters = d.Name, r.clock(ctx).told(kept.LastSeen), kept.clusters(in.Cluster)
		if in.Cluster != "" && len(out.Clusters) == 0 {
			return nil, out, fmt.Errorf("%q has no cluster %q: without cluster, every one with a value is shown", d.Name, in.Cluster)
		}

		return nil, out, nil
	})
}

// zigbeeKept is what ZHA keeps of a device, as its diagnostics give it: when it was last heard from, and each endpoint's clusters with the
// values it last heard.
type zigbeeKept struct {
	LastSeen  string `json:"last_seen"`
	Endpoints map[string]struct {
		In  []keptCluster `json:"in_clusters"`
		Out []keptCluster `json:"out_clusters"`
	} `json:"endpoints"`
}

// keptCluster is one cluster as ZHA's diagnostics give it.
type keptCluster struct {
	ID         string `json:"cluster_id"`
	Name       string `json:"endpoint_attribute"`
	Attributes []struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Value any    `json:"value"`
	} `json:"attributes"`
}

// zigbeeCluster is one cluster of a device with the values ZHA last heard of it.
type zigbeeCluster struct {
	Cluster    string            `json:"cluster"`
	ID         string            `json:"id"`
	Endpoint   int               `json:"endpoint"`
	Direction  string            `json:"direction"  jsonschema:"in when the device keeps it, such as a sensor's readings; out when it sends it, such as a remote's on/off"`
	Attributes []zigbeeAttribute `json:"attributes"`
}

// zigbeeAttribute is one value of a cluster.
type zigbeeAttribute struct {
	Name  string `json:"name"`
	ID    string `json:"id"`
	Value any    `json:"value"`
}

// clusters is the clusters with a value, endpoint by endpoint, or the one asked for, by name or number, with or without one.
func (k zigbeeKept) clusters(asked string) []zigbeeCluster {
	endpoints := slices.SortedFunc(maps.Keys(k.Endpoints), func(a, b string) int { return cmp.Compare(numberOf(a), numberOf(b)) })
	var out []zigbeeCluster
	for _, ep := range endpoints {
		for direction, clusters := range map[string][]keptCluster{"in": k.Endpoints[ep].In, "out": k.Endpoints[ep].Out} {
			for _, c := range clusters {
				if asked != "" && !strings.EqualFold(c.Name, asked) && !sameNumber(c.ID, asked) {
					continue
				}
				one := zigbeeCluster{Cluster: c.Name, ID: c.ID, Endpoint: numberOf(ep), Direction: direction, Attributes: []zigbeeAttribute{}}
				for _, a := range c.Attributes {
					if a.Value != nil {
						one.Attributes = append(one.Attributes, zigbeeAttribute{Name: a.Name, ID: a.ID, Value: a.Value})
					}
				}
				if asked != "" || len(one.Attributes) > 0 {
					out = append(out, one)
				}
			}
		}
	}
	slices.SortStableFunc(out, func(a, b zigbeeCluster) int {
		return cmp.Or(cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Direction, b.Direction), cmp.Compare(a.ID, b.ID))
	})

	return out
}

// numberOf is a number written in decimal, or in hex after 0x, or -1 when it is not one.
func numberOf(text string) int {
	n, err := strconv.ParseInt(text, 0, 32)
	if err != nil {
		return -1
	}

	return int(n)
}

// sameNumber is whether two numbers written in decimal or hex are one.
func sameNumber(a, b string) bool { return numberOf(a) >= 0 && numberOf(a) == numberOf(b) }

// secondsARouter is about how long ZHA takes to ask one router who it hears: a request or two, each followed by a pause of a second or so.
const secondsARouter = 4

// about is a wait said roughly, as "about 40 seconds" or "about 3 minutes".
func about(d time.Duration) string {
	if d < time.Minute {
		return "about " + many(int(d.Round(10*time.Second)/time.Second), "second", "seconds")
	}

	return "about " + many(int(d.Round(time.Minute)/time.Minute), "minute", "minutes")
}

// zigbee is what ZHA says of its network and the devices on it, and who each router last said it hears, by its address.
type zigbee struct {
	network zigbeeNetwork
	devices []zigbeeRow
	heard   map[string][]homeassistant.ZhaDevicesResultItemNeighborsItem
}

// zigbee reads ZHA's network, its settings and its devices; errNoZHA when it does not run.
func (r *registry) zigbee(ctx context.Context, h *home) (*zigbee, error) {
	devices, err := r.ha.Zha.Devices(ctx)
	if client.IsRefusedCall(err, "unknown_command") {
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

	z := &zigbee{heard: map[string][]homeassistant.ZhaDevicesResultItemNeighborsItem{}}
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
		n.NewestBackup = h.clock.stamp(newest)
	}

	for _, d := range devices.Answer {
		row := zigbeeRow{ID: d.DeviceRegId, Name: d.Name, Address: d.Ieee, Manufacturer: d.Manufacturer, Model: d.Model, LastSeen: h.clock.told(d.LastSeen), Available: d.Available, LQI: d.Lqi, RSSI: d.Rssi}
		row.Role, row.Power = roleOf(d.DeviceType), "battery"
		// ZHA keeps the radio it ran on before when it moves to a new one
		if row.Role == "coordinator" && !d.ActiveCoordinator {
			row.Role = "old_coordinator"
		}
		// ZHA says "Battery or Unknown" of every device that does not say it is on mains, and waits for it as for one on battery
		if d.PowerSource == "Mains" {
			row.Power = "mains"
		}
		if d.QuirkApplied {
			row.Quirk = d.QuirkClass
		}
		if len(d.Neighbors) > 0 {
			z.heard[d.Ieee], n.Mapped = d.Neighbors, true
		}
		if reg := h.device[d.DeviceRegId]; reg != nil {
			row.Name, row.Area = deviceName(reg), h.areaName(reg.AreaId)
		}
		// ZHA names the radio by its maker and model, with a space before the model when it has no maker
		row.Name = strings.TrimSpace(row.Name)
		z.devices = append(z.devices, row)

		if row.Role == "coordinator" || row.Role == "old_coordinator" {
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
	z.through()

	return z, nil
}

// routes is whether a device passes messages on for others, as the coordinator and routers do.
func routes(role string) bool { return role == "coordinator" || role == "router" }

// lqiOf is a link's quality as ZHA writes it, a number in text, or nil when it is not one.
func lqiOf(text string) *int {
	n, err := strconv.Atoi(text)
	if err != nil {
		return nil
	}

	return &n
}

// row is the device at an address, or nil for one ZHA does not know.
func (z *zigbee) row(address string) *zigbeeRow {
	for i := range z.devices {
		if strings.EqualFold(z.devices[i].Address, address) {
			return &z.devices[i]
		}
	}

	return nil
}

// through finds what each device that does not pass messages on reaches the network through: the router or coordinator that calls it its child,
// the one hearing it best when the tables of two still do, as one it left may not have been asked again since.
func (z *zigbee) through() {
	for _, router := range slices.Sorted(maps.Keys(z.heard)) {
		parent := z.row(router)
		if parent == nil {
			continue
		}
		for _, nb := range z.heard[router] {
			child := z.row(nb.Ieee)
			if child == nil || routes(child.Role) || nb.Relationship != "Child" {
				continue
			}
			lqi := lqiOf(nb.Lqi)
			if child.throughAt != "" && (lqi == nil || child.ThroughLQI != nil && *child.ThroughLQI >= *lqi) {
				continue
			}
			if was := z.row(child.throughAt); was != nil {
				was.Connected--
			}
			child.Through, child.ThroughLQI, child.throughAt = parent.Name, lqi, parent.Address
			parent.Connected++
		}
	}
}

// find is the device asked for by its name, its id or its Zigbee address.
func (z *zigbee) find(asked string) (*zigbeeRow, error) {
	var named []*zigbeeRow
	for i := range z.devices {
		d := &z.devices[i]
		if string(d.ID) == asked || strings.EqualFold(d.Address, asked) {
			return d, nil
		}
		if strings.EqualFold(d.Name, asked) {
			named = append(named, d)
		}
	}

	switch len(named) {
	case 0:
		return nil, fmt.Errorf("%w %q: zigbee_list lists them", errNoZigbeeDevice, asked)
	case 1:
		return named[0], nil
	}
	addresses := make([]string, 0, len(named))
	for _, d := range named {
		addresses = append(addresses, d.Address)
	}

	return nil, fmt.Errorf("%d Zigbee devices are called %q: ask for one by its address, %s", len(named), asked, strings.Join(addresses, " or "))
}

// linksOf is each device a device hears or is heard by, from what the routers last told ZHA, merged by the other device.
func (z *zigbee) linksOf(d *zigbeeRow) []zigbeeLink {
	// each link is changed through the pointer it is given before the next is added
	out, at := []zigbeeLink{}, map[string]int{}
	link := func(address string, entry homeassistant.ZhaDevicesResultItemNeighborsItem) *zigbeeLink {
		key := strings.ToLower(address)
		if i, ok := at[key]; ok {
			return &out[i]
		}
		l := zigbeeLink{Address: address, Role: roleOf(entry.DeviceType), Link: linkNeighbour}
		if other := z.row(address); other != nil {
			l.Name, l.ID, l.Role, l.Available = other.Name, other.ID, other.Role, new(other.Available)
		}
		at[key] = len(out)
		out = append(out, l)

		return &out[len(out)-1]
	}
	// a child of the device is one that reaches the network through it, and the device is a child of the one it reaches it through
	kind := func(relationship string, child *zigbeeRow, now, was string) string {
		if child == nil || routes(child.Role) {
			return ""
		}
		switch relationship {
		case "Child":
			return now
		case "PreviousChild":
			return was
		}

		return ""
	}

	// who it hears, as it said
	for _, nb := range z.heard[d.Address] {
		if strings.EqualFold(nb.Ieee, d.Address) {
			continue
		}
		l := link(nb.Ieee, nb)
		l.Hears = lqiOf(nb.Lqi)
		// a child that has since been found reaching the network through another was this one's before
		child := z.row(nb.Ieee)
		k := kind(nb.Relationship, child, linkConnected, linkWasConnected)
		if k == linkConnected && !strings.EqualFold(child.throughAt, d.Address) {
			k = linkWasConnected
		}
		l.Link = cmp.Or(k, l.Link)
	}
	// who hears it, as each said
	for _, router := range slices.Sorted(maps.Keys(z.heard)) {
		if strings.EqualFold(router, d.Address) {
			continue
		}
		for _, nb := range z.heard[router] {
			if !strings.EqualFold(nb.Ieee, d.Address) {
				continue
			}
			l := link(router, homeassistant.ZhaDevicesResultItemNeighborsItem{DeviceType: deviceTypeOf(z.row(router))})
			l.Heard = lqiOf(nb.Lqi)
			k := kind(nb.Relationship, d, linkThrough, linkWasThrough)
			if k == linkThrough && !strings.EqualFold(d.throughAt, router) {
				k = linkWasThrough
			}
			if k != "" && (l.Link == linkNeighbour || k == linkThrough) {
				l.Link = k
			}
		}
	}

	order := map[string]int{linkThrough: 0, linkConnected: 1, linkNeighbour: 2, linkWasThrough: 3, linkWasConnected: 4}
	slices.SortFunc(out, func(a, b zigbeeLink) int {
		return cmp.Or(cmp.Compare(order[a.Link], order[b.Link]), -cmp.Compare(bestOf(a), bestOf(b)), cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Address, b.Address))
	})

	return out
}

// deviceTypeOf is a known device's role as ZHA words it, for a link to a router that told ZHA who it hears.
func deviceTypeOf(d *zigbeeRow) string {
	if d == nil {
		return "Router"
	}
	switch d.Role {
	case "coordinator":
		return "Coordinator"
	case "end_device":
		return "EndDevice"
	}

	return "Router"
}

// bestOf is how well a link is heard the better way round, or -1 for not at all.
func bestOf(l zigbeeLink) int {
	best := -1
	for _, lqi := range []*int{l.Hears, l.Heard} {
		if lqi != nil && *lqi > best {
			best = *lqi
		}
	}

	return best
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
		switch d.Role {
		case "coordinator":
			continue
		case "old_coordinator":
			f.add(notice, "old_radio", "device", string(d.ID), d.Name, d.Area, fmt.Sprintf("the Zigbee device %q is a radio ZHA ran on before, last heard %s: it is left behind, and zigbee_remove takes it off", d.Name, cmp.Or(d.LastSeen, "never")))

			continue
		}

		if !d.Available {
			wait := quietAfter(z.network.QuietAfterMains)
			why := "it is off, unplugged, or out of reach of the network"
			if d.Power == "battery" {
				wait, why = quietAfter(z.network.QuietAfterBattery), "its battery may be flat, or it is out of reach of the network"
			}
			detail := fmt.Sprintf("the Zigbee device %q has not been heard from since %s, longer than the %s ZHA waits for a device on %s: %s", d.Name, cmp.Or(d.LastSeen, "it joined"), wait, d.Power, why)
			if parent := z.row(d.throughAt); parent != nil && !parent.Available {
				detail += fmt.Sprintf(". It reached the network through %q, which is gone too: bring that back first", parent.Name)
			}
			if d.Connected > 0 {
				detail += fmt.Sprintf(". %s reached the network through it", many(d.Connected, "device", "devices"))
			}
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

// weak is whether a device is heard badly: by what it reaches the network through, where that is known, as the radio hears only the last step.
func weak(d zigbeeRow) bool {
	if d.ThroughLQI != nil {
		return *d.ThroughLQI < weakLQI
	}

	return (d.LQI != nil && *d.LQI < weakLQI) || (d.RSSI != nil && *d.RSSI < weakRSSI)
}

// heard is how well a device is heard, as "link quality 35 of 255, by "Hall Plug", which it reaches the network through" or "link quality 35
// of 255, signal -89 dBm".
func heard(d zigbeeRow) string {
	if d.ThroughLQI != nil {
		return fmt.Sprintf("link quality %d of 255, by %q, which it reaches the network through", *d.ThroughLQI, d.Through)
	}

	var said []string
	if d.LQI != nil {
		said = append(said, fmt.Sprintf("link quality %d of 255", *d.LQI))
	}
	if d.RSSI != nil {
		said = append(said, fmt.Sprintf("signal %d dBm", *d.RSSI))
	}

	return strings.Join(said, ", ")
}
