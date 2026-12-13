//go:build acceptance

package homeassistant_test

import (
	"net/http"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/workarounds"
	"github.com/katbyte/pandorest/client"
	"github.com/katbyte/pandorest/config"
	"github.com/katbyte/pandorest/definitions"
	"github.com/katbyte/pandorest/sweep"
)

// loadWebDefinitions reads the definitions sdk/homeassistantweb was generated from.
func loadWebDefinitions(t *testing.T) *definitions.Service {
	t.Helper()

	svc, _ := config.Find(workarounds.Services, workarounds.WebService)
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

// declaredIn matches the integration whose source declares an address, in what the document says of it.
var declaredIn = regexp.MustCompile(`at homeassistant/components/(\w+)/`)

// integrationOf is the integration an address belongs to.
func integrationOf(op *definitions.Operation) string {
	found := declaredIn.FindStringSubmatch(op.Description)
	if found == nil {
		return ""
	}

	return found[1]
}

// running is the integrations the Home Assistant under test runs, by what its web API says.
func running(t *testing.T, api *homeassistantwebclient.Client) []string {
	t.Helper()

	answered, err := api.Components.GetComponents(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	return said[[]string](t, answered.Answer)
}

// webNotRunning is the case of every address that belongs to an integration the Home Assistant under test does not run, which it answers
// as an address it has never heard of. They are worked out from what it says it runs, so a server that starts running one fails its case.
func webNotRunning(defs *definitions.Service, running []string) map[string]sweep.Case {
	cases := map[string]sweep.Case{}
	for _, op := range defs.Operations() {
		integration := integrationOf(op)
		if op.Method != http.MethodGet || integration == "" || slices.Contains(running, integration) {
			continue
		}

		// the address is refused whatever is asked at it, and has to be asked at something
		path := map[string]string{}
		for _, p := range op.PathParameters {
			path[p.Name] = "suite-none"
		}
		cases[op.Name] = sweep.Case{Status: 404, Why: "the Home Assistant under test does not run " + integration, Path: path}
	}

	return cases
}

// Every address of the web API that is only read is asked, and each answers with something that lands in its type, or has a case that says
// why not.
func TestWebReadSweep(t *testing.T) {
	_, ha := live(t)
	api := web(t)
	defs := loadWebDefinitions(t)
	planted := webPlant(t, api, ha)
	integrations := running(t, api)

	cases := webNotRunning(defs, integrations)
	t.Logf("%d addresses belong to integrations this Home Assistant does not run", len(cases))
	for name, c := range webSweepCases(planted) {
		if _, ok := cases[name]; ok {
			t.Errorf("%s has a case, and belongs to an integration that is not running: drop the case", name)
		}
		cases[name] = c
	}

	if slices.Contains(integrations, "hassio") {
		cases["GetErrorLog"] = sweep.Case{Status: 404, Why: "the Supervisor keeps Home Assistant's log, and it is read through the Supervisor"}
		cases["GetHassioByPath"] = sweep.Case{Path: map[string]string{"path": "core/logs"}}
		cases["GetHassioIngressByTokenByPath"] = sweep.Case{Skip: "an app's page is opened by TestAnAppsPageIsOpenedThroughHomeAssistant, which installs the pretend app first"}
	}
	if slices.Contains(integrations, "esphome") {
		cases["GetEsphomeFfmpegProxyByDeviceIdByFilename"] = sweep.Case{Status: 404, Path: map[string]string{"device_id": "suite-none", "filename": "suite-none.mp3"}, Why: "ESPHome converts media only for a device playing it, and the pretend plug plays nothing"}
	}
	if why := testenv.Offline(); why != "" {
		for _, name := range webOnline {
			cases[name] = sweep.Case{Skip: why}
		}
	}

	sweep.Sweep{
		Definitions: defs,
		Client:      *api,
		StatusCode:  client.StatusCode,
		Fixtures:    webFixtures(planted),
		Cases:       cases,
		Timeout:     20 * time.Second,
		EventWait:   2 * time.Second,
	}.Run(t)
}
