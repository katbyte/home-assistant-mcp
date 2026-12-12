//go:build acceptance

// Package tools_test runs every MCP tool against a real Home Assistant: the throwaway one .scripts/testenv.sh starts, with Home Assistant's
// own pretend devices in it. The run fails when a registered tool was never seen to answer, and when a tool says the token it was given.
//
//	make testacc-tools                                                              # a Home Assistant started, tested and removed
//
//	eval "$(make testenv-up)" && go test -tags acceptance ./acceptance/tools/...   # or against one that is up
package tools_test

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) { os.Exit(runSuite(m)) }
