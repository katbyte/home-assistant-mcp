package tools

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// repairRow is one repair Home Assistant has raised.
type repairRow struct {
	IssueID  string `json:"issue_id"                 jsonschema:"what the repair is known by, within its domain"`
	Domain   string `json:"domain"                   jsonschema:"the integration that raised it"`
	About    string `json:"about,omitempty"          jsonschema:"the integration it is about, when that is another one"`
	Severity string `json:"severity"                 jsonschema:"critical, error or warning, as Home Assistant rates it"`
	Key      string `json:"key"                      jsonschema:"what kind of problem it is, as the integration names it"`
	Fixable  bool   `json:"fixable"                  jsonschema:"whether Home Assistant offers to fix it itself, from Settings, Repairs"`
	Ignored  bool   `json:"ignored"                  jsonschema:"whether someone chose to ignore it"`
	BreaksIn string `json:"breaks_in,omitempty"      jsonschema:"the release in which what it warns of stops working"`
	Created  string `json:"created,omitempty"`
	LearnURL string `json:"learn_more_url,omitempty"`
}

// repairs is every repair Home Assistant has raised, the gravest first.
func (r *registry) repairs(ctx context.Context) ([]repairRow, error) {
	listed, err := r.ha.Repairs.ListIssues(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the repairs: %w", err)
	}

	rows := []repairRow{}
	if listed.Answer == nil {
		return rows, nil
	}
	c := r.clock(ctx)
	for _, i := range listed.Answer.Issues {
		rows = append(rows, repairRow{IssueID: i.IssueId, Domain: i.Domain, About: differs(i.IssueDomain, i.Domain), Severity: string(i.Severity), Key: i.TranslationKey, Fixable: i.IsFixable, Ignored: i.Ignored, BreaksIn: text(i.BreaksInHaVersion), Created: c.told(text(i.Created)), LearnURL: text(i.LearnMoreUrl)})
	}
	order := []string{"critical", "error", "warning"}
	slices.SortFunc(rows, func(a, b repairRow) int {
		return cmp.Or(cmp.Compare(slices.Index(order, a.Severity), slices.Index(order, b.Severity)), cmp.Compare(a.Domain, b.Domain), cmp.Compare(a.IssueID, b.IssueID))
	})

	return rows, nil
}

// differs is a value when it is not the one it is told beside, and "" when it only repeats it.
func differs(value, beside string) string {
	if value == beside {
		return ""
	}

	return value
}

func registerDiagnoseTools(r *registry) {
	type repairsIn struct {
		Domain  string `json:"domain,omitempty"  jsonschema:"only repairs this integration raised"`
		Ignored bool   `json:"ignored,omitempty" jsonschema:"list the ignored repairs too"`
		pageIn
	}
	type repairsOut struct {
		Repairs []repairRow `json:"repairs"`
		pageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "repair_list",
		Description: "List the repairs Home Assistant has raised, as on its Settings, Repairs page: which integration raised each, how serious it rates it, what kind of problem it is, whether it offers to fix it itself, and the release in which what it warns of stops working. Ignored repairs are left out unless asked for. The gravest first.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in repairsIn) (*mcp.CallToolResult, repairsOut, error) {
		all, err := r.repairs(ctx)
		if err != nil {
			return nil, repairsOut{}, err
		}

		rows := slices.DeleteFunc(all, func(row repairRow) bool { return !same(in.Domain, row.Domain) || (row.Ignored && !in.Ignored) })

		var out repairsOut
		out.Repairs, out.pageOut = pageRows(rows, in.pageIn)

		return nil, out, nil
	})

	type logRow struct {
		Level     string `json:"level"               jsonschema:"ERROR, WARNING or CRITICAL"`
		Name      string `json:"name"                jsonschema:"which part of Home Assistant logged it, e.g. homeassistant.components.mqtt"`
		Message   string `json:"message"             jsonschema:"what was logged; several messages when the same place logged different ones"`
		Count     int    `json:"count"               jsonschema:"how many times it has been logged since Home Assistant started"`
		First     string `json:"first"               jsonschema:"when it was first logged"`
		Last      string `json:"last"                jsonschema:"when it was last logged"`
		Source    string `json:"source,omitempty"    jsonschema:"the file and line that logged it"`
		Exception string `json:"exception,omitempty" jsonschema:"the error it was logged with, when there was one"`
	}
	type logIn struct {
		Query string `json:"query,omitempty" jsonschema:"only lines with this in their name or message, whatever its case"`
		Level string `json:"level,omitempty" jsonschema:"only lines at this level: ERROR, WARNING or CRITICAL"`
		pageIn
	}
	type logOut struct {
		Lines []logRow `json:"lines"`
		pageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "log_list",
		Description: "List the warnings and errors Home Assistant has logged since it started, as on its Settings, System, Logs page: each with which part logged it, how many times, and when first and last. The same line logged many times is one row with a count. Filter by a part of the name or message, or by level. The latest first.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in logIn) (*mcp.CallToolResult, logOut, error) {
		listed, err := r.ha.SystemLog.List(ctx)
		if err != nil {
			return nil, logOut{}, fmt.Errorf("reading the log: %w", err)
		}

		// by when they were last logged, not by the text of it, which an hour's change of the clocks would put out of order
		slices.SortStableFunc(listed.Answer, func(a, b homeassistant.SystemLogListResultItem) int { return b.Timestamp.Compare(a.Timestamp.Time) })

		c, rows := r.clock(ctx), []logRow{}
		for _, l := range listed.Answer {
			row := logRow{Level: string(l.Level), Name: l.Name, Message: strings.Join(l.Message, "\n"), Count: l.Count, First: c.stamp(l.FirstOccurred.Time), Last: c.stamp(l.Timestamp.Time), Source: placeOf(l), Exception: l.Exception}
			if !has(in.Query, row.Name, row.Message) || !same(in.Level, row.Level) {
				continue
			}
			rows = append(rows, row)
		}

		var out logOut
		out.Lines, out.pageOut = pageRows(rows, in.pageIn)

		return nil, out, nil
	})
}

// placeOf is the file and line a log line came from, as file:line.
func placeOf(l homeassistant.SystemLogListResultItem) string {
	parts := make([]string, 0, len(l.Source))
	for _, part := range l.Source {
		parts = append(parts, text(part))
	}

	return strings.Join(parts, ":")
}
