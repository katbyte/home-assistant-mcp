//go:build acceptance

// The binary, not the package. Everything else in this suite drives tools.RegisterAll in process, which is every line of tool code the
// binary runs; what it never touches is the thin layer around it: stdio framing, the flags and environment reaching the server, and what a
// bad start says. Those break silently: a stray line on stdout corrupts the protocol and a client simply fails to connect.
//
// So this is a smoke test: the real binary, built from this checkout, spoken to the way a client speaks to it, against the same server.
package tools_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// binary is home-assistant-mcp built from this checkout, once per run, so the test speaks to the code in the tree. The suite gives it the token
// to never write.
var binary = &acctest.Binary{Root: "../..", Name: "home-assistant-mcp", CoverPkg: "./tools/...,./sdk/...,./lib/...,./cli/..."}

// serverEnv is the environment a client would give the binary: the Home Assistant under test and its token.
func serverEnv(t *testing.T, extra ...string) []string {
	t.Helper()

	return acctest.BareEnv(t, append([]string{"HOME_ASSISTANT_SERVER=" + env.Server, "HOME_ASSISTANT_TOKEN=" + env.Token}, extra...)...)
}

// run runs the binary to its end and answers what it wrote and whether it failed.
func run(t *testing.T, environment []string, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	if !suite.Ready {
		t.Skip(suite.NotReady)
	}

	return binary.Run(t, "", environment, args...)
}

// stdio starts "home-assistant-mcp serve" as a client does, connects an MCP session over its stdin and stdout, and keeps what it wrote to
// stderr.
func stdio(t *testing.T, environment []string, args ...string) (*mcp.ClientSession, *acctest.Output) {
	t.Helper()

	if !suite.Ready {
		t.Skip(suite.NotReady)
	}
	session, _, stderr := binary.Stdio(t, "", environment, append([]string{"serve"}, args...)...)

	return session, stderr
}

func TestTheBinaryServesTheDefaultToolsOverStdio(t *testing.T) {
	session, _ := stdio(t, serverEnv(t))

	// the tools of core and audit that read, as the ones that change something load only with writes on
	described, err := tools.Describe(tools.Options{Toolsets: []string{"core", "audit"}})
	if err != nil {
		t.Fatal(err)
	}
	want := make([]string, 0, len(described))
	for _, d := range described {
		want = append(want, d.Name)
	}
	slices.Sort(want)
	if got := acctest.ToolNamesOf(t, session); !slices.Equal(got, want) || slices.Contains(want, "undo") || !slices.Contains(want, "audit_all") {
		t.Errorf("the binary told nothing about its tools serves %v, want the reads of core and audit: %v", got, want)
	}

	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "server_info"})
	if err != nil {
		t.Fatal(err)
	}
	info, isObject := acctest.Answer(res.StructuredContent)
	if res.IsError || !isObject || info["version"] != homeassistant.DocumentVersion || info["user"] != "Suite Owner" {
		t.Errorf("server_info through the binary answered %v", res.StructuredContent)
	}
}

func TestTheBinaryServesEveryToolsetWhenAsked(t *testing.T) {
	session, _ := stdio(t, serverEnv(t, "HOME_ASSISTANT_TOOLSETS=all"))

	var want []string
	for _, set := range tools.Toolsets {
		want = append(want, set...)
	}
	slices.Sort(want)

	// nothing that changes anything is registered without being asked for, whatever the toolsets
	got := acctest.ToolNamesOf(t, session)
	for _, name := range got {
		if !slices.Contains(want, name) {
			t.Errorf("the binary serves %s, which is in no toolset", name)
		}
	}
	if len(got) == 0 || len(got) > len(want) {
		t.Errorf("the binary asked for every toolset serves %d tools of %d", len(got), len(want))
	}
}

func TestTheBinarySaysWhichHomeAssistantItReached(t *testing.T) {
	out, _, err := run(t, serverEnv(t), "info")
	if err != nil || !strings.Contains(out, "Home Assistant "+homeassistant.DocumentVersion+" at ") {
		t.Errorf("info wrote %q and ended %v", out, err)
	}
}

// The binary reads ~/.home-assistant-mcp, or the one file --config names in its place.
func TestTheBinaryReadsItsSettingsFile(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".home-assistant-mcp")
	if err := os.WriteFile(path, []byte("SERVER="+env.Server+"\nTOKEN="+env.Token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, environment := range map[string][]string{"in home": {"PATH=" + os.Getenv("PATH"), "HOME=" + home}, "named by --config": acctest.BareEnv(t)} {
		args := []string{"info"}
		if name == "named by --config" {
			args = append(args, "--config", path)
		}
		out, _, err := run(t, environment, args...)
		if err != nil || !strings.Contains(out, "Home Assistant "+homeassistant.DocumentVersion) {
			t.Errorf("info with only a settings file %s wrote %q and ended %v", name, out, err)
		}
	}
}

func TestTheBinaryRefusesAStartItCannotMake(t *testing.T) {
	for name, c := range map[string]struct {
		env  []string
		args []string
		want string
	}{
		"no server":              {acctest.BareEnv(t), []string{"serve"}, "no Home Assistant to reach"},
		"no token":               {acctest.BareEnv(t, "HOME_ASSISTANT_SERVER="+env.Server), []string{"serve"}, "no token to sign in with"},
		"a wrong token":          {acctest.BareEnv(t, "HOME_ASSISTANT_SERVER="+env.Server, "HOME_ASSISTANT_TOKEN=not-a-token"), []string{"info"}, "token"},
		"delete without write":   {serverEnv(t), []string{"serve", "--enable-delete"}, "--enable-delete needs --enable-write"},
		"a setting that is gone": {serverEnv(t), []string{"serve", "--read-only"}, "unknown flag: --read-only"},
		"a toolset not there":    {serverEnv(t), []string{"serve", "--toolsets", "nosuchset"}, "nosuchset"},
		"an open port, no auth":  {serverEnv(t), []string{"serve", "--listen", "127.0.0.1:0"}, "auth"},
	} {
		t.Run(name, func(t *testing.T) {
			out, stderr, err := run(t, c.env, c.args...)
			if err == nil || !strings.Contains(stderr, c.want) {
				t.Errorf("ended %v having written %q to stderr, want a refusal saying %q", err, stderr, c.want)
			}
			if out != "" {
				t.Errorf("a refused start wrote to stdout, which carries the protocol: %q", out)
			}
		})
	}
}
