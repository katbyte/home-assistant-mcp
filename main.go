// Package main implements home-assistant-mcp, an MCP server and CLI for reading, checking and managing Home Assistant.
package main

import (
	"os"

	"github.com/gookit/color"
	"github.com/katbyte/go-kt/clog"
	"github.com/katbyte/home-assistant-mcp/cli"
)

func main() {
	// the log level comes from HOME_ASSISTANT_LOG; read it once here, before anything logs
	clog.SetLevelFromEnv("HOME_ASSISTANT_LOG")

	cmd, err := cli.Make()
	if err != nil {
		clog.Log.Error(color.Sprintf("<red>home-assistant-mcp: building cmd</> %v", err))

		os.Exit(1)
	}

	if err := cmd.Execute(); err != nil {
		clog.Log.Error(color.Sprintf("<red>home-assistant-mcp:</> %v", err))

		os.Exit(1)
	}

	os.Exit(0)
}
