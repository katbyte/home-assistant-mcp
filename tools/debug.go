package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// span is the stretch of time a logbook or history read covers: from start, or a day back, to end, or now. A time with no offset is read in
// the clock's zone.
func span(start, end string, c clock) (from, to time.Time, err error) {
	to = time.Now()
	if end != "" {
		if to, err = c.read(end); err != nil {
			return from, to, fmt.Errorf("end %w", err)
		}
	}
	from = to.Add(-24 * time.Hour)
	if start != "" {
		if from, err = c.read(start); err != nil {
			return from, to, fmt.Errorf("start %w", err)
		}
	}
	if !from.Before(to) {
		return from, to, errors.New("start has to be before end")
	}

	return from, to, nil
}

// entityIDs are entity ids asked for as text, in the client's terms.
func entityIDs(asked []string) []homeassistant.EntityID {
	out := make([]homeassistant.EntityID, 0, len(asked))
	for _, id := range asked {
		out = append(out, homeassistant.EntityID(id))
	}

	return out
}

// maxTemplate caps what a rendered template answers: a template looping over every state is a whole home in one answer.
const maxTemplate = 64 << 10

func registerDebugTools(r *registry) {
	type logbookIn struct {
		Entities []string `json:"entities,omitempty" jsonschema:"entity_ids to read the logbook of; every entity when neither these nor devices are given"`
		Devices  []string `json:"devices,omitempty"  jsonschema:"or device ids, for every entity of each"`
		Start    string   `json:"start,omitempty"    jsonschema:"from when, as 2026-12-11T08:00:00; a day before end unless given"`
		End      string   `json:"end,omitempty"      jsonschema:"to when; now unless given"`
		Context  string   `json:"context,omitempty"  jsonschema:"only what one context did: a context id from a trace or an earlier row"`
		mcpregistry.PageIn
	}
	type logbookRow struct {
		When     string `json:"when"`
		EntityID string `json:"entity_id,omitempty"`
		Name     string `json:"name,omitempty"`
		State    string `json:"state,omitempty"     jsonschema:"what it changed to"`
		Message  string `json:"message,omitempty"   jsonschema:"what happened, as the logbook says it"`
		By       string `json:"by,omitempty"        jsonschema:"what caused it: an automation or script's entity_id, an action called, or a person"`
		ByWhy    string `json:"by_why,omitempty"    jsonschema:"what set that off, as the logbook says it: triggered by a state of an entity"`
		Context  string `json:"context,omitempty"   jsonschema:"the context id, to read everything the same cause did"`
	}
	type logbookOut struct {
		Rows []logbookRow `json:"rows" jsonschema:"latest first"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "logbook_list",
		Description: "Read the logbook: what changed and when, latest first, and what caused each change: the automation or script, the action called, or the person. The way to find why a light came on, or what an automation did. Narrow it to entities, devices, a time, or everything one cause did.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in logbookIn) (*mcp.CallToolResult, logbookOut, error) {
		c := r.clock(ctx)
		from, to, err := span(in.Start, in.End, c)
		if err != nil {
			return nil, logbookOut{}, err
		}

		fields := homeassistant.LogbookGetEventsFields{StartTime: homeassistant.Time{Time: from}, EndTime: homeassistant.Time{Time: to}, EntityIds: entityIDs(in.Entities), ContextId: in.Context}
		for _, id := range in.Devices {
			fields.DeviceIds = append(fields.DeviceIds, homeassistant.DeviceID(id))
		}
		got, err := r.ha.Logbook.GetEvents(ctx, fields)
		if err != nil {
			return nil, logbookOut{}, fmt.Errorf("reading the logbook: %w", err)
		}

		rows := make([]logbookRow, 0, len(got.Answer))
		for _, e := range slices.Backward(got.Answer) {
			row := logbookRow{When: c.stamp(e.When.Time), EntityID: string(e.EntityId), Name: e.Name, State: e.State, Message: e.Message, Context: e.ContextId}
			switch {
			case e.ContextEntityId != "":
				row.By, row.ByWhy = e.ContextEntityId, e.ContextMessage
			case e.ContextService != "":
				row.By = e.ContextDomain + "." + e.ContextService
			case e.ContextUserId != "":
				row.By = "user " + string(e.ContextUserId)
			}
			rows = append(rows, row)
		}

		var out logbookOut
		out.Rows, out.PageOut = mcpregistry.Page(rows, in.PageIn)

		return nil, out, nil
	})

	type historyIn struct {
		Entities   []string `json:"entities"             jsonschema:"entity_ids to read the history of"`
		Start      string   `json:"start,omitempty"      jsonschema:"from when, as 2026-12-11T08:00:00; a day before end unless given"`
		End        string   `json:"end,omitempty"        jsonschema:"to when; now unless given"`
		Attributes bool     `json:"attributes,omitempty" jsonschema:"also each state's attributes: a light's brightness, a thermostat's target"`
		mcpregistry.PageIn
	}
	type historyRow struct {
		EntityID   string         `json:"entity_id"`
		At         string         `json:"at"`
		State      string         `json:"state"`
		Attributes map[string]any `json:"attributes,omitempty"`
	}
	type historyOut struct {
		Rows []historyRow `json:"rows" jsonschema:"each entity's states oldest first, the first being what it was at start"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "history_get",
		Description: "Read what entities' states were over a time: each change with when it happened, starting from what each was at start. The way to see whether a sensor crossed a value, when a door opened, or how long a light was on.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in historyIn) (*mcp.CallToolResult, historyOut, error) {
		if len(in.Entities) == 0 {
			return nil, historyOut{}, errors.New("give the entities to read the history of")
		}
		c := r.clock(ctx)
		from, to, err := span(in.Start, in.End, c)
		if err != nil {
			return nil, historyOut{}, err
		}

		fields := homeassistant.HistoryHistoryDuringPeriodFields{EntityIds: entityIDs(in.Entities), StartTime: homeassistant.Time{Time: from}, EndTime: homeassistant.Time{Time: to}, IncludeStartTimeState: new(true), NoAttributes: new(!in.Attributes)}
		got, err := r.ha.History.HistoryDuringPeriod(ctx, fields)
		if err != nil {
			return nil, historyOut{}, fmt.Errorf("reading the history: %w", err)
		}

		var rows []historyRow
		for _, id := range slices.Sorted(maps.Keys(got.Answer)) {
			for _, s := range got.Answer[id] {
				at := time.Unix(0, int64(s.Lu*float64(time.Second)))
				rows = append(rows, historyRow{EntityID: id, At: c.stamp(at), State: s.S, Attributes: c.toldEach(s.A)})
			}
		}
		if rows == nil {
			rows = []historyRow{}
		}

		var out historyOut
		out.Rows, out.PageOut = mcpregistry.Page(rows, in.PageIn)

		return nil, out, nil
	})

	type templateIn struct {
		Template  string         `json:"template"            jsonschema:"the template, as an automation or a card would hold it: {{ states('sensor.outside') }}"`
		Variables map[string]any `json:"variables,omitempty" jsonschema:"values the template names, as a trigger would give them"`
	}
	type templateOut struct {
		Rendered  string `json:"rendered"`
		Truncated bool   `json:"truncated,omitempty" jsonschema:"what it rendered was longer than 64 KiB, and is cut there"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "template_render",
		Description: "Render a template now against the home as it is, as the template editor in Developer tools does: the way to try a template before an automation uses it. A template that fails says why.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in templateIn) (*mcp.CallToolResult, templateOut, error) {
		if strings.TrimSpace(in.Template) == "" {
			return nil, templateOut{}, errors.New("give the template to render")
		}

		body, err := json.Marshal(map[string]any{"template": in.Template, "variables": in.Variables})
		if err != nil {
			return nil, templateOut{}, err
		}
		got, err := r.web.Template.PostTemplate(ctx, body)
		if err != nil {
			if client.StatusCode(err) == http.StatusBadRequest {
				if said := client.Messages(err); len(said) > 0 {
					return nil, templateOut{}, errors.New(strings.Join(said, "; "))
				}
			}

			return nil, templateOut{}, fmt.Errorf("rendering the template: %w", err)
		}
		reader, _ := got.Reader()
		defer func() { _ = reader.Close() }()

		rendered, err := io.ReadAll(io.LimitReader(reader, maxTemplate+1))
		if err != nil {
			return nil, templateOut{}, fmt.Errorf("reading what the template rendered: %w", err)
		}

		out := templateOut{Rendered: string(rendered)}
		if len(rendered) > maxTemplate {
			out.Rendered, out.Truncated = string(rendered[:maxTemplate]), true
		}

		return nil, out, nil
	})

	type conditionIn struct {
		Condition any            `json:"condition"           jsonschema:"a condition as an automation holds it, or a list of them that must all pass: {\"condition\": \"state\", \"entity_id\": \"light.kitchen\", \"state\": \"on\"}"`
		Variables map[string]any `json:"variables,omitempty" jsonschema:"values its templates name, as a trigger would give them"`
	}
	type conditionOut struct {
		Passes bool `json:"passes" jsonschema:"whether it passes now"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "condition_test",
		Description: "Test whether a condition passes now, against the home as it is: the way to find why an automation stopped at its conditions, or to try one before saving it. A condition Home Assistant cannot read says why.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in conditionIn) (*mcp.CallToolResult, conditionOut, error) {
		if in.Condition == nil {
			return nil, conditionOut{}, errors.New("give the condition to test")
		}

		condition := in.Condition
		if list, ok := condition.([]any); ok {
			condition = map[string]any{"condition": "and", "conditions": list}
		}
		got, err := r.ha.Core.TestCondition(ctx, homeassistant.TestConditionFields{Condition: condition, Variables: in.Variables})
		if err != nil {
			return nil, conditionOut{}, fmt.Errorf("testing the condition: %w", err)
		}
		if got.Answer == nil {
			return nil, conditionOut{}, errors.New("no answer came of whether the condition passes")
		}

		return nil, conditionOut{Passes: got.Answer.Result}, nil
	})
}
