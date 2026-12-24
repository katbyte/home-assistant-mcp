package tools

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/go-kt/mcp/server"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// askingSession is a session with the devices toolset and Ask on, over a client whose user answers each question with say; with say empty the
// client has no way to ask its user. It answers the questions the user was asked, and how many device changes reached Home Assistant.
func askingSession(t *testing.T, say string) (suite *acctest.Suite, asked func() []string, sent func() int) {
	t.Helper()

	k := registering(t)
	home := k.Home
	srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, &mcp.ServerOptions{Capabilities: server.FixedTools()})
	web, err := homeassistantwebclient.New(home.Address(), homeassistanttest.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RegisterAll(srv, connected(t, home), web, Options{Toolsets: []string{"devices"}, EnableWrite: true, Ask: true}); err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var questions []string
	opts := &mcp.ClientOptions{}
	if say != "" {
		opts.ElicitationHandler = func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			mu.Lock()
			defer mu.Unlock()
			questions = append(questions, req.Params.Message)

			return &mcp.ElicitResult{Action: say}, nil
		}
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, opts).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	return acctest.Over(t.Context(), cs), func() []string {
		mu.Lock()
		defer mu.Unlock()

		return questions
	}, func() int { return len(k.Sent("config/device_registry/update")) }
}

// With --ask, a change waits for the person at the client: a yes runs it, a no does not, and a client that cannot ask is refused. A read, and a
// dry run, which changes nothing, are not asked about.
func TestChangesAskThePersonFirst(t *testing.T) {
	t.Parallel()

	rename := map[string]any{"devices": []any{"d-plug"}, "name": "Kettle"}
	dry := map[string]any{"devices": []any{"d-plug"}, "name": "Kettle", "dry_run": true}

	yes, asked, sent := askingSession(t, "accept")
	yes.Call(t, "device_list", nil)
	if said := changesSaid(t, yes.Call(t, "device_update", dry)); !strings.Contains(said, "would have") || len(asked()) != 0 || sent() != 0 {
		t.Errorf("a dry run said %q, and the person was asked %q", said, asked())
	}
	if said := changesSaid(t, yes.Call(t, "device_update", rename)); !strings.Contains(said, `renamed it "Kettle"`) || sent() != 1 {
		t.Errorf("a change said yes to said %q", said)
	}
	if got := asked(); len(got) != 1 || !strings.HasPrefix(got[0], "t: run device_update?") || !strings.Contains(got[0], "name: Kettle") {
		t.Errorf("the person was asked %q", got)
	}

	no, _, unsent := askingSession(t, "decline")
	if said := no.CallErr(t, "device_update", rename); !strings.Contains(said, "did not say yes, so device_update was not run") || unsent() != 0 {
		t.Errorf("a change said no to was answered %q", said)
	}

	mute, _, _ := askingSession(t, "")
	if said := mute.CallErr(t, "device_update", rename); !strings.Contains(said, "this client cannot ask its user") {
		t.Errorf("a client that cannot ask was answered %q", said)
	}
	mute.Call(t, "device_update", dry)
}

// Every tool that changes something takes dry_run, which the registry is told means the call changes nothing, so --ask runs it unasked.
func TestEveryChangeTakesDryRun(t *testing.T) {
	t.Parallel()

	described, err := Describe(everything)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := session(t, lived(t)).Session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	changes := map[string]bool{}
	for _, d := range described {
		changes[d.Name] = d.Kind != "read"
	}
	checked := 0
	for _, tool := range listed.Tools {
		if !changes[tool.Name] {
			continue
		}
		checked++
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("%s's schema is a %T", tool.Name, tool.InputSchema)
		}
		if _, takes := acctest.Object(t, schema["properties"], tool.Name+" properties")["dry_run"]; !takes {
			t.Errorf("%s changes something and takes no dry_run", tool.Name)
		}
	}
	if checked < 80 {
		t.Errorf("only %d tools that change something were listed", checked)
	}
}

// --ask needs writes on, and asks about what the other flags load: changes with --enable-write, and deletes too with --enable-delete.
func TestAskAsksAboutWhatTheOtherFlagsLoad(t *testing.T) {
	t.Parallel()

	if _, err := Describe(Options{Ask: true}); err == nil || !strings.Contains(err.Error(), "--ask needs --enable-write") {
		t.Errorf("--ask on its own: %v", err)
	}
	if _, err := Describe(Options{Ask: true, EnableWrite: true, Undo: true}); err != nil {
		t.Errorf("--ask with --undo: %v", err)
	}

	for want, opts := range map[string]Options{
		"device_update entity_update undo":                             {Toolsets: []string{"devices"}, EnableWrite: true, Ask: true},
		"device_delete device_update entity_delete entity_update undo": {Toolsets: []string{"devices"}, EnableWrite: true, EnableDelete: true, Ask: true},
		"": {Toolsets: []string{"devices"}, EnableWrite: true, EnableDelete: true},
	} {
		described, err := Describe(opts)
		if err != nil {
			t.Fatal(err)
		}
		var asks []string
		for _, d := range described {
			if d.Asks != (opts.Ask && d.Kind != "read") {
				t.Errorf("%s, a %s tool, asks %v with %+v", d.Name, d.Kind, d.Asks, opts)
			}
			if d.Asks {
				asks = append(asks, d.Name)
			}
		}
		slices.Sort(asks)
		if strings.Join(asks, " ") != want {
			t.Errorf("with %+v, %v ask, want %s", opts, asks, want)
		}
	}
}

// With --undo, a delete that undo can put back says so when the person is asked about it; one it cannot says only that it deletes.
func TestADeleteUndoCanPutBackSaysSo(t *testing.T) {
	t.Parallel()

	described, err := Describe(everything)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, d := range described {
		kinds[d.Name] = d.Kind
	}
	for _, tool := range undoneDeletes {
		if kinds[tool] != "delete" {
			t.Errorf("%s is said to be a delete undo puts back, and is a %q tool", tool, kinds[tool])
		}
	}

	r := &registry{opts: Options{EnableWrite: true, Undo: true}}
	if risk := r.hints()["automation_delete"].Risk; risk != "It deletes, and undo can put it back." {
		t.Errorf("with --undo, automation_delete says %q", risk)
	}
	if risk := r.hints()["device_delete"].Risk; risk != "" {
		t.Errorf("device_delete, which undo cannot put back, says %q", risk)
	}
	if risk := (&registry{opts: Options{EnableWrite: true}}).hints()["automation_delete"].Risk; risk != "" {
		t.Errorf("without --undo, automation_delete says %q", risk)
	}
}
