package cli

import (
	"github.com/katbyte/go-kt/clog"
	"github.com/katbyte/go-kt/mcp/server"
	"github.com/katbyte/go-kt/version"
	"github.com/katbyte/home-assistant-mcp/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
)

func serveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Run the MCP server (stdio by default, HTTP with --listen)",
		Long: `Runs the MCP server for AI clients such as Claude Code.

Without --listen it speaks MCP over stdio: register it in .mcp.json with the HOME_ASSISTANT_* environment variables set. With --listen (HOME_ASSISTANT_LISTEN,
e.g. :8080) it serves the Streamable HTTP transport at /mcp instead, for an always-on deployment. --auth-token (HOME_ASSISTANT_AUTH_TOKEN) is then required,
and clients must send "Authorization: Bearer <token>"; to serve with no token at all, which lets anyone who can reach the port use every tool, say so
with --allow-no-auth (HOME_ASSISTANT_ALLOW_NO_AUTH=true).

Every tool only reads unless --enable-write (HOME_ASSISTANT_ENABLE_WRITE=true) is given, and none deletes without --enable-delete beside it.
With --ask (HOME_ASSISTANT_ASK=true) beside them, each call of a tool that changes or deletes asks the person at the client first.

Home Assistant is not called at start: one that is down is something the tools report, not a reason to have no tools.`,
		Args: cobra.NoArgs,
		// the version comes first, so that a start that is refused still says what refused it
		PreRunE: func(cmd *cobra.Command, args []string) error {
			announce("home-assistant-mcp %s starting", versionLine())

			return connectionGiven(cmd, args)
		},
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true

			f := GetFlags()
			opts, err := f.ToolOptions()
			if err != nil {
				return err
			}
			// an open port is refused before Home Assistant is asked anything; stdio has no port to guard
			if f.Listen != "" {
				if err := server.CheckAuth(f.serveOptions()); err != nil {
					return err
				}
			}
			ha, err := f.NewConn()
			if err != nil {
				return err
			}
			defer func() { _ = ha.Close() }()
			web, err := f.NewWeb()
			if err != nil {
				return err
			}

			// the tools never change while it runs, and tools that take or answer the same type share its schema
			srv := mcp.NewServer(&mcp.Implementation{
				Name:    "home-assistant",
				Title:   "Home Assistant",
				Version: version.Version,
			}, &mcp.ServerOptions{Instructions: server.Instructions(tools.Instructions...), Capabilities: server.FixedTools(), SchemaCache: mcp.NewSchemaCache()})

			registered, err := tools.RegisterAll(srv, ha, web, opts)
			if err != nil {
				return err
			}
			clog.Log.Infof("registered %d tools for the Home Assistant at %s", len(registered), ha.Address())

			return server.Run(cmd.Context(), srv, f.serveOptions())
		},
	}
}
