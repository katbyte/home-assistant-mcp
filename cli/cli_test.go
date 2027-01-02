package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/go-kt/settings"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/home-assistant-mcp/tools"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// What the tests below say more than twice.
const (
	info         = "info"
	serverFlag   = "--server"
	tokenFlag    = "--token"
	tagged       = "v0.1.0"
	serve        = "serve"
	toolsCommand = "tools"
	configName   = "." + toolName
	noServer     = "no Home Assistant to reach: give --server (HOME_ASSISTANT_SERVER)"
	noToken      = "no token to sign in with: give --token (HOME_ASSISTANT_TOKEN)"
	// planted is a token no answer or error may hold
	planted      = "Q_CFNjTuj7aj-not-a-real-token"
	enableDelete = "--enable-delete"
	denyGet      = "*_get"
	// secured is a Home Assistant reached over https
	secured = "https://homeassistant.local:8123"
)

// isolate keeps a developer's own settings out of a run: with a real Home Assistant configured in ~/.home-assistant-mcp or the environment, info
// would connect to it.
func isolate(t *testing.T, home string) {
	t.Helper()

	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())

	// a variable set to nothing is one not set
	f := configureFlags(&cobra.Command{Use: toolName})
	f.flags.VisitAll(func(flag *pflag.Flag) { t.Setenv(f.from.EnvName(flag.Name), "") })
}

// run executes the command tree the binary builds, beside an empty home folder, and returns what it printed.
func run(t *testing.T, args ...string) (string, error) {
	t.Helper()

	return runAt(t, t.TempDir(), args...)
}

// runAt is run beside a home folder of the test's own, for one with a settings file in it.
func runAt(t *testing.T, home string, args ...string) (string, error) {
	t.Helper()

	isolate(t, home)

	root := Make()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()

	return out.String(), err
}

//nolint:paralleltest // the environment and the home folder are the process's, and run sets both
func TestMakeBuildsTheCommands(t *testing.T) {
	out, err := run(t)
	if err != nil || !strings.Contains(out, `Run "home-assistant-mcp help"`) {
		t.Errorf("with no command: %q, %v", out, err)
	}

	out, err = run(t, "version")
	if err != nil || !strings.HasPrefix(out, "home-assistant-mcp ") {
		t.Errorf("version: %q, %v", out, err)
	}

	out, _ = run(t, "help")
	for _, command := range []string{serve, toolsCommand, info, "version"} {
		if !strings.Contains(out, command) {
			t.Errorf("help does not list %s", command)
		}
	}
}

//nolint:paralleltest // the environment and the home folder are the process's, and run sets both
func TestInfoLogsInAndPrintsTheRelease(t *testing.T) {
	home := homeassistanttest.New(t)

	out, err := run(t, info, serverFlag, home.Address(), tokenFlag, homeassistanttest.Token)
	if err != nil || !strings.Contains(out, "Home Assistant "+homeassistanttest.Release+" at ws://127.0.0.1:") {
		t.Errorf("info: %q, %v", out, err)
	}

	_, err = run(t, info, serverFlag, home.Address(), tokenFlag, "a-wrong-token")
	if err == nil || !strings.Contains(err.Error(), "refused the token") || strings.Contains(err.Error(), "a-wrong-token") {
		t.Errorf("info with a wrong token: %v", err)
	}

	for want, args := range map[string][]string{noServer: {info}, noToken: {info, serverFlag, home.Address()}} {
		if _, err := run(t, args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
}

// Each command that reads a setting reads the settings file first, and stops on a name in it that is no setting; version reads none, so it
// still runs beside a wrong file.
//
//nolint:paralleltest // the environment and the home folder are the process's, and run sets both
func TestEachCommandReadsTheFileAndStopsOnANameThatIsNoSetting(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, configName)
	if err := os.WriteFile(path, []byte("SERVER=https://homeassistant.local:8123\nTOKEN="+planted+"\nREAD_ONLY=true\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, command := range []string{info, serve, toolsCommand} {
		out, err := runAt(t, home, command)
		if err == nil || !strings.Contains(err.Error(), "READ_ONLY in "+path+" names no setting") || strings.Contains(err.Error(), planted) {
			t.Errorf("%s beside a file naming READ_ONLY: %v", command, err)
		}
		// the one setting that is wrong is said alone, without every flag listed after it
		if strings.Contains(out, "Usage:") {
			t.Errorf("%s beside a wrong file printed its usage:\n%s", command, out)
		}
	}
	if out, err := runAt(t, home, "version"); err != nil || !strings.HasPrefix(out, "home-assistant-mcp ") {
		t.Errorf("version beside a wrong file: %q, %v", out, err)
	}
}

//nolint:paralleltest // the environment and the home folder are the process's, and run sets both
func TestToolsListsWhatWouldBeRegisteredWithNothingConfigured(t *testing.T) {
	out, err := run(t, toolsCommand)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"core (9)", "audit (17)", "server_info", "audit_all", "26 tools: 26 read, 0 write, 0 delete", "only tools that read are listed", "toolsets: all, actions, apps, areas, audit, automations, backups, calendars, core, dashboards, devices, energy, esphome, helpers, integrations, machine, marketplace, server, statistics, todos, zigbee"} {
		if !strings.Contains(out, want) {
			t.Errorf("tools does not say %q:\n%s", want, out)
		}
	}

	out, err = run(t, toolsCommand, "-q", "--toolsets", "core", "--deny-tools", denyGet)
	if err != nil || strings.Contains(out, "device_get") || !strings.Contains(out, "device_list\n") || strings.Contains(out, "audit_all") {
		t.Errorf("tools -q for core without *_get: %q, %v", out, err)
	}

	out, err = run(t, toolsCommand, "--toolsets", "devices", "--enable-write", "--ask")
	if err != nil || !strings.Contains(out, "device_update                    write (asks)") || strings.Contains(out, "device_delete") || !strings.Contains(out, "3 ask the person at the client before each call") || !strings.Contains(out, "delete tools are hidden") {
		t.Errorf("tools with --enable-write --ask: %q, %v", out, err)
	}
	if _, err := run(t, toolsCommand, "--ask"); err == nil || !strings.Contains(err.Error(), "--ask needs --enable-write") {
		t.Errorf("--ask on its own: %v", err)
	}

	for want, args := range map[string][]string{"nosuchset": {toolsCommand, "--toolsets", "nosuchset"}, enableDelete + " needs --enable-write": {toolsCommand, enableDelete}, "--undo needs --enable-write": {toolsCommand, "--undo"}, "is no time zone": {toolsCommand, "--time-zone", "Mars/Olympus"}} {
		if _, err := run(t, args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
}

//nolint:paralleltest // the environment and the home folder are the process's, and run sets both
func TestServeRefusesAStartItCannotMake(t *testing.T) {
	home := homeassistanttest.New(t)

	for want, args := range map[string][]string{
		noServer:                               {serve},
		noToken:                                {serve, serverFlag, home.Address()},
		enableDelete + " needs --enable-write": {serve, serverFlag, home.Address(), tokenFlag, homeassistanttest.Token, enableDelete},
		"auth":                                 {serve, serverFlag, home.Address(), tokenFlag, homeassistanttest.Token, "--listen", "127.0.0.1:0"},
		"narrows nothing":                      {serve, serverFlag, home.Address(), tokenFlag, homeassistanttest.Token, "--allow-http", "--allow-http-for", "ha.test:8123"},
		"lists an address that is not plain http": {serve, serverFlag, home.Address(), tokenFlag, homeassistanttest.Token, "--allow-http-for", "https://ha.test"},
	} {
		if _, err := run(t, args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}

	// nothing is dialled to refuse a start
	if home.Logins() != 0 {
		t.Errorf("a refused start logged into Home Assistant %d times", home.Logins())
	}
}

func TestTheVersionNamesItsCommitOnce(t *testing.T) {
	t.Parallel()

	for _, c := range []struct{ version, commit, want string }{
		{tagged, "abc1234", "v0.1.0 (commit abc1234)"},
		{"v0.1.0+6@gabc1234", "abc1234", "v0.1.0+6@gabc1234"},
		{tagged, "unknown", tagged},
		{"dev", "", "dev"},
	} {
		if got := versionOf(c.version, c.commit); got != c.want {
			t.Errorf("%s at %s is %q, want %q", c.version, c.commit, got, c.want)
		}
	}
}

// toolNamed matches a tool's name in the first cell of a table row.
var toolNamed = regexp.MustCompile("(?m)^\\| `([a-z_]+)` \\|")

// The tools page and the README list every tool there is and none there is not, and count them right.
func TestTheDocsNameEveryToolAndNoOther(t *testing.T) {
	t.Parallel()

	all, err := tools.Describe(tools.Options{Toolsets: []string{"all", "actions", "backups"}, EnableWrite: true, EnableDelete: true})
	if err != nil {
		t.Fatal(err)
	}
	registered := make([]string, 0, len(all))
	for _, tool := range all {
		registered = append(registered, tool.Name)
	}
	slices.Sort(registered)

	page, err := os.ReadFile("../docs/tools.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := toolNamed.FindAllStringSubmatch(string(page), -1)
	documented := make([]string, 0, len(rows))
	for _, m := range rows {
		documented = append(documented, m[1])
	}
	slices.Sort(documented)
	if !slices.Equal(documented, registered) {
		t.Errorf("docs/tools.md lists\n  %v\nand the tools are\n  %v", documented, registered)
	}

	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for set, members := range tools.Toolsets {
		if row := fmt.Sprintf("| %#q | %d |", set, len(members)); !strings.Contains(string(readme), row) {
			t.Errorf("the README does not have the row %q", row)
		}
	}
	for _, name := range tools.Toolsets["audit"] {
		if !strings.Contains(string(readme), "`"+name+"`") {
			t.Errorf("the README does not name the audit %s", name)
		}
	}
}

// A Home Assistant over plain http on another machine is refused, as the token would cross the network readable, and the refusal names the
// flags that allow one; one on this machine needs no flag.
func TestPlainHTTPIsRefusedUnlessAllowed(t *testing.T) {
	t.Parallel()

	const key = planted

	plain := &FlagData{Server: "http://homeassistant.local:8123", Token: key}
	if _, err := plain.NewConn(); !errors.Is(err, homeassistantws.ErrPlainHTTP) || !strings.Contains(err.Error(), "--allow-http (HOME_ASSISTANT_ALLOW_HTTP=true)") || strings.Contains(err.Error(), key) {
		t.Errorf("the connection over plain http: %v", err)
	}
	if _, err := plain.NewWeb(); !errors.Is(err, homeassistantws.ErrPlainHTTP) || !strings.Contains(err.Error(), "--allow-http (HOME_ASSISTANT_ALLOW_HTTP=true)") || strings.Contains(err.Error(), key) {
		t.Errorf("the web client over plain http: %v", err)
	}

	home := t.TempDir()
	write(t, home, configName, "SERVER=http://homeassistant.local:8123\nTOKEN="+key+"\nALLOW_HTTP=true\n")
	allowed, err := load(t, home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := allowed.NewConn(); err != nil {
		t.Errorf("the connection with ALLOW_HTTP set: %v", err)
	}
	if _, err := allowed.NewWeb(); err != nil {
		t.Errorf("the web client with ALLOW_HTTP set: %v", err)
	}

	// --allow-http-for allows the Home Assistants it names and no other, and refuses a name that is no plain http address
	write(t, home, configName, "SERVER=http://homeassistant.local:8123\nTOKEN="+key+"\nALLOW_HTTP_FOR=http://other.local, homeassistant.local:8123\n")
	named, err := load(t, home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := named.NewConn(); err != nil {
		t.Errorf("the connection with its address in ALLOW_HTTP_FOR: %v", err)
	}
	if _, err := named.NewWeb(); err != nil {
		t.Errorf("the web client with its address in ALLOW_HTTP_FOR: %v", err)
	}
	other := &FlagData{Server: "http://homeassistant.local:8123", Token: key, Plain: settings.PlainHTTP{For: []string{"http://other.local:8123"}}}
	if _, err := other.NewConn(); !errors.Is(err, homeassistantws.ErrPlainHTTP) || !strings.Contains(err.Error(), "--allow-http-for homeassistant.local:8123 (HOME_ASSISTANT_ALLOW_HTTP_FOR) allows this server alone") {
		t.Errorf("the connection with another address listed: %v", err)
	}
	if _, err := other.NewWeb(); !errors.Is(err, homeassistantws.ErrPlainHTTP) {
		t.Errorf("the web client with another address listed: %v", err)
	}
	wrong := &FlagData{Server: secured, Token: key, Plain: settings.PlainHTTP{For: []string{secured}}}
	if _, err := wrong.NewConn(); err == nil || !strings.Contains(err.Error(), "not a plain http address") {
		t.Errorf("the connection with an https address listed: %v", err)
	}
	if _, err := wrong.NewWeb(); err == nil || !strings.Contains(err.Error(), "not a plain http address") {
		t.Errorf("the web client with an https address listed: %v", err)
	}

	for _, server := range []string{"http://127.0.0.1:8123", secured} {
		f := &FlagData{Server: server, Token: key}
		if _, err := f.NewConn(); err != nil {
			t.Errorf("the connection to %s: %v", server, err)
		}
		if _, err := f.NewWeb(); err != nil {
			t.Errorf("the web client of %s: %v", server, err)
		}
	}
}
