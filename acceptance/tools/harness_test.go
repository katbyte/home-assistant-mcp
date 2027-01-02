//go:build acceptance

package tools_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/go-kt/mcp/server"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/home-assistant-mcp/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	// env is the throwaway Home Assistant the run is against
	env *testenv.Env
	// suite is the one client session every test calls the tools through, with every tool registered, and the record of what was called
	suite = &acctest.Suite{NotReady: "the live tests need the throwaway Home Assistant: make testacc-tools"}
	// planting is a connection of the suite's own for making what a test needs and checking what a tool said, apart from the tools' one
	planting *homeassistantws.Conn
	ha       *homeassistantclient.Client
	// undos is the folder the suite's changes keep their undo files in, removed when it ends
	undos string
)

// runSuite connects to the Home Assistant, runs the tests and holds the run to having called every tool and shown no secret, returning
// the code to exit with.
func runSuite(m *testing.M) int {
	var err error
	if env, err = testenv.FromEnv(); err != nil {
		fmt.Fprintln(os.Stderr, err)

		return 1
	}
	binary.Secrets = []string{env.Token}

	conn, err := start(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "acceptance setup:", err)

		return 1
	}
	defer func() { _, _ = conn.Close(), planting.Close() }()

	code := m.Run()
	binary.Remove()
	_ = os.RemoveAll(undos)

	// every registered tool must have answered something above, not only refused it. Only a whole run can say that, so a -run or -skip
	// filter skips the check
	if acctest.WholeRun() {
		report, err := coverage()
		if err != nil {
			fmt.Fprintln(os.Stderr, "\n"+err.Error())
			code = 1
		}
		if report != "" {
			fmt.Fprint(os.Stderr, report)
			code = 1
		}
	}
	if report := suite.LeakReport(); report != "" {
		fmt.Fprint(os.Stderr, report)
		code = 1
	}
	if err := env.Save(); err != nil {
		fmt.Fprintln(os.Stderr, "noting what the commands answered:", err)
		code = 1
	}

	return code
}

// coverage is what the suite says of the tools no test saw answer: "" when every one did. While the Home Assistant under test has no internet,
// or GitHub turned it away, the Marketplace's are left out, as what it lists comes from GitHub.
func coverage() (string, error) {
	why := cmp.Or(testenv.Offline(), marketAway)
	if why == "" {
		return suite.CoverageReport()
	}

	never, onlyFailed, err := suite.Uncovered()
	if err != nil {
		return "", fmt.Errorf("tool coverage: could not list tools: %w", err)
	}
	online := func(name string) bool { return strings.HasPrefix(name, "marketplace_") }
	never, onlyFailed = slices.DeleteFunc(never, online), slices.DeleteFunc(onlyFailed, online)
	if len(never)+len(onlyFailed) == 0 {
		return "", nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "\nthese tools did not answer in this suite, leaving out the Marketplace's (%s):\n", why)
	for _, name := range never {
		fmt.Fprintf(&b, "  %s was never called\n", name)
	}
	for _, name := range onlyFailed {
		fmt.Fprintf(&b, "  %s only ever failed\n", name)
	}
	fmt.Fprintln(&b, "every tool needs a test that it answers; add one or remove the tool")

	return b.String(), nil
}

// start connects the suite to an MCP server registering every tool on the Home Assistant, and makes the suite's own connection.
func start(ctx context.Context) (*homeassistantws.Conn, error) {
	conn, err := env.Connect()
	if err != nil {
		return nil, err
	}
	if planting, err = env.Connect(); err != nil {
		return nil, err
	}
	if ha, err = homeassistantclient.New(planting); err != nil {
		return nil, err
	}

	// a Home Assistant that is not the release the client was made for is refused here, before a test fails on it less plainly
	release, err := conn.Version(ctx)
	if err != nil {
		return nil, err
	}
	if release != homeassistant.DocumentVersion {
		return nil, fmt.Errorf("the Home Assistant at %s is %s, and the client was generated from %s", env.Server, release, homeassistant.DocumentVersion)
	}

	// the pretend devices the audits are held to finding: a battery nearly flat, a plug that cannot be reached
	if err := env.Broker(ctx); err != nil {
		return nil, err
	}
	if err := env.ESPHome(ctx); err != nil && !errors.Is(err, testenv.ErrNoESPHome) {
		return nil, err
	}
	if err := env.Zigbee(ctx); err != nil && !errors.Is(err, testenv.ErrNoZigbee) {
		return nil, err
	}
	if err := testenv.Pretending(ha).Standing(ctx); err != nil {
		return nil, err
	}

	// all leaves out running actions and restoring backups, which are asked for by name. With no Supervisor the app, machine and file tools
	// only refuse, and with no Zigbee radio the Zigbee tools do, so they are left out here, where every tool must answer, and their journeys
	// ask for them on their own
	// every change keeps an undo file, so every journey also holds keeping them to never getting in a change's way
	if undos, err = os.MkdirTemp("", "home-assistant-mcp-undos-"); err != nil {
		return nil, err
	}
	everything := tools.Options{Toolsets: []string{registry.All, "actions", "backups"}, EnableWrite: true, EnableDelete: true, Undo: true, UndoDir: undos}
	if testenv.App() == "" {
		everything.Deny = []string{"app_*", "machine_*", "file_*"}
	}
	if testenv.ZigbeeContainer() == "" {
		everything.Deny = append(everything.Deny, "zigbee_*")
	}
	// only a repository added by hand can be taken off the Marketplace's list, and adding one needs a GitHub account the throwaway home has not
	everything.Deny = append(everything.Deny, "marketplace_repository_remove")
	connected, err := served(ctx, conn, everything)
	if err != nil {
		return nil, err
	}
	suite = connected
	for _, secret := range []string{env.Token, os.Getenv("HOME_ASSISTANT_TEST_PASSWORD")} {
		suite.Secret(secret)
	}

	return conn, nil
}

// served is a client session to an MCP server registering the tools the options ask for on a connection.
func served(ctx context.Context, conn *homeassistantws.Conn, opts tools.Options) (*acctest.Suite, error) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "home-assistant-mcp-acceptance", Version: "test"}, &mcp.ServerOptions{Capabilities: server.FixedTools()})
	web, err := env.Web()
	if err != nil {
		return nil, err
	}
	if _, err := tools.RegisterAll(srv, conn, web, opts); err != nil {
		return nil, err
	}

	return acctest.Connect(ctx, srv)
}

// call calls a tool that is expected to answer.
func call(t *testing.T, tool string, args map[string]any) map[string]any {
	t.Helper()

	if !suite.Ready {
		t.Skip(suite.NotReady)
	}

	return suite.Call(t, tool, args)
}

// refused calls a tool that is expected to refuse, and answers what it said.
func refused(t *testing.T, tool string, args map[string]any) string {
	t.Helper()

	if !suite.Ready {
		t.Skip(suite.NotReady)
	}

	return suite.CallErr(t, tool, args)
}

// everyRow reads every page of a list a tool gives, a few rows at a time so that the paging is walked, and answers all its rows.
func everyRow(t *testing.T, tool, field string, args map[string]any) []map[string]any {
	t.Helper()

	var rows []map[string]any
	for offset := 0; ; {
		paged := map[string]any{"limit": 40, "offset": offset}
		maps.Copy(paged, args)

		got := call(t, tool, paged)
		rows = append(rows, acctest.Rows(t, got[field], field)...)

		next := acctest.NumOr0(got["next_offset"])
		if next == 0 {
			if total := acctest.Num(t, got["total"], "total"); total != len(rows) {
				t.Fatalf("%s says there are %d rows in all, and its pages held %d", tool, total, len(rows))
			}

			return rows
		}
		if next <= offset {
			t.Fatalf("%s answered a next_offset of %d from %d", tool, next, offset)
		}
		offset = next
	}
}

// offline has the Supervisor of a Home Assistant OS test machine, which reaches no internet, do what it otherwise refuses without it, until
// the test ends: internet_host to install an app, and internet_system as well to restore a backup. A Home Assistant with no Supervisor needs
// nothing.
func offline(t *testing.T, conditions ...string) {
	t.Helper()

	if testenv.App() == "" {
		return
	}
	jobs := func(ignore []string) error {
		_, err := ha.Supervisor.Api(ktenv.CleanupContext(t), homeassistant.SupervisorApiFields{Endpoint: "/jobs/options", Method: "post", Data: map[string]any{"ignore_conditions": ignore}})

		return err
	}
	if err := jobs(conditions); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = jobs([]string{}) })
}
