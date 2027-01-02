// Package main implements home-assistant-mcp, an MCP server and CLI for reading, checking and managing Home Assistant.
package main

import (
	"os"
	// the time zones' rules, for a machine that has none of its own, such as Windows, to tell the home's times by
	_ "time/tzdata"

	"github.com/gookit/color"
	"github.com/katbyte/go-kt/clog"
	"github.com/katbyte/home-assistant-mcp/cli"
)

func main() {
	if err := cli.Make().Execute(); err != nil {
		clog.Log.Error(color.Sprintf("<red>home-assistant-mcp:</> %v", err))

		os.Exit(1)
	}

	os.Exit(0)
}
