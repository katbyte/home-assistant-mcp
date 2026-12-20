//go:build acceptance

package tools_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// sumsRead are the running sums statistic_get reads of a statistic, oldest first.
func sumsRead(t *testing.T, id string, from time.Time) []float64 {
	t.Helper()

	got := call(t, "statistic_get", map[string]any{"statistics": []string{id}, "start": from.Format(time.RFC3339), "end": from.Add(3 * time.Hour).Format(time.RFC3339)})
	values := acctest.Rows(t, acctest.Rows(t, got["statistics"], "statistics")[0]["values"], "values")
	sums := make([]float64, 0, len(values))
	for _, v := range values {
		sums = append(sums, acctest.DecimalOr0(v["sum"]))
	}

	return sums
}

// Journey: the suite brings three hours of an energy meter of its own in, which has no sensor, and finds it listed, read and audited as gone;
// brings in the hour before, converts it to Wh, takes a jump off its running sum, and removes it. Then the kitchen sink's sensor whose unit
// changed from cats to dogs is found and relabelled, as Home Assistant asks.
func TestJourneyStatisticsArePutRightAndRemoved(t *testing.T) {
	run := strconv.FormatInt(time.Now().UnixMilli(), 36)
	id := "sensor.tools_suite_meter_" + run
	from := time.Now().UTC().Truncate(time.Hour).Add(-4 * time.Hour)

	values := make([]map[string]any, 0, 3)
	for i := range 3 {
		values = append(values, map[string]any{"start": from.Add(time.Duration(i) * time.Hour).Format(time.RFC3339), "sum": 10 * (i + 1), "state": 10 * (i + 1)})
	}
	t.Cleanup(func() {
		_, _ = ha.Recorder.ClearStatistics(ktenv.CleanupContext(t), homeassistant.RecorderClearStatisticsFields{StatisticIds: []string{id}})
	})
	brought := call(t, "statistic_import", map[string]any{"statistic": id, "unit": "kWh", "unit_class": "energy", "values": values})
	if said := strings.Join(acctest.Strs(t, brought["changes"], "changes"), "; "); !strings.HasPrefix(said, "brought in 3 hours of "+id) || !strings.HasSuffix(said, "which is new") {
		t.Errorf("bringing the meter in said %q", said)
	}

	// the recorder brings them in the background
	var listed []map[string]any
	if !acctest.Eventually(func() bool {
		listed = acctest.Rows(t, call(t, "statistic_list", map[string]any{"query": run})["statistics"], "statistics")
		return len(listed) == 1
	}) {
		t.Fatalf("the meter brought in was never listed: %v", listed)
	}
	if listed[0]["statistic"] != id || listed[0]["kind"] != "sum" || listed[0]["unit"] != "kWh" || listed[0]["source"] != "recorder" {
		t.Errorf("the meter was listed as %v", listed[0])
	}
	if sums := sumsRead(t, id, from); !slices.Equal(sums, []float64{10, 20, 30}) {
		t.Errorf("the meter was read as %v", sums)
	}

	// the hour before is added and the first hour written again, which leaves the rest as they were
	earlier := []map[string]any{{"start": from.Add(-time.Hour).Format(time.RFC3339), "sum": 4, "state": 4}, values[0]}
	again := call(t, "statistic_import", map[string]any{"statistic": id, "values": earlier})
	if said := strings.Join(acctest.Strs(t, again["changes"], "changes"), "; "); !strings.Contains(said, "brought in 2 hours of") || !strings.HasSuffix(said, "1 of them over what was kept") {
		t.Errorf("bringing an earlier hour in said %q", said)
	}
	if sums := sumsRead(t, id, from.Add(-time.Hour)); !slices.Equal(sums, []float64{4, 10, 20}) {
		t.Errorf("with the hour before, the meter was read as %v", sums)
	}

	gone := false
	for _, f := range findings(t, "audit_statistics", nil)["no_state"] {
		gone = gone || f["id"] == id
	}
	if !gone {
		t.Error("audit_statistics did not find the meter with no sensor")
	}

	converted := call(t, "statistic_update", map[string]any{"statistic": id, "unit": "Wh"})
	if acctest.Object(t, converted["statistic"], "statistic")["unit"] != "Wh" {
		t.Errorf("converting answered %v", converted)
	}
	if sums := sumsRead(t, id, from); !slices.Equal(sums, []float64{10000, 20000, 30000}) {
		t.Errorf("after converting the meter was read as %v", sums)
	}

	adjusted := call(t, "statistic_update", map[string]any{"statistic": id, "adjust_at": from.Add(time.Hour).Format(time.RFC3339), "adjust_by": -5, "adjust_unit": "kWh"})
	if said := strings.Join(acctest.Strs(t, adjusted["changes"], "changes"), "; "); !strings.HasPrefix(said, "took 5 kWh off the running sum of") {
		t.Errorf("adjusting said %q", said)
	}
	if sums := sumsRead(t, id, from); !slices.Equal(sums, []float64{10000, 15000, 25000}) {
		t.Errorf("after taking 5 kWh off from the second hour the meter was read as %v", sums)
	}

	call(t, "statistic_delete", map[string]any{"statistics": []string{id}})
	if left := acctest.Rows(t, call(t, "statistic_list", map[string]any{"query": run})["statistics"], "statistics"); len(left) != 0 {
		t.Errorf("after removing, listed %v", left)
	}

	const cats = "sensor.statistics_issues_issue_2"
	if !acctest.Eventually(func() bool {
		return slices.ContainsFunc(findings(t, "audit_statistics", nil)["units_changed"], func(f map[string]any) bool { return f["id"] == cats })
	}) {
		t.Fatalf("audit_statistics never found that %s changed its unit", cats)
	}
	t.Cleanup(func() {
		_, _ = ha.Recorder.UpdateStatisticsMetadata(ktenv.CleanupContext(t), homeassistant.RecorderUpdateStatisticsMetadataFields{StatisticId: cats, UnitOfMeasurement: client.NullableOf("cats"), UnitClass: client.Null[string]()})
	})

	relabelled := call(t, "statistic_update", map[string]any{"statistic": cats, "unit": "dogs"})
	if acctest.Object(t, relabelled["statistic"], "statistic")["unit"] != "dogs" || relabelled["issues"] != nil {
		t.Errorf("relabelling answered %v", relabelled)
	}
}
