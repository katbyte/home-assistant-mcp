//go:build acceptance

package tools_test

import (
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"

	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/home-assistant-mcp/tools"
)

// marketCard is a dashboard card on the Marketplace's own list, small and long kept, which the journey installs and uninstalls.
const marketCard = "RomRider/apexcharts-card"

// marketAway is why GitHub turned the Marketplace away, as it does a shared test machine that asks too often: "" while it has not. The
// Marketplace's tools are then left out of the suite's check that every tool answered.
var marketAway string

// market calls a Marketplace tool that reaches GitHub, failing the test on an error and skipping it when GitHub turns the Marketplace away.
func market(t *testing.T, tool string, args map[string]any) map[string]any {
	t.Helper()

	if !suite.Ready {
		t.Skip(suite.NotReady)
	}
	out, err := suite.Invoke(tool, args)
	if err != nil && strings.Contains(err.Error(), "GitHub limits how often") {
		marketAway = err.Error()
		t.Skip(marketAway)
	}
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// Journey: the suite finds a dashboard card in the Marketplace, is held to its first-run warning, installs the card, finds it installed and
// reads it, is told a second install changes nothing, and uninstalls it. The throwaway home has no GitHub account, so adding a repository is
// refused and says why, and one from the Marketplace's own list cannot be taken off it.
func TestJourneyAMarketplaceCardIsInstalledAndUninstalled(t *testing.T) {
	// what the Marketplace lists is fetched from GitHub
	if why := testenv.Offline(); why != "" {
		t.Skip(why)
	}

	found := market(t, "marketplace_list", map[string]any{"query": marketCard, "category": "plugin"})
	rows := acctest.Rows(t, found["repositories"], "repositories")
	if len(rows) != 1 || rows[0]["repository"] != marketCard || rows[0]["category"] != "plugin" || rows[0]["available_version"] == nil {
		t.Fatalf("looking for %s found %v", marketCard, rows)
	}
	state, ok := found["marketplace"].(map[string]any)
	if !ok || state["stage"] != "running" || state["version"] == nil {
		t.Fatalf("the Marketplace was said to be %v", found["marketplace"])
	}
	if acctest.IsBool(rows[0]["installed"], true) {
		market(t, "marketplace_uninstall", map[string]any{"repositories": []string{marketCard}})
	}
	t.Cleanup(func() {
		_, _ = suite.Invoke("marketplace_uninstall", map[string]any{"repositories": []string{marketCard}})
	})

	if acctest.IsBool(state["warning_accepted"], false) {
		if said := refused(t, "marketplace_install", map[string]any{"repository": marketCard}); !strings.Contains(said, "first-run warning has not been accepted") {
			t.Errorf("installing before the warning said %q", said)
		}
	}
	dry := market(t, "marketplace_install", map[string]any{"repository": marketCard, "accept_warning": true, "dry_run": true})
	if said := strings.Join(acctest.Strs(t, dry["changes"], "changes"), "; "); !strings.Contains(said, "would have installed") || !strings.Contains(said, marketCard) {
		t.Errorf("a dry run said %q", said)
	}
	if got := acctest.Rows(t, market(t, "marketplace_list", map[string]any{"installed": true, "query": marketCard})["repositories"], "repositories"); len(got) != 0 {
		t.Fatalf("after a dry run %v is installed", got)
	}

	installed := market(t, "marketplace_install", map[string]any{"repository": marketCard, "accept_warning": true})
	now, ok := installed["repository"].(map[string]any)
	if said := strings.Join(acctest.Strs(t, installed["changes"], "changes"), "; "); !ok || !strings.Contains(said, "installed") || !acctest.IsBool(now["installed"], true) || now["installed_version"] != rows[0]["available_version"] {
		t.Fatalf("installing said %q and read back %v", said, installed["repository"])
	}
	if again := market(t, "marketplace_install", map[string]any{"repository": marketCard}); !acctest.IsBool(again["changed"], false) {
		t.Errorf("installing it again answered %v", again)
	}
	if got := acctest.Rows(t, market(t, "marketplace_list", map[string]any{"installed": true, "query": marketCard})["repositories"], "repositories"); len(got) != 1 || got[0]["repository"] != marketCard {
		t.Errorf("the installed are listed as %v", got)
	}
	read := market(t, "marketplace_get", map[string]any{"repository": marketCard, "readme": true})
	if read["repository"] != marketCard || len(acctest.Strs(t, read["versions"], "versions")) == 0 || read["readme"] == nil || read["installed_at"] == nil || read["default_branch"] == nil || read["left_out"] != nil {
		t.Errorf("the installed card was read as %v", read)
	}

	// a server that only reads answers what the list knows, and says what it left out
	reading, err := env.Connect(homeassistantws.ReadsOnly(homeassistant.IsRead))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reading.Close() })
	reader, err := served(t.Context(), reading, tools.Options{Toolsets: []string{"marketplace"}})
	if err != nil {
		t.Fatal(err)
	}
	if part := reader.Call(t, "marketplace_get", map[string]any{"repository": marketCard, "readme": true}); part["repository"] != marketCard || part["readme"] != nil || !strings.Contains(acctest.Str(part["left_out"]), "--enable-write") {
		t.Errorf("a server that only reads answered %v", part)
	}

	// without a GitHub account connected nothing is added, one already listed is answered as it is, and the Marketplace's own cannot be taken off
	if acctest.IsBool(state["github_connected"], false) {
		if said := refused(t, "marketplace_repository_add", map[string]any{"repository": "katbyte/home-assistant-mcp"}); !strings.Contains(said, "no GitHub account is connected") {
			t.Errorf("adding without GitHub said %q", said)
		}
	}
	if there := market(t, "marketplace_repository_add", map[string]any{"repository": "https://github.com/" + marketCard}); !acctest.IsBool(there["changed"], false) {
		t.Errorf("adding one that is listed answered %v", there)
	}
	remover, err := served(t.Context(), planting, tools.Options{Allow: []string{"marketplace_repository_remove"}, EnableWrite: true, EnableDelete: true})
	if err != nil {
		t.Fatal(err)
	}
	if said := remover.CallErr(t, "marketplace_repository_remove", map[string]any{"repositories": []string{marketCard}}); !strings.Contains(said, "on the Marketplace's own list") {
		t.Errorf("taking the Marketplace's own off said %q", said)
	}

	if said := refused(t, "marketplace_uninstall", map[string]any{"repositories": []string{"homeassistant-ai/ha-mcp"}}); !strings.Contains(said, "is not installed") {
		t.Errorf("uninstalling what is not installed said %q", said)
	}
	gone := market(t, "marketplace_uninstall", map[string]any{"repositories": []string{marketCard}})
	if said := strings.Join(acctest.Strs(t, gone["changes"], "changes"), "; "); !strings.Contains(said, "uninstalled "+marketCard) {
		t.Errorf("uninstalling said %q", said)
	}
	if got := acctest.Rows(t, market(t, "marketplace_list", map[string]any{"installed": true, "query": marketCard})["repositories"], "repositories"); len(got) != 0 {
		t.Errorf("after uninstalling %v is installed", got)
	}
}
