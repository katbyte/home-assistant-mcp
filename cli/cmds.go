// Package cli implements the home-assistant-mcp command line interface: the cobra commands and the flag, environment and config file handling.
package cli

import (
	"fmt"
	"strings"

	"github.com/katbyte/go-kt/text"
	"github.com/katbyte/home-assistant-mcp/tools"
	"github.com/spf13/cobra"
)

func Make() *cobra.Command {
	root := &cobra.Command{
		Use:   "home-assistant-mcp [command]",
		Short: "home-assistant-mcp is an MCP server and CLI for looking after a Home Assistant",
		Long: `An MCP server (and CLI) for looking after a Home Assistant from an AI client such as Claude Code.
Complete documentation is available at https://github.com/katbyte/home-assistant-mcp`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Run \"home-assistant-mcp help\" for more information about available home-assistant-mcp commands.")

			return nil
		},
	}

	f := configureFlags(root)

	root.AddCommand(&cobra.Command{
		Use:           "version",
		Short:         "Print the version number of home-assistant-mcp",
		Long:          `Print the version number of home-assistant-mcp`,
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		Run: func(cmd *cobra.Command, _ []string) {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "home-assistant-mcp "+versionLine())
		},
	})

	root.AddCommand(serveCmd(f))
	root.AddCommand(toolsCmd(f))

	root.AddCommand(&cobra.Command{
		Use:           "info",
		Short:         "Check the connection and the token, and print the Home Assistant's version",
		Long:          `Connects to the configured Home Assistant, logs in with the token and prints the version it runs: the way to find out that the address and the token are right.`,
		Args:          cobra.NoArgs,
		PreRunE:       func(cmd *cobra.Command, _ []string) error { return f.connection(cmd) },
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true

			conn, err := f.NewConn()
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()

			release, err := conn.Version(cmd.Context())
			if err != nil {
				return err
			}

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Home Assistant %s at %s\n", release, conn.Address())

			return nil
		},
	})

	return root
}

func toolsCmd(f *FlagData) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tools",
		Short: "List the tools and toolsets, and what the current flags would register",
		Long: `Lists every tool home-assistant-mcp would register with the current flags, grouped by toolset, with its kind (read, write or delete) and what it does.

Needs no Home Assistant: it reports what would be registered, not what a Home Assistant accepts.

  home-assistant-mcp tools                               # the default sets (core and audit), reads only
  home-assistant-mcp tools --toolsets all                # every tool that only reads
  home-assistant-mcp tools --toolsets all --enable-write # and the ones that change something
  home-assistant-mcp tools --toolsets all --enable-write --ask # those, each asking first
  home-assistant-mcp tools -q                            # names only`,
		Args:          cobra.NoArgs,
		PreRunE:       func(cmd *cobra.Command, _ []string) error { return f.load(cmd) },
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			out := cmd.OutOrStdout()
			quiet, _ := cmd.Flags().GetBool("quiet")

			opts, err := f.ToolOptions()
			if err != nil {
				return err
			}
			list, err := tools.Describe(opts)
			if err != nil {
				return err
			}

			if quiet {
				for _, t := range list {
					_, _ = fmt.Fprintln(out, t.Name)
				}

				return nil
			}

			byset := map[string][]tools.ToolInfo{}
			counts := map[string]int{}
			asked := 0
			for _, t := range list {
				byset[t.Toolset] = append(byset[t.Toolset], t)
				counts[t.Kind]++
				if t.Asks {
					asked++
				}
			}

			for _, set := range tools.ToolsetOrder {
				in := byset[set]
				if len(in) == 0 {
					continue
				}
				_, _ = fmt.Fprintf(out, "\n%s (%d)\n", set, len(in))
				for _, t := range in {
					kind := t.Kind
					if t.Asks {
						kind += " (asks)"
					}
					_, _ = fmt.Fprintf(out, "  %-32s %-6s %s\n", t.Name, kind, text.FirstSentence(t.Description))
				}
			}
			_, _ = fmt.Fprintf(out, "\n%d tools: %d read, %d write, %d delete\n", len(list), counts["read"], counts["write"], counts["delete"])
			if opts.Ask {
				_, _ = fmt.Fprintf(out, "%d ask the person at the client before each call, and are refused to a client that cannot ask\n", asked)
			}
			switch {
			case !opts.EnableWrite:
				_, _ = fmt.Fprintln(out, "only tools that read are listed; --enable-write registers the ones that change something, and --enable-delete beside it the ones that delete; --ask beside them has each ask the person at the client first")
			case !opts.EnableDelete:
				_, _ = fmt.Fprintln(out, "delete tools are hidden; --enable-delete registers them")
			default:
			}
			_, _ = fmt.Fprintf(out, "\ntoolsets: all, %s\n", strings.Join(tools.ToolsetNames(), ", "))
			_, _ = fmt.Fprintf(out, "families: %s\n", strings.Join(tools.FamilyNames(), ", "))
			_, _ = fmt.Fprintf(out, "select with --toolsets / HOME_ASSISTANT_TOOLSETS; core is always included. Default is %s - use --toolsets all for every tool but service_call and backup_restore, which --toolsets all,actions,backups adds. --allow-tools adds tools to the sets by name, and with no --toolsets registers only the tools it names; --deny-tools takes tools away.\n", strings.Join(DefaultToolsets, ","))

			return nil
		},
	}
	cmd.Flags().BoolP("quiet", "q", false, "print tool names only")

	return cmd
}
