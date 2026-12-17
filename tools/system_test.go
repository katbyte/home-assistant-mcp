package tools

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// serving is the stand-in's home as the server tools find it, answering what they change: its settings, its log levels, three updates (one
// waiting that backs up first, one only its maker installs, one up to date), its repairs and its backups. Its configuration is valid until
// broken is set, and restarting it has it say it is starting before it is running again.
type serving struct {
	*homeassistanttest.Home
	mu       sync.Mutex
	broken   bool
	config   map[string]any
	levels   []map[string]any
	updates  []map[string]any
	issues   []map[string]any
	backups  []map[string]any
	starting int
	// rebooting is how many reads of the states are left before the plug flashed comes back with its new firmware
	rebooting int
}

// objectOf is a value as a record, or nil when it is not one.
func objectOf(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}

	return m
}

func (s *serving) set(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

func newServing(t *testing.T) *serving {
	t.Helper()

	s := &serving{Home: lived(t)}
	s.config = map[string]any{"version": homeassistanttest.Release, "location_name": "Stand-in", "state": "RUNNING", "time_zone": "UTC", "currency": "EUR", "latitude": 52.1, "longitude": 4.3, "config_dir": "/config", "components": []string{"mqtt"}, "unit_system": map[string]any{"temperature": "°C", "length": "km"}}
	s.levels = []map[string]any{{"domain": "mqtt", "level": 10}}
	s.updates = []map[string]any{
		{"entity_id": "update.addon", "state": "on", "attributes": map[string]any{"title": "AdGuard Home", "installed_version": "1.0.0", "latest_version": "1.0.1", "supported_features": 9, "in_progress": false}},
		{"entity_id": "update.bulb", "state": "on", "attributes": map[string]any{"title": "Lamp Firmware", "installed_version": "1.93.3", "latest_version": "1.94.2", "supported_features": 0, "in_progress": false}},
		{"entity_id": "update.current", "state": "off", "attributes": map[string]any{"title": "Router", "installed_version": "2.0", "latest_version": "2.0", "supported_features": 1, "in_progress": false}},
		{"entity_id": "update.plug", "state": "on", "attributes": map[string]any{"title": "ESPHome", "installed_version": "2026.5.3", "latest_version": "2026.11.3", "supported_features": 1, "in_progress": false}},
	}
	s.issues = []map[string]any{
		{"issue_id": "old_yaml", "domain": "mqtt", "severity": "warning", "translation_key": "deprecated_yaml", "ignored": false},
		{"issue_id": "old_yaml", "domain": "hue", "severity": "warning", "translation_key": "deprecated_yaml", "ignored": false},
		{"issue_id": "no_disk", "domain": "recorder", "severity": "critical", "translation_key": "disk_full", "ignored": true},
	}
	s.backups = []map[string]any{{"backup_id": "b-old", "name": "Old", "date": "2026-01-01T00:00:00+00:00", "agents": map[string]any{"backup.local": map[string]any{"size": 10, "protected": false}}, "database_included": true, "failed_agent_ids": []string{}}}

	s.WebHandle(http.MethodPost, "/api/config/core/check_config", func(json.RawMessage) (int, any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.broken {
			return http.StatusOK, map[string]any{"result": "invalid", "errors": "Integration error: nope - Integration 'nope' not found.", "warnings": nil}
		}

		return http.StatusOK, map[string]any{"result": "valid", "errors": nil, "warnings": nil}
	})
	s.Answer("get_services", map[string]any{
		"automation": map[string]any{"reload": map[string]any{"fields": map[string]any{}}, "trigger": map[string]any{"fields": map[string]any{}}},
		"script":     map[string]any{"reload": map[string]any{"fields": map[string]any{}}},
		"notify":     map[string]any{"reload": map[string]any{"fields": map[string]any{}}},
		"frontend":   map[string]any{"reload_themes": map[string]any{"fields": map[string]any{}}},
	})
	s.Handle("get_config", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		s.mu.Lock()
		defer s.mu.Unlock()
		answer := maps.Clone(s.config)
		if s.starting > 0 {
			s.starting--
			answer["state"] = "STARTING"
		}

		return answer, nil
	})
	s.Handle("config/core/update", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		s.set(func() {
			maps.Copy(s.config, recordOf(fields))
			if s.config["unit_system"] == "us_customary" {
				s.config["unit_system"] = map[string]any{"temperature": "°F", "length": "mi"}
			}
		})

		return nil, nil
	})
	s.Handle("logger/log_info", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		s.mu.Lock()
		defer s.mu.Unlock()

		return slices.Clone(s.levels), nil
	})
	s.Handle("logger/integration_log_level", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		sent := recordOf(fields)
		level := map[string]int{"DEBUG": 10, "INFO": 20, "WARNING": 30, "NOTSET": 0}[text(sent["level"])]
		s.set(func() {
			// an integration put back logs at the default, warning
			s.levels = slices.DeleteFunc(s.levels, func(l map[string]any) bool { return l["domain"] == sent["integration"] })
			s.levels = append(s.levels, map[string]any{"domain": sent["integration"], "level": cmp.Or(level, 30)})
		})

		return nil, nil
	})
	s.Handle("get_states", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		s.mu.Lock()
		defer s.mu.Unlock()

		// a plug comes back with its new firmware on the second read after it is flashed
		if s.rebooting > 0 {
			s.rebooting--
			if s.rebooting == 0 {
				plug := s.updates[3]
				objectOf(plug["attributes"])["installed_version"], plug["state"] = "2026.11.3", "off"
			}
		}

		return slices.Clone(s.updates), nil
	})
	s.Handle("call_service", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		sent := recordOf(fields)
		entity := text(objectOf(sent["target"])["entity_id"])
		s.set(func() {
			for _, u := range s.updates {
				if u["entity_id"] != entity {
					continue
				}
				attributes := objectOf(u["attributes"])
				switch sent["service"] {
				case "install":
					if entity == "update.plug" {
						u["state"], s.rebooting = "unavailable", 2

						continue
					}
					attributes["installed_version"], u["state"] = attributes["latest_version"], "off"
				case "skip":
					attributes["skipped_version"], u["state"] = attributes["latest_version"], "off"
				case "clear_skipped":
					delete(attributes, "skipped_version")
					u["state"] = "on"
				}
			}
			if sent["service"] == "restart" {
				s.starting = 2
			}
		})

		return map[string]any{"context": map[string]any{"id": "c1"}}, nil
	})
	s.Handle("repairs/list_issues", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		s.mu.Lock()
		defer s.mu.Unlock()

		return map[string]any{"issues": slices.Clone(s.issues)}, nil
	})
	s.Handle("repairs/ignore_issue", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		sent := recordOf(fields)
		s.set(func() {
			for _, i := range s.issues {
				if i["issue_id"] == sent["issue_id"] && i["domain"] == sent["domain"] {
					i["ignored"] = sent["ignore"]
				}
			}
		})

		return nil, nil
	})
	s.Answer("backup/agents/info", map[string]any{"agents": []map[string]any{{"agent_id": "cloud.offsite", "name": "Offsite"}, {"agent_id": "backup.local", "name": "This system"}}})
	s.Handle("backup/info", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		s.mu.Lock()
		defer s.mu.Unlock()

		return map[string]any{"backups": slices.Clone(s.backups), "state": "idle", "agent_errors": map[string]any{}}, nil
	})
	s.Handle("backup/generate", func(fields map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		sent := recordOf(fields)
		s.set(func() {
			agents := map[string]any{}
			for _, a := range acctest.Texts(sent["agent_ids"]) {
				agents[a] = map[string]any{"size": 2048, "protected": sent["password"] != nil}
			}
			s.backups = append(s.backups, map[string]any{"backup_id": "b-made", "name": sent["name"], "date": "2026-12-11T10:00:00+00:00", "agents": agents, "database_included": sent["include_database"], "failed_agent_ids": []string{}})
		})

		return map[string]any{"backup_job_id": "job-1"}, nil
	})

	return s
}

func TestTheConfigurationIsCheckedBeforeAReloadOrARestart(t *testing.T) {
	t.Parallel()

	home := newServing(t)
	s := session(t, home.Home)

	if got := s.Call(t, "server_check", nil); !acctest.IsBool(got["valid"], true) || got["errors"] != nil {
		t.Errorf("a valid configuration is checked as %v", got)
	}
	if said := s.CallErr(t, "server_reload", map[string]any{"parts": []string{"nope"}}); !strings.Contains(said, "nope cannot be reloaded: it is one of automation, core, custom_templates, script, themes") {
		t.Errorf("a part there is none of: %s", said)
	}
	if dry := s.Call(t, "server_reload", map[string]any{"parts": []string{"automation", "core"}, "dry_run": true}); changesSaid(t, dry) != "would have reloaded automation and core" || len(home.Sent("call_service")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}

	s.Call(t, "server_reload", map[string]any{"parts": []string{"automation", "core", "Automation"}})
	reloaded := make([]string, 0, 2)
	for _, sent := range home.Sent("call_service") {
		reloaded = append(reloaded, text(recordOf(sent)["domain"])+"."+text(recordOf(sent)["service"]))
	}
	if !slices.Equal(reloaded, []string{"automation.reload", "homeassistant.reload_core_config"}) {
		t.Errorf("reloaded %v", reloaded)
	}
	if all := s.Call(t, "server_reload", nil); changesSaid(t, all) != "reloaded all of configuration.yaml" || recordOf(home.Sent("call_service")[2])["service"] != "reload_all" {
		t.Errorf("reloading everything answered %v", all)
	}

	home.set(func() { home.broken = true })
	if got := s.Call(t, "server_check", nil); !acctest.IsBool(got["valid"], false) || !strings.Contains(acctest.Str(got["errors"]), "Integration 'nope' not found") {
		t.Errorf("a broken configuration is checked as %v", got)
	}
	for _, tool := range []string{"server_reload", "server_restart"} {
		if said := s.CallErr(t, tool, nil); !strings.Contains(said, "the configuration is not valid, so Home Assistant was not") || len(home.Sent("call_service")) != 3 {
			t.Errorf("%s with a broken configuration: %s", tool, said)
		}
	}
}

func TestARestartIsWaitedFor(t *testing.T) {
	t.Parallel()

	home := newServing(t)
	s := session(t, home.Home)

	if dry := s.Call(t, "server_restart", map[string]any{"safe_mode": true, "dry_run": true}); changesSaid(t, dry) != "would have restarted Home Assistant in safe mode" || !acctest.IsBool(dry["back"], false) || len(home.Sent("call_service")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}

	got := s.Call(t, "server_restart", nil)
	if sent := recordOf(home.Sent("call_service")[0]); sent["service"] != "restart" || !acctest.IsBool(objectOf(sent["service_data"])["safe_mode"], false) {
		t.Errorf("sent %v", sent)
	}
	if changesSaid(t, got) != "restarted Home Assistant" || !acctest.IsBool(got["back"], true) || acctest.Str(got["away"]) == "" {
		t.Errorf("a restart answered %v", got)
	}
}

func TestTheHomesSettingsAreChangedWithoutSayingWhereItIs(t *testing.T) {
	t.Parallel()

	home := newServing(t)
	s := session(t, home.Home)

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "nothing was given to change"},
		{map[string]any{"update_units": true}, "nothing was given to change"},
		{map[string]any{"unit_system": "imperial"}, "unit_system is metric or us_customary, not imperial"},
	} {
		if said := s.CallErr(t, "server_update", c.args); !strings.Contains(said, c.want) {
			t.Errorf("%v was refused with %q, want %q", c.args, said, c.want)
		}
	}

	got := s.Call(t, "server_update", map[string]any{"name": "Cabin", "latitude": 61.25, "longitude": 7.5, "unit_system": "us_customary", "external_url": "https://cabin.example", "internal_url": "none"})
	sent := recordOf(home.Sent("config/core/update")[0])
	if sent["location_name"] != "Cabin" || sent["latitude"] != 61.25 || sent["unit_system"] != "us_customary" || sent["external_url"] != "https://cabin.example" {
		t.Errorf("sent %v", sent)
	}
	if _, cleared := sent["internal_url"]; cleared {
		t.Errorf("an address there was none of was taken away: %v", sent)
	}
	if want := `renamed the home "Cabin", moved the home, made its units us_customary, made its external address "https://cabin.example"`; changesSaid(t, got) != want {
		t.Errorf("changed %q, want %q", changesSaid(t, got), want)
	}
	if settings := acctest.Object(t, got["settings"], "settings"); settings["name"] != "Cabin" || settings["unit_system"] != "us_customary" || settings["external_url"] != "https://cabin.example" {
		t.Errorf("read back %v", settings)
	}
	if raw, _ := json.Marshal(got); strings.Contains(string(raw), "61.25") || strings.Contains(string(raw), "latitude") {
		t.Errorf("the answer says where the home is: %s", raw)
	}

	if again := s.Call(t, "server_update", map[string]any{"name": "Cabin", "currency": "EUR"}); !acctest.IsBool(again["changed"], false) || len(home.Sent("config/core/update")) != 1 {
		t.Errorf("the same settings again answered %v", again)
	}
}

func TestAnIntegrationsLoggingIsRaisedAndPutBack(t *testing.T) {
	t.Parallel()

	home := newServing(t)
	s := session(t, home.Home)

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"integration": "zha", "level": "loud"}, `level is debug, info, warning, error, critical or default, not "loud"`},
		{map[string]any{"integration": "zha", "level": "debug", "persistence": "forever"}, `persistence is none, once or permanent, not "forever"`},
	} {
		if said := s.CallErr(t, "log_level", c.args); !strings.Contains(said, c.want) {
			t.Errorf("%v was refused with %q, want %q", c.args, said, c.want)
		}
	}

	raised := s.Call(t, "log_level", map[string]any{"integration": "zha", "level": "debug"})
	if sent := recordOf(home.Sent("logger/integration_log_level")[0]); sent["integration"] != "zha" || sent["level"] != "DEBUG" || sent["persistence"] != "none" {
		t.Errorf("sent %v", sent)
	}
	if changesSaid(t, raised) != "set zha to log at debug, until Home Assistant restarts" || raised["level"] != "debug" {
		t.Errorf("raised %v", raised)
	}
	if again := s.Call(t, "log_level", map[string]any{"integration": "zha", "level": "debug"}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("the same level again answered %v", again)
	}

	back := s.Call(t, "log_level", map[string]any{"integration": "mqtt", "level": "default", "persistence": "once"})
	if sent := recordOf(home.Sent("logger/integration_log_level")[1]); sent["level"] != "NOTSET" || sent["persistence"] != "once" || back["level"] != "warning" || changesSaid(t, back) != "put mqtt back to logging at the default" {
		t.Errorf("sent %v and read back %v", sent, back)
	}
}

func TestUpdatesAreInstalledAndSkippedOnlyAsTheyAllow(t *testing.T) {
	t.Parallel()

	home := newServing(t)
	s := session(t, home.Home)

	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"update_install", map[string]any{"update": "switch.kettle"}, "switch.kettle is not an update: entity_list with domain update lists them"},
		{"update_install", map[string]any{"update": "update.gone"}, "there is no update update.gone"},
		{"update_install", map[string]any{"update": "update.bulb"}, "Lamp Firmware (update.bulb) cannot be installed from Home Assistant"},
		{"update_install", map[string]any{"update": "update.current"}, "Router (update.current) is up to date at 2.0, so nothing was installed"},
		{"update_install", map[string]any{"update": "update.addon", "version": "1.0.0"}, "installs only the newest version, 1.0.1"},
		{"update_skip", map[string]any{"update": "update.current"}, "is up to date at 2.0, so there is nothing to skip"},
	} {
		if said := s.CallErr(t, c.tool, c.args); !strings.Contains(said, c.want) {
			t.Errorf("%s %v was refused with %q, want %q", c.tool, c.args, said, c.want)
		}
	}

	if dry := s.Call(t, "update_install", map[string]any{"update": "update.addon", "backup": true, "dry_run": true}); changesSaid(t, dry) != "would have installed 1.0.1 of AdGuard Home (update.addon), which was at 1.0.0" || len(home.Sent("call_service")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}
	installed := s.Call(t, "update_install", map[string]any{"update": "update.addon", "backup": true})
	if sent := recordOf(home.Sent("call_service")[0]); sent["service"] != "install" || !acctest.IsBool(objectOf(sent["service_data"])["backup"], true) || objectOf(sent["target"])["entity_id"] != "update.addon" {
		t.Errorf("sent %v", sent)
	}
	if u := acctest.Object(t, installed["update"], "update"); u["installed"] != "1.0.1" || !acctest.IsBool(u["waiting"], false) {
		t.Errorf("read back %v", u)
	}

	skipped := s.Call(t, "update_skip", map[string]any{"update": "update.bulb"})
	if u := acctest.Object(t, skipped["update"], "update"); changesSaid(t, skipped) != "skipped 1.94.2 of Lamp Firmware (update.bulb)" || u["skipped"] != "1.94.2" || !acctest.IsBool(u["waiting"], false) {
		t.Errorf("skipped %v", skipped)
	}
	if again := s.Call(t, "update_skip", map[string]any{"update": "update.bulb"}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("skipping it again answered %v", again)
	}
	offered := s.Call(t, "update_skip", map[string]any{"update": "update.bulb", "clear": true})
	if u := acctest.Object(t, offered["update"], "update"); changesSaid(t, offered) != "offered 1.94.2 of Lamp Firmware (update.bulb) again" || u["skipped"] != nil || !acctest.IsBool(u["waiting"], true) {
		t.Errorf("offered again %v", offered)
	}
}

func TestARepairIsIgnoredAndListedAgain(t *testing.T) {
	t.Parallel()

	home := newServing(t)
	s := session(t, home.Home)

	if said := s.CallErr(t, "repair_ignore", map[string]any{"repair": "old_yaml"}); !strings.Contains(said, `2 repairs go by "old_yaml": give the domain that raised it, hue and mqtt`) {
		t.Errorf("a repair two raised: %s", said)
	}
	if said := s.CallErr(t, "repair_ignore", map[string]any{"repair": "nope"}); !strings.Contains(said, "repair_list lists them") {
		t.Errorf("a repair there is none of: %s", said)
	}

	ignored := s.Call(t, "repair_ignore", map[string]any{"repair": "old_yaml", "domain": "mqtt"})
	if sent := recordOf(home.Sent("repairs/ignore_issue")[0]); sent["domain"] != "mqtt" || sent["issue_id"] != "old_yaml" || !acctest.IsBool(sent["ignore"], true) {
		t.Errorf("sent %v", sent)
	}
	if changesSaid(t, ignored) != "ignored the repair old_yaml that mqtt raised" || !acctest.IsBool(acctest.Object(t, ignored["repair"], "repair")["ignored"], true) {
		t.Errorf("ignored %v", ignored)
	}
	if again := s.Call(t, "repair_ignore", map[string]any{"repair": "old_yaml", "domain": "mqtt"}); !acctest.IsBool(again["changed"], false) || len(home.Sent("repairs/ignore_issue")) != 1 {
		t.Errorf("ignoring it again answered %v", again)
	}

	if back := s.Call(t, "repair_ignore", map[string]any{"repair": "no_disk", "undo": true}); changesSaid(t, back) != "stopped ignoring the repair no_disk that recorder raised" || !acctest.IsBool(recordOf(home.Sent("repairs/ignore_issue")[1])["ignore"], false) {
		t.Errorf("stopped ignoring %v", back)
	}
}

func TestABackupIsMadeWhereItIsAsked(t *testing.T) {
	t.Parallel()

	home := newServing(t)
	s := session(t, home.Home)

	if said := s.CallErr(t, "backup_create", map[string]any{"places": []string{"nas.share"}}); !strings.Contains(said, "nas.share is not a place Home Assistant keeps backups: it is one of cloud.offsite and backup.local") {
		t.Errorf("a place there is none of: %s", said)
	}
	if dry := s.Call(t, "backup_create", map[string]any{"name": "Before the move", "dry_run": true}); changesSaid(t, dry) != `would have made the backup "Before the move", kept on backup.local` || len(home.Sent("backup/generate")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}

	made := s.Call(t, "backup_create", map[string]any{"name": "Before the move", "without_database": true, "password": "hunter2"})
	sent := recordOf(home.Sent("backup/generate")[0])
	if !slices.Equal(acctest.Texts(sent["agent_ids"]), []string{"backup.local"}) || !acctest.IsBool(sent["include_database"], false) || sent["password"] != "hunter2" || sent["name"] != "Before the move" {
		t.Errorf("sent %v", sent)
	}
	backup := acctest.Object(t, made["backup"], "backup")
	if backup["backup_id"] != "b-made" || !acctest.IsBool(backup["database"], false) || !acctest.IsBool(backup["protected"], true) || !slices.Equal(acctest.Texts(backup["places"]), []string{"backup.local"}) {
		t.Errorf("made %v", backup)
	}
	if raw, _ := json.Marshal(made); strings.Contains(string(raw), "hunter2") {
		t.Errorf("the answer says the password: %s", raw)
	}
}

func TestAnUpdateIsReadBackOnceItReportsTheNewVersion(t *testing.T) {
	t.Parallel()

	// the plug restarts with its new firmware, and says so on the second read after it is flashed
	installed := session(t, newServing(t).Home).Call(t, "update_install", map[string]any{"update": "update.plug"})
	if u := acctest.Object(t, installed["update"], "update"); u["installed"] != "2026.11.3" || !acctest.IsBool(u["waiting"], false) || changesSaid(t, installed) != "installed 2026.11.3 of ESPHome (update.plug), which was at 2026.5.3" {
		t.Errorf("installing the plug's firmware answered %v", installed)
	}
}

// The web server's settings are read with which ones Home Assistant runs on, its own moved out of configuration.yaml or that file's.
func TestTheWebServersSettingsAreRead(t *testing.T) {
	t.Parallel()

	home := lived(t)
	stable := map[string]any{"cors_allowed_origins": []string{"https://cast.home-assistant.io"}, "created_at": "2026-09-21T19:08:12+00:00", "error": nil, "error_message": nil, "ip_ban_enabled": true, "login_attempts_threshold": 5, "server_port": 8123, "ssl_peer_certificate_remote": false, "ssl_profile": "modern", "trusted_proxies": []string{"172.30.33.0/24"}, "use_x_forwarded_for": true, "use_x_frame_options": true}
	fallback := map[string]any{"cors_allowed_origins": []string{}, "created_at": "2026-09-21T19:08:12+00:00", "error": nil, "error_message": nil, "ip_ban_enabled": false, "login_attempts_threshold": -1, "server_port": 8123, "ssl_peer_certificate_remote": false, "ssl_profile": "modern", "use_x_frame_options": true}
	home.Answer("http/config", map[string]any{"active_config_type": "stable", "default": fallback, "pending": nil, "revert_at": nil, "stable": stable})

	got := session(t, home).Call(t, "server_http", nil)
	if got["active"] != "stable" || got["pending"] != nil || got["revert_at"] != nil {
		t.Errorf("server_http answered %v", got)
	}
	own := acctest.Object(t, got["stable"], "stable")
	if acctest.Num(t, own["port"], "port") != 8123 || !acctest.IsBool(own["use_x_forwarded_for"], true) || !slices.Equal(acctest.Strs(t, own["trusted_proxies"], "trusted_proxies"), []string{"172.30.33.0/24"}) || own["saved"] != "2026-09-21T19:08:12Z" || own["error"] != nil {
		t.Errorf("its own settings were read as %v", own)
	}
	if acctest.Num(t, acctest.Object(t, got["default"], "default")["login_attempts_threshold"], "login_attempts_threshold") != -1 {
		t.Errorf("the settings with none set were read as %v", got["default"])
	}
}
