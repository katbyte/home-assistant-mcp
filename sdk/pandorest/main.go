// Command pandorest generates sdk/homeassistant with github.com/katbyte/pandorest from the list of socket commands under api-defs, which spec
// writes by reading Home Assistant's own source, because Home Assistant publishes no complete document of its API.
//
// It is run from the repository root, as the make targets do:
//
//	go run ./sdk/pandorest spec ../core   # a checkout of the release -> api-defs/homeassistant-methods-<release>.json
//	go run ./sdk/pandorest import         # the list -> api-defs/homeassistant-<release>/
//	go run ./sdk/pandorest generate       # the definitions -> sdk/homeassistant
//	go run ./sdk/pandorest check          # the definitions match the list, and every command has a method
package main

import (
	"fmt"
	"os"

	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/workarounds"
	"github.com/katbyte/pandorest"
)

func main() {
	// the list is read from the Home Assistant source, which pandorest has no part in (spec.go)
	if len(os.Args) > 1 && os.Args[1] == "spec" {
		if err := spec(os.Args[2:], "api-defs", os.Stdout); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "spec:", err)
			os.Exit(1)
		}

		return
	}

	pandorest.Main(pandorest.Config{Services: workarounds.Services, Workarounds: workarounds.All})
}
