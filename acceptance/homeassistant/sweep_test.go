//go:build acceptance

package homeassistant_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/workarounds"
	"github.com/katbyte/pandorest/client"
	"github.com/katbyte/pandorest/config"
	"github.com/katbyte/pandorest/definitions"
	"github.com/katbyte/pandorest/sweep"
)

// loadDefinitions reads the definitions sdk/homeassistant was generated from.
func loadDefinitions(t *testing.T) *definitions.Service {
	t.Helper()

	svc, _ := config.Find(workarounds.Services, workarounds.Service)
	svc, err := svc.In("../..").Resolve()
	if err != nil {
		t.Fatal(err)
	}
	defs, err := definitions.Load(svc.Path(svc.Definitions))
	if err != nil {
		t.Fatal(err)
	}

	return defs
}

// socketsOwn are the groups of commands that belong to no integration of their name: the socket's own, and the settings pages'.
var socketsOwn = []string{"config_entries", "entity", "integration", "manifest"}

// notRunning is the case of every read that belongs to an integration the Home Assistant under test does not run, which it refuses as a
// command it has never heard of. They are worked out from what it says it runs, so a server that starts running one fails its case.
func notRunning(running []string) map[string]sweep.Case {
	cases := map[string]sweep.Case{}
	for _, op := range homeassistant.Operations {
		integration, _, grouped := strings.Cut(op.Method, "/")
		// a command of the socket's own, grouped or not, is one every Home Assistant runs
		if !op.Read || !grouped || slices.Contains(socketsOwn, integration) || slices.Contains(running, integration) {
			continue
		}

		cases[op.Name] = sweep.Case{Refused: "unknown_command", Why: "the Home Assistant under test does not run " + integration}
	}

	return cases
}

// Every command that changes nothing is called against the server, and each answers with something that lands in its type, or has a case
// that says why not.
func TestReadSweep(t *testing.T) {
	conn, ha := live(t)

	said, err := ha.Core.GetConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	cases := notRunning(said.Components)
	t.Logf("%d reads belong to integrations this Home Assistant does not run", len(cases))
	for name, c := range sweepCases(t, conn, ha) {
		if _, ok := cases[name]; ok {
			t.Errorf("%s has a case, and belongs to an integration that is not running: drop the case", name)
		}
		cases[name] = c
	}
	// Home Assistant OS runs on a machine, which has serial ports where a container has none
	if slices.Contains(said.Components, "hassio") {
		delete(cases, "UsbListSerialPorts")
	}
	// what the marketplace lists is fetched from the internet
	if why := testenv.Offline(); why != "" {
		for _, name := range []string{"MarketplaceCriticalList", "MarketplaceRepositoriesList", "MarketplaceRepositoriesRemoved"} {
			cases[name] = sweep.Case{Skip: why}
		}
	}

	sweep.Sweep{
		Definitions: loadDefinitions(t),
		Client:      *ha,
		StatusCode:  client.StatusCode,
		Cases:       cases,
		// a read is answered at once; one that is not would otherwise hold the suite for minutes
		Timeout: 20 * time.Second,
	}.Run(t)
}
