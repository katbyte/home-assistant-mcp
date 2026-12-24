package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
	"github.com/katbyte/home-assistant-mcp/tools"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

// What the tests below say more than twice.
const (
	info         = "info"
	serverFlag   = "--server"
	tagged       = "v0.1.0"
	serve        = "serve"
	toolsCommand = "tools"
)

// run executes the command tree the binary builds and returns what it printed. viper is global, so none of these tests can run in
// parallel.
func run(t *testing.T, args ...string) (string, error) {
	t.Helper()

	viper.Reset()
	t.Cleanup(viper.Reset)
	// a developer's own ~/.home-assistant-mcp must not leak into the run: with a real Home Assistant configured, info would connect to it
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	for _, name := range envNames {
		t.Setenv(name, "")
	}

	root, err := Make()
	if err != nil {
		t.Fatalf("Make: %v", err)
	}
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err = root.Execute()

	return out.String(), err
}

// load drives the real flag wiring against a temporary home and working directory.
func load(t *testing.T, home, wd string) *FlagData {
	t.Helper()

	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("HOME", home)
	t.Chdir(wd)

	if err := configureFlags(&cobra.Command{Use: "home-assistant-mcp"}); err != nil {
		t.Fatalf("configureFlags: %v", err)
	}

	return GetFlags()
}

func write(t *testing.T, dir, body string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, configName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

//nolint:paralleltest // viper is global state; Make mutates it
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

//nolint:paralleltest // viper is global state
func TestInfoLogsInAndPrintsTheRelease(t *testing.T) {
	home := homeassistanttest.New(t)

	out, err := run(t, info, serverFlag, home.Address(), "--token", homeassistanttest.Token)
	if err != nil || !strings.Contains(out, "Home Assistant "+homeassistanttest.Release+" at ws://127.0.0.1:") {
		t.Errorf("info: %q, %v", out, err)
	}

	_, err = run(t, info, serverFlag, home.Address(), "--token", "a-wrong-token")
	if err == nil || !strings.Contains(err.Error(), "refused the token") || strings.Contains(err.Error(), "a-wrong-token") {
		t.Errorf("info with a wrong token: %v", err)
	}

	for want, args := range map[string][]string{"server parameter can't be empty": {info}, "token parameter can't be empty": {info, serverFlag, home.Address()}} {
		if _, err := run(t, args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
}

// A .home-assistant-mcp in the working directory is per-project settings: what it names wins over the one in $HOME, and what it leaves
// out still comes from there. The environment wins over both, and a flag would over that.
//

func TestSettingsComeFromTheConfigFilesThenTheEnvironment(t *testing.T) {
	home, wd := t.TempDir(), t.TempDir()
	for _, name := range envNames {
		t.Setenv(name, "")
	}
	write(t, home, "SERVER=http://home.example:8123\nTOKEN=home-token\nHOME_ASSISTANT_ENABLE_WRITE=true\n")
	write(t, wd, "SERVER=http://project.example:8123\nTOOLSETS=audit\n")

	f := load(t, home, wd)
	if f.Server != "http://project.example:8123" || f.Token != "home-token" || !f.EnableWrite || !slices.Equal(f.Toolsets, []string{"audit"}) {
		t.Errorf("the two files together are %+v", f)
	}

	t.Setenv("HOME_ASSISTANT_SERVER", "http://env.example:8123")
	t.Setenv("HOME_ASSISTANT_DENY_TOOLS", "audit_b*,log_list")
	t.Setenv("HOME_ASSISTANT_ENABLE_DELETE", "true")
	f = load(t, home, wd)
	if f.Server != "http://env.example:8123" || !slices.Equal(f.DenyTools, []string{"audit_b*", "log_list"}) || !f.EnableDelete {
		t.Errorf("the environment over the files is %+v", f)
	}
}

func TestEveryEnvironmentVariableReachesItsSetting(t *testing.T) {
	for name, env := range envNames {
		if !strings.HasPrefix(env, "HOME_ASSISTANT_") || env != "HOME_ASSISTANT_"+strings.ToUpper(strings.ReplaceAll(name, "-", "_")) {
			t.Errorf("--%s is set by %s, which is not its name in capitals", name, env)
		}
	}

	root := &cobra.Command{Use: "home-assistant-mcp"}
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("HOME", t.TempDir())
	if err := configureFlags(root); err != nil {
		t.Fatal(err)
	}
	root.PersistentFlags().VisitAll(func(f *pflag.Flag) {
		if _, bound := envNames[f.Name]; !bound {
			t.Errorf("--%s has no environment variable", f.Name)
		}
	})
}

//nolint:paralleltest // viper is global state
func TestToolOptionsReadUntilToldOtherwise(t *testing.T) {
	opts, err := (&FlagData{}).ToolOptions()
	if err != nil || opts.EnableWrite || opts.EnableDelete || !slices.Equal(opts.Toolsets, DefaultToolsets) {
		t.Errorf("told nothing: %+v, %v", opts, err)
	}

	// an allow list on its own is the whole choice
	if opts, _ = (&FlagData{AllowTools: []string{"essential"}}).ToolOptions(); len(opts.Toolsets) != 0 {
		t.Errorf("an allow list alone still loads %v", opts.Toolsets)
	}
	if _, err := (&FlagData{ReadOnly: true, EnableWrite: true}).ToolOptions(); err == nil || !strings.Contains(err.Error(), "contradict") {
		t.Errorf("--read-only beside --enable-write: %v", err)
	}
	if opts, err = (&FlagData{ReadOnly: true}).ToolOptions(); err != nil || opts.EnableWrite {
		t.Errorf("--read-only on its own: %+v, %v", opts, err)
	}
	if _, err := (&FlagData{ReadOnly: true, Ask: true}).ToolOptions(); err == nil || !strings.Contains(err.Error(), "--read-only and --ask contradict") {
		t.Errorf("--read-only beside --ask: %v", err)
	}
	if opts, err = (&FlagData{EnableWrite: true, Ask: true}).ToolOptions(); err != nil || !opts.Ask || !opts.EnableWrite {
		t.Errorf("--enable-write --ask: %+v, %v", opts, err)
	}

	for _, set := range DefaultToolsets {
		if !slices.Contains(tools.ToolsetOrder, set) {
			t.Errorf("the default toolset %s is no toolset", set)
		}
	}
}

//nolint:paralleltest // viper is global state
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

	out, err = run(t, toolsCommand, "-q", "--toolsets", "core", "--deny-tools", "*_get")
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

	for want, args := range map[string][]string{"nosuchset": {toolsCommand, "--toolsets", "nosuchset"}, "--enable-delete needs --enable-write": {toolsCommand, "--enable-delete"}, "contradict": {toolsCommand, "--read-only", "--enable-write"}} {
		if _, err := run(t, args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
}

//nolint:paralleltest // viper is global state
func TestServeRefusesAStartItCannotMake(t *testing.T) {
	home := homeassistanttest.New(t)

	for want, args := range map[string][]string{
		"server parameter can't be empty":      {serve},
		"token parameter can't be empty":       {serve, serverFlag, home.Address()},
		"--enable-delete needs --enable-write": {serve, serverFlag, home.Address(), "--token", homeassistanttest.Token, "--enable-delete"},
		"auth":                                 {serve, serverFlag, home.Address(), "--token", homeassistanttest.Token, "--listen", "127.0.0.1:0"},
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

func TestFirstSentenceStopsAtTheFirstFullStopThatEndsOne(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{"One. Two.": "One.", "Filter by domain, e.g. mqtt. Sorted.": "Filter by domain, e.g. mqtt.", "No stop": "No stop"} {
		if got := firstSentence(in); got != want {
			t.Errorf("the first sentence of %q is %q, want %q", in, got, want)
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
