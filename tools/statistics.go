package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The long-term statistics Home Assistant keeps, as Developer tools > Statistics shows them: what is kept, read over a stretch of time, and
// the problems it finds put right by relabelling or converting a unit, adjusting a running sum, or removing what was kept; and hours of
// one written in, as for a meter read somewhere else before Home Assistant read it.

const (
	// statisticSettle is how long a change the recorder makes in the background is waited for, before it is read back
	statisticSettle = 15 * time.Second
	// statisticPoints is the most values one statistic is read as at once: a longer stretch needs a longer period
	statisticPoints = 1000
)

// statisticPeriods are the periods statistics are read in, with how long each is, near enough to count how many values a stretch holds.
var statisticPeriods = map[string]time.Duration{"5minute": 5 * time.Minute, "hour": time.Hour, "day": 24 * time.Hour, "week": 7 * 24 * time.Hour, "month": 30 * 24 * time.Hour}

// statisticRow is one statistic as the statistics tools list it.
type statisticRow struct {
	Statistic string `json:"statistic"      jsonschema:"its statistic_id: the entity_id of a sensor Home Assistant records, or source:name for one an integration brings"`
	Name      string `json:"name"`
	Unit      string `json:"unit,omitempty" jsonschema:"the unit its values are kept in"`
	Kind      string `json:"kind"           jsonschema:"mean for something measured, such as a temperature, kept as mean, min and max; sum for something that adds up, such as an energy meter, kept as a running sum"`
	Source    string `json:"source"         jsonschema:"recorder for a sensor Home Assistant records, else the integration that brings it"`

	unitClass string
	// keptName is the name Home Assistant keeps for it, which a sensor's has none of, and meanType how its mean is worked out
	keptName string
	meanType int
}

func statisticID(s *statisticRow) string   { return s.Statistic }
func statisticName(s *statisticRow) string { return s.Name }

// statisticOf is a statistic as Home Assistant describes it, named as the entity it is kept for is named when there is one.
func (h *home) statisticOf(m *homeassistant.StatisticMetadata) statisticRow {
	row := statisticRow{Statistic: m.StatisticId, Name: cmp.Or(m.Name, m.StatisticId), Unit: m.StatisticsUnitOfMeasurement, Source: m.Source, unitClass: m.UnitClass, keptName: m.Name, meanType: m.MeanType}
	if s := h.state[homeassistant.EntityID(m.StatisticId)]; s != nil && m.Source == "recorder" {
		row.Name = h.entityRow(s.EntityId).Name
	}

	var kinds []string
	if m.HasMean || m.MeanType != 0 {
		kinds = append(kinds, "mean")
	}
	if m.HasSum {
		kinds = append(kinds, "sum")
	}
	row.Kind = strings.Join(kinds, " and ")

	return row
}

// statistics is every statistic Home Assistant keeps, by id.
func (r *registry) statistics(ctx context.Context, h *home) ([]statisticRow, error) {
	got, err := r.ha.Recorder.ListStatisticIds(ctx, homeassistant.RecorderListStatisticIdsFields{})
	if err != nil {
		return nil, fmt.Errorf("reading the statistics: %w", err)
	}

	rows := make([]statisticRow, 0, len(got.Answer))
	for i := range got.Answer {
		rows = append(rows, h.statisticOf(&got.Answer[i]))
	}
	slices.SortFunc(rows, func(a, b statisticRow) int { return strings.Compare(a.Statistic, b.Statistic) })

	return rows, nil
}

// statisticIssue is a problem Home Assistant finds with a statistic, with what it means and how it is put right.
type statisticIssue struct {
	Statistic string
	Check     string
	Severity  string
	Detail    string
	// stateUnit and stateUnitClass are the unit a sensor reports now and its kind, for a unit that changed
	stateUnit, stateUnitClass string
}

// statisticIssues is every problem Home Assistant finds with the statistics it keeps, by statistic.
func (r *registry) statisticIssues(ctx context.Context) (map[string][]statisticIssue, error) {
	got, err := r.ha.Recorder.ValidateStatistics(ctx)
	if err != nil {
		return nil, fmt.Errorf("checking the statistics: %w", err)
	}

	out := map[string][]statisticIssue{}
	for id, found := range got.Answer {
		for _, issue := range found {
			d := homeassistant.RecorderValidateStatisticsResultValueItemData{}
			if issue.Data != nil {
				d = *issue.Data
			}

			i := statisticIssue{Statistic: id, Check: issue.Type, Severity: warning, stateUnit: d.StateUnit, stateUnitClass: d.StateUnitClass}
			switch issue.Type {
			case "units_changed":
				i.Detail = fmt.Sprintf("%s now reports %s, and its statistics are kept in %s, which it cannot be converted to; no new statistics are kept until that is put right: statistic_update with unit %s relabels what was kept without converting it, statistic_delete removes it, or the sensor can be set back to %s", id, cmp.Or(d.StateUnit, "no unit"), cmp.Or(d.MetadataUnit, "no unit"), cmp.Or(d.StateUnit, "none"), cmp.Or(d.SupportedUnit, d.MetadataUnit))
			case "state_class_removed":
				i.Detail = id + " no longer has a state class, so no new statistics are kept; statistic_delete removes what was kept, or the sensor can be given its state class back"
			case "mean_type_changed":
				i.Detail = id + " changed how its mean is worked out, so what was kept no longer fits; no new statistics are kept until statistic_delete removes the old ones"
			case "no_state":
				i.Severity = notice
				i.Detail = id + " has statistics kept and is no longer there; statistic_delete removes them"
			case "entity_no_longer_recorded":
				i.Severity = notice
				i.Detail = id + " has statistics kept, and the recorder is now set to leave it out; statistic_delete removes them, or the recorder can record it again"
			case "entity_not_recorded":
				i.Severity = notice
				i.Detail = id + " would have statistics kept, and the recorder is set to leave it out"
			default:
				i.Detail = fmt.Sprintf("Home Assistant finds %s with %s", strings.ReplaceAll(issue.Type, "_", " "), id)
			}
			out[id] = append(out[id], i)
		}
	}

	return out, nil
}

func auditStatistics(ctx context.Context, r *registry, h *home, _ auditOptions) (*findings, error) {
	issues, err := r.statisticIssues(ctx)
	// a Home Assistant that does not know the command does not run its recorder, so keeps no statistics to check
	if client.IsRefusedCall(err, "unknown_command") {
		return &findings{}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := r.statistics(ctx, h)
	if err != nil {
		return nil, err
	}

	named := map[string]string{}
	for _, s := range rows {
		named[s.Statistic] = s.Name
	}
	f := &findings{checked: len(rows)}
	for id, found := range issues {
		name := cmp.Or(named[id], id)
		if s := h.state[homeassistant.EntityID(id)]; s != nil {
			name = h.entityRow(s.EntityId).Name
		}
		for _, i := range found {
			f.add(i.Severity, i.Check, "statistic", id, name, "", i.Detail)
		}
	}

	return f, nil
}

// statisticValue is one value of a statistic over one period, as statistic_get answers it.
type statisticValue struct {
	Start  string   `json:"start"`
	End    string   `json:"end"`
	Mean   *float64 `json:"mean,omitempty"`
	Min    *float64 `json:"min,omitempty"`
	Max    *float64 `json:"max,omitempty"`
	Change *float64 `json:"change,omitempty" jsonschema:"how much it went up in the period"`
	Sum    *float64 `json:"sum,omitempty"    jsonschema:"the running sum at the end of the period"`
	State  *float64 `json:"state,omitempty"  jsonschema:"what the meter read at the end of the period, for a sensor Home Assistant records"`
}

// statisticChanged is what a tool that changes a statistic answers.
type statisticChanged struct {
	Changed   bool         `json:"changed"          jsonschema:"something was changed; with a dry run, something would be"`
	Changes   []string     `json:"changes"`
	Statistic statisticRow `json:"statistic"        jsonschema:"the statistic read back afterwards; with a dry run, as it is now"`
	Issues    []string     `json:"issues,omitempty" jsonschema:"what Home Assistant still finds wrong with it"`
}

// recorderDone asks done again until it says the recorder has made a change, which it does in the background, or statisticSettle is over;
// it reports which.
func recorderDone(ctx context.Context, done func() (bool, error)) (bool, error) {
	for start := time.Now(); ; {
		ok, err := done()
		if err != nil || ok {
			return ok, err
		}
		if time.Since(start) > statisticSettle {
			return false, nil
		}

		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// statisticNow is a statistic read back, with what is still wrong with it, once done says the change shows or the wait is over; nil when it
// is gone.
func (r *registry) statisticNow(ctx context.Context, id string, done func(*statisticRow) bool) (*statisticRow, []statisticIssue, error) {
	var row *statisticRow
	var issues []statisticIssue
	_, err := recorderDone(ctx, func() (bool, error) {
		h, err := r.home(ctx)
		if err != nil {
			return false, err
		}
		rows, err := r.statistics(ctx, h)
		if err != nil {
			return false, err
		}
		all, err := r.statisticIssues(ctx)
		if err != nil {
			return false, err
		}

		row, issues = nil, all[id]
		if i := slices.IndexFunc(rows, func(s statisticRow) bool { return s.Statistic == id }); i >= 0 {
			row = &rows[i]
		}

		return done(row), nil
	})

	return row, issues, err
}

// sumAt is the running sum of a statistic at the end of the hour from at, and whether it has one then.
func (r *registry) sumAt(ctx context.Context, id string, at time.Time) (sum float64, kept bool, err error) {
	got, err := r.ha.Recorder.StatisticsDuringPeriod(ctx, homeassistant.RecorderStatisticsDuringPeriodFields{StartTime: homeassistant.Time{Time: at}, EndTime: homeassistant.Time{Time: at.Add(time.Hour)}, Period: "hour", StatisticIds: []string{id}, Types: []string{"sum"}})
	if err != nil {
		return 0, false, fmt.Errorf("reading the running sum of %s: %w", id, err)
	}
	if values := got.Answer[id]; len(values) > 0 {
		return values[0].Sum, true, nil
	}

	return 0, false, nil
}

// adjustSum adds by, in unit, to the running sum of a statistic from the hour at on, and waits until the sum shows it.
func (r *registry) adjustSum(ctx context.Context, s *statisticRow, at time.Time, by float64, unit string) error {
	before, kept, err := r.sumAt(ctx, s.Statistic, at)
	if err != nil {
		return err
	}
	if _, err := r.ha.Recorder.AdjustSumStatistics(ctx, homeassistant.RecorderAdjustSumStatisticsFields{StatisticId: s.Statistic, StartTime: homeassistant.Time{Time: at}, Adjustment: by, AdjustmentUnitOfMeasurement: client.NullableOf(unit)}); err != nil {
		return fmt.Errorf("adjusting the running sum of %s: %w", s.Name, err)
	}
	// with nothing kept for that hour there is nothing to see the change in
	if !kept {
		return nil
	}

	shown, err := recorderDone(ctx, func() (bool, error) {
		now, _, readErr := r.sumAt(ctx, s.Statistic, at)
		return now != before, readErr
	})
	if err == nil && !shown {
		err = fmt.Errorf("the change was taken, and the running sum of %s was still %g after %s: Home Assistant's log may say why", s.Name, before, statisticSettle)
	}

	return err
}

// newStatistic is the statistic_id a new statistic can have: a sensor's entity_id, or source:name for one an integration brings.
var newStatistic = regexp.MustCompile(`^[a-z0-9_]+[.:][a-z0-9_]+$`)

// hours is a count of hours, said.
func hours(n int) string {
	if n == 1 {
		return "1 hour"
	}

	return fmt.Sprintf("%d hours", n)
}

// near reports whether a value read back is the one written, whatever is lost keeping it.
func near(got, want float64) bool {
	return math.Abs(got-want) <= 1e-6*max(1, math.Abs(want))
}

// hourKept is what is kept of a statistic for the hour from at: its mean and running sum, and whether anything is.
func (r *registry) hourKept(ctx context.Context, id string, at time.Time) (mean, sum float64, kept bool, err error) {
	got, err := r.ha.Recorder.StatisticsDuringPeriod(ctx, homeassistant.RecorderStatisticsDuringPeriodFields{StartTime: homeassistant.Time{Time: at}, EndTime: homeassistant.Time{Time: at.Add(time.Hour)}, Period: "hour", StatisticIds: []string{id}, Types: []string{"mean", "sum"}})
	if err != nil {
		return 0, 0, false, fmt.Errorf("reading %s back: %w", id, err)
	}
	if values := got.Answer[id]; len(values) > 0 {
		return values[0].Mean, values[0].Sum, true, nil
	}

	return 0, 0, false, nil
}

// details is what each issue says.
func details(issues []statisticIssue) []string {
	out := make([]string, 0, len(issues))
	for _, i := range issues {
		out = append(out, i.Detail)
	}

	return out
}

func registerStatisticTools(r *registry) {
	type listIn struct {
		Query  string `json:"query,omitempty"  jsonschema:"only statistics whose id or name has this"`
		Kind   string `json:"kind,omitempty"   jsonschema:"mean or sum"`
		Source string `json:"source,omitempty" jsonschema:"recorder for the sensors Home Assistant records, or an integration's domain"`
		mcpregistry.PageIn
	}
	type listOut struct {
		Statistics []statisticRow `json:"statistics" jsonschema:"sorted by statistic_id"`
		mcpregistry.PageOut
	}
	add(r, readTool, &mcp.Tool{
		Name:        "statistic_list",
		Description: "List the long-term statistics Home Assistant keeps, as Developer tools > Statistics does: each one's name, unit, whether it is a mean or a running sum, and where it comes from.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
		if in.Kind != "" && in.Kind != "mean" && in.Kind != "sum" {
			return nil, listOut{}, fmt.Errorf("kind is mean or sum, not %s", in.Kind)
		}
		h, err := r.home(ctx)
		if err != nil {
			return nil, listOut{}, err
		}
		rows, err := r.statistics(ctx, h)
		if err != nil {
			return nil, listOut{}, err
		}

		kept := make([]statisticRow, 0, len(rows))
		for _, s := range rows {
			if has(in.Query, s.Statistic, s.Name) && (in.Kind == "" || strings.Contains(s.Kind, in.Kind)) && (in.Source == "" || s.Source == in.Source) {
				kept = append(kept, s)
			}
		}
		var out listOut
		out.Statistics, out.PageOut = mcpregistry.Page(kept, in.PageIn)

		return nil, out, nil
	})

	type getIn struct {
		Statistics []string `json:"statistics"       jsonschema:"the statistics to read, by statistic_id or name"`
		Start      string   `json:"start,omitempty"  jsonschema:"from when, as 2026-12-11T08:00:00; a day before end unless given"`
		End        string   `json:"end,omitempty"    jsonschema:"to when; now unless given"`
		Period     string   `json:"period,omitempty" jsonschema:"5minute, hour, day, week or month; hour unless given"`
	}
	type gotStatistic struct {
		statisticRow
		Values []statisticValue `json:"values" jsonschema:"one per period, oldest first"`
	}
	type getOut struct {
		Statistics []gotStatistic `json:"statistics"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "statistic_get",
		Description: "Read statistics over a stretch of time, a value per period: the mean, min and max of something measured, or how much something that adds up went up and its running sum. A day of hours unless told.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
		period := cmp.Or(in.Period, "hour")
		length, ok := statisticPeriods[period]
		if !ok {
			return nil, getOut{}, fmt.Errorf("period is 5minute, hour, day, week or month, not %s", period)
		}
		c := r.clock(ctx)
		from, to, err := span(in.Start, in.End, c)
		if err != nil {
			return nil, getOut{}, err
		}
		if points := int(to.Sub(from) / length); points > statisticPoints {
			return nil, getOut{}, fmt.Errorf("that is %d periods of %s: read at most %d at once, with a longer period or a shorter stretch", points, period, statisticPoints)
		}
		if len(in.Statistics) == 0 {
			return nil, getOut{}, errors.New("name the statistics to read: statistic_list lists them")
		}

		h, err := r.home(ctx)
		if err != nil {
			return nil, getOut{}, err
		}
		rows, err := r.statistics(ctx, h)
		if err != nil {
			return nil, getOut{}, err
		}
		asked, err := picks("statistic", "statistic_list", rows, in.Statistics, statisticID, statisticName)
		if err != nil {
			return nil, getOut{}, err
		}

		ids := make([]string, 0, len(asked))
		for _, s := range asked {
			ids = append(ids, s.Statistic)
		}
		got, err := r.ha.Recorder.StatisticsDuringPeriod(ctx, homeassistant.RecorderStatisticsDuringPeriodFields{StartTime: homeassistant.Time{Time: from}, EndTime: homeassistant.Time{Time: to}, Period: homeassistant.RecorderStatisticsDuringPeriodFieldsPeriod(period), StatisticIds: ids, Types: []string{"change", "max", "mean", "min", "state", "sum"}})
		if err != nil {
			return nil, getOut{}, fmt.Errorf("reading the statistics: %w", err)
		}

		out := getOut{Statistics: make([]gotStatistic, 0, len(asked))}
		for _, s := range asked {
			if s == nil {
				continue
			}
			one := gotStatistic{statisticRow: *s, Values: []statisticValue{}}
			// a value is answered as 0 when it is not kept, so only the values of the statistic's own kind are given
			mean, sum := strings.Contains(s.Kind, "mean"), strings.Contains(s.Kind, "sum")
			for _, v := range got.Answer[s.Statistic] {
				value := statisticValue{Start: c.stamp(v.Start.Time), End: c.stamp(v.End.Time)}
				if mean {
					value.Mean, value.Min, value.Max = new(v.Mean), new(v.Min), new(v.Max)
				}
				if sum {
					value.Change, value.Sum = new(v.Change), new(v.Sum)
					if s.Source == "recorder" {
						value.State = new(v.State)
					}
				}
				one.Values = append(one.Values, value)
			}
			out.Statistics = append(out.Statistics, one)
		}

		return nil, out, nil
	})

	type updateIn struct {
		Statistic  string   `json:"statistic"             jsonschema:"the statistic to change, by statistic_id or name"`
		Unit       string   `json:"unit,omitempty"        jsonschema:"the unit to keep it in: the unit a sensor reports now relabels what was kept without converting it, as Developer tools > Statistics does for a unit that changed; another unit converts what was kept"`
		AdjustAt   string   `json:"adjust_at,omitempty"   jsonschema:"for a running sum, the hour from which adjust_by is added, as 2026-12-11T08:00:00"`
		AdjustBy   *float64 `json:"adjust_by,omitempty"   jsonschema:"for a running sum, how much to add from adjust_at on; negative to take away, as for a meter that jumped"`
		AdjustUnit string   `json:"adjust_unit,omitempty" jsonschema:"the unit adjust_by is in; the statistic's own unless given"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "statistic_update",
		Description: "Put a statistic right, as Developer tools > Statistics does: relabel or convert the unit it is kept in, or adjust a running sum from an hour on, as for an energy meter that jumped. Answers the statistic read back and what is still wrong with it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, statisticChanged, error) {
		if in.Unit == "" && in.AdjustBy == nil {
			return nil, statisticChanged{}, errors.New("give a unit, or adjust_by and adjust_at")
		}
		if (in.AdjustBy == nil) != (in.AdjustAt == "") {
			return nil, statisticChanged{}, errors.New("adjust_by and adjust_at go together")
		}
		var at time.Time
		c := r.clock(ctx)
		if in.AdjustAt != "" {
			var err error
			if at, err = c.read(in.AdjustAt); err != nil {
				return nil, statisticChanged{}, fmt.Errorf("adjust_at %w", err)
			}
		}

		h, err := r.home(ctx)
		if err != nil {
			return nil, statisticChanged{}, err
		}
		rows, err := r.statistics(ctx, h)
		if err != nil {
			return nil, statisticChanged{}, err
		}
		s, err := pick("statistic", "statistic_list", rows, in.Statistic, statisticID, statisticName)
		if err != nil {
			return nil, statisticChanged{}, err
		}
		issues, err := r.statisticIssues(ctx)
		if err != nil {
			return nil, statisticChanged{}, err
		}
		if in.AdjustBy != nil && !strings.Contains(s.Kind, "sum") {
			return nil, statisticChanged{}, fmt.Errorf("%s is not a running sum, so it cannot be adjusted", s.Name)
		}

		out := statisticChanged{Statistic: *s, Issues: details(issues[s.Statistic])}
		done := &changes{dry: in.DryRun}
		relabel := slices.IndexFunc(issues[s.Statistic], func(i statisticIssue) bool { return i.Check == "units_changed" && i.stateUnit == in.Unit })
		switch {
		case in.Unit == "" || in.Unit == s.Unit:
		case relabel >= 0:
			if done.did("relabelled the statistics of %s as kept in %s, as it reports now, without converting what was kept in %s", s.Name, in.Unit, cmp.Or(s.Unit, "no unit")) {
				fields := homeassistant.RecorderUpdateStatisticsMetadataFields{StatisticId: s.Statistic, UnitOfMeasurement: client.NullableOf(in.Unit), UnitClass: client.Null[string]()}
				if class := issues[s.Statistic][relabel].stateUnitClass; class != "" {
					fields.UnitClass = client.NullableOf(class)
				}
				if _, err := r.ha.Recorder.UpdateStatisticsMetadata(ctx, fields); err != nil {
					return nil, out, fmt.Errorf("relabelling the unit of %s: %w", s.Name, err)
				}
			}
		case s.Source != "recorder":
			// Home Assistant converts only what it records itself, and leaves an integration's own as they are without saying so
			return nil, out, fmt.Errorf("only the statistics of a sensor Home Assistant records can be converted: those of %s come from %s, which keeps them in its own unit", s.Name, s.Source)
		default:
			if done.did("converted the statistics of %s from %s to %s", s.Name, cmp.Or(s.Unit, "no unit"), in.Unit) {
				if _, err := r.ha.Recorder.ChangeStatisticsUnit(ctx, homeassistant.RecorderChangeStatisticsUnitFields{StatisticId: s.Statistic, OldUnitOfMeasurement: client.NullableOf(s.Unit), NewUnitOfMeasurement: client.NullableOf(in.Unit)}); err != nil {
					return nil, out, fmt.Errorf("converting the statistics of %s: %w", s.Name, err)
				}
			}
		}

		unitNow := cmp.Or(in.Unit, s.Unit)
		if in.AdjustBy != nil {
			by, adjust := *in.AdjustBy, "added %g %s to the running sum of %s from %s on"
			if by < 0 {
				by, adjust = -by, "took %g %s off the running sum of %s from %s on"
			}
			if done.did(adjust, by, cmp.Or(in.AdjustUnit, unitNow), s.Name, c.stamp(at)) {
				if err := r.adjustSum(ctx, s, at, *in.AdjustBy, cmp.Or(in.AdjustUnit, unitNow)); err != nil {
					return nil, out, err
				}
			}
		}

		if len(done.said) > 0 && !in.DryRun {
			row, left, err := r.statisticNow(ctx, s.Statistic, func(now *statisticRow) bool { return now != nil && now.Unit == unitNow })
			if err != nil {
				return nil, out, err
			}
			if row == nil {
				return nil, out, fmt.Errorf("%s was no longer there afterwards", s.Name)
			}
			if row.Unit != unitNow {
				return nil, out, fmt.Errorf("the change was taken, and %s was still kept in %s after %s: Home Assistant's log may say why", s.Name, cmp.Or(row.Unit, "no unit"), statisticSettle)
			}
			out.Statistic, out.Issues = *row, details(left)
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})

	type importValue struct {
		Start string   `json:"start"           jsonschema:"the hour it is for, as 2026-12-11T08:00:00"`
		Mean  *float64 `json:"mean,omitempty"  jsonschema:"for something measured, its mean over the hour"`
		Min   *float64 `json:"min,omitempty"`
		Max   *float64 `json:"max,omitempty"`
		Sum   *float64 `json:"sum,omitempty"   jsonschema:"for something that adds up, the running sum at the end of the hour"`
		State *float64 `json:"state,omitempty" jsonschema:"what the meter read at the end of the hour"`
	}
	type importIn struct {
		Statistic string        `json:"statistic"            jsonschema:"the statistic to write hours of, by statistic_id or name; or the statistic_id of a new one, a sensor's entity_id or source:name, with unit"`
		Unit      string        `json:"unit,omitempty"       jsonschema:"for a new one, the unit its values are in"`
		UnitClass string        `json:"unit_class,omitempty" jsonschema:"for a new one, what its unit measures, as energy, power, temperature or volume, so that it can be converted later; nothing unless given"`
		Name      string        `json:"name,omitempty"       jsonschema:"for a new one an integration would bring, what to call it"`
		Values    []importValue `json:"values"               jsonschema:"one per hour, each with a mean or each with a sum; an hour already kept is written over"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "statistic_import",
		Description: "Write hours of a statistic in, as for a meter that was read somewhere else before Home Assistant read it: a mean, or a running sum, for each hour. An hour already kept is written over, and a running sum has to join the one kept after it, or the hour between shows the jump. Answers the statistic read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in importIn) (*mcp.CallToolResult, statisticChanged, error) {
		if len(in.Values) == 0 {
			return nil, statisticChanged{}, errors.New("give the values to write, one per hour")
		}
		if len(in.Values) > statisticPoints {
			return nil, statisticChanged{}, fmt.Errorf("that is %d hours: write at most %d at once", len(in.Values), statisticPoints)
		}

		c := r.clock(ctx)
		stats := make([]homeassistant.RecorderImportStatisticsFieldsStats, 0, len(in.Values))
		means, sums := 0, 0
		for i, v := range in.Values {
			at, err := c.read(v.Start)
			if err != nil {
				return nil, statisticChanged{}, fmt.Errorf("the start of value %d: %w", i+1, err)
			}
			if at.Minute() != 0 || at.Second() != 0 || at.Nanosecond() != 0 {
				return nil, statisticChanged{}, fmt.Errorf("value %d starts at %s, which is not on the hour: statistics are kept an hour at a time", i+1, c.stamp(at))
			}
			if v.Mean == nil && v.Sum == nil {
				return nil, statisticChanged{}, fmt.Errorf("value %d (%s) has neither a mean nor a sum", i+1, c.stamp(at))
			}
			if v.Mean != nil {
				means++
			}
			if v.Sum != nil {
				sums++
			}
			stats = append(stats, homeassistant.RecorderImportStatisticsFieldsStats{Start: homeassistant.Time{Time: at}, Mean: v.Mean, Min: v.Min, Max: v.Max, Sum: v.Sum, State: v.State})
		}
		if (means != 0 && means != len(stats)) || (sums != 0 && sums != len(stats)) {
			return nil, statisticChanged{}, errors.New("some values have a mean or a sum and some do not: give every hour the same")
		}
		slices.SortFunc(stats, func(a, b homeassistant.RecorderImportStatisticsFieldsStats) int { return a.Start.Compare(b.Start.Time) })
		for i := 1; i < len(stats); i++ {
			if stats[i].Start.Equal(stats[i-1].Start.Time) {
				return nil, statisticChanged{}, fmt.Errorf("two values are for the hour from %s", c.stamp(stats[i].Start.Time))
			}
		}
		var kinds []string
		if means > 0 {
			kinds = append(kinds, "mean")
		}
		if sums > 0 {
			kinds = append(kinds, "sum")
		}
		kind := strings.Join(kinds, " and ")

		h, err := r.home(ctx)
		if err != nil {
			return nil, statisticChanged{}, err
		}
		rows, err := r.statistics(ctx, h)
		if err != nil {
			return nil, statisticChanged{}, err
		}

		s, isNew := statisticRow{Statistic: in.Statistic, Name: cmp.Or(in.Name, in.Statistic), Unit: in.Unit, Kind: kind, Source: "recorder", unitClass: in.UnitClass, meanType: min(means, 1)}, false
		switch kept, err := pick("statistic", "statistic_list", rows, in.Statistic, statisticID, statisticName); {
		case err == nil && kept != nil:
			s = *kept
		case in.Unit == "":
			return nil, statisticChanged{}, fmt.Errorf("%w; a new one is made by giving its statistic_id and unit", err)
		case !newStatistic.MatchString(in.Statistic):
			return nil, statisticChanged{}, fmt.Errorf("%q is not kept, and is not the statistic_id of a new one: that is a sensor's entity_id, or source:name", in.Statistic)
		default:
			isNew = true
			if source, name, brought := strings.Cut(in.Statistic, ":"); brought {
				s.Source, s.keptName = source, cmp.Or(in.Name, name)
				s.Name = s.keptName
			}
		}
		if !isNew && in.Unit != "" && in.Unit != s.Unit {
			return nil, statisticChanged{}, fmt.Errorf("%s is kept in %s: give its values in that, not in %s", s.Name, cmp.Or(s.Unit, "no unit"), in.Unit)
		}
		if !isNew && s.Kind != kind {
			return nil, statisticChanged{}, fmt.Errorf("%s is kept as a %s, so each value needs a %s, and these have a %s", s.Name, s.Kind, s.Kind, kind)
		}

		first, last := stats[0].Start.Time, stats[len(stats)-1].Start.Time
		over := 0
		if !isNew {
			kept, err := r.ha.Recorder.StatisticsDuringPeriod(ctx, homeassistant.RecorderStatisticsDuringPeriodFields{StartTime: homeassistant.Time{Time: first}, EndTime: homeassistant.Time{Time: last.Add(time.Hour)}, Period: "hour", StatisticIds: []string{s.Statistic}, Types: []string{"mean", "sum"}})
			if err != nil {
				return nil, statisticChanged{}, fmt.Errorf("reading what is kept of %s: %w", s.Name, err)
			}
			given := make(map[int64]bool, len(stats))
			for _, v := range stats {
				given[v.Start.UnixMilli()] = true
			}
			for _, v := range kept.Answer[s.Statistic] {
				if given[v.Start.UnixMilli()] {
					over++
				}
			}
		}

		out := statisticChanged{Statistic: s}
		done := &changes{dry: in.DryRun}
		said := fmt.Sprintf("%s of %s, from %s to %s", hours(len(stats)), s.Name, c.stamp(first), c.stamp(last.Add(time.Hour)))
		switch {
		case isNew:
			said += ", which is new"
		case over > 0:
			said += fmt.Sprintf(", %d of them over what was kept", over)
		}
		if done.did("brought in %s", said) {
			meta := &homeassistant.RecorderImportStatisticsFieldsMetadata{HasMean: new(means > 0), HasSum: sums > 0, MeanType: s.meanType, Name: client.Null[string](), Source: s.Source, StatisticId: s.Statistic, UnitClass: client.Null[string](), UnitOfMeasurement: client.Null[string]()}
			if s.keptName != "" {
				meta.Name = client.NullableOf(s.keptName)
			}
			if s.unitClass != "" {
				meta.UnitClass = client.NullableOf(s.unitClass)
			}
			if s.Unit != "" {
				meta.UnitOfMeasurement = client.NullableOf(s.Unit)
			}
			if _, err := r.ha.Recorder.ImportStatistics(ctx, homeassistant.RecorderImportStatisticsFields{Metadata: meta, Stats: stats}); err != nil {
				return nil, out, fmt.Errorf("bringing in the hours of %s: %w", s.Name, err)
			}

			// the recorder writes them in the background, the last hour last
			want := stats[len(stats)-1]
			shown, err := recorderDone(ctx, func() (bool, error) {
				mean, sum, kept, readErr := r.hourKept(ctx, s.Statistic, last)
				return kept && (want.Sum == nil || near(sum, *want.Sum)) && (want.Mean == nil || near(mean, *want.Mean)), readErr
			})
			if err != nil {
				return nil, out, err
			}
			if !shown {
				return nil, out, fmt.Errorf("the hours were taken, and the last of them did not show for %s after %s: Home Assistant's log may say why", s.Name, statisticSettle)
			}

			row, left, err := r.statisticNow(ctx, s.Statistic, func(now *statisticRow) bool { return now != nil })
			if err != nil {
				return nil, out, err
			}
			if row == nil {
				return nil, out, fmt.Errorf("%s was not listed afterwards", s.Name)
			}
			out.Statistic, out.Issues = *row, details(left)
		}
		out.Changed, out.Changes = true, done.list()

		return nil, out, nil
	})

	type deleteIn struct {
		Statistics []string `json:"statistics" jsonschema:"the statistics to remove, by statistic_id or name"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "statistic_delete",
		Description: "Remove the long-term statistics kept for some statistics, all of them, as Developer tools > Statistics does for one with a problem. A sensor that still has a state class starts new ones within the hour.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, removedOut, error) {
		out := removedOut{Changes: []string{}}
		h, err := r.home(ctx)
		if err != nil {
			return nil, out, err
		}
		rows, err := r.statistics(ctx, h)
		if err != nil {
			return nil, out, err
		}
		gone, err := picks("statistic", "statistic_list", rows, in.Statistics, statisticID, statisticName)
		if err != nil {
			return nil, out, err
		}

		done := &changes{dry: in.DryRun}
		ids := make([]string, 0, len(gone))
		for _, s := range gone {
			if s.Name == s.Statistic {
				done.did("removed the statistics kept for %s", s.Name)
			} else {
				done.did("removed the statistics kept for %s (%s)", s.Name, s.Statistic)
			}
			ids = append(ids, s.Statistic)
		}
		if !in.DryRun {
			if _, err := r.ha.Recorder.ClearStatistics(ctx, homeassistant.RecorderClearStatisticsFields{StatisticIds: ids}); err != nil {
				return nil, out, fmt.Errorf("removing the statistics: %w", err)
			}
			// the recorder removes them in the background, so they are waited for
			for _, id := range ids {
				if left, _, err := r.statisticNow(ctx, id, func(now *statisticRow) bool { return now == nil }); err != nil {
					return nil, out, err
				} else if left != nil {
					return nil, out, fmt.Errorf("the statistics of %s were still there after %s", left.Name, statisticSettle)
				}
			}
		}
		out.Changed, out.Changes = len(done.said) > 0, done.list()

		return nil, out, nil
	})
}
