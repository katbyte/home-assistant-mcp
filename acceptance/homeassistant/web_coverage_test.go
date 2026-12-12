//go:build acceptance

package homeassistant_test

// Every operation of the web client is called against the server by a whole run, or is named here with why not. The generated tests prove
// each method builds its request; only a call proves Home Assistant takes it.

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/workarounds"
	"github.com/katbyte/pandorest/config"
	"github.com/katbyte/pandorest/definitions"
	"github.com/katbyte/pandorest/sweep"
)

// cloud is why nothing of Home Assistant Cloud's is called.
const cloud = "talks to Home Assistant Cloud, an outside service the suite has no account with"

// webSkipped are the read addresses the sweep leaves alone, and why.
var webSkipped = map[string]string{
	"GetHacsByTail":                 "sends whoever asks on to the marketplace's page, and the client follows no one to an address it was not given",
	"GetImageProxyStreamByEntityId": "sends a picture each time it changes and never ends, and the pretend picture never changes",
}

// webNotCalled are the other operations the suite leaves alone, and why. One named here that is called after all fails the run, so the list
// cannot go stale.
var webNotCalled = map[string]string{
	"PostCloudForgotPassword":           cloud,
	"PostCloudGoogleActionsSync":        cloud,
	"PostCloudLogin":                    cloud,
	"PostCloudLogout":                   cloud,
	"PostCloudRegister":                 cloud,
	"PostCloudRegisterAutoLogin":        cloud,
	"PostCloudResendConfirm":            cloud,
	"PostOnboardingCloudForgotPassword": cloud,
	"PostOnboardingCloudLogin":          cloud,
	"PostOnboardingCloudLogout":         cloud,

	"PostAuthLinkUser": "ties a second way of logging in to someone, and the pretend home has only the one way",
}

// webOnline are the reads that fetch from the internet, which the sweep skips where the Home Assistant cannot reach it: brand pictures, map
// tiles, the cloud's support package and a media player's picture.
var webOnline = []string{
	"GetBrandsHardwareByCategoryByImage", "GetBrandsIntegrationByDomainByImage", "GetBrandsMarketplaceByDomainByImage", "GetCloudSupportPackage", "GetMapTilesFontsByFontstackByGlyphRange",
	"GetMapTilesRasterByZByXByYPng", "GetMapTilesSpritesBySpriteSetByNameJson", "GetMapTilesSpritesBySpriteSetByNamePng", "GetMapTilesTilejsonJson", "GetMapTilesVectorByZByXByYMvt", "GetMediaPlayerProxyByEntityId",
}

// noAddOnPage is why nothing of an add-on's own page is called.
const noAddOnPage = "no add-on with a page of its own is installed"

// webSupervised are the addresses a Home Assistant under the Supervisor has that the suite leaves alone, and why.
var webSupervised = map[string]string{
	"PostHassioByPath":                 "changes the machine through the Supervisor: an add-on installed, a backup restored, the host restarted",
	"PostHassioAuth":                   "is asked only by an add-on, from the Supervisor's own network",
	"PostHassioAuthPasswordReset":      "is asked only by an add-on, from the Supervisor's own network",
	"DeleteHassioIngressByTokenByPath": noAddOnPage,
	"GetHassioIngressByTokenByPath":    noAddOnPage,
	"PatchHassioIngressByTokenByPath":  noAddOnPage,
	"PostHassioIngressByTokenByPath":   noAddOnPage,
	"PutHassioIngressByTokenByPath":    noAddOnPage,
	"DeleteHassioPushDiscoveryByUuid":  "is pushed only by the Supervisor, when an add-on offers a service",
	"PostHassioPushDiscoveryByUuid":    "is pushed only by the Supervisor, when an add-on offers a service",
	"DeleteHassioPushPanelByAddon":     "is pushed only by the Supervisor, when an add-on adds a panel",
	"PostHassioPushPanelByAddon":       "is pushed only by the Supervisor, when an add-on adds a panel",
}

// webUncovered is what a whole run left wrong with the web client's operations, and how many there are: each one nothing called that is
// not excused, and each excused that was called after all. Those of an integration the server does not run are excused by that, except
// the reads, which the sweep calls to see them refused.
func webUncovered() (problems []string, total int, err error) {
	svc, _ := config.Find(workarounds.Services, workarounds.WebService)
	if svc, err = svc.In("../..").Resolve(); err != nil {
		return nil, 0, err
	}
	defs, err := definitions.Load(svc.Path(svc.Definitions))
	if err != nil {
		return nil, 0, err
	}

	api, err := env.Web()
	if err != nil {
		return nil, 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	said, err := api.Components.GetComponents(ctx)
	if err != nil {
		return nil, 0, err
	}
	data, err := json.Marshal(said.Answer)
	if err != nil {
		return nil, 0, err
	}
	var running []string
	if err := json.Unmarshal(data, &running); err != nil {
		return nil, 0, err
	}

	excused := maps.Clone(webNotCalled)
	maps.Copy(excused, webSkipped)
	if slices.Contains(running, "hassio") {
		maps.Copy(excused, webSupervised)
	}
	if why := testenv.Offline(); why != "" {
		for _, name := range webOnline {
			excused[name] = why
		}
	}
	for _, op := range defs.Operations() {
		if integration := integrationOf(op); op.Method != http.MethodGet && integration != "" && !slices.Contains(running, integration) {
			excused[op.Name] = "the Home Assistant under test does not run " + integration
		}
	}

	return sweep.NeverCalled(defs, webCalls.Seen(), excused), len(defs.Operations()), nil
}
