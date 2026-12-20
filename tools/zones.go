package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// zoneOut is a zone as the zone tools answer it. Where it is on the map is left out, as server_info leaves out where the home is: no tool
// needs it, and a zone is a place its people go.
type zoneOut struct {
	ID      string  `json:"id"             jsonschema:"what the zone is asked for by"`
	Name    string  `json:"name"`
	Radius  float64 `json:"radius"         jsonschema:"how far it reaches from its middle, in meters"`
	Icon    string  `json:"icon,omitempty"`
	Passive bool    `json:"passive"        jsonschema:"used only by automations: no one is shown as in it"`
}

func zoneRow(z *homeassistant.Zone) zoneOut {
	return zoneOut{ID: z.Id, Name: z.Name, Radius: z.Radius, Icon: z.Icon, Passive: z.Passive}
}

func zoneID(z *homeassistant.Zone) string    { return z.Id }
func zoneNamed(z *homeassistant.Zone) string { return z.Name }

// zones is every zone made in the app; the home's own is set in the general settings and is not one of them.
func (r *registry) zones(ctx context.Context) ([]homeassistant.Zone, error) {
	got, err := r.ha.Zone.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the zones: %w", err)
	}

	return got.Answer, nil
}

// placed refuses a position that is not on the map, and a radius that reaches nowhere.
func placed(latitude, longitude, radius *float64) error {
	var errs []error
	if latitude != nil && (*latitude < -90 || *latitude > 90) {
		errs = append(errs, errors.New("latitude is from -90 to 90"))
	}
	if longitude != nil && (*longitude < -180 || *longitude > 180) {
		errs = append(errs, errors.New("longitude is from -180 to 180"))
	}
	if radius != nil && *radius <= 0 {
		errs = append(errs, errors.New("radius is in meters, more than 0"))
	}

	return errors.Join(errs...)
}

func registerZoneTools(r *registry) {
	type listOut struct {
		Zones []zoneOut `json:"zones" jsonschema:"sorted by name"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "zone_list",
		Description: "List the zones made in the app, the places whose comings and goings Home Assistant follows: each one's name, radius, icon and whether it is passive. Not where each is on the map. The home's own zone is set in the general settings and is not listed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpregistry.PageIn) (*mcp.CallToolResult, listOut, error) {
		zones, err := r.zones(ctx)
		if err != nil {
			return nil, listOut{}, err
		}

		rows := make([]zoneOut, 0, len(zones))
		for i := range zones {
			rows = append(rows, zoneRow(&zones[i]))
		}
		slices.SortFunc(rows, func(a, b zoneOut) int {
			return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
		})

		var out listOut
		out.Zones, out.PageOut = mcpregistry.Page(rows, in)

		return nil, out, nil
	})

	type createIn struct {
		Name      string   `json:"name"`
		Latitude  *float64 `json:"latitude"          jsonschema:"where its middle is, in degrees north"`
		Longitude *float64 `json:"longitude"         jsonschema:"where its middle is, in degrees east"`
		Radius    *float64 `json:"radius,omitempty"  jsonschema:"how far it reaches, in meters; 100 unless given"`
		Icon      string   `json:"icon,omitempty"    jsonschema:"an icon such as mdi:briefcase"`
		Passive   bool     `json:"passive,omitempty" jsonschema:"for automations only: no one is shown as in it"`
		dryRunIn
	}
	type createOut struct {
		Changed bool     `json:"changed"        jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
		Zone    *zoneOut `json:"zone,omitempty" jsonschema:"the zone as Home Assistant made it; absent with a dry run"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "zone_create",
		Description: "Make a zone, a place whose comings and goings Home Assistant follows, as Settings > Areas > Zones does: its name, where its middle is, how far it reaches, an icon, and whether it is passive.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, createOut, error) {
		if strings.TrimSpace(in.Name) == "" {
			return nil, createOut{}, errors.New("give the zone a name")
		}
		if in.Latitude == nil || in.Longitude == nil {
			return nil, createOut{}, errors.New("give where the zone's middle is: latitude and longitude")
		}
		if err := placed(in.Latitude, in.Longitude, in.Radius); err != nil {
			return nil, createOut{}, err
		}

		fields := homeassistant.ZoneCreateFields{Name: strings.TrimSpace(in.Name), Latitude: *in.Latitude, Longitude: *in.Longitude, Radius: in.Radius, Icon: in.Icon}
		if in.Passive {
			fields.Passive = new(true)
		}

		done := &changes{dry: in.DryRun}
		out := createOut{Changed: true}
		if done.did("made the zone %s", fields.Name) {
			made, err := r.ha.Zone.Create(ctx, fields)
			if err != nil {
				return nil, out, fmt.Errorf("making the zone %s: %w", fields.Name, err)
			}
			if made.Answer == nil {
				return nil, out, errors.New("no answer came of the zone made")
			}
			r.madeListed(ctx, "zone", made.Answer.Id, made.Answer.Name)
			out.Zone = new(zoneRow(made.Answer))
		}
		out.Changes = done.list()

		return nil, out, nil
	})

	type updateIn struct {
		Zone      string   `json:"zone"                jsonschema:"the zone to change, by name or id"`
		Name      string   `json:"name,omitempty"      jsonschema:"a new name"`
		Latitude  *float64 `json:"latitude,omitempty"  jsonschema:"where to move its middle, in degrees north"`
		Longitude *float64 `json:"longitude,omitempty" jsonschema:"where to move its middle, in degrees east"`
		Radius    *float64 `json:"radius,omitempty"    jsonschema:"how far it reaches, in meters"`
		Icon      string   `json:"icon,omitempty"      jsonschema:"an icon such as mdi:briefcase"`
		Passive   *bool    `json:"passive,omitempty"   jsonschema:"true for automations only, where no one is shown as in it"`
		dryRunIn
	}
	type updateOut struct {
		Changed bool     `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string `json:"changes"`
		Zone    zoneOut  `json:"zone"    jsonschema:"the zone read back afterwards; with a dry run, as it is now"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "zone_update",
		Description: "Change a zone: rename it, move it, change how far it reaches, its icon, or whether it is passive. Answers the zone read back afterwards. The home's own zone is changed in the general settings.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		if in.Name == "" && in.Latitude == nil && in.Longitude == nil && in.Radius == nil && in.Icon == "" && in.Passive == nil {
			return nil, updateOut{}, errors.New("nothing was given to change")
		}
		if err := placed(in.Latitude, in.Longitude, in.Radius); err != nil {
			return nil, updateOut{}, err
		}
		zones, err := r.zones(ctx)
		if err != nil {
			return nil, updateOut{}, err
		}
		z, err := pick("zone", "zone_list", zones, in.Zone, zoneID, zoneNamed)
		if err != nil {
			return nil, updateOut{}, err
		}

		fields := homeassistant.ZoneUpdateFields{ZoneId: z.Id}
		var said []string
		if in.Name != "" && in.Name != z.Name {
			fields.Name, said = in.Name, append(said, fmt.Sprintf("renamed it %q", in.Name))
		}
		if (in.Latitude != nil && *in.Latitude != z.Latitude) || (in.Longitude != nil && *in.Longitude != z.Longitude) {
			fields.Latitude, fields.Longitude, said = in.Latitude, in.Longitude, append(said, "moved it")
		}
		if in.Radius != nil && *in.Radius != z.Radius {
			fields.Radius, said = in.Radius, append(said, fmt.Sprintf("made it reach %g m", *in.Radius))
		}
		if in.Icon != "" && in.Icon != z.Icon {
			fields.Icon, said = in.Icon, append(said, "gave it the icon "+in.Icon)
		}
		if in.Passive != nil && *in.Passive != z.Passive {
			fields.Passive, said = in.Passive, append(said, map[bool]string{true: "made it passive", false: "made it show who is in it"}[*in.Passive])
		}

		done := &changes{dry: in.DryRun}
		out := updateOut{Zone: zoneRow(z)}
		if len(said) > 0 && done.didTo(z.Name, said) {
			if err := r.keepListed(ctx, "zone", z.Id, z.Name); err != nil {
				return nil, out, err
			}
			got, err := r.ha.Zone.Update(ctx, fields)
			if err != nil {
				return nil, out, fmt.Errorf("changing the zone %s: %w", z.Name, err)
			}
			if got.Answer != nil {
				out.Zone = zoneRow(got.Answer)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type deleteIn struct {
		Zones []string `json:"zones" jsonschema:"the zones to remove, by name or id"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "zone_delete",
		Description: "Remove zones, the places whose comings and goings Home Assistant follows. Automations that name one are not changed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		zones, err := r.zones(ctx)
		if err != nil {
			return nil, out, err
		}
		gone, err := picks("zone", "zone_list", zones, in.Zones, zoneID, zoneNamed)
		if err != nil {
			return nil, out, err
		}

		done := &changes{dry: in.DryRun}
		for _, z := range gone {
			if !done.did("removed the zone %s", z.Name) {
				continue
			}
			if err := r.keepListed(ctx, "zone", z.Id, z.Name); err != nil {
				return nil, out, err
			}
			if _, err := r.ha.Zone.Delete(ctx, homeassistant.ZoneDeleteFields{ZoneId: z.Id}); err != nil {
				return nil, out, fmt.Errorf("removing the zone %s: %w", z.Name, err)
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}
