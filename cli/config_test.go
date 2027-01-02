package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/home-assistant-mcp/tools"
	"github.com/spf13/cobra"
)

const (
	// a pattern for tools
	deviceGlob = "device_*"
	// what the environment sets, to tell from what the file and the flags do
	fromEnv = "from-env"
	yes     = "true"
)

// load reads a command line as the binary does and fills the rest of the settings from the environment given and the settings file in home.
// Reading the settings is go-kt's and tested there; what is tested here is that every setting of this tool is read that way.
func load(t *testing.T, home string, env map[string]string, args ...string) (*FlagData, error) {
	t.Helper()

	root := &cobra.Command{Use: toolName}
	f := configureFlags(root)
	f.from.Home = home
	f.from.Getenv = func(name string) (string, bool) {
		value, set := env[name]

		return value, set
	}
	if err := root.ParseFlags(args); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}

	err := f.load(root)

	return f, err
}

func write(t *testing.T, dir, name, body string) string {
	t.Helper()

	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

// Each of this tool's settings, and the ones every server shares, is read from the home file, the environment and the command line, a flag
// beating the environment and the environment the file.
func TestEverySettingIsReadAllThreeWays(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	write(t, home, configName, "SERVER=https://from-file\nTOKEN=from-file\nALLOW_HTTP_FOR=ha.test:8123, http://other.test\nUNDO=true\nundo-dir=/tmp/undos\nHOME_ASSISTANT_TIME_ZONE=UTC\nENABLE_WRITE=true\nTOOLSETS=devices, areas\nLISTEN=:1\nAUTH_TOKEN=from-file\n")
	env := map[string]string{"HOME_ASSISTANT_SERVER": "https://from-env", "HOME_ASSISTANT_TOKEN": fromEnv, "HOME_ASSISTANT_AUTH_TOKEN": fromEnv, "HOME_ASSISTANT_ENABLE_DELETE": yes, "HOME_ASSISTANT_ASK": yes, "HOME_ASSISTANT_DENY_TOOLS": denyGet, "HOME_ASSISTANT_ALLOW_NO_AUTH": yes}

	f, err := load(t, home, env, serverFlag, "https://from-flag", "--allow-tools", deviceGlob)
	if err != nil {
		t.Fatal(err)
	}
	if f.Server != "https://from-flag" || f.Token != fromEnv || !slices.Equal(f.Plain.For, []string{"ha.test:8123", "http://other.test"}) || !f.Undo || f.UndoDir != "/tmp/undos" || f.TimeZone != "UTC" {
		t.Errorf("this tool's settings = %+v", f)
	}
	if !f.Tools.EnableWrite || !f.Tools.EnableDelete || !f.Tools.Ask || !slices.Equal(f.Tools.Toolsets, []string{"devices", "areas"}) || !slices.Equal(f.Tools.Allow, []string{deviceGlob}) || !slices.Equal(f.Tools.Deny, []string{denyGet}) {
		t.Errorf("which tools = %+v", f.Tools)
	}
	if f.Serve.Listen != ":1" || f.Serve.AuthToken != fromEnv || !f.Serve.AllowNoAuth || f.Serve.Name != toolName || f.Serve.EnvPrefix != envPrefix {
		t.Errorf("how it serves = %+v", f.Serve)
	}

	// the short flags read the same settings
	if f, err = load(t, t.TempDir(), nil, "-s", "https://short", "-t", "short"); err != nil || f.Server != "https://short" || f.Token != "short" {
		t.Errorf("-s and -t: %+v, %v", f, err)
	}
}

// With no settings file and nothing in the environment, nothing is set: the tool only reads, over stdio.
func TestNothingIsSetByDefault(t *testing.T) {
	t.Parallel()

	f, err := load(t, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.Server != "" || f.Token != "" || f.Plain.Allow || len(f.Plain.For) != 0 || f.Undo || f.TimeZone != "" || f.Tools.EnableWrite || f.Tools.EnableDelete || f.Tools.Ask || f.Serve.Listen != "" || f.Serve.AllowNoAuth {
		t.Errorf("flags = %+v, want nothing set", f)
	}
}

// --config names a settings file to read in place of the one in home, and a name in either that is no setting stops the start without the
// file's values shown. --read-only was a setting once: a file that still holds it is told so, and not quietly left to do nothing.
func TestTheSettingsFile(t *testing.T) {
	t.Parallel()

	home, elsewhere := t.TempDir(), t.TempDir()
	write(t, home, configName, "SERVER=https://from-home\nTOKEN=from-home\n")
	named := write(t, elsewhere, "work", "SERVER=https://from-named\n")

	for name, how := range map[string]struct {
		env  map[string]string
		args []string
	}{
		"the flag":     {nil, []string{"--config", named}},
		"the variable": {map[string]string{"HOME_ASSISTANT_CONFIG": named}, nil},
	} {
		if f, err := load(t, home, how.env, how.args...); err != nil || f.Server != "https://from-named" || f.Token != "" {
			t.Errorf("a file named by %s: server %q, token set %t, %v; want the named file alone", name, f.Server, f.Token != "", err)
		}
	}

	for name, body := range map[string]string{"READ_ONLY": "SERVER=https://ha.test\nREAD_ONLY=true\n", "ENABLE_WRITES": "ENABLE_WRITES=true\nTOKEN=" + planted + "\n"} {
		wrong := t.TempDir()
		path := write(t, wrong, configName, body)
		if _, err := load(t, wrong, nil); err == nil || !strings.Contains(err.Error(), name+" in "+path+" names no setting") || strings.Contains(err.Error(), planted) {
			t.Errorf("a file holding %s: %v, want the start stopped naming it and the file", name, err)
		}
	}
}

// The binary registers core and audit unless told otherwise, with nothing that changes anything, and an allow list given with no toolsets
// chooses from every tool.
func TestToolOptions(t *testing.T) {
	t.Parallel()

	options := func(args ...string) (tools.Options, error) {
		f, err := load(t, t.TempDir(), nil, args...)
		if err != nil {
			t.Fatalf("load with %v: %v", args, err)
		}

		return f.ToolOptions()
	}

	opts, err := options()
	if err != nil || !slices.Equal(opts.Toolsets, DefaultToolsets) || opts.EnableWrite || opts.EnableDelete || opts.Ask || opts.Undo || len(opts.Allow) != 0 {
		t.Errorf("with nothing asked for = %+v, %v", opts, err)
	}

	opts, err = options("--allow-tools", "essential")
	if err != nil || len(opts.Toolsets) != 0 || !slices.Equal(opts.Allow, []string{"essential"}) {
		t.Errorf("an allow list alone = %+v, %v, want it to choose from every tool", opts, err)
	}

	opts, err = options("--toolsets", "devices,all", "--allow-tools", deviceGlob, "--deny-tools", denyGet, "--enable-write", enableDelete, "--ask", "--undo", "--undo-dir", "/tmp/undos", "--time-zone", "UTC")
	if err != nil || !slices.Equal(opts.Toolsets, []string{"devices", "all"}) || !slices.Equal(opts.Allow, []string{deviceGlob}) || !slices.Equal(opts.Deny, []string{denyGet}) || !opts.EnableWrite || !opts.EnableDelete || !opts.Ask || !opts.Undo || opts.UndoDir != "/tmp/undos" || opts.TimeZone != "UTC" {
		t.Errorf("everything asked for = %+v, %v", opts, err)
	}

	// deletes and asking are changes, so each is refused with writes off, naming this tool's variable
	for _, alone := range []string{enableDelete, "--ask"} {
		if _, err := options(alone); err == nil || !strings.Contains(err.Error(), alone+" needs --enable-write (HOME_ASSISTANT_ENABLE_WRITE=true)") {
			t.Errorf("%s with writes off = %v", alone, err)
		}
	}

	for _, set := range DefaultToolsets {
		if !slices.Contains(tools.ToolsetOrder, set) {
			t.Errorf("the default toolset %s is no toolset", set)
		}
	}
}
