package tools

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// machined is the stand-in home on a Home Assistant OS machine: a Raspberry Pi whose disk has 3 of 32 GB free and is nearly worn out, off
// the internet, its clock not kept right, wired with an address set by hand and on Wi-Fi heard weakly, and a share for its backups. The
// Supervisor keeps the name and what is set for each interface as they are changed, and says what is set for the wired one the newer way
// only, as an older Supervisor would for the Wi-Fi.
func machined(t *testing.T) *homeassistanttest.Home {
	t.Helper()

	home := lived(t)
	var mu sync.Mutex
	hostname := "homeassistant"
	set := map[string]*ipSetting{
		"end0":  {Method: "static", Address: []string{"192.168.1.20/24"}, Gateway: "192.168.1.1", Nameservers: []string{"192.168.1.1"}, RouteMetric: new(100)},
		"wlan0": {Method: "auto", Nameservers: []string{"9.9.9.9"}, RouteMetric: new(600)},
	}
	lease := map[string]string{"end0": "192.168.1.22/24", "wlan0": "192.168.1.21/24"}

	// what an interface has: what is set by hand, or what the router gave it besides the nameservers set
	has := func(name string) map[string]any {
		s := set[name]
		had := map[string]any{"method": s.Method, "address": orEmpty(s.Address), "nameservers": orEmpty(s.Nameservers), "gateway": nil, "route_metric": s.RouteMetric, "ready": true}
		if s.Gateway != "" {
			had["gateway"] = s.Gateway
		}
		if s.Method == "auto" {
			had["address"], had["gateway"], had["nameservers"] = []string{lease[name]}, "192.168.1.1", append([]string{"192.168.1.1"}, s.Nameservers...)
		}

		return had
	}

	home.Handle("supervisor/api", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		mu.Lock()
		defer mu.Unlock()
		sent := recordOf(fields)
		data := anyRecord(sent["data"])

		switch text(sent["method"]) + " " + text(sent["endpoint"]) {
		case "get /host/info":
			return map[string]any{"hostname": hostname, "operating_system": "Home Assistant OS 16.3", "kernel": "6.12.47-haos-raspi", "chassis": "embedded", "timezone": "Europe/Amsterdam", "disk_total": 32.0, "disk_used": 29.0, "disk_free": 3.0, "disk_life_time": 92.0, "boot_timestamp": 1796774400000000, "dt_synchronized": false}, nil
		case "get /os/info":
			return map[string]any{"version": "16.3", "version_latest": "16.4", "update_available": true, "board": "rpi5-64"}, nil
		case "get /core/stats":
			return map[string]any{"cpu_percent": 2.4, "memory_usage": 1073741824, "memory_limit": 8589934592, "memory_percent": 12.5, "network_rx": 0, "network_tx": 0, "blk_read": 0, "blk_write": 0}, nil
		case "get /supervisor/stats":
			return map[string]any{"cpu_percent": 0.3, "memory_usage": 157286400, "memory_limit": 8589934592, "memory_percent": 1.83, "network_rx": 0, "network_tx": 0, "blk_read": 0, "blk_write": 0}, nil
		case "get /network/info":
			return map[string]any{
				"interfaces": []map[string]any{
					{"interface": "end0", "type": "ethernet", "enabled": true, "connected": true, "primary": true, "mac": "aa:bb:cc:dd:ee:ff", "ipv4": has("end0"), "ipv6": map[string]any{"method": "auto", "address": []string{"fe80::1/64"}, "nameservers": []string{}, "gateway": nil}, "wifi": nil},
					{"interface": "wlan0", "type": "wireless", "enabled": true, "connected": true, "primary": false, "ipv4": has("wlan0"), "wifi": map[string]any{"mode": "infrastructure", "auth": "wpa-psk", "ssid": "Upstairs", "signal": 30}},
				},
				"host_internet": false, "supervisor_internet": false,
			}, nil
		case "get /mounts":
			return map[string]any{"mounts": []map[string]any{{"name": "nas_backups", "usage": "backup", "type": "cifs", "server": "nas.local", "share": "backups", "state": "active", "read_only": false}}}, nil
		case "post /host/options":
			hostname = text(data["hostname"])

			return map[string]any{}, nil
		case "get /v2/network/interfaces/end0":
			s := set["end0"]

			return map[string]any{"name": "end0", "config": map[string]any{"enabled": true, "ipv4": map[string]any{"method": s.Method, "addresses": orEmpty(s.Address), "gateway": s.Gateway, "nameservers": orEmpty(s.Nameservers), "route_metric": s.RouteMetric}}}, nil
		case "get /network/interface/wlan0/info":
			return map[string]any{"interface": "wlan0", "type": "wireless", "ipv4": has("wlan0")}, nil
		case "post /network/interface/end0/update", "post /network/interface/wlan0/update":
			raw, _ := json.Marshal(data["ipv4"])
			var s ipSetting
			if err := json.Unmarshal(raw, &s); err != nil {
				return nil, &homeassistanttest.Refusal{Code: "unknown_error", Message: err.Error()}
			}
			set[strings.Split(text(sent["endpoint"]), "/")[3]] = &s

			return map[string]any{}, nil
		}

		return nil, &homeassistanttest.Refusal{Code: "unknown_error", Message: "404: Not Found"}
	})

	return home
}

func TestTheMachineIsDescribed(t *testing.T) {
	t.Parallel()

	got := session(t, machined(t)).Call(t, "machine_get", nil)
	want := map[string]any{"hostname": "homeassistant", "system": "Home Assistant OS 16.3", "board": "rpi5-64", "os_latest": "16.4", "started": "2026-12-09T00:00:00Z", "time_zone": "Europe/Amsterdam", "disk_gb": 32.0, "disk_free_gb": 3.0, "disk_worn": 92.0}
	for field, value := range want {
		if got[field] != value {
			t.Errorf("%s = %v, want %v", field, got[field], value)
		}
	}
	core, supervisor := anyRecord(got["core"]), anyRecord(got["supervisor"])
	if got["memory_gb"] != 8.0 || core["memory_mb"] != 1024.0 || core["memory_percent"] != 12.5 || core["cpu_percent"] != 2.4 || supervisor["memory_mb"] != 150.0 {
		t.Errorf("the machine's memory is %v, with Home Assistant using %v and the Supervisor %v", got["memory_gb"], core, supervisor)
	}
	if !acctest.IsBool(got["internet"], false) || !acctest.IsBool(got["clock_synced"], false) {
		t.Errorf("the machine was said to reach the internet %v, with its clock kept right %v", got["internet"], got["clock_synced"])
	}

	interfaces := acctest.Rows(t, got["interfaces"], "interfaces")
	if len(interfaces) != 2 {
		t.Fatalf("interfaces = %v, want the wired one and the Wi-Fi", interfaces)
	}
	wired, wifi := interfaces[0], interfaces[1]
	if ipv4 := anyRecord(wired["ipv4"]); wired["name"] != "end0" || !acctest.IsBool(wired["primary"], true) || ipv4["method"] != "static" || ipv4["gateway"] != "192.168.1.1" || !reflect.DeepEqual(ipv4["addresses"], []any{"192.168.1.20/24"}) {
		t.Errorf("the wired interface was given as %v", wired)
	}
	if wifi["wifi"] != "Upstairs" || acctest.Num(t, wifi["signal"], "signal") != 30 {
		t.Errorf("the Wi-Fi was given as %v", wifi)
	}
	if mounts := acctest.Rows(t, got["mounts"], "mounts"); len(mounts) != 1 || mounts[0]["share"] != "backups" || mounts[0]["state"] != "active" {
		t.Errorf("mounts = %v, want the share for backups", mounts)
	}
}

func TestTheMachineIsRenamedAndReaddressedAndPutBack(t *testing.T) {
	t.Parallel()

	home := machined(t)
	s, _ := undoSession(t, home)

	dry := s.Call(t, "machine_update", map[string]any{"hostname": "kitchen-pi", "dry_run": true})
	if said := acctest.Strs(t, dry["changes"], "changes"); !slices.Equal(said, []string{"would have renamed the machine from homeassistant to kitchen-pi"}) {
		t.Errorf("a dry run said %v", said)
	}

	renamed := s.Call(t, "machine_update", map[string]any{"hostname": "kitchen-pi"})
	if got := postedLast(t, home); got["endpoint"] != "/host/options" || !reflect.DeepEqual(got["data"], map[string]any{"hostname": "kitchen-pi"}) {
		t.Errorf("renaming sent %v", got)
	}
	if machine := s.Call(t, "machine_get", nil); machine["hostname"] != "kitchen-pi" {
		t.Errorf("renamed, the machine is called %v", machine["hostname"])
	}

	// the router gives it an address again, with a DNS server of its own besides; the route's priority, which machine_update does not set,
	// stays as it was
	readdressed := s.Call(t, "machine_update", map[string]any{"ipv4": map[string]any{"method": "auto", "nameservers": []string{"9.9.9.9"}}})
	if said := acctest.Strs(t, readdressed["changes"], "changes"); !slices.Equal(said, []string{"set end0's IPv4 from the router"}) {
		t.Errorf("readdressing said %v", said)
	}
	if got := postedLast(t, home); got["endpoint"] != "/network/interface/end0/update" || !reflect.DeepEqual(got["data"], map[string]any{"ipv4": map[string]any{"method": "auto", "nameservers": []any{"9.9.9.9"}, "route_metric": 100.0}}) {
		t.Errorf("readdressing sent %v", got)
	}
	if again := s.Call(t, "machine_update", map[string]any{"ipv4": map[string]any{"method": "auto", "nameservers": []string{"9.9.9.9"}}}); acctest.IsBool(again["changed"], true) {
		t.Errorf("asked again, machine_update said %v", again["changes"])
	}

	// each change is put back from its file
	for _, file := range []string{undoFileOf(t, readdressed), undoFileOf(t, renamed)} {
		s.Call(t, "undo", map[string]any{"file": file})
	}
	want := map[string]any{"ipv4": map[string]any{"method": "static", "address": []any{"192.168.1.20/24"}, "gateway": "192.168.1.1", "nameservers": []any{"192.168.1.1"}, "route_metric": 100.0}}
	if got := sent(t, home, "/network/interface/end0/update"); !reflect.DeepEqual(got, want) {
		t.Errorf("undoing sent %v, want %v", got, want)
	}
	if machine := s.Call(t, "machine_get", nil); machine["hostname"] != "homeassistant" {
		t.Errorf("undone, the machine is called %v", machine["hostname"])
	}
}

// An older Supervisor gives only what an interface has, so with auto, the nameservers set by hand are not kept; the route's priority is.
func TestAnOlderSupervisorsInterfaceIsPutBackFromWhatItHas(t *testing.T) {
	t.Parallel()

	home := machined(t)
	s, _ := undoSession(t, home)

	readdressed := s.Call(t, "machine_update", map[string]any{"interface": "wlan0", "ipv4": map[string]any{"method": "static", "addresses": []string{"192.168.1.21/24"}, "gateway": "192.168.1.1"}})
	if got := postedLast(t, home)["data"]; !reflect.DeepEqual(got, map[string]any{"ipv4": map[string]any{"method": "static", "address": []any{"192.168.1.21/24"}, "gateway": "192.168.1.1", "route_metric": 600.0}}) {
		t.Errorf("readdressing sent %v", got)
	}

	s.Call(t, "undo", map[string]any{"file": undoFileOf(t, readdressed)})
	if got := sent(t, home, "/network/interface/wlan0/update"); !reflect.DeepEqual(got, map[string]any{"ipv4": map[string]any{"method": "auto", "route_metric": 600.0}}) {
		t.Errorf("undoing sent %v", got)
	}
}

// sent is what was last sent to change one of the Supervisor's endpoints.
func sent(t *testing.T, home *homeassistanttest.Home, endpoint string) any {
	t.Helper()

	for _, one := range slices.Backward(home.Sent("supervisor/api")) {
		if got := recordOf(one); got["endpoint"] == endpoint {
			return got["data"]
		}
	}
	t.Fatalf("nothing was sent to %s", endpoint)

	return nil
}

// postedLast is the last change sent to the Supervisor, among the reads around it.
func postedLast(t *testing.T, home *homeassistanttest.Home) map[string]any {
	t.Helper()

	for _, one := range slices.Backward(home.Sent("supervisor/api")) {
		if got := recordOf(one); got["method"] == "post" {
			return got
		}
	}
	t.Fatal("nothing was sent to the Supervisor to change")

	return nil
}

func TestAddressesTheSupervisorWouldRefuseAreRefused(t *testing.T) {
	t.Parallel()

	s := session(t, machined(t))
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "nothing to change"},
		{map[string]any{"ipv4": map[string]any{"method": "dhcp"}}, "auto, static or disabled"},
		{map[string]any{"ipv4": map[string]any{"method": "static"}}, "needs an address"},
		{map[string]any{"ipv4": map[string]any{"method": "static", "addresses": []string{"192.168.1.20"}}}, "with the size of its network"},
		{map[string]any{"ipv4": map[string]any{"method": "static", "addresses": []string{"fd00::20/64"}}}, "with the size of its network"},
		{map[string]any{"ipv6": map[string]any{"method": "static", "addresses": []string{"fd00::20/64"}, "gateway": "192.168.1.1"}}, "is not an IPv6 address"},
		{map[string]any{"ipv4": map[string]any{"method": "auto", "addresses": []string{"192.168.1.20/24"}}}, "only when it is static"},
		{map[string]any{"interface": "eth9", "ipv4": map[string]any{"method": "auto"}}, "has no network interface eth9: it has end0 and wlan0"},
	} {
		if said := s.CallErr(t, "machine_update", c.args); !strings.Contains(said, c.want) {
			t.Errorf("machine_update with %v said %q, want it to say %q", c.args, said, c.want)
		}
	}
}

func TestWhatIsWrongWithTheMachineIsAudited(t *testing.T) {
	t.Parallel()

	got := session(t, machined(t)).Call(t, "audit_machine", nil)
	found := acctest.Rows(t, got["findings"], "findings")
	said := make([]string, 0, len(found))
	for _, f := range found {
		said = append(said, acctest.Str(f["severity"])+" "+acctest.Str(f["check"]))
	}
	if want := []string{"warning disk_worn", "warning no_internet", "notice clock", "notice disk_low", "notice weak_wifi"}; !slices.Equal(said, want) {
		t.Errorf("found %v, want %v", said, want)
	}
}

func TestAHomeWithNoSupervisorHasNoMachine(t *testing.T) {
	t.Parallel()

	s := session(t, lived(t))
	if said := s.CallErr(t, "machine_get", nil); !strings.Contains(said, "no Supervisor") {
		t.Errorf("machine_get without a Supervisor said %q", said)
	}
	if got := s.Call(t, "audit_machine", nil); len(acctest.Rows(t, got["findings"], "findings")) != 0 {
		t.Errorf("audit_machine found %v without a Supervisor", got["findings"])
	}
}
