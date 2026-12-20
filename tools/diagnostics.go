package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// keysShown is how many keys an answer names when a path asks for one it does not have.
const keysShown = 30

// registerDiagnosticsTools adds the tool that reads what an integration gives for debugging, as Download diagnostics in its menu does.
func registerDiagnosticsTools(r *registry) {
	type diagnosticsIn struct {
		Integration string `json:"integration,omitempty" jsonschema:"the setup, by entry_id, title, or domain when it is set up once; left out with device, the device's own setup"`
		Device      string `json:"device,omitempty"      jsonschema:"one of the setup's devices, by id or exact name, for what the integration gives of it alone; not every integration gives this"`
		Path        string `json:"path,omitempty"        jsonschema:"only this part of the answer, by its keys joined with dots, such as info.panelLayout; a list's item by its place counting from 0"`
	}
	type diagnosticsOut struct {
		EntryID homeassistant.ConfigEntryID `json:"entry_id"`
		Domain  string                      `json:"domain"           jsonschema:"the integration"`
		Title   string                      `json:"title"`
		Device  string                      `json:"device,omitempty" jsonschema:"the device it is of, when one was asked for"`
		Path    string                      `json:"path,omitempty"`
		Data    any                         `json:"data"             jsonschema:"what the integration gives, as it chooses: passwords, keys and the like hidden by it as **REDACTED**"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "integration_diagnostics",
		Description: "Read what an integration gives for debugging one of its setups, or one of its devices, as Download diagnostics in its menu does: the settings and state it keeps, with passwords and keys hidden by the integration. Not every integration gives this. path picks one part out of a big answer.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in diagnosticsIn) (*mcp.CallToolResult, diagnosticsOut, error) {
		if in.Integration == "" && in.Device == "" {
			return nil, diagnosticsOut{}, errors.New("name the integration's setup, one of its devices, or both")
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, diagnosticsOut{}, err
		}

		var e *homeassistant.ConfigEntry
		if in.Integration != "" {
			if e, err = setupAsked(h.entries, in.Integration); err != nil {
				return nil, diagnosticsOut{}, err
			}
		}
		var d *homeassistant.Device
		if in.Device != "" {
			if d, err = h.findDevice(in.Device); err != nil {
				return nil, diagnosticsOut{}, err
			}
			switch {
			case e == nil && h.entry[d.PrimaryConfigEntry] == nil:
				return nil, diagnosticsOut{}, fmt.Errorf("%q belongs to no setup, so it has no diagnostics", deviceName(d))
			case e == nil:
				e = h.entry[d.PrimaryConfigEntry]
			case !slices.Contains(d.ConfigEntries, e.EntryId):
				return nil, diagnosticsOut{}, fmt.Errorf("%q is not one of %s's devices: device_get says which setups it belongs to", deviceName(d), setupTitle(e))
			}
		}

		out := diagnosticsOut{EntryID: e.EntryId, Domain: e.Domain, Title: e.Title, Path: in.Path}
		if d != nil {
			out.Device = deviceName(d)
		}
		data, err := r.diagnostics(ctx, e, d)
		if err != nil {
			return nil, out, diagnosticsFailed(err, e, out.Device)
		}

		// read again as plain JSON, numbers kept as they were sent, so a path walks it the same whatever the answer was decoded into
		raw, err := json.Marshal(data)
		if err != nil {
			return nil, out, err
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&out.Data); err != nil {
			return nil, out, err
		}

		if in.Path != "" {
			if out.Data, err = diagnosticsPart(out.Data, in.Path); err != nil {
				return nil, out, err
			}
		}

		return nil, out, nil
	})
}

// diagnostics is what a setup's integration gives for debugging it, or for one of its devices when d is not nil.
func (r *registry) diagnostics(ctx context.Context, e *homeassistant.ConfigEntry, d *homeassistant.Device) (any, error) {
	if d == nil {
		got, err := r.web.Diagnostics.GetDiagnosticsByDTypeByDId(ctx, "config_entry", string(e.EntryId))
		if err != nil {
			return nil, err
		}

		return got.Data, nil
	}

	got, err := r.web.Diagnostics.GetDiagnosticsByDTypeByDIdBySubTypeBySubId(ctx, "config_entry", string(e.EntryId), "device", string(d.Id))
	if err != nil {
		return nil, err
	}

	return got.Data, nil
}

// diagnosticsFailed says why reading a setup's diagnostics, or a device's when device is given, did not work.
func diagnosticsFailed(err error, e *homeassistant.ConfigEntry, device string) error {
	of := setupTitle(e)
	if device != "" {
		of = fmt.Sprintf("%q of %s", device, of)
	}
	if client.StatusCode(err) == http.StatusNotFound {
		if device != "" {
			return fmt.Errorf("%s gives no diagnostics of a device alone: ask without device for the whole setup's", e.Domain)
		}

		return fmt.Errorf("%s gives no diagnostics", e.Domain)
	}

	return fmt.Errorf("reading the diagnostics of %s: %w", of, err)
}

// diagnosticsPart is the part of an answer at a path of keys joined with dots, a list's item by its place counting from 0.
func diagnosticsPart(data any, path string) (any, error) {
	keys := strings.Split(path, ".")
	where := func(i int) string {
		if i == 0 {
			return "the answer"
		}

		return strings.Join(keys[:i], ".")
	}

	at := data
	for i, key := range keys {
		switch v := at.(type) {
		case map[string]any:
			next, ok := v[key]
			if !ok {
				has := slices.Sorted(maps.Keys(v))
				if len(has) > keysShown {
					has = append(has[:keysShown], fmt.Sprintf("and %d more", len(v)-keysShown))
				}

				return nil, fmt.Errorf("%s has no %q: it has %s", where(i), key, strings.Join(has, ", "))
			}
			at = next
		case []any:
			n, err := strconv.Atoi(key)
			if err != nil || n < 0 || n >= len(v) {
				return nil, fmt.Errorf("%s is a list of %d, counted from 0, so it has no %q", where(i), len(v), key)
			}
			at = v[n]
		default:
			return nil, fmt.Errorf("%s is a single value, with no %q in it", where(i), key)
		}
	}

	return at, nil
}
