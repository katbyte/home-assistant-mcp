package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
)

// machineWait is how long machine_restart waits for Home Assistant to come back: the machine starts again from cold, which on a small board
// takes minutes.
const machineWait = 10 * time.Minute

// What audit_machine finds. A disk is nearly full under a tenth free, until the Supervisor's own repair takes over at two gigabytes, and worn
// past nine tenths of the life its maker gives it. Wi-Fi is weak under 40 percent.
const (
	diskLowShare   = 0.10
	supervisorFull = 2.0
	diskWornOut    = 90.0
	weakWiFi       = 40
)

// errNoMachine is a machine tool used on a Home Assistant that runs on its own, as in a container.
var errNoMachine = errors.New("this Home Assistant has no Supervisor, so there is no Home Assistant OS machine to read or change: it runs in a container, or on a machine it does not look after")

// What the Supervisor says of the machine, its system, its network and its network storage.
type (
	hostAnswer struct {
		Hostname        string   `json:"hostname"`
		OperatingSystem string   `json:"operating_system"`
		Kernel          string   `json:"kernel"`
		Timezone        string   `json:"timezone"`
		DiskTotal       float64  `json:"disk_total"`
		DiskFree        float64  `json:"disk_free"`
		DiskLifeTime    *float64 `json:"disk_life_time"`
		BootTimestamp   int64    `json:"boot_timestamp"`
		DTSynchronized  *bool    `json:"dt_synchronized"`
	}
	osAnswer struct {
		Version       string `json:"version"`
		VersionLatest string `json:"version_latest"`
		Board         string `json:"board"`
	}
	// the older answer says address, the newer addresses
	ipAnswer struct {
		Method      string   `json:"method"`
		Address     []string `json:"address"`
		Addresses   []string `json:"addresses"`
		Nameservers []string `json:"nameservers"`
		Gateway     *string  `json:"gateway"`
		RouteMetric *int     `json:"route_metric"`
		AddrGenMode string   `json:"addr_gen_mode"`
		IP6Privacy  string   `json:"ip6_privacy"`
	}
	interfaceAnswer struct {
		Interface string    `json:"interface"`
		Type      string    `json:"type"`
		Enabled   bool      `json:"enabled"`
		Connected bool      `json:"connected"`
		Primary   bool      `json:"primary"`
		IPv4      *ipAnswer `json:"ipv4"`
		IPv6      *ipAnswer `json:"ipv6"`
		WiFi      *struct {
			SSID   string `json:"ssid"`
			Signal int    `json:"signal"`
		} `json:"wifi"`
	}
	networkAnswer struct {
		Interfaces   []interfaceAnswer `json:"interfaces"`
		HostInternet *bool             `json:"host_internet"`
	}
	mountsAnswer struct {
		Mounts []struct {
			Name   string `json:"name"`
			Usage  string `json:"usage"`
			Type   string `json:"type"`
			Server string `json:"server"`
			Share  string `json:"share"`
			Path   string `json:"path"`
			State  string `json:"state"`
		} `json:"mounts"`
	}
	// what Home Assistant itself or the Supervisor uses, its memory in bytes; the limit is the machine's memory, as neither is held to less
	statsAnswer struct {
		CPU         float64 `json:"cpu_percent"`
		Memory      float64 `json:"memory_usage"`
		MemoryLimit float64 `json:"memory_limit"`
		Percent     float64 `json:"memory_percent"`
	}
)

// machineUse is how much of the machine Home Assistant itself or the Supervisor uses.
type machineUse struct {
	CPU      float64 `json:"cpu_percent"    jsonschema:"of the machine's processor"`
	MemoryMB float64 `json:"memory_mb"`
	Memory   float64 `json:"memory_percent" jsonschema:"of the machine's memory"`
}

// machineIP is one interface's IPv4 or IPv6 settings, as machine_get gives them and machine_update takes them.
type machineIP struct {
	Method      string   `json:"method"                jsonschema:"auto: the router gives the address; static: the addresses given; disabled: none"`
	Addresses   []string `json:"addresses,omitempty"   jsonschema:"each address with the size of its network, as 192.168.1.20/24; with auto, the ones the router gave"`
	Gateway     string   `json:"gateway,omitempty"     jsonschema:"the router other networks are reached through"`
	Nameservers []string `json:"nameservers,omitempty" jsonschema:"the DNS servers asked for names"`
}

// machineInterface is one network interface as machine_get gives it.
type machineInterface struct {
	Name      string     `json:"name"             jsonschema:"as machine_update takes it, such as end0 or wlan0"`
	Type      string     `json:"type"             jsonschema:"ethernet, wireless or vlan"`
	Primary   bool       `json:"primary"          jsonschema:"the one the machine reaches other networks through"`
	Connected bool       `json:"connected"`
	Enabled   bool       `json:"enabled"`
	IPv4      *machineIP `json:"ipv4,omitempty"`
	IPv6      *machineIP `json:"ipv6,omitempty"`
	WiFi      string     `json:"wifi,omitempty"   jsonschema:"for a wireless one, the network it is on"`
	Signal    int        `json:"signal,omitempty" jsonschema:"for a wireless one, how strong that network is heard, as a percent; under 40 is weak"`
}

// machineMount is one network storage the machine reaches.
type machineMount struct {
	Name   string `json:"name"`
	Usage  string `json:"usage"  jsonschema:"what Home Assistant keeps on it: backup, media or share"`
	Type   string `json:"type"   jsonschema:"cifs for a Windows or Samba share, nfs for NFS"`
	Server string `json:"server"`
	Share  string `json:"share"  jsonschema:"the share or folder on the server"`
	State  string `json:"state"  jsonschema:"active while it is reached; anything else means it is not"`
}

// machineOut is the machine as machine_get gives it.
type machineOut struct {
	Hostname    string             `json:"hostname"               jsonschema:"its name on the network, which it is found by as hostname.local"`
	System      string             `json:"system"                 jsonschema:"the operating system, as Home Assistant OS 16.3"`
	Board       string             `json:"board,omitempty"        jsonschema:"what Home Assistant OS was built for, as rpi5-64, green or generic-x86-64"`
	OSLatest    string             `json:"os_latest,omitempty"    jsonschema:"the newest Home Assistant OS, when it is not the one running"`
	Kernel      string             `json:"kernel,omitempty"`
	Started     string             `json:"started,omitempty"      jsonschema:"when the machine last started"`
	TimeZone    string             `json:"time_zone,omitempty"`
	ClockSynced *bool              `json:"clock_synced,omitempty" jsonschema:"its clock is kept right from the internet"`
	DiskGB      float64            `json:"disk_gb"                jsonschema:"the size of the disk Home Assistant keeps its data on, in gigabytes"`
	DiskFreeGB  float64            `json:"disk_free_gb"`
	DiskWorn    *float64           `json:"disk_worn,omitempty"    jsonschema:"how much of its life the disk has used up, as a percent, where the disk says"`
	MemoryGB    float64            `json:"memory_gb,omitempty"    jsonschema:"the machine's memory, in gigabytes"`
	Core        *machineUse        `json:"core,omitempty"         jsonschema:"what Home Assistant itself uses; app_get gives what an app uses"`
	Supervisor  *machineUse        `json:"supervisor,omitempty"   jsonschema:"what the Supervisor uses"`
	Internet    *bool              `json:"internet,omitempty"     jsonschema:"the machine reaches the internet"`
	Interfaces  []machineInterface `json:"interfaces"`
	Mounts      []machineMount     `json:"mounts"                 jsonschema:"the network storage it reaches, set up in Settings > System > Storage"`
}

// machine reads the machine from the Supervisor; errNoMachine when there is none.
func (r *registry) machine(ctx context.Context) (*machineOut, error) {
	var host hostAnswer
	if err := r.machineRead(ctx, "/host/info", &host); err != nil {
		return nil, err
	}
	var network networkAnswer
	if err := r.machineRead(ctx, "/network/info", &network); err != nil {
		return nil, err
	}
	var mounts mountsAnswer
	if err := r.machineRead(ctx, "/mounts", &mounts); err != nil {
		return nil, err
	}
	// a machine the Supervisor looks after that does not run Home Assistant OS has no OS to describe, and says so
	var system osAnswer
	_ = r.machineRead(ctx, "/os/info", &system)

	out := &machineOut{Hostname: host.Hostname, System: host.OperatingSystem, Board: system.Board, Kernel: host.Kernel, TimeZone: host.Timezone, ClockSynced: host.DTSynchronized, DiskGB: host.DiskTotal, DiskFreeGB: host.DiskFree, DiskWorn: host.DiskLifeTime, Internet: network.HostInternet}
	if system.VersionLatest != "" && system.VersionLatest != system.Version {
		out.OSLatest = system.VersionLatest
	}
	if host.BootTimestamp > 0 {
		out.Started = r.clock(ctx).stamp(time.UnixMicro(host.BootTimestamp))
	}

	out.Interfaces = []machineInterface{}
	for _, i := range network.Interfaces {
		row := machineInterface{Name: i.Interface, Type: i.Type, Primary: i.Primary, Connected: i.Connected, Enabled: i.Enabled, IPv4: ipOf(i.IPv4), IPv6: ipOf(i.IPv6)}
		if i.WiFi != nil {
			row.WiFi, row.Signal = i.WiFi.SSID, i.WiFi.Signal
		}
		out.Interfaces = append(out.Interfaces, row)
	}
	out.Mounts = []machineMount{}
	for _, m := range mounts.Mounts {
		out.Mounts = append(out.Mounts, machineMount{Name: m.Name, Usage: m.Usage, Type: m.Type, Server: m.Server, Share: cmp.Or(m.Share, m.Path), State: m.State})
	}

	return out, nil
}

// machineRead reads one of the Supervisor's answers about the machine.
func (r *registry) machineRead(ctx context.Context, endpoint string, out any) error {
	err := r.supervisor(ctx, "get", endpoint, nil, appRunWait, out)
	if errors.Is(err, errNoSupervisor) {
		return errNoMachine
	}
	if err != nil {
		return fmt.Errorf("asking the Supervisor about the machine (%s): %w", endpoint, err)
	}

	return nil
}

// ipOf is an interface's IPv4 or IPv6 settings as machine_get gives them, or nil when it has none.
func ipOf(ip *ipAnswer) *machineIP {
	if ip == nil {
		return nil
	}

	out := &machineIP{Method: ip.Method, Addresses: ip.Address, Nameservers: ip.Nameservers}
	if ip.Gateway != nil {
		out.Gateway = *ip.Gateway
	}

	return out
}

// interfaceNamed is the interface by its name, or the primary one when no name is given.
func (m *machineOut) interfaceNamed(name string) (*machineInterface, error) {
	var names []string
	for i := range m.Interfaces {
		one := &m.Interfaces[i]
		if (name == "" && one.Primary) || (name != "" && strings.EqualFold(one.Name, name)) {
			return one, nil
		}
		names = append(names, one.Name)
	}
	if name == "" {
		return nil, fmt.Errorf("the machine has no primary network interface: name one of %s", joined(names))
	}

	return nil, fmt.Errorf("the machine has no network interface %s: it has %s", name, joined(names))
}

// ipSetting is an interface's IPv4 or IPv6 settings as the Supervisor keeps and takes them. A change sends them all, as any left out goes back
// to its default.
type ipSetting struct {
	Method      string   `json:"method"`
	Address     []string `json:"address,omitempty"`
	Gateway     string   `json:"gateway,omitempty"`
	Nameservers []string `json:"nameservers,omitempty"`
	RouteMetric *int     `json:"route_metric,omitempty"`
	AddrGenMode string   `json:"addr_gen_mode,omitempty"`
	IP6Privacy  string   `json:"ip6_privacy,omitempty"`
}

// interfaceThing is an interface's settings as the Supervisor keeps them, which an undo file keeps and a change sends.
type interfaceThing struct {
	IPv4 *ipSetting `json:"ipv4,omitempty"`
	IPv6 *ipSetting `json:"ipv6,omitempty"`
}

// settingsOf is what is set for an interface. The newer answer says it; an older Supervisor gives only what the interface has, which is what
// is set when it is set by hand, and with auto does not say which nameservers were set by hand, so none are kept.
func (r *registry) settingsOf(ctx context.Context, name string) (*interfaceThing, error) {
	var newer struct {
		Config *struct {
			IPv4 *ipAnswer `json:"ipv4"`
			IPv6 *ipAnswer `json:"ipv6"`
		} `json:"config"`
	}
	if err := r.supervisor(ctx, "get", "/v2/network/interfaces/"+name, nil, appRunWait, &newer); err == nil && newer.Config != nil {
		return &interfaceThing{IPv4: newer.Config.IPv4.setting(true), IPv6: newer.Config.IPv6.setting(true)}, nil
	}

	var older interfaceAnswer
	if err := r.machineRead(ctx, "/network/interface/"+name+"/info", &older); err != nil {
		return nil, err
	}

	return &interfaceThing{IPv4: older.IPv4.setting(false), IPv6: older.IPv6.setting(false)}, nil
}

// setting is what an answer says is set: all of it from the newer answer, and from the older only what is set by hand.
func (ip *ipAnswer) setting(newer bool) *ipSetting {
	if ip == nil {
		return nil
	}

	out := &ipSetting{Method: ip.Method, RouteMetric: ip.RouteMetric, AddrGenMode: ip.AddrGenMode, IP6Privacy: ip.IP6Privacy}
	if newer || ip.Method == "static" {
		out.Address, out.Nameservers = slices.Concat(ip.Address, ip.Addresses), ip.Nameservers
		if ip.Gateway != nil {
			out.Gateway = *ip.Gateway
		}
	}

	return out
}

// setInterface sets an interface's IPv4 or IPv6, or both.
func (r *registry) setInterface(ctx context.Context, name string, thing *interfaceThing) error {
	if thing.IPv4 == nil && thing.IPv6 == nil {
		return fmt.Errorf("%s had nothing set to put back", name)
	}
	raw, err := json.Marshal(thing)
	if err != nil {
		return err
	}
	body, err := asRecord(raw)
	if err != nil {
		return err
	}

	return r.supervisor(ctx, "post", "/network/interface/"+name+"/update", body, appRunWait, nil)
}

// setting is the settings asked for as the Supervisor takes them, with what machine_update does not set kept from what is set now.
func (ip *machineIP) setting(now *ipSetting) *ipSetting {
	out := &ipSetting{Method: ip.Method, Nameservers: ip.Nameservers}
	if ip.Method == "static" {
		out.Address, out.Gateway = ip.Addresses, ip.Gateway
	}
	if now != nil {
		out.RouteMetric, out.AddrGenMode, out.IP6Privacy = now.RouteMetric, now.AddrGenMode, now.IP6Privacy
	}

	return out
}

// check refuses settings the Supervisor would, or that would leave an interface set by hand with nothing to be reached at.
func (ip *machineIP) check(family string, v6 bool) error {
	if !slices.Contains([]string{"auto", "static", "disabled"}, ip.Method) {
		return fmt.Errorf("%s's method is auto, static or disabled, not %q", family, ip.Method)
	}
	if ip.Method == "static" && len(ip.Addresses) == 0 {
		return fmt.Errorf("%s set static needs an address, with the size of its network, as 192.168.1.20/24", family)
	}
	if ip.Method != "static" && (len(ip.Addresses) > 0 || ip.Gateway != "") {
		return fmt.Errorf("%s takes addresses and a gateway only when it is static", family)
	}

	for _, a := range ip.Addresses {
		p, err := netip.ParsePrefix(a)
		if err != nil || p.Addr().Is6() != v6 {
			return fmt.Errorf("%s's address %q is not one with the size of its network, as %s", family, a, map[bool]string{false: "192.168.1.20/24", true: "fd00::20/64"}[v6])
		}
	}
	for _, a := range append([]string{ip.Gateway}, ip.Nameservers...) {
		if a == "" {
			continue
		}
		if p, err := netip.ParseAddr(a); err != nil || p.Is6() != v6 {
			return fmt.Errorf("%s's %q is not an %s address", family, a, family)
		}
	}

	return nil
}

// same is whether settings asked for are what is set now.
func (ip *machineIP) same(now *ipSetting) bool {
	if now == nil || ip.Method != now.Method || !slices.Equal(ip.Nameservers, now.Nameservers) {
		return false
	}

	return ip.Method != "static" || (slices.Equal(ip.Addresses, now.Address) && ip.Gateway == now.Gateway)
}

// said is settings in a few words, as "static 192.168.1.20/24 through 192.168.1.1".
func (ip *machineIP) said() string {
	switch ip.Method {
	case "auto":
		return "from the router"
	case "disabled":
		return "turned off"
	}

	said := "set to " + strings.Join(ip.Addresses, " and ")
	if ip.Gateway != "" {
		said += " through " + ip.Gateway
	}

	return said
}

// the kind for the machine's name, of which there is one
var _ = undoable(&undoKind{
	name: "hostname", called: "the machine's name",
	read: func(ctx context.Context, r *registry, _ string) (json.RawMessage, error) {
		var host hostAnswer
		if err := r.machineRead(ctx, "/host/info", &host); err != nil {
			return nil, err
		}

		return json.Marshal(map[string]string{"hostname": host.Hostname})
	},
	put: func(ctx context.Context, r *registry, _ string, was, _ json.RawMessage) error {
		fields, err := asRecord(was)
		if err != nil {
			return err
		}

		return r.supervisor(ctx, "post", "/host/options", fields, appRunWait, nil)
	},
})

// the kind for a network interface's settings, by its name
var _ = undoable(&undoKind{
	name: "interface",
	read: func(ctx context.Context, r *registry, name string) (json.RawMessage, error) {
		thing, err := r.settingsOf(ctx, name)
		if err != nil {
			return nil, err
		}

		return json.Marshal(thing)
	},
	put: func(ctx context.Context, r *registry, name string, was, _ json.RawMessage) error {
		thing, err := fromJSON[interfaceThing](was)
		if err != nil {
			return err
		}

		return r.setInterface(ctx, name, &thing)
	},
})

func registerMachineTools(r *registry) {
	add(r, readTool, &mcp.Tool{
		Name:        "machine_get",
		Description: "Describe the Home Assistant OS machine, as Settings > System > Hardware and Network do: its name, system and board, when it started, its disk and how full and worn it is, its memory and how much Home Assistant and the Supervisor use of it and of its processor, whether it reaches the internet, each network interface with its addresses and Wi-Fi, and the network storage it reaches.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, machineOut, error) {
		m, err := r.machine(ctx)
		if err != nil {
			return nil, machineOut{}, err
		}

		for endpoint, use := range map[string]**machineUse{"/core/stats": &m.Core, "/supervisor/stats": &m.Supervisor} {
			var stats statsAnswer
			if err := r.machineRead(ctx, endpoint, &stats); err != nil {
				return nil, machineOut{}, err
			}
			*use = &machineUse{CPU: stats.CPU, MemoryMB: math.Round(stats.Memory/(1<<20)*10) / 10, Memory: stats.Percent}
			m.MemoryGB = math.Round(stats.MemoryLimit/(1<<30)*10) / 10
		}

		return nil, *m, nil
	})

	type updateIn struct {
		Hostname  string     `json:"hostname,omitempty"  jsonschema:"its name on the network, which it is found by as hostname.local"`
		Interface string     `json:"interface,omitempty" jsonschema:"the network interface whose ipv4 or ipv6 to set, by its name as machine_get gives it; the primary one unless given"`
		IPv4      *machineIP `json:"ipv4,omitempty"      jsonschema:"its IPv4 settings, replacing what it has"`
		IPv6      *machineIP `json:"ipv6,omitempty"      jsonschema:"its IPv6 settings, replacing what it has"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "machine_update",
		Description: "Rename the Home Assistant OS machine, or set how one of its network interfaces gets its address, as Settings > System > Network does: from the router, set by hand, or turned off. An address the machine cannot be reached at cuts it off, and only someone at the machine can put it back, so try a change with dry_run first.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		if in.Hostname == "" && in.IPv4 == nil && in.IPv6 == nil {
			return nil, out, errors.New("nothing to change: give a hostname, or ipv4 or ipv6 for an interface")
		}
		if in.IPv4 != nil {
			if err := in.IPv4.check("IPv4", false); err != nil {
				return nil, out, err
			}
		}
		if in.IPv6 != nil {
			if err := in.IPv6.check("IPv6", true); err != nil {
				return nil, out, err
			}
		}
		m, err := r.machine(ctx)
		if err != nil {
			return nil, out, err
		}

		done := &changes{dry: in.DryRun}
		if in.Hostname != "" && in.Hostname != m.Hostname && done.did("renamed the machine from %s to %s", m.Hostname, in.Hostname) {
			if err := r.keep(ctx, "hostname", "host", "machine"); err != nil {
				return nil, out, err
			}
			if err := r.supervisor(ctx, "post", "/host/options", map[string]any{"hostname": in.Hostname}, appRunWait, nil); err != nil {
				return nil, out, fmt.Errorf("renaming the machine: %w", err)
			}
		}

		if in.IPv4 != nil || in.IPv6 != nil {
			i, err := m.interfaceNamed(in.Interface)
			if err != nil {
				return nil, out, err
			}

			now, err := r.settingsOf(ctx, i.Name)
			if err != nil {
				return nil, out, err
			}

			body, said := interfaceThing{}, []string{}
			if in.IPv4 != nil && !in.IPv4.same(now.IPv4) {
				body.IPv4, said = in.IPv4.setting(now.IPv4), append(said, "IPv4 "+in.IPv4.said())
			}
			if in.IPv6 != nil && !in.IPv6.same(now.IPv6) {
				body.IPv6, said = in.IPv6.setting(now.IPv6), append(said, "IPv6 "+in.IPv6.said())
			}
			if len(said) > 0 && done.did("set %s's %s", i.Name, joined(said)) {
				if err := r.keep(ctx, "interface", i.Name, "interface."+i.Name); err != nil {
					return nil, out, err
				}
				if err := r.setInterface(ctx, i.Name, &body); err != nil {
					return nil, out, fmt.Errorf("setting %s: %w", i.Name, err)
				}
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type restartOut struct {
		Changed bool     `json:"changed"        jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
		Back    bool     `json:"back"           jsonschema:"Home Assistant answered again, running, after the machine restarted; false with a dry run"`
		Away    string   `json:"away,omitempty" jsonschema:"how long it was gone, as 1m41s"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "machine_restart",
		Description: "Restart the Home Assistant OS machine, as Settings > System > Restart > Reboot system does, and wait up to ten minutes for Home Assistant to come back. Home Assistant, its apps and the devices on the machine's radios all stop until it is back. The configuration is checked first, and the machine is not restarted when it is not valid.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in dryRunIn) (*mcp.CallToolResult, restartOut, error) {
		out := restartOut{Changes: []string{}}
		m, err := r.machine(ctx)
		if err != nil {
			return nil, out, err
		}
		if err := r.refuseBroken(ctx, "restarted"); err != nil {
			return nil, out, err
		}

		done := &changes{dry: in.DryRun}
		if done.did("restarted the machine %s", m.Hostname) {
			// the Supervisor may restart the machine before its answer reaches Home Assistant, or Home Assistant before it reaches here
			err := r.supervisor(ctx, "post", "/host/reboot", nil, appRunWait, nil)
			if err != nil && !errors.Is(err, homeassistantws.ErrLost) && !errors.Is(err, context.DeadlineExceeded) {
				return nil, out, fmt.Errorf("restarting the machine: %w", err)
			}

			back, took := r.restarted(ctx, machineWait)
			out.Away = took.Round(time.Second).String()
			if back == nil {
				done.said = append(done.said, "Home Assistant was not back after "+out.Away)
			} else {
				out.Back = true
			}
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})
}

func auditMachine(ctx context.Context, r *registry, _ *home, _ auditOptions) (*findings, error) {
	m, err := r.machine(ctx)
	if errors.Is(err, errNoMachine) {
		return &findings{}, nil
	}
	if err != nil {
		return nil, err
	}

	f := &findings{checked: 1}
	found := func(severity, check, detail string) {
		f.add(severity, check, "machine", m.Hostname, m.Hostname, "", detail)
	}

	if m.DiskGB > 0 && m.DiskFreeGB >= supervisorFull && m.DiskFreeGB < diskLowShare*m.DiskGB {
		found(notice, "disk_low", fmt.Sprintf("the machine's disk has %.1f of its %.1f GB free: backups, the database and updates fill it, and under %.0f GB the Supervisor stops updating anything. backup_list shows the backups kept on it", m.DiskFreeGB, m.DiskGB, supervisorFull))
	}
	if m.DiskWorn != nil && *m.DiskWorn >= diskWornOut {
		found(warning, "disk_worn", fmt.Sprintf("the machine's disk has used %.0f%% of the life its maker gives it, and may soon fail: make sure a backup is kept off the machine, and move to a new disk", *m.DiskWorn))
	}
	if m.Internet != nil && !*m.Internet {
		found(warning, "no_internet", "the machine does not reach the internet, so updates, backups sent elsewhere and anything from the cloud stop: machine_get gives its network settings")
	}
	if m.ClockSynced != nil && !*m.ClockSynced {
		found(notice, "clock", "the machine's clock is not kept right from the internet, so what happens at a time may happen at the wrong one")
	}
	for _, i := range m.Interfaces {
		f.checked++
		if i.Type == "wireless" && i.Connected && i.Signal > 0 && i.Signal < weakWiFi {
			found(notice, "weak_wifi", fmt.Sprintf("the machine hears the Wi-Fi network %q at %d%%, so it may drop off it: a cable, or the machine nearer the router, helps", i.WiFi, i.Signal))
		}
	}

	return f, nil
}
