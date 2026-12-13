//go:build acceptance

// The binary, not the package. Everything else in this suite drives tools.RegisterAll in process, which is every line of tool code the
// binary runs; what it never touches is the thin layer around it: stdio framing, the flags and environment reaching the server, and what a
// bad start says. Those break silently: a stray line on stdout corrupts the protocol and a client simply fails to connect.
//
// So this is a smoke test: the real binary, built from this checkout, spoken to the way a client speaks to it, against the same server.
package tools_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	binOnce   sync.Once
	binPath   string
	binDir    string
	errBinary error
)

// removeBinary deletes the binary the smoke test built, at the end of the run: it is built once for the suite, so no one test can.
func removeBinary() {
	if binDir != "" {
		_ = os.RemoveAll(binDir)
	}
}

// builtBinary builds home-assistant-mcp from this checkout, once per run, so the test speaks to the code in the tree.
func builtBinary(t *testing.T) string {
	t.Helper()

	if !suite.Ready {
		t.Skip(suite.NotReady)
	}
	binOnce.Do(func() {
		// not t.TempDir: the binary is built once and outlives the test that built it
		binDir, errBinary = os.MkdirTemp("", "home-assistant-mcp-binary") //nolint:usetesting // removed by removeBinary at the end of the run
		if errBinary != nil {
			return
		}
		binPath = filepath.Join(binDir, "home-assistant-mcp")
		build := exec.CommandContext(context.Background(), "go", "build", "-o", binPath, ".") //nolint:gosec // G204: go build, with the arguments the test wrote
		build.Dir = "../.."
		if out, err := build.CombinedOutput(); err != nil {
			errBinary = fmt.Errorf("building home-assistant-mcp: %w\n%s", err, out)
		}
	})
	if errBinary != nil {
		t.Fatal(errBinary)
	}

	return binPath
}

// bareEnv is an environment with nothing of ours in it: a stray HOME_ASSISTANT_* in the shell running the tests cannot change what is
// registered, and HOME is an empty directory, so a real ~/.home-assistant-mcp cannot either.
func bareEnv(t *testing.T, extra ...string) []string {
	t.Helper()

	return append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}, extra...)
}

// serverEnv is the environment a client would give the binary: the Home Assistant under test and its token.
func serverEnv(t *testing.T, extra ...string) []string {
	t.Helper()

	return bareEnv(t, append([]string{"HOME_ASSISTANT_SERVER=" + env.Server, "HOME_ASSISTANT_TOKEN=" + env.Token}, extra...)...)
}

// run runs the binary to its end and answers what it wrote and whether it failed.
func run(t *testing.T, dir string, environment []string, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), builtBinary(t), args...) //nolint:gosec // G204: the binary this test built itself, run with the arguments the test wrote
	cmd.Env, cmd.Dir = environment, dir
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()

	for _, text := range []string{out.String(), errOut.String()} {
		if strings.Contains(text, env.Token) {
			t.Errorf("the binary wrote the token: %s", strings.ReplaceAll(text, env.Token, "<the token>"))
		}
	}

	return out.String(), errOut.String(), err
}

// syncBuffer collects output a process writes while a test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// teeReadCloser is a reader that also closes the process's stdout.
type teeReadCloser struct {
	io.Reader
	io.Closer
}

// stdio starts "home-assistant-mcp serve" as a client does, connects an MCP session over its stdin and stdout, and keeps what it wrote to
// stderr.
func stdio(t *testing.T, environment []string, args ...string) (*mcp.ClientSession, *syncBuffer) {
	t.Helper()

	ctx := ktenv.CleanupContext(t)
	cmd := exec.CommandContext(ctx, builtBinary(t), append([]string{"serve"}, args...)...) //nolint:gosec // G204: the binary this test built itself, run with the arguments the test wrote
	cmd.Env, cmd.Dir = environment, t.TempDir()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	errOut := &syncBuffer{}
	cmd.Stderr = errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	session, err := mcp.NewClient(&mcp.Implementation{Name: "binary-test", Version: "0"}, nil).Connect(ctx, &mcp.IOTransport{Reader: teeReadCloser{Reader: stdout, Closer: stdout}, Writer: stdin}, nil)
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("connecting to the binary over stdio: %v\nstderr: %s", err, errOut)
	}
	t.Cleanup(func() {
		_ = session.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	return session, errOut
}

// toolNamesOf lists the tools a session's server registered.
func toolNamesOf(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()

	res, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	listed := make([]string, 0, len(res.Tools))
	for _, tool := range res.Tools {
		listed = append(listed, tool.Name)
	}
	slices.Sort(listed)

	return listed
}

func TestTheBinaryServesTheDefaultToolsOverStdio(t *testing.T) {
	session, stderr := stdio(t, serverEnv(t))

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
	if got := toolNamesOf(t, session); !slices.Equal(got, want) || slices.Contains(want, "undo") || !slices.Contains(want, "audit_all") {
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

	if strings.Contains(stderr.String(), env.Token) {
		t.Error("the binary wrote the token to stderr")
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
	got := toolNamesOf(t, session)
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
	out, _, err := run(t, t.TempDir(), serverEnv(t), "info")
	if err != nil || !strings.Contains(out, "Home Assistant "+homeassistant.DocumentVersion+" at ") {
		t.Errorf("info wrote %q and ended %v", out, err)
	}
}

func TestTheBinaryReadsItsConfigFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".home-assistant-mcp"), []byte("SERVER="+env.Server+"\nTOKEN="+env.Token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, _, err := run(t, dir, bareEnv(t), "info")
	if err != nil || !strings.Contains(out, "Home Assistant "+homeassistant.DocumentVersion) {
		t.Errorf("info with only a config file wrote %q and ended %v", out, err)
	}
}

func TestTheBinaryRefusesAStartItCannotMake(t *testing.T) {
	for name, c := range map[string]struct {
		env  []string
		args []string
		want string
	}{
		"no server":             {bareEnv(t), []string{"serve"}, "server parameter can't be empty"},
		"no token":              {bareEnv(t, "HOME_ASSISTANT_SERVER="+env.Server), []string{"serve"}, "token parameter can't be empty"},
		"a wrong token":         {bareEnv(t, "HOME_ASSISTANT_SERVER="+env.Server, "HOME_ASSISTANT_TOKEN=not-a-token"), []string{"info"}, "token"},
		"delete without write":  {serverEnv(t), []string{"serve", "--enable-delete"}, "--enable-delete needs --enable-write"},
		"read-only and write":   {serverEnv(t), []string{"serve", "--read-only", "--enable-write"}, "contradict each other"},
		"a toolset not there":   {serverEnv(t), []string{"serve", "--toolsets", "nosuchset"}, "nosuchset"},
		"an open port, no auth": {serverEnv(t), []string{"serve", "--listen", "127.0.0.1:0"}, "auth"},
	} {
		t.Run(name, func(t *testing.T) {
			out, stderr, err := run(t, t.TempDir(), c.env, c.args...)
			if err == nil || !strings.Contains(stderr, c.want) {
				t.Errorf("ended %v having written %q to stderr, want a refusal saying %q", err, stderr, c.want)
			}
			if out != "" {
				t.Errorf("a refused start wrote to stdout, which carries the protocol: %q", out)
			}
		})
	}
}
