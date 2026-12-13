package tools

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// With --undo, each change keeps what it changed in a file first, and answers the file, which the undo tool takes to put it back: one file
// for each thing changed, named for the thing and the moment.

// undoKind is a kind of thing whose changes can be undone: how it is read whole, and how what was read is put back.
type undoKind struct {
	// name is the word for one, as the file and the undo tool say it
	name string
	// read is the thing as it is now, as JSON, or nil when there is none
	read func(ctx context.Context, r *registry, id string) (json.RawMessage, error)
	// put makes the thing what was read, or removes it when was is nil; now is what it is at present, nil when there is none
	put func(ctx context.Context, r *registry, id string, was, now json.RawMessage) error
	// same, when set, is what a check that it was not changed again compares, in place of all of it
	same func(json.RawMessage) json.RawMessage
	// called, when set, is what the undo tool calls the one thing of the kind there is, in place of the name its file has
	called string
}

// undoKinds are the kinds, by name.
var undoKinds = map[string]*undoKind{}

// undoable adds a kind.
func undoable(k *undoKind) *undoKind {
	undoKinds[k.name] = k

	return k
}

// undoOut is the undo files a change answers with --undo.
type undoOut struct {
	Undo []string `json:"undo,omitempty" jsonschema:"with --undo, the files the undo tool takes to put back what this changed, one for each thing changed"`
}

func (u *undoOut) setUndo(files []string) { u.Undo = files }

// keptCall is what one call to a tool changes, kept as it was before.
type keptCall struct {
	mu   sync.Mutex
	kept []*keptThing
}

// keptThing is one thing a call changes, as it was before.
type keptThing struct {
	kind     *undoKind
	id, name string
	before   json.RawMessage
}

type keptCallKey struct{}

// keep keeps a thing of a kind, by the kind's name, as it is before a change to it, when the change is to be undoable; a thing kept already
// in the call is kept once. name is what the undo file is named for, such as its entity_id.
func (r *registry) keep(ctx context.Context, kindName, id, name string) error {
	k, ok := ctx.Value(keptCallKey{}).(*keptCall)
	if !ok {
		return nil
	}
	kind := undoKinds[kindName]

	k.mu.Lock()
	defer k.mu.Unlock()
	for _, t := range k.kept {
		if t.kind == kind && t.id == id {
			return nil
		}
	}

	before, err := kind.read(ctx, r, id)
	if err != nil {
		return fmt.Errorf("keeping the %s %s as it is, to undo the change: %w", kind.name, name, err)
	}
	k.kept = append(k.kept, &keptThing{kind: kind, id: id, name: name, before: before})

	return nil
}

// made keeps a thing of a kind a change made, which was not there before.
func (*registry) made(ctx context.Context, kindName, id, name string) {
	if k, ok := ctx.Value(keptCallKey{}).(*keptCall); ok {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.kept = append(k.kept, &keptThing{kind: undoKinds[kindName], id: id, name: name})
	}
}

// undoFile is what an undo file holds.
type undoFile struct {
	Server string          `json:"server"`
	Tool   string          `json:"tool"`
	Kind   string          `json:"kind"`
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Made   time.Time       `json:"made"`
	Before json.RawMessage `json:"before"`
	After  json.RawMessage `json:"after"`
}

// undoDir is where the undo files are kept: the one asked for, or home-assistant-mcp/undos under $XDG_STATE_HOME, ~/.local/state unless set.
func (o *Options) undoDir() string {
	if o.UndoDir != "" {
		return o.UndoDir
	}

	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, _ := os.UserHomeDir()
		state = filepath.Join(home, ".local", "state")
	}

	return filepath.Join(state, "home-assistant-mcp", "undos")
}

// unsafe is what a file name may not have.
var unsafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// undoFiles writes an undo file for each thing a call changed, and answers where they are; a thing it left as it was has none.
func (r *registry) undoFiles(ctx context.Context, k *keptCall, tool string) ([]string, error) {
	var files []string
	for _, t := range k.kept {
		after, err := t.kind.read(ctx, r, t.id)
		if err != nil {
			return files, fmt.Errorf("the change was made, and reading the %s %s afterwards to undo it failed: %w", t.kind.name, t.name, err)
		}
		if sameJSON(t.before, after) {
			continue
		}

		made := time.Now().UTC()
		record, err := json.MarshalIndent(undoFile{Server: r.conn.Address(), Tool: tool, Kind: t.kind.name, ID: t.id, Name: t.name, Made: made, Before: t.before, After: after}, "", "  ")
		if err != nil {
			return files, err
		}

		dir := r.opts.undoDir()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return files, fmt.Errorf("the change was made, and its undo file could not be written: %w", err)
		}
		// named for the moment where it was made, which is the time someone looking in the folder knows
		base := strings.Trim(unsafe.ReplaceAllString(t.name, "_"), "_") + "-" + made.Local().Format("2006-01-02-150405")
		path := filepath.Join(dir, base+".json")
		for n := 2; ; n++ {
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				break
			}
			path = filepath.Join(dir, fmt.Sprintf("%s-%d.json", base, n))
		}
		if err := os.WriteFile(path, record, 0o600); err != nil {
			return files, fmt.Errorf("the change was made, and its undo file could not be written: %w", err)
		}
		files = append(files, path)
	}

	return files, nil
}

// sameJSON reports whether two JSON values say the same, whatever the order of their keys.
func sameJSON(a, b json.RawMessage) bool {
	return bytes.Equal(canonical(a), canonical(b))
}

// canonical is JSON written one way, its keys in order, null for nothing.
func canonical(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return []byte("null")
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	out, _ := json.Marshal(v)

	return out
}

// orNil is nil for JSON that says null.
func orNil(raw json.RawMessage) json.RawMessage {
	if bytes.Equal(canonical(raw), []byte("null")) {
		return nil
	}

	return raw
}

// fromJSON reads a value kept as JSON.
func fromJSON[T any](raw json.RawMessage) (T, error) {
	var v T
	err := json.Unmarshal(raw, &v)

	return v, err
}

// undoPath is an undo file asked for, by its path or its name, refused when it is not in the undo folder.
func (o *Options) undoPath(asked string) (string, error) {
	dir, err := filepath.Abs(o.undoDir())
	if err != nil {
		return "", err
	}
	path := asked
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	path = filepath.Clean(path)

	if rel, err := filepath.Rel(dir, path); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.Dir(rel) != "." {
		return "", fmt.Errorf("%s is not an undo file: they are kept in %s", asked, dir)
	}

	return path, nil
}

func registerUndoTools(r *registry) {
	type undoIn struct {
		File  string `json:"file"            jsonschema:"the undo file a change answered, by its path or its name"`
		Force bool   `json:"force,omitempty" jsonschema:"put it back as it was before that change even when it was changed again since, undoing the later changes too"`
		dryRunIn
	}
	type undoAnswer struct {
		Changed bool     `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "undo",
		Description: "Put back what a change made with --undo changed, from the undo file the change answered: an automation, script, scene, dashboard, helper, area, floor, label, zone or category, the settings of a device, an entity, an app, the home or the energy dashboard, the items of a to-do list, an event, or a file in the configuration folder. Refused when the thing was changed again since, as that would be undone too, unless force is given. A thing removed comes back with a new id where Home Assistant gives it one.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in undoIn) (*mcp.CallToolResult, undoAnswer, error) {
		path, err := r.opts.undoPath(in.File)
		if err != nil {
			return nil, undoAnswer{}, err
		}
		raw, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			return nil, undoAnswer{}, fmt.Errorf("reading the undo file: %w", err)
		}
		file, err := fromJSON[undoFile](raw)
		if err != nil {
			return nil, undoAnswer{}, fmt.Errorf("%s is not an undo file: %w", path, err)
		}
		// a thing that was not there is kept as null
		file.Before, file.After = orNil(file.Before), orNil(file.After)
		if file.Server != r.conn.Address() {
			return nil, undoAnswer{}, fmt.Errorf("that change was made to the Home Assistant at %s, not this one", file.Server)
		}
		kind := undoKinds[file.Kind]
		if kind == nil {
			return nil, undoAnswer{}, fmt.Errorf("a change to a %s cannot be undone", file.Kind)
		}

		now, err := kind.read(ctx, r, file.ID)
		if err != nil {
			return nil, undoAnswer{}, fmt.Errorf("reading %s as it is now: %w", file.Name, err)
		}
		compare := func(raw json.RawMessage) json.RawMessage {
			if kind.same == nil || raw == nil {
				return raw
			}

			return kind.same(raw)
		}

		out := undoAnswer{Changes: []string{}}
		switch {
		case sameJSON(compare(now), compare(file.Before)):
			return nil, out, nil
		case !in.Force && !sameJSON(compare(now), compare(file.After)):
			return nil, out, fmt.Errorf("%s was changed again after %s changed it at %s, so it is not put back: that would undo the later change too, which force does", cmp.Or(kind.called, file.Name), file.Tool, file.Made.Format(time.RFC3339))
		}

		done, at, name := &changes{dry: in.DryRun}, file.Made.Format(time.RFC3339), cmp.Or(kind.called, file.Name)
		said := fmt.Sprintf("undid the change %s made to %s at %s", file.Tool, name, at)
		switch {
		case file.Before == nil:
			said = fmt.Sprintf("removed %s, which %s made at %s", name, file.Tool, at)
		case now == nil:
			said = fmt.Sprintf("made %s again, as it was before %s removed it at %s", name, file.Tool, at)
		}
		if done.did("%s", said) {
			if err := r.keep(ctx, kind.name, file.ID, file.Name); err != nil {
				return nil, out, err
			}
			if err := kind.put(ctx, r, file.ID, file.Before, now); err != nil {
				return nil, out, fmt.Errorf("putting back %s: %w", file.Name, err)
			}
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})
}
