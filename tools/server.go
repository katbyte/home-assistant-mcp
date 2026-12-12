package tools

import (
	"context"
	"fmt"

	"github.com/katbyte/go-kt/version"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerServerTools(r *registry) {
	// serverInfoOut names this binary's build beside Home Assistant's release, because an MCP client keeps the binary it started with, and
	// that is the one that goes stale unnoticed. Where the home is on a map is left out: no tool needs it, and it is the owner's address.
	type serverInfoOut struct {
		HomeAssistantMCPVersion string `json:"home_assistant_mcp_version" jsonschema:"the build of this MCP server answering, e.g. v0.1.0+4@g8909c7c: the tag, the commits since it, and the commit"`
		ClientRelease           string `json:"client_release"             jsonschema:"the Home Assistant release this MCP server's commands were read from; a different release may take them differently"`
		Address                 string `json:"address"                    jsonschema:"the address Home Assistant is asked at"`
		Version                 string `json:"version"                    jsonschema:"the Home Assistant release it runs, e.g. 2026.12.1"`
		Name                    string `json:"name"                       jsonschema:"what the home is called"`
		State                   string `json:"state"                      jsonschema:"RUNNING, or STARTING or STOPPING while it starts or stops, when much of what it holds is not there yet"`
		SafeMode                bool   `json:"safe_mode"                  jsonschema:"started with custom integrations and the frontend's extras left out, to get past one that breaks it"`
		RecoveryMode            bool   `json:"recovery_mode"              jsonschema:"started with almost nothing because its configuration could not be read"`
		TimeZone                string `json:"time_zone"                  jsonschema:"the time zone the home keeps"`
		Country                 string `json:"country,omitempty"`
		Language                string `json:"language,omitempty"`
		ConfigDir               string `json:"config_dir"                 jsonschema:"the folder its configuration is in, on the machine it runs on"`
		Components              int    `json:"components"                 jsonschema:"how many pieces of integrations are loaded"`
		User                    string `json:"user"                       jsonschema:"the user the token belongs to"`
		Admin                   bool   `json:"admin"                      jsonschema:"whether that user is an administrator: one that is not is refused most of what these tools ask"`
		Owner                   bool   `json:"owner"                      jsonschema:"whether that user is the owner"`
		Note                    string `json:"note,omitempty"             jsonschema:"what a caller should know before going further, when there is something"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "server_info",
		Description: "Check Home Assistant answers and say what it is: the release it runs, whether it is running, started in safe or recovery mode, its name, time zone and configuration folder, and the user the token belongs to with whether that user is an administrator. Also names this MCP server's own build and the release its commands were read from. A Home Assistant that cannot be reached, or that refuses the token, is an error that says which. Call it first.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, serverInfoOut, error) {
		out := serverInfoOut{HomeAssistantMCPVersion: version.Version, ClientRelease: homeassistant.DocumentVersion, Address: r.conn.Address()}

		config, err := r.ha.Core.GetConfig(ctx)
		if err != nil {
			return nil, out, fmt.Errorf("the Home Assistant at %s would not describe itself: %w", out.Address, err)
		}
		if c := config.Answer; c != nil {
			out.Version, out.Name, out.State, out.SafeMode, out.RecoveryMode = c.Version, c.LocationName, c.State, c.SafeMode, c.RecoveryMode
			out.TimeZone, out.Country, out.Language, out.ConfigDir, out.Components = c.TimeZone, c.Country, c.Language, c.ConfigDir, len(c.Components)
		}

		me, err := r.ha.Auth.CurrentUser(ctx)
		if err != nil {
			return nil, out, fmt.Errorf("the Home Assistant at %s answers, and would not say who the token belongs to: %w", out.Address, err)
		}
		if u := me.Answer; u != nil {
			out.User, out.Admin, out.Owner = u.Name, u.IsAdmin, u.IsOwner
		}

		switch {
		case out.State != "RUNNING":
			out.Note = "Home Assistant is " + out.State + ": until it is RUNNING much of what it holds is not there, and what is may be out of date"
		case out.RecoveryMode:
			out.Note = "Home Assistant is in recovery mode: its configuration could not be read, and almost none of its integrations are loaded"
		case out.SafeMode:
			out.Note = "Home Assistant is in safe mode: custom integrations are not loaded, so their devices and entities are missing"
		case !out.Admin:
			out.Note = "the token's user is not an administrator: Home Assistant refuses such a user most of what these tools ask"
		case out.Version != out.ClientRelease:
			out.Note = "Home Assistant runs " + out.Version + " and this MCP server's commands were read from " + out.ClientRelease + ": a command that changed between them may be refused or answer differently"
		}

		return nil, out, nil
	})
}
