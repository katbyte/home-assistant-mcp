package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// restartWait is how long server_restart waits for Home Assistant to come back: a Home Assistant OS machine can take minutes.
const restartWait = 5 * time.Minute

// configChecked is what Home Assistant says of its configuration files: whether they are valid, and what is wrong or warned of.
type configChecked struct {
	Valid    bool   `json:"valid"`
	Errors   string `json:"errors,omitempty"   jsonschema:"what makes it invalid, as Home Assistant words it"`
	Warnings string `json:"warnings,omitempty" jsonschema:"what it warns of, which does not stop a restart"`
}

// configCheck checks the configuration files, as the app does before a restart.
func (r *registry) configCheck(ctx context.Context) (configChecked, error) {
	got, err := r.web.Config.PostConfigCoreCheckConfig(ctx)
	if err != nil {
		return configChecked{}, fmt.Errorf("checking the configuration: %w", err)
	}
	if got.Answer == nil {
		return configChecked{}, errors.New("no answer came of checking the configuration")
	}

	return configChecked{Valid: got.Answer.Result == "valid", Errors: text(got.Answer.Errors), Warnings: text(got.Answer.Warnings)}, nil
}

// refuseBroken refuses to go on when the configuration files are not valid, which Home Assistant would refuse too.
func (r *registry) refuseBroken(ctx context.Context, what string) error {
	checked, err := r.configCheck(ctx)
	if err != nil {
		return err
	}
	if !checked.Valid {
		return fmt.Errorf("the configuration is not valid, so Home Assistant was not %s: %s", what, checked.Errors)
	}

	return nil
}

// action is one of Home Assistant's actions, by its domain and its name.
type action struct{ domain, service string }

// reloadables are what can be reloaded from configuration.yaml without a restart, by the name server_reload takes: every integration with a
// reload action, and the parts of Home Assistant's own.
func (r *registry) reloadables(ctx context.Context) (map[string]action, error) {
	services, err := r.ha.Core.GetServices(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the actions: %w", err)
	}

	parts := map[string]action{"core": {"homeassistant", "reload_core_config"}, "custom_templates": {"homeassistant", "reload_custom_templates"}}
	if _, has := services.Answer["frontend"]["reload_themes"]; has {
		parts["themes"] = action{"frontend", "reload_themes"}
	}
	for domain, actions := range services.Answer {
		if _, has := actions["reload"]; has && domain != "notify" {
			parts[domain] = action{domain, "reload"}
		}
	}

	return parts, nil
}

// restarted waits for Home Assistant to go away and come back running, and answers how it came back and how long that took. It is nil when
// Home Assistant was not back in time.
func (r *registry) restarted(ctx context.Context, wait time.Duration) (*homeassistant.GetConfigResult, time.Duration) {
	start := time.Now()
	away := false
	for time.Since(start) < wait {
		asked, cancel := context.WithTimeout(ctx, 5*time.Second)
		got, err := r.ha.Core.GetConfig(asked)
		cancel()

		switch {
		case err != nil || got.Answer == nil || got.Answer.State != "RUNNING":
			away = true
		case away:
			// back means the Supervisor is done with it too, where there is one; Home Assistant is back either way
			_ = r.settled(ctx, wait-time.Since(start))

			return got.Answer, time.Since(start)
		}

		select {
		case <-ctx.Done():
			return nil, time.Since(start)
		case <-time.After(250 * time.Millisecond):
		}
	}

	return nil, time.Since(start)
}

// unitSystemOf is the name of the units a home keeps, as server_update takes it.
func unitSystemOf(units *homeassistant.GetConfigResultUnitSystem) string {
	if units != nil && units.Temperature == "°F" {
		return "us_customary"
	}

	return "metric"
}

// logLevels are the levels a log can be set to, by name, as Home Assistant counts them.
var logLevels = map[string]int{"default": 0, "debug": 10, "info": 20, "warning": 30, "error": 40, "critical": 50}

// logLevelOf is the level an integration logs at, by name: default for one never set.
func (r *registry) logLevelOf(ctx context.Context, integration string) (string, error) {
	got, err := r.ha.Logger.LogInfo(ctx)
	if err != nil {
		return "", fmt.Errorf("reading the log levels: %w", err)
	}
	for _, l := range got.Answer {
		if l.Domain != integration {
			continue
		}
		for name, level := range logLevels {
			if level == l.Level {
				return name, nil
			}
		}

		return strconv.Itoa(l.Level), nil
	}

	return "default", nil
}

func registerSystemTools(r *registry) {
	add(r, readTool, &mcp.Tool{
		Name:        "server_check",
		Description: "Check the configuration files, as Developer tools > YAML does before a restart: whether they are valid, what makes them not, and what they warn of. Changes nothing.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, configChecked, error) {
		checked, err := r.configCheck(ctx)

		return nil, checked, err
	})

	type httpSettings struct {
		Port                   int      `json:"port"`
		UseXForwardedFor       bool     `json:"use_x_forwarded_for"            jsonschema:"whether it takes a visitor's address from a proxy in front of it"`
		TrustedProxies         []string `json:"trusted_proxies,omitempty"      jsonschema:"the proxies it takes that address from"`
		IPBanEnabled           bool     `json:"ip_ban_enabled"                 jsonschema:"whether it bans an address after too many failed logins"`
		LoginAttemptsThreshold int      `json:"login_attempts_threshold"       jsonschema:"how many failed logins ban an address"`
		CorsAllowedOrigins     []string `json:"cors_allowed_origins,omitempty" jsonschema:"the web pages elsewhere let call it"`
		SslProfile             string   `json:"ssl_profile,omitempty"`
		UseXFrameOptions       bool     `json:"use_x_frame_options"            jsonschema:"whether it refuses to be shown inside another site's page"`
		Saved                  string   `json:"saved,omitempty"`
		Error                  string   `json:"error,omitempty"                jsonschema:"why Home Assistant could not use them"`
	}
	type httpOut struct {
		Active   string        `json:"active"              jsonschema:"which settings it runs on, as Home Assistant names them: yaml for the http: block of configuration.yaml, stable for its own, pending for a change being tried, default for none"`
		Stable   *httpSettings `json:"stable,omitempty"    jsonschema:"its own settings, which it keeps once they are moved out of configuration.yaml"`
		Pending  *httpSettings `json:"pending,omitempty"   jsonschema:"a change being tried, put back at revert_at unless kept"`
		RevertAt string        `json:"revert_at,omitempty"`
		Default  *httpSettings `json:"default,omitempty"   jsonschema:"what it runs on with nothing set"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "server_http",
		Description: "Read the settings of the web server Home Assistant answers on: its port, the proxies it trusts, and whether it bans an address after failed logins. Says which it runs on, the http: block of configuration.yaml or its own, the way to see whether that block can come out. Changes nothing.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, httpOut, error) {
		got, err := r.ha.Http.Config(ctx)
		if err != nil {
			return nil, httpOut{}, fmt.Errorf("reading the web server's settings: %w", err)
		}
		a := got.Answer
		if a == nil {
			return nil, httpOut{}, errors.New("no settings came back for the web server")
		}

		c := r.clock(ctx)
		out := httpOut{Active: a.ActiveConfigType}
		if at, ok := a.RevertAt.(string); ok {
			out.RevertAt = c.told(at)
		}
		if s := a.Stable; s != nil {
			out.Stable = &httpSettings{Port: s.ServerPort, UseXForwardedFor: s.UseXForwardedFor, TrustedProxies: s.TrustedProxies, IPBanEnabled: s.IpBanEnabled, LoginAttemptsThreshold: s.LoginAttemptsThreshold, CorsAllowedOrigins: s.CorsAllowedOrigins, SslProfile: s.SslProfile, UseXFrameOptions: s.UseXFrameOptions, Saved: c.stamp(s.CreatedAt.Time), Error: cmp.Or(s.ErrorMessage, s.Error)}
		}
		if s := a.Pending; s != nil {
			out.Pending = &httpSettings{Port: s.ServerPort, IPBanEnabled: s.IpBanEnabled, LoginAttemptsThreshold: s.LoginAttemptsThreshold, CorsAllowedOrigins: s.CorsAllowedOrigins, SslProfile: s.SslProfile, UseXFrameOptions: s.UseXFrameOptions, Saved: c.stamp(s.CreatedAt.Time), Error: cmp.Or(s.ErrorMessage, s.Error)}
		}
		if s := a.Default; s != nil {
			out.Default = &httpSettings{Port: s.ServerPort, IPBanEnabled: s.IpBanEnabled, LoginAttemptsThreshold: s.LoginAttemptsThreshold, CorsAllowedOrigins: s.CorsAllowedOrigins, SslProfile: s.SslProfile, UseXFrameOptions: s.UseXFrameOptions}
		}

		return nil, out, nil
	})

	type reloadIn struct {
		Parts []string `json:"parts,omitempty" jsonschema:"what to reload, by the integration that reads it: automation, script, scene, group, template, input_boolean and more; core for the name, units and customizations; themes; custom_templates; all of it unless given"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "server_reload",
		Description: "Reload what configuration.yaml sets up, without a restart, as Developer tools > YAML does: all of it, or the parts named. The configuration is checked first, and nothing is reloaded when it is not valid; server_check says why.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in reloadIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		parts, err := r.reloadables(ctx)
		if err != nil {
			return nil, out, err
		}

		var asked []action
		var named []string
		for _, part := range in.Parts {
			if strings.EqualFold(part, "all") {
				asked, named = nil, nil

				break
			}
			a, ok := parts[strings.ToLower(part)]
			if !ok {
				return nil, out, fmt.Errorf("%s cannot be reloaded: it is one of %s", part, strings.Join(slices.Sorted(maps.Keys(parts)), ", "))
			}
			if !slices.Contains(asked, a) {
				asked, named = append(asked, a), append(named, strings.ToLower(part))
			}
		}
		if err := r.refuseBroken(ctx, "reloaded"); err != nil {
			return nil, out, err
		}

		done := &changes{dry: in.DryRun}
		if len(asked) == 0 {
			if done.did("reloaded all of configuration.yaml") {
				if _, err := r.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "homeassistant", Service: "reload_all"}); err != nil {
					return nil, out, fmt.Errorf("reloading: %w", err)
				}
			}
		} else if done.did("reloaded %s", joined(named)) {
			for _, a := range asked {
				if _, err := r.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: a.domain, Service: a.service}); err != nil {
					return nil, out, fmt.Errorf("reloading %s: %w", a.domain, err)
				}
			}
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})

	type restartIn struct {
		SafeMode bool `json:"safe_mode,omitempty" jsonschema:"start without custom integrations and the frontend's extras, to get past one that breaks it"`
		dryRunIn
	}
	type restartOut struct {
		Changed  bool     `json:"changed"             jsonschema:"something was changed; with a dry run, something would be"`
		Changes  []string `json:"changes"`
		Back     bool     `json:"back"                jsonschema:"Home Assistant answered again, running, after it restarted; false with a dry run"`
		Away     string   `json:"away,omitempty"      jsonschema:"how long it was gone, as 41s"`
		SafeMode bool     `json:"safe_mode,omitempty" jsonschema:"it came back in safe mode"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "server_restart",
		Description: "Restart Home Assistant, as Settings > System > Restart does, and wait up to five minutes for it to come back. The configuration is checked first, and it is not restarted when it is not valid; server_check says why. Everything it runs stops while it restarts.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in restartIn) (*mcp.CallToolResult, restartOut, error) {
		out := restartOut{Changed: true}
		if err := r.refuseBroken(ctx, "restarted"); err != nil {
			return nil, out, err
		}

		done := &changes{dry: in.DryRun}
		how := "restarted Home Assistant"
		if in.SafeMode {
			how += " in safe mode"
		}
		if done.did("%s", how) {
			_, err := r.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "homeassistant", Service: "restart", ServiceData: map[string]any{"safe_mode": in.SafeMode}})
			if err != nil && !errors.Is(err, homeassistantws.ErrLost) {
				return nil, out, fmt.Errorf("restarting: %w", err)
			}

			back, took := r.restarted(ctx, restartWait)
			out.Away = took.Round(time.Second).String()
			if back == nil {
				done.said = append(done.said, "it was not back after "+out.Away)
			} else {
				out.Back, out.SafeMode = true, back.SafeMode
			}
		}
		out.Changes = done.list()

		return nil, out, nil
	})

	type serverIn struct {
		Name        string   `json:"name,omitempty"         jsonschema:"what the home is called"`
		Latitude    *float64 `json:"latitude,omitempty"     jsonschema:"where the home is, with longitude; never said back"`
		Longitude   *float64 `json:"longitude,omitempty"`
		Elevation   *int     `json:"elevation,omitempty"    jsonschema:"how high the home is, in metres or feet by its units"`
		Radius      *int     `json:"radius,omitempty"       jsonschema:"how far the home zone reaches, in metres"`
		UnitSystem  string   `json:"unit_system,omitempty"  jsonschema:"metric or us_customary"`
		UpdateUnits bool     `json:"update_units,omitempty" jsonschema:"with unit_system, also change the units entities show to the new ones"`
		TimeZone    string   `json:"time_zone,omitempty"    jsonschema:"as Europe/Amsterdam"`
		Currency    string   `json:"currency,omitempty"     jsonschema:"as EUR"`
		Country     string   `json:"country,omitempty"      jsonschema:"as NL"`
		Language    string   `json:"language,omitempty"     jsonschema:"as en or nl"`
		InternalURL string   `json:"internal_url,omitempty" jsonschema:"its address on the home network; none for none"`
		ExternalURL string   `json:"external_url,omitempty" jsonschema:"its address from outside; none for none"`
		dryRunIn
	}
	type settingsOut struct {
		Name        string `json:"name"`
		UnitSystem  string `json:"unit_system"`
		TimeZone    string `json:"time_zone"`
		Currency    string `json:"currency,omitempty"`
		Country     string `json:"country,omitempty"`
		Language    string `json:"language,omitempty"`
		InternalURL string `json:"internal_url,omitempty"`
		ExternalURL string `json:"external_url,omitempty"`
	}
	type serverOut struct {
		Changed  bool        `json:"changed"  jsonschema:"something was changed; with a dry run, something would be"`
		Changes  []string    `json:"changes"`
		Settings settingsOut `json:"settings" jsonschema:"the home's settings read back afterwards, where it is left out; with a dry run, as they are now"`
		undoOut
	}
	settingsOf := func(c *homeassistant.GetConfigResult) settingsOut {
		return settingsOut{Name: c.LocationName, UnitSystem: unitSystemOf(c.UnitSystem), TimeZone: c.TimeZone, Currency: c.Currency, Country: c.Country, Language: c.Language, InternalURL: text(c.InternalUrl), ExternalURL: text(c.ExternalUrl)}
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "server_update",
		Description: "Change the home's settings, as Settings > System > General does: its name, where it is, its units, time zone, currency, country, language and addresses. Settings not given are kept. Answers the settings read back afterwards; where it is on a map is never said back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in serverIn) (*mcp.CallToolResult, serverOut, error) {
		if in == (serverIn{dryRunIn: in.dryRunIn, UpdateUnits: in.UpdateUnits}) {
			return nil, serverOut{}, errors.New("nothing was given to change")
		}
		got, err := r.ha.Core.GetConfig(ctx)
		if err != nil {
			return nil, serverOut{}, fmt.Errorf("reading the settings: %w", err)
		}
		if got.Answer == nil {
			return nil, serverOut{}, errors.New("no answer came of reading the settings")
		}
		now := got.Answer
		if in.UnitSystem != "" && in.UnitSystem != "metric" && in.UnitSystem != "us_customary" {
			return nil, serverOut{}, fmt.Errorf("unit_system is metric or us_customary, not %s", in.UnitSystem)
		}

		var fields homeassistant.ConfigCoreUpdateFields
		var said []string
		if name := strings.TrimSpace(in.Name); name != "" && name != now.LocationName {
			fields.LocationName, said = name, append(said, fmt.Sprintf("renamed the home %q", name))
		}
		if (in.Latitude != nil && *in.Latitude != now.Latitude) || (in.Longitude != nil && *in.Longitude != now.Longitude) {
			fields.Latitude, fields.Longitude, said = in.Latitude, in.Longitude, append(said, "moved the home")
		}
		if in.Elevation != nil && *in.Elevation != now.Elevation {
			fields.Elevation, said = in.Elevation, append(said, "changed its elevation")
		}
		if in.Radius != nil && *in.Radius != now.Radius {
			fields.Radius, said = in.Radius, append(said, fmt.Sprintf("made its home zone reach %d metres", *in.Radius))
		}
		if in.UnitSystem != "" && in.UnitSystem != unitSystemOf(now.UnitSystem) {
			fields.UnitSystem, said = homeassistant.ConfigCoreUpdateFieldsUnitSystem(in.UnitSystem), append(said, "made its units "+in.UnitSystem)
			if in.UpdateUnits {
				fields.UpdateUnits, said = new(true), append(said, "changed the units its entities show")
			}
		}
		if in.TimeZone != "" && in.TimeZone != now.TimeZone {
			fields.TimeZone, said = in.TimeZone, append(said, "set its time zone to "+in.TimeZone)
		}
		if in.Currency != "" && in.Currency != now.Currency {
			fields.Currency, said = in.Currency, append(said, "set its currency to "+in.Currency)
		}
		if in.Country != "" && in.Country != now.Country {
			fields.Country, said = homeassistant.ConfigCoreUpdateFieldsCountry(in.Country), append(said, "set its country to "+in.Country)
		}
		if in.Language != "" && in.Language != now.Language {
			fields.Language, said = homeassistant.ConfigCoreUpdateFieldsLanguage(in.Language), append(said, "set its language to "+in.Language)
		}
		for _, address := range []struct {
			asked, now, what string
			field            *client.Nullable[string]
		}{{in.InternalURL, text(now.InternalUrl), "internal address", &fields.InternalUrl}, {in.ExternalURL, text(now.ExternalUrl), "external address", &fields.ExternalUrl}} {
			*address.field = cleared(address.asked, address.now, address.what, &said)
		}

		done := &changes{dry: in.DryRun}
		out := serverOut{Settings: settingsOf(now)}
		if len(said) > 0 && done.did("%s", strings.Join(said, ", ")) {
			if err := r.keep(ctx, "server", "core", "server"); err != nil {
				return nil, out, err
			}
			if _, err := r.ha.ConfigCore.Update(ctx, fields); err != nil {
				return nil, out, fmt.Errorf("changing the settings: %w", err)
			}
			back, err := r.ha.Core.GetConfig(ctx)
			if err != nil {
				return nil, out, fmt.Errorf("reading the settings back: %w", err)
			}
			if back.Answer != nil {
				out.Settings = settingsOf(back.Answer)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type levelIn struct {
		Integration string `json:"integration"           jsonschema:"the integration, by its domain: zha, mqtt"`
		Level       string `json:"level"                 jsonschema:"debug, info, warning, error or critical; default puts it back"`
		Persistence string `json:"persistence,omitempty" jsonschema:"how long it lasts: none, until Home Assistant restarts (unless given); once, through its next start as well; permanent"`
		dryRunIn
	}
	type levelOut struct {
		Changed bool     `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
		Level   string   `json:"level"   jsonschema:"the level it logs at, read back afterwards, which is warning by default; with a dry run, as it is now"`
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "log_level",
		Description: "Set how much one integration logs, as its page's Enable debug logging does: debug while chasing a problem, then default to put it back. What it logs is in log_list.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in levelIn) (*mcp.CallToolResult, levelOut, error) {
		level := strings.ToLower(in.Level)
		if _, ok := logLevels[level]; !ok {
			return nil, levelOut{}, fmt.Errorf("level is debug, info, warning, error, critical or default, not %q", in.Level)
		}
		persistence := homeassistant.LoggerLogLevelFieldsPersistence(cmp.Or(in.Persistence, "none"))
		if !slices.Contains(homeassistant.PossibleValuesForLoggerLogLevelFieldsPersistence(), string(persistence)) {
			return nil, levelOut{}, fmt.Errorf("persistence is none, once or permanent, not %q", in.Persistence)
		}
		now, err := r.logLevelOf(ctx, in.Integration)
		if err != nil {
			return nil, levelOut{}, err
		}

		done := &changes{dry: in.DryRun}
		out := levelOut{Level: now}
		// what Home Assistant reads back is the level an integration logs at, which says nothing of whether it is its default, so putting one
		// back is always sent
		lasting := map[homeassistant.LoggerLogLevelFieldsPersistence]string{"none": "until Home Assistant restarts", "once": "through its next start", "permanent": "for good"}[persistence]
		did := false
		switch {
		case level == "default":
			did = done.did("put %s back to logging at the default", in.Integration)
		case level != now:
			did = done.did("set %s to log at %s, %s", in.Integration, level, lasting)
		}
		if did {
			// Home Assistant takes the level in capitals, and NOTSET for its default
			sent := strings.ToUpper(level)
			if level == "default" {
				sent = "NOTSET"
			}
			if _, err := r.ha.Logger.IntegrationLogLevel(ctx, homeassistant.LoggerIntegrationLogLevelFields{Integration: in.Integration, Level: sent, Persistence: persistence}); err != nil {
				return nil, out, fmt.Errorf("setting how much %s logs: %w", in.Integration, err)
			}
			if out.Level, err = r.logLevelOf(ctx, in.Integration); err != nil {
				return nil, out, err
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}
