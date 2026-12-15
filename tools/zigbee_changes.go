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
	"sync"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// registerZigbeeChanges adds the tools that change the Zigbee network: pairing and removing devices, setting one up again, binding one to
// another, backing the network up, and how long ZHA waits before it counts a device as gone.
func registerZigbeeChanges(r *registry) {
	type permitIn struct {
		Through string `json:"through,omitempty" jsonschema:"the router or coordinator to join through, by name as zigbee_list shows it, id or Zigbee address: only it lets devices join, so a device paired where it will live joins through the router beside it. Without it, any router does"`
		Seconds int    `json:"seconds,omitempty" jsonschema:"how long devices may join, 1 to 254; 60 unless given"`
		dryRunIn
	}
	type permitOut struct {
		Changed bool           `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string       `json:"changes"`
		Joined  []joinedDevice `json:"joined"  jsonschema:"the devices that joined while it waited"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "zigbee_permit",
		Description: "Let devices join the Zigbee network for a while, through one router or the coordinator, or through any router, then wait for one to join: put the device in pairing mode once this is called. It answers once a device has joined and ZHA has set it up, and stops letting others join then, or when the time is up, with what joined.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in permitIn) (*mcp.CallToolResult, permitOut, error) {
		out := permitOut{Changes: []string{}, Joined: []joinedDevice{}}
		seconds := cmp.Or(in.Seconds, joinSeconds)
		if seconds < 1 || seconds > joinLongest {
			return nil, out, fmt.Errorf("seconds is %d: ZHA lets devices join for 1 to %d", seconds, joinLongest)
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		z, err := r.zigbee(ctx, h)
		if err != nil {
			return nil, out, err
		}

		fields, where := map[string]any{"duration": seconds}, "through any router"
		if in.Through != "" {
			var d *zigbeeRow
			if d, err = z.find(in.Through); err != nil {
				return nil, out, err
			}
			switch {
			case !routes(d.Role):
				return nil, out, fmt.Errorf("%q does not pass messages on, so no device can join through it: name a router, such as a Zigbee plug or bulb on mains, or the coordinator", d.Name)
			case !d.Available:
				return nil, out, fmt.Errorf("%q has not been heard from lately, so no device can join through it: zigbee_links shows the routers near it", d.Name)
			}
			fields["ieee"], where = d.Address, fmt.Sprintf("through %q", d.Name)
		}

		done := &changes{dry: in.DryRun}
		if !done.did("let devices join the Zigbee network %s for %s", where, many(seconds, "second", "seconds")) {
			out.Changed, out.Changes = true, done.list()

			return nil, out, nil
		}

		j := &joining{ready: make(chan struct{}, 1)}
		sub, err := r.conn.Subscribe(ctx, "zha/devices/permit", fields, j.heard)
		if err != nil {
			return nil, out, fmt.Errorf("letting devices join: %w", err)
		}
		closing := context.WithoutCancel(ctx)
		defer func() { _ = sub.Close(closing) }()

		window := time.NewTimer(time.Duration(seconds) * time.Second)
		defer window.Stop()
		ended := false
		select {
		case <-j.ready:
		case <-window.C:
			ended = true
		case <-ctx.Done():
		}

		// one device at a time: no other joins unasked once the one being paired has, nor any once the caller has gone
		if !ended {
			stop := maps.Clone(fields)
			stop["duration"] = 0
			if _, err := r.ha.Core.CallService(closing, homeassistant.CallServiceFields{Domain: "zha", Service: "permit", ServiceData: stop}); err != nil {
				return nil, out, fmt.Errorf("stopping devices joining before the time was up failed, so they may until it is: %w", err)
			}
			if ctx.Err() == nil {
				done.did("stopped letting devices join once one had joined")
			}
		}
		j.settle(ctx)

		out.Joined = j.devices()
		if now, err := r.home(closing); err == nil {
			for i, d := range out.Joined {
				if reg := now.device[d.ID]; reg != nil {
					out.Joined[i].Name = deviceName(reg)
				}
			}
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, ctx.Err()
	})

	type zigbeeRemoveIn struct {
		Devices []string `json:"devices" jsonschema:"the Zigbee devices, by name as zigbee_list shows them, id or Zigbee address"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "zigbee_remove",
		Description: "Remove devices from the Zigbee network with all their entities, as Remove on a ZHA device's page does: ZHA tells each to leave and forgets it, and one asleep or gone is forgotten all the same. One removed joins again only once it is reset and paired, with zigbee_permit. Every one asked for is found before any is removed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in zigbeeRemoveIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		if len(in.Devices) == 0 {
			return nil, out, errors.New("name the Zigbee devices to remove")
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		z, err := r.zigbee(ctx, h)
		if err != nil {
			return nil, out, err
		}
		var asked []*zigbeeRow
		for _, name := range in.Devices {
			d, err := z.find(name)
			switch {
			case err != nil:
				return nil, out, err
			case d.Role == "coordinator":
				return nil, out, fmt.Errorf("%q is the coordinator, the radio itself, which is never removed", d.Name)
			}
			if !slices.Contains(asked, d) {
				asked = append(asked, d)
			}
		}

		done := &changes{dry: in.DryRun}
		for _, d := range asked {
			if !done.did("removed %s (%s) from the Zigbee network, and its %s", d.Name, d.Address, many(h.entitiesByDevice()[d.ID], "entity", "entities")) {
				continue
			}
			if _, err := r.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "zha", Service: "remove", ServiceData: map[string]any{"ieee": d.Address}}); err != nil {
				return nil, out, fmt.Errorf("removing %s: %w", d.Name, err)
			}
		}
		if !in.DryRun {
			if err := r.forgotten(ctx, asked); err != nil {
				return nil, out, err
			}
		}
		out.Changes, out.Changed = done.list(), len(done.said) > 0

		return nil, out, nil
	})

	type reconfigureIn struct {
		Device string `json:"device" jsonschema:"the device, by name as zigbee_list shows it, id or Zigbee address"`
		dryRunIn
	}
	type reconfigureOut struct {
		Changed  bool                  `json:"changed"  jsonschema:"something was changed; with a dry run, something would be"`
		Changes  []string              `json:"changes"`
		Clusters []reconfiguredCluster `json:"clusters" jsonschema:"what the device took, cluster by cluster"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "zigbee_reconfigure",
		Description: "Set a Zigbee device up again, as Reconfigure on its page does: ZHA asks it what it is once more, has it send its news to the radio, and tells it how often to report each value. It mends a device that joined and stopped reporting, without pairing it again. A device on battery sleeps, so press its button to wake it just before; one that does not answer is an error.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in reconfigureIn) (*mcp.CallToolResult, reconfigureOut, error) {
		out := reconfigureOut{Changes: []string{}, Clusters: []reconfiguredCluster{}}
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
		if d.Role == "coordinator" {
			return nil, out, fmt.Errorf("%q is the coordinator, the radio itself, which ZHA never sets up again", d.Name)
		}

		done := &changes{dry: in.DryRun}
		out.Changed = true
		if !done.did("set %q up again", d.Name) {
			out.Changes = done.list()

			return nil, out, nil
		}
		c := &reconfiguring{finished: make(chan struct{})}
		sub, err := r.conn.Subscribe(ctx, "zha/devices/reconfigure", map[string]any{"ieee": d.Address}, c.heard)
		if err != nil {
			return nil, out, fmt.Errorf("setting %q up again: %w", d.Name, err)
		}
		defer func() { _ = sub.Close(context.WithoutCancel(ctx)) }()

		wait := time.NewTimer(reconfigureWait)
		defer wait.Stop()
		select {
		case <-c.finished:
		case <-wait.C:
			return nil, out, fmt.Errorf("ZHA was still setting %q up after %s: zigbee_list shows whether it is heard", d.Name, quietAfter(int(reconfigureWait/time.Second)))
		case <-ctx.Done():
			return nil, out, ctx.Err()
		}
		if out.Clusters = c.clusters(); len(out.Clusters) == 0 {
			return nil, out, fmt.Errorf("%q did not answer, or ZHA was already setting it up, so nothing was set up: a device on battery sleeps, so press its button to wake it and call again", d.Name)
		}
		out.Changes = done.list()

		return nil, out, nil
	})

	type backupOut struct {
		Changed  bool     `json:"changed"        jsonschema:"something was changed; with a dry run, something would be"`
		Changes  []string `json:"changes"`
		Made     string   `json:"made,omitempty" jsonschema:"when the backup was made"`
		Complete bool     `json:"complete"       jsonschema:"it holds every device; one not complete is kept all the same"`
		Backups  int      `json:"backups"        jsonschema:"how many backups ZHA keeps now"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "zigbee_backup",
		Description: "Back the Zigbee network up now, as ZHA does on its own every day: its keys, channel and devices, which move it to a new radio without pairing every device again. Worth doing before a risky change. ZHA keeps the backup; its keys are never answered.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in dryRunIn) (*mcp.CallToolResult, backupOut, error) {
		out := backupOut{Changes: []string{}}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		if _, err := r.zigbee(ctx, h); err != nil {
			return nil, out, err
		}

		done := &changes{dry: in.DryRun}
		out.Changed = true
		if !done.did("backed up the Zigbee network") {
			out.Changes = done.list()

			return nil, out, nil
		}
		made, err := r.ha.ZhaNetworkBackups.Create(ctx)
		if err != nil {
			return nil, out, fmt.Errorf("backing up the Zigbee network: %w", err)
		}
		var got struct {
			Backup struct {
				Time string `json:"backup_time"`
			} `json:"backup"`
			Complete bool `json:"is_complete"`
		}
		if err := json.Unmarshal(made.Answer, &got); err != nil {
			return nil, out, fmt.Errorf("reading ZHA's answer to backing up: %w", err)
		}
		out.Made, out.Complete = h.clock.told(got.Backup.Time), got.Complete
		if all, err := r.ha.ZhaNetworkBackups.List(ctx); err == nil {
			out.Backups = len(all.Answer)
		}
		out.Changes = done.list()

		return nil, out, nil
	})

	type zigbeeUpdateIn struct {
		QuietAfterMains   int `json:"quiet_after_mains,omitempty"   jsonschema:"seconds ZHA waits to hear from a device on mains before it counts it as gone; ZHA's own is 7200, two hours"`
		QuietAfterBattery int `json:"quiet_after_battery,omitempty" jsonschema:"seconds ZHA waits to hear from a device on battery before it counts it as gone; ZHA's own is 21600, six hours"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "zigbee_update",
		Description: "Change how long ZHA waits to hear from a Zigbee device before it counts it as gone, on mains or on battery, as ZHA's settings page does. ZHA starts again to take it, so its devices are unavailable for a few seconds. zigbee_get shows the times now.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in zigbeeUpdateIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		for _, asked := range []int{in.QuietAfterMains, in.QuietAfterBattery} {
			if asked != 0 && asked < quietLeast {
				return nil, out, fmt.Errorf("%d seconds is too short: below %d a device asleep between its reports would count as gone", asked, quietLeast)
			}
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		z, err := r.zigbee(ctx, h)
		if err != nil {
			return nil, out, err
		}

		was := zhaSettings{QuietAfterMains: z.network.QuietAfterMains, QuietAfterBattery: z.network.QuietAfterBattery}
		to := zhaSettings{QuietAfterMains: cmp.Or(in.QuietAfterMains, was.QuietAfterMains), QuietAfterBattery: cmp.Or(in.QuietAfterBattery, was.QuietAfterBattery)}
		done := &changes{dry: in.DryRun}
		if to.QuietAfterMains != was.QuietAfterMains {
			done.did("set how long a device on mains may go unheard from %s to %s", quietAfter(was.QuietAfterMains), quietAfter(to.QuietAfterMains))
		}
		if to.QuietAfterBattery != was.QuietAfterBattery {
			done.did("set how long a device on battery may go unheard from %s to %s", quietAfter(was.QuietAfterBattery), quietAfter(to.QuietAfterBattery))
		}
		out.Changes, out.Changed = done.list(), len(done.said) > 0
		if in.DryRun || !out.Changed {
			return nil, out, nil
		}
		if err := r.keep(ctx, "zigbee_settings", "zha", "ZHA"); err != nil {
			return nil, out, err
		}
		if err := r.setZHA(ctx, to); err != nil {
			return nil, out, err
		}

		return nil, out, nil
	})

	add(r, writeTool, &mcp.Tool{
		Name:        "zigbee_bind",
		Description: "Bind a Zigbee remote or switch straight to a bulb, plug, blind or ZHA group, as Bind on a device's page does, so it works them even with Home Assistant down. What one sends and the other takes is bound: on/off, brightness, colour and blinds. ZHA does not say whether the device took it, and one on battery must be awake: press its button just before.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in bindIn) (*mcp.CallToolResult, bindOut, error) {
		out, err := r.bind(ctx, in, false)

		return nil, out, err
	})
	add(r, writeTool, &mcp.Tool{
		Name:        "zigbee_unbind",
		Description: "Take away a binding zigbee_bind made, so a remote or switch no longer works a bulb, plug, blind or ZHA group directly. One on battery must be awake: press its button just before.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in bindIn) (*mcp.CallToolResult, bindOut, error) {
		out, err := r.bind(ctx, in, true)

		return nil, out, err
	})
}

// forgotten waits until ZHA no longer lists the devices it was asked to remove, as it tells each to leave before it forgets it.
func (r *registry) forgotten(ctx context.Context, devices []*zigbeeRow) error {
	wait, cancel := context.WithTimeout(ctx, removeWait)
	defer cancel()

	for {
		got, err := r.ha.Zha.Devices(wait)
		var left []string
		if err == nil {
			for _, d := range devices {
				if slices.ContainsFunc(got.Answer, func(z homeassistant.ZhaDevicesResultItem) bool { return strings.EqualFold(z.Ieee, d.Address) }) {
					left = append(left, d.Name)
				}
			}
			if len(left) == 0 {
				return nil
			}
		}

		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}

			return fmt.Errorf("ZHA was asked to remove %s and still lists it after %s: zigbee_list shows whether it went", strings.Join(left, ", "), quietAfter(int(removeWait/time.Second)))
		case <-time.After(removeLookEach):
		}
	}
}

// How long zigbee_permit lets devices join unless told, the longest ZHA allows, and how much longer it waits for a device that joined as time
// ran out to finish being set up; and how long zigbee_remove waits for ZHA to forget a device, looking every so often.
const (
	joinSeconds    = 60
	joinLongest    = 254
	joinGrace      = 30 * time.Second
	removeWait     = time.Minute
	removeLookEach = 2 * time.Second
)

// zigbeeJoin is what ZHA says of a device while devices may join: that it joined, that it said what it is, and that it is set up.
type zigbeeJoin struct {
	Type   string `json:"type"`
	Device struct {
		Ieee         string                 `json:"ieee"`
		Name         string                 `json:"name"`
		Manufacturer string                 `json:"manufacturer"`
		Model        string                 `json:"model"`
		DeviceRegID  homeassistant.DeviceID `json:"device_reg_id"`
	} `json:"device_info"`
}

// joinedDevice is a device that joined while zigbee_permit waited.
type joinedDevice struct {
	Name         string                 `json:"name,omitempty"`
	ID           homeassistant.DeviceID `json:"id,omitempty"           jsonschema:"the device, as device_get takes it, once it is set up"`
	Address      string                 `json:"address"`
	Manufacturer string                 `json:"manufacturer,omitempty"`
	Model        string                 `json:"model,omitempty"`
	Ready        bool                   `json:"ready"                  jsonschema:"ZHA has set it up and made its entities; one not ready is likely asleep, and pressing its button wakes it"`
}

// joining is the devices that have joined, in the order they did, as ZHA's messages come in, and a signal once one is set up.
type joining struct {
	mu    sync.Mutex
	order []joinedDevice
	ready chan struct{}
}

// heard takes one of ZHA's messages, ignoring the log lines it sends among them.
func (j *joining) heard(raw json.RawMessage) {
	var e zigbeeJoin
	if json.Unmarshal(raw, &e) != nil || e.Device.Ieee == "" {
		return
	}
	switch e.Type {
	case "device_joined", "raw_device_initialized", "device_fully_initialized":
	default:
		return
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	i := slices.IndexFunc(j.order, func(d joinedDevice) bool { return strings.EqualFold(d.Address, e.Device.Ieee) })
	switch {
	// a device set up again without joining, such as one reconfigured, is not one that joined
	case i < 0 && e.Type == "device_fully_initialized":
		return
	case i < 0:
		j.order, i = append(j.order, joinedDevice{Address: e.Device.Ieee}), len(j.order)
	}
	d := &j.order[i]
	d.Manufacturer, d.Model = cmp.Or(e.Device.Manufacturer, d.Manufacturer), cmp.Or(e.Device.Model, d.Model)
	if e.Type == "device_fully_initialized" {
		d.Name, d.ID, d.Ready = strings.TrimSpace(e.Device.Name), e.Device.DeviceRegID, true
		select {
		case j.ready <- struct{}{}:
		default:
		}
	}
}

// settling is whether a device joined and is not yet set up.
func (j *joining) settling() bool {
	j.mu.Lock()
	defer j.mu.Unlock()

	return slices.ContainsFunc(j.order, func(d joinedDevice) bool { return !d.Ready })
}

// settle waits, up to joinGrace, for every device that joined to be set up.
func (j *joining) settle(ctx context.Context) {
	grace := time.NewTimer(joinGrace)
	defer grace.Stop()

	for j.settling() {
		select {
		case <-j.ready:
		case <-grace.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// devices is the devices that joined, as they are now.
func (j *joining) devices() []joinedDevice {
	j.mu.Lock()
	defer j.mu.Unlock()

	return slices.Clone(j.order)
}

// How long zigbee_reconfigure waits for ZHA to set a device up again, which asks it what it is once more before it binds and sets reporting;
// and the least a device may go unheard before it counts as gone, below which one asleep between its reports would.
const (
	reconfigureWait = 3 * time.Minute
	quietLeast      = 60
)

// bindable is the clusters ZHA binds one device to another by, as people know them: what a remote sends a light, a plug or a blind.
var bindable = map[int]string{0x0006: "on/off", 0x0008: "brightness", 0x0300: "colour", 0x0102: "blinds", 0x000d: "analog output"}

// reconfiguredCluster is what a device took of one cluster while ZHA set it up again.
type reconfiguredCluster struct {
	Cluster   string   `json:"cluster"`
	Bound     *bool    `json:"bound,omitempty"     jsonschema:"whether it now sends this cluster's news to the radio"`
	Reporting []string `json:"reporting,omitempty" jsonschema:"each value it was told to report on its own, with what it said: SUCCESS when it took it"`
}

// reconfiguring is what ZHA says while it sets a device up again, cluster by cluster, and a signal once it is done.
type reconfiguring struct {
	mu       sync.Mutex
	order    []reconfiguredCluster
	finished chan struct{}
	once     sync.Once
}

// heard takes one of ZHA's messages.
func (c *reconfiguring) heard(raw json.RawMessage) {
	var e struct {
		Type string `json:"type"`
		Data struct {
			Cluster    string `json:"cluster_name"`
			Success    *bool  `json:"success"`
			Attributes map[string]struct {
				Status string `json:"status"`
			} `json:"attributes"`
		} `json:"zha_channel_msg_data"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return
	}
	switch e.Type {
	case "zha_channel_cfg_done":
		c.once.Do(func() { close(c.finished) })

		return
	case "zha_channel_bind", "zha_channel_configure_reporting":
	default:
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.order, func(r reconfiguredCluster) bool { return r.Cluster == e.Data.Cluster })
	if i < 0 {
		c.order, i = append(c.order, reconfiguredCluster{Cluster: e.Data.Cluster}), len(c.order)
	}
	if e.Data.Success != nil {
		c.order[i].Bound = new(*e.Data.Success)
	}
	for _, name := range slices.Sorted(maps.Keys(e.Data.Attributes)) {
		c.order[i].Reporting = append(c.order[i].Reporting, name+": "+e.Data.Attributes[name].Status)
	}
}

// clusters is what the device took, as it is now.
func (c *reconfiguring) clusters() []reconfiguredCluster {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.order)
}

// zhaSettings is ZHA's settings as zigbee_update changes them: how long it waits to hear from a device before it counts it as gone.
type zhaSettings struct {
	QuietAfterMains   int `json:"quiet_after_mains"`
	QuietAfterBattery int `json:"quiet_after_battery"`
}

// zhaConfiguration is all of ZHA's settings, section by section, as it answers them and takes them back whole.
func (r *registry) zhaConfiguration(ctx context.Context) (map[string]map[string]any, error) {
	var got struct {
		Data map[string]map[string]any `json:"data"`
	}
	if err := r.conn.Call(ctx, "zha/configuration", nil, &got); err != nil {
		return nil, fmt.Errorf("reading ZHA's settings: %w", err)
	}
	if got.Data["zha_options"] == nil {
		return nil, errors.New("ZHA answered no settings")
	}

	return got.Data, nil
}

// setZHA changes how long ZHA waits to hear from a device, keeping every other setting as it is. ZHA starts again to take it.
func (r *registry) setZHA(ctx context.Context, to zhaSettings) error {
	data, err := r.zhaConfiguration(ctx)
	if err != nil {
		return err
	}
	data["zha_options"]["consider_unavailable_mains"], data["zha_options"]["consider_unavailable_battery"] = to.QuietAfterMains, to.QuietAfterBattery

	var started bool
	if err := r.conn.Call(ctx, "zha/configuration/update", []any{map[string]any{"data": data}}, &started); err != nil {
		return fmt.Errorf("changing ZHA's settings: %w", err)
	}
	if !started {
		return errors.New("ZHA took the change and did not start again: integration_list shows why")
	}

	return nil
}

// the kind for how long ZHA waits to hear from a device, of which there is one
var _ = undoable(&undoKind{
	name: "zigbee_settings", called: "ZHA's settings",
	read: func(ctx context.Context, r *registry, _ string) (json.RawMessage, error) {
		data, err := r.zhaConfiguration(ctx)
		if err != nil {
			return nil, err
		}

		return json.Marshal(zhaSettings{QuietAfterMains: wholeOf(data["zha_options"]["consider_unavailable_mains"]), QuietAfterBattery: wholeOf(data["zha_options"]["consider_unavailable_battery"])})
	},
	put: func(ctx context.Context, r *registry, _ string, was, _ json.RawMessage) error {
		settings, err := fromJSON[zhaSettings](was)
		if err != nil {
			return err
		}

		return r.setZHA(ctx, settings)
	},
})

// wholeOf is a number as JSON gives it, as a whole number, or 0 when it is none.
func wholeOf(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}

	return 0
}

// zhaGroupCalled is the ZHA group with a name or number, or nil.
func zhaGroupCalled(groups []homeassistant.ZhaGroupsResultItem, asked string) *homeassistant.ZhaGroupsResultItem {
	for i, g := range groups {
		if strings.EqualFold(g.Name, asked) || strconv.Itoa(g.GroupId) == asked {
			return &groups[i]
		}
	}

	return nil
}

// bindIn is what zigbee_bind and zigbee_unbind take.
type bindIn struct {
	Device string `json:"device" jsonschema:"the device that sends, such as a remote or a wall switch, by name as zigbee_list shows it, id or Zigbee address"`
	To     string `json:"to"     jsonschema:"what it works: a Zigbee bulb, plug or blind by name, id or address, or a ZHA group by name"`
	dryRunIn
}

// bindOut is what zigbee_bind and zigbee_unbind answer.
type bindOut struct {
	Changed bool     `json:"changed"        jsonschema:"something was changed; with a dry run, something would be"`
	Changes []string `json:"changes"`
	Note    string   `json:"note,omitempty"`
}

// bind binds one device to another or to a group, or with unbind takes the binding away, on what one sends and the other takes.
func (r *registry) bind(ctx context.Context, in bindIn, unbind bool) (bindOut, error) {
	out := bindOut{Changes: []string{}}
	h, err := r.home(ctx)
	if err != nil {
		return out, err
	}
	z, err := r.zigbee(ctx, h)
	if err != nil {
		return out, err
	}
	from, err := z.find(in.Device)
	if err != nil {
		return out, err
	}
	if from.Role == "coordinator" {
		return out, fmt.Errorf("%q is the coordinator, the radio itself, which sends nothing to bind: name the remote or switch", from.Name)
	}
	sends, err := r.clustersOf(ctx, from, "out")
	if err != nil {
		return out, err
	}
	if len(sends) == 0 {
		return out, fmt.Errorf("%q sends nothing that can be bound, such as on/off or brightness: name a remote or a switch", from.Name)
	}

	to, err := z.find(in.To)
	var group *homeassistant.ZhaGroupsResultItem
	if errors.Is(err, errNoZigbeeDevice) {
		groups, gErr := r.ha.Zha.Groups(ctx)
		if gErr != nil {
			return out, fmt.Errorf("reading ZHA's groups: %w", gErr)
		}
		if group = zhaGroupCalled(groups.Answer, in.To); group == nil {
			return out, fmt.Errorf("no Zigbee device or ZHA group is called %q: zigbee_list lists the devices", in.To)
		}
	} else if err != nil {
		return out, err
	}

	matched := sends
	var what string
	switch {
	case group != nil:
		what = fmt.Sprintf("the ZHA group %q", group.Name)
	case to == from:
		return out, fmt.Errorf("%q cannot be bound to itself", from.Name)
	default:
		what = fmt.Sprintf("%q", to.Name)
		// the radio takes all of it, which is how a remote that only sends to what it is bound to reaches Home Assistant
		if to.Role != "coordinator" {
			var takes []homeassistant.ZhaDevicesClustersResultItem
			if takes, err = r.clustersOf(ctx, to, "in"); err != nil {
				return out, err
			}
			matched = slices.DeleteFunc(slices.Clone(sends), func(c homeassistant.ZhaDevicesClustersResultItem) bool {
				return !slices.ContainsFunc(takes, func(t homeassistant.ZhaDevicesClustersResultItem) bool { return t.Id == c.Id })
			})
		}
		if len(matched) == 0 {
			return out, fmt.Errorf("%q takes nothing %q sends: bind a remote to a bulb, plug or blind", to.Name, from.Name)
		}
	}

	var names []string
	for _, c := range matched {
		if !slices.Contains(names, bindable[c.Id]) {
			names = append(names, bindable[c.Id])
		}
	}
	done := &changes{dry: in.DryRun}
	said := fmt.Sprintf("bound %q's %s to %s", from.Name, strings.Join(names, ", "), what)
	if unbind {
		said = fmt.Sprintf("unbound %q's %s from %s", from.Name, strings.Join(names, ", "), what)
	}
	out.Changed = true
	if !done.did("%s", said) {
		out.Changes = done.list()

		return out, nil
	}

	switch {
	case group != nil:
		bindings := make([]homeassistant.ZhaGroupsBindFieldsBindings, 0, len(matched))
		for _, c := range matched {
			bindings = append(bindings, homeassistant.ZhaGroupsBindFieldsBindings(c))
		}
		if unbind {
			unbinding := make([]homeassistant.ZhaGroupsUnbindFieldsBindings, 0, len(bindings))
			for _, b := range bindings {
				unbinding = append(unbinding, homeassistant.ZhaGroupsUnbindFieldsBindings(b))
			}
			_, err = r.ha.ZhaGroups.Unbind(ctx, homeassistant.ZhaGroupsUnbindFields{SourceIeee: from.Address, GroupId: group.GroupId, Bindings: unbinding})
		} else {
			_, err = r.ha.ZhaGroups.Bind(ctx, homeassistant.ZhaGroupsBindFields{SourceIeee: from.Address, GroupId: group.GroupId, Bindings: bindings})
		}
	case unbind:
		_, err = r.ha.ZhaDevices.Unbind(ctx, homeassistant.ZhaDevicesUnbindFields{SourceIeee: from.Address, TargetIeee: to.Address})
	default:
		_, err = r.ha.ZhaDevices.Bind(ctx, homeassistant.ZhaDevicesBindFields{SourceIeee: from.Address, TargetIeee: to.Address})
	}
	if err != nil {
		return out, fmt.Errorf("%s: %w", strings.Replace(said, "bound", "binding", 1), err)
	}
	out.Changes = done.list()
	// ZHA asks the device and says nothing of how it answered
	if from.Power == "battery" {
		out.Note = fmt.Sprintf("%q runs on battery and took this only if it was awake: if it does not work, press its button and call again", from.Name)
	}

	return out, nil
}

// clustersOf is the bindable clusters a device sends (out) or takes (in).
func (r *registry) clustersOf(ctx context.Context, d *zigbeeRow, direction string) ([]homeassistant.ZhaDevicesClustersResultItem, error) {
	got, err := r.ha.ZhaDevices.Clusters(ctx, homeassistant.ZhaDevicesClustersFields{Ieee: d.Address})
	if err != nil {
		return nil, fmt.Errorf("reading what %q sends and takes: %w", d.Name, err)
	}

	return slices.DeleteFunc(got.Answer, func(c homeassistant.ZhaDevicesClustersResultItem) bool {
		return c.Type != direction || bindable[c.Id] == ""
	}), nil
}
