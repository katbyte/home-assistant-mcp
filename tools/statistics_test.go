package tools

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistanttest"
)

// recording is the stand-in server with an energy meter, a pool sensor whose unit changed, statistics an integration brings and those of a
// sensor that is gone, which keeps what the tools do to them as Home Assistant's recorder would.
type recording struct {
	*homeassistanttest.Home

	mu     sync.Mutex
	kept   map[string]map[string]any
	issues map[string][]map[string]any
	// sums are the meter's running sum at the end of each hour from 08:00
	sums []float64
	// brought are the hours written in, by statistic and then by when each starts
	brought map[string]map[time.Time]map[string]any
}

// recordedFrom is the first hour the stand-in keeps the meter's sum for.
var recordedFrom = time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)

func recorded(t *testing.T) *recording {
	t.Helper()

	r := &recording{Home: lived(t), sums: []float64{29.5, 35.5, 41.5}, brought: map[string]map[time.Time]map[string]any{}, kept: map[string]map[string]any{
		"sensor.meter":     {"statistic_id": "sensor.meter", "source": "recorder", "statistics_unit_of_measurement": "kWh", "unit_class": "energy", "has_sum": true, "has_mean": false, "mean_type": 0},
		"sensor.pool_temp": {"statistic_id": "sensor.pool_temp", "source": "recorder", "statistics_unit_of_measurement": "m³", "unit_class": "volume", "has_sum": false, "has_mean": true, "mean_type": 1},
		"sensor.gone":      {"statistic_id": "sensor.gone", "source": "recorder", "statistics_unit_of_measurement": "°C", "has_sum": false, "has_mean": true, "mean_type": 1},
		"kitchen_sink:gas": {"statistic_id": "kitchen_sink:gas", "source": "kitchen_sink", "name": "Gas", "statistics_unit_of_measurement": "m³", "unit_class": "volume", "has_sum": true, "mean_type": 0},
	}, issues: map[string][]map[string]any{
		"sensor.pool_temp": {{"type": "units_changed", "data": map[string]any{"statistic_id": "sensor.pool_temp", "state_unit": "W", "state_unit_class": "power", "metadata_unit": "m³", "supported_unit": "L, m³"}}},
		"sensor.gone":      {{"type": "no_state", "data": map[string]any{"statistic_id": "sensor.gone"}}},
	}}
	r.Answer("get_states", []map[string]any{
		{"entity_id": "sensor.meter", "state": "41.5", "attributes": map[string]any{"friendly_name": "Meter", "unit_of_measurement": "kWh", "state_class": "total_increasing"}},
		{"entity_id": "sensor.pool_temp", "state": "3", "attributes": map[string]any{"friendly_name": "Pool", "unit_of_measurement": "W", "state_class": "measurement"}},
	})
	r.Answer("repairs/list_issues", map[string]any{"issues": []map[string]any{
		{"issue_id": "units_changed_sensor.pool_temp", "domain": "sensor", "severity": "warning", "translation_key": "units_changed", "is_fixable": false, "ignored": false},
	}})

	r.Handle("recorder/list_statistic_ids", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		r.mu.Lock()
		defer r.mu.Unlock()

		out := make([]map[string]any, 0, len(r.kept))
		for _, m := range r.kept {
			out = append(out, m)
		}

		return out, nil
	})
	r.Handle("recorder/validate_statistics", func(map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		r.mu.Lock()
		defer r.mu.Unlock()

		return r.issues, nil
	})
	r.Handle("recorder/statistics_during_period", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)
		from, _ := time.Parse(time.RFC3339, fmt.Sprint(asked["start_time"]))
		to, _ := time.Parse(time.RFC3339, fmt.Sprint(asked["end_time"]))

		r.mu.Lock()
		defer r.mu.Unlock()
		out := map[string][]map[string]any{}
		for _, id := range acctest.Texts(asked["statistic_ids"]) {
			hours := map[time.Time]map[string]any{}
			for i, sum := range r.sums {
				start := recordedFrom.Add(time.Duration(i) * time.Hour)
				switch id {
				case "sensor.meter":
					hours[start] = map[string]any{"sum": sum, "state": sum, "change": 6.0}
				case "sensor.pool_temp":
					hours[start] = map[string]any{"mean": 2.5, "min": 2.0, "max": 3.0}
				}
			}
			// an hour written in takes the place of the one kept
			maps.Copy(hours, r.brought[id])

			for _, start := range slices.SortedFunc(maps.Keys(hours), time.Time.Compare) {
				if start.Before(from) || !start.Before(to) {
					continue
				}
				value := maps.Clone(hours[start])
				value["start"], value["end"] = start.UnixMilli(), start.Add(time.Hour).UnixMilli()
				out[id] = append(out[id], value)
			}
		}

		return out, nil
	})
	r.Handle("recorder/import_statistics", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)
		meta := objectOf(asked["metadata"])
		id := fmt.Sprint(meta["statistic_id"])

		r.mu.Lock()
		defer r.mu.Unlock()
		if r.kept[id] == nil {
			r.kept[id] = map[string]any{"statistic_id": id, "source": meta["source"], "name": meta["name"], "statistics_unit_of_measurement": meta["unit_of_measurement"], "unit_class": meta["unit_class"], "has_sum": meta["has_sum"], "has_mean": meta["has_mean"], "mean_type": meta["mean_type"]}
		}
		if r.brought[id] == nil {
			r.brought[id] = map[time.Time]map[string]any{}
		}
		for _, s := range acctest.Rows(t, asked["stats"], "stats") {
			value := maps.Clone(s)
			start, err := time.Parse(time.RFC3339, fmt.Sprint(value["start"]))
			if err != nil {
				return nil, &homeassistanttest.Refusal{Code: "invalid_format", Message: err.Error()}
			}
			delete(value, "start")
			r.brought[id][start.UTC()] = value
		}

		return nil, nil
	})
	r.Handle("recorder/update_statistics_metadata", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)
		id := fmt.Sprint(asked["statistic_id"])

		r.mu.Lock()
		defer r.mu.Unlock()
		r.kept[id]["statistics_unit_of_measurement"], r.kept[id]["unit_class"] = asked["unit_of_measurement"], asked["unit_class"]
		delete(r.issues, id)

		return nil, nil
	})
	r.Handle("recorder/change_statistics_unit", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)

		r.mu.Lock()
		defer r.mu.Unlock()
		r.kept[fmt.Sprint(asked["statistic_id"])]["statistics_unit_of_measurement"] = asked["new_unit_of_measurement"]

		return nil, nil
	})
	r.Handle("recorder/adjust_sum_statistics", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		asked := recordOf(sent)
		from, _ := time.Parse(time.RFC3339, fmt.Sprint(asked["start_time"]))
		by := acctest.DecimalOr0(asked["adjustment"])

		r.mu.Lock()
		defer r.mu.Unlock()
		for i := range r.sums {
			if !recordedFrom.Add(time.Duration(i) * time.Hour).Before(from) {
				r.sums[i] += by
			}
		}

		return nil, nil
	})
	r.Handle("recorder/clear_statistics", func(sent map[string]json.RawMessage) (any, *homeassistanttest.Refusal) {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, id := range acctest.Texts(recordOf(sent)["statistic_ids"]) {
			delete(r.kept, id)
			delete(r.issues, id)
		}

		return nil, nil
	})

	return r
}

// statisticsListed is the statistic_ids a statistics tool answered, in order.
func statisticsListed(t *testing.T, answer map[string]any) string {
	t.Helper()

	listed := acctest.Rows(t, answer["statistics"], "statistics")
	ids := make([]string, 0, len(listed))
	for _, s := range listed {
		ids = append(ids, fmt.Sprint(s["statistic"]))
	}

	return strings.Join(ids, ", ")
}

func TestStatisticsAreListedReadAndAudited(t *testing.T) {
	t.Parallel()

	s := session(t, recorded(t).Home)

	if sums := s.Call(t, "statistic_list", map[string]any{"kind": "sum"}); statisticsListed(t, sums) != "kitchen_sink:gas, sensor.meter" {
		t.Errorf("the running sums: %v", sums)
	}
	if pool := s.Call(t, "statistic_list", map[string]any{"query": "pool"}); statisticsListed(t, pool) != "sensor.pool_temp" {
		t.Errorf("finding the pool by its name: %v", pool)
	}

	got := s.Call(t, "statistic_get", map[string]any{"statistics": []string{"Meter", "sensor.pool_temp"}, "start": "2026-12-12T08:00:00Z", "end": "2026-12-12T10:00:00Z"})
	read := acctest.Rows(t, got["statistics"], "statistics")
	meter, pool := acctest.Rows(t, read[0]["values"], "values"), acctest.Rows(t, read[1]["values"], "values")
	if len(meter) != 2 || meter[1]["sum"] != 35.5 || meter[1]["change"] != 6.0 || meter[1]["mean"] != nil || meter[0]["start"] != "2026-12-12T08:00:00Z" {
		t.Errorf("the meter was read as %v", meter)
	}
	if len(pool) != 2 || pool[0]["mean"] != 2.5 || pool[0]["sum"] != nil {
		t.Errorf("the pool was read as %v", pool)
	}
	if said := s.CallErr(t, "statistic_get", map[string]any{"statistics": []string{"sensor.meter"}, "period": "5minute", "start": "2026-12-01T00:00:00Z", "end": "2026-12-12T00:00:00Z"}); !strings.Contains(said, "that is 3168 periods of 5minute") {
		t.Errorf("eleven days of five minutes: %s", said)
	}

	audit := s.Call(t, "audit_statistics", map[string]any{})
	found := acctest.Rows(t, audit["findings"], "findings")
	if len(found) != 2 || found[0]["check"] != "units_changed" || found[0]["name"] != "Pool" || found[1]["check"] != "no_state" || found[1]["severity"] != "notice" {
		t.Fatalf("audit_statistics found %v", found)
	}
	if detail := fmt.Sprint(found[0]["detail"]); !strings.Contains(detail, "now reports W, and its statistics are kept in m³") || !strings.Contains(detail, "statistic_update with unit W relabels") {
		t.Errorf("the changed unit was said as %s", detail)
	}

	// the sensor raises the changed unit as a repair too, which audit_all gives once, as audit_statistics says it
	all := s.Call(t, "audit_all", map[string]any{})
	for _, f := range acctest.Rows(t, all["findings"], "findings") {
		if f["id"] == "units_changed_sensor.pool_temp" {
			t.Errorf("audit_all gave the sensor's repair beside the statistic's finding: %v", f)
		}
	}
	if repairs := s.Call(t, "audit_repairs", map[string]any{}); acctest.Rows(t, repairs["findings"], "findings")[0]["id"] != "units_changed_sensor.pool_temp" {
		t.Errorf("audit_repairs alone left out the sensor's repair: %v", repairs)
	}
}

func TestStatisticsArePutRightAndRemoved(t *testing.T) {
	t.Parallel()

	home := recorded(t)
	s := session(t, home.Home)

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"statistic": "sensor.meter"}, "give a unit, or adjust_by and adjust_at"},
		{map[string]any{"statistic": "sensor.meter", "adjust_by": 1}, "adjust_by and adjust_at go together"},
		{map[string]any{"statistic": "Gas", "unit": "L"}, "only the statistics of a sensor Home Assistant records can be converted: those of Gas come from kitchen_sink"},
		{map[string]any{"statistic": "Pool", "adjust_by": 1, "adjust_at": "2026-12-12T09:00:00Z"}, "Pool is not a running sum"},
	} {
		if said := s.CallErr(t, "statistic_update", c.args); !strings.Contains(said, c.want) {
			t.Errorf("statistic_update %v: %s, want %q", c.args, said, c.want)
		}
	}

	dry := s.Call(t, "statistic_update", map[string]any{"statistic": "Pool", "unit": "W", "dry_run": true})
	if changesSaid(t, dry) != "would have relabelled the statistics of Pool as kept in W, as it reports now, without converting what was kept in m³" || len(home.Sent("recorder/update_statistics_metadata")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}
	relabelled := s.Call(t, "statistic_update", map[string]any{"statistic": "Pool", "unit": "W"})
	if sent := sentLast(t, home.Home, "recorder/update_statistics_metadata"); sent["unit_of_measurement"] != "W" || sent["unit_class"] != "power" {
		t.Errorf("relabelling was sent as %v", sent)
	}
	if objectOf(relabelled["statistic"])["unit"] != "W" || relabelled["issues"] != nil {
		t.Errorf("relabelling answered %v", relabelled)
	}

	converted := s.Call(t, "statistic_update", map[string]any{"statistic": "sensor.meter", "unit": "Wh"})
	if sent := sentLast(t, home.Home, "recorder/change_statistics_unit"); sent["old_unit_of_measurement"] != "kWh" || sent["new_unit_of_measurement"] != "Wh" || objectOf(converted["statistic"])["unit"] != "Wh" {
		t.Errorf("converting was sent as %v and answered %v", sent, converted)
	}

	adjusted := s.Call(t, "statistic_update", map[string]any{"statistic": "sensor.meter", "adjust_at": "2026-12-12T09:00:00Z", "adjust_by": -2})
	home.mu.Lock()
	sums := slices.Clone(home.sums)
	home.mu.Unlock()
	if changesSaid(t, adjusted) != "took 2 Wh off the running sum of Meter from 2026-12-12T09:00:00Z on" || !slices.Equal(sums, []float64{29.5, 33.5, 39.5}) {
		t.Errorf("adjusting answered %v and left %v", adjusted, sums)
	}

	removed := s.Call(t, "statistic_delete", map[string]any{"statistics": []string{"sensor.gone"}})
	if changesSaid(t, removed) != "removed the statistics kept for sensor.gone" || !slices.Equal(acctest.Texts(sentLast(t, home.Home, "recorder/clear_statistics")["statistic_ids"]), []string{"sensor.gone"}) {
		t.Errorf("removing answered %v", removed)
	}
	if left := s.Call(t, "statistic_list", map[string]any{}); statisticsListed(t, left) != "kitchen_sink:gas, sensor.meter, sensor.pool_temp" {
		t.Errorf("after removing: %v", left)
	}
}

func TestHoursOfAStatisticAreWrittenIn(t *testing.T) {
	t.Parallel()

	home := recorded(t)
	s := session(t, home.Home)

	hour := func(at string, fields map[string]any) map[string]any {
		fields["start"] = "2026-12-12T" + at + ":00Z"
		return fields
	}
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"statistic": "Meter", "values": []any{}}, "give the values to write, one per hour"},
		{map[string]any{"statistic": "Meter", "values": []any{hour("08:30", map[string]any{"sum": 1})}}, "value 1 starts at 2026-12-12T08:30:00Z, which is not on the hour"},
		{map[string]any{"statistic": "Meter", "values": []any{hour("08:00", map[string]any{"state": 1})}}, "value 1 (2026-12-12T08:00:00Z) has neither a mean nor a sum"},
		{map[string]any{"statistic": "Meter", "values": []any{hour("08:00", map[string]any{"sum": 1}), hour("09:00", map[string]any{"mean": 1})}}, "give every hour the same"},
		{map[string]any{"statistic": "Meter", "values": []any{hour("08:00", map[string]any{"sum": 1}), hour("08:00", map[string]any{"sum": 2})}}, "two values are for the hour from 2026-12-12T08:00:00Z"},
		{map[string]any{"statistic": "Water", "values": []any{hour("08:00", map[string]any{"sum": 1})}}, "a new one is made by giving its statistic_id and unit"},
		{map[string]any{"statistic": "Water", "unit": "L", "values": []any{hour("08:00", map[string]any{"sum": 1})}}, `"Water" is not kept, and is not the statistic_id of a new one`},
		{map[string]any{"statistic": "Pool", "values": []any{hour("08:00", map[string]any{"sum": 1})}}, "Pool is kept as a mean, so each value needs a mean, and these have a sum"},
		{map[string]any{"statistic": "Meter", "unit": "Wh", "values": []any{hour("08:00", map[string]any{"sum": 1})}}, "Meter is kept in kWh: give its values in that, not in Wh"},
	} {
		if said := s.CallErr(t, "statistic_import", c.args); !strings.Contains(said, c.want) {
			t.Errorf("statistic_import %v: %s, want %q", c.args, said, c.want)
		}
	}

	dry := s.Call(t, "statistic_import", map[string]any{"statistic": "Meter", "dry_run": true, "values": []any{hour("09:00", map[string]any{"sum": 30}), hour("10:00", map[string]any{"sum": 40})}})
	if changesSaid(t, dry) != "would have brought in 2 hours of Meter, from 2026-12-12T09:00:00Z to 2026-12-12T11:00:00Z, 2 of them over what was kept" || len(home.Sent("recorder/import_statistics")) != 0 {
		t.Errorf("a dry run answered %v", dry)
	}

	// the hour before what is kept and the first one kept, given the later first
	if said := changesSaid(t, s.Call(t, "statistic_import", map[string]any{"statistic": "Meter", "values": []any{hour("08:00", map[string]any{"sum": 28, "state": 128}), hour("07:00", map[string]any{"sum": 22, "state": 122})}})); said != "brought in 2 hours of Meter, from 2026-12-12T07:00:00Z to 2026-12-12T09:00:00Z, 1 of them over what was kept" {
		t.Errorf("bringing in said %q", said)
	}
	sent := sentLast(t, home.Home, "recorder/import_statistics")
	meta, stats := objectOf(sent["metadata"]), acctest.Rows(t, sent["stats"], "stats")
	if meta["statistic_id"] != "sensor.meter" || meta["source"] != "recorder" || !acctest.IsBool(meta["has_sum"], true) || !acctest.IsBool(meta["has_mean"], false) || meta["mean_type"] != 0.0 || meta["name"] != nil || meta["unit_of_measurement"] != "kWh" || meta["unit_class"] != "energy" {
		t.Errorf("the meter was described as %v", meta)
	}
	if len(stats) != 2 || stats[0]["sum"] != 22.0 || stats[1]["state"] != 128.0 || !strings.HasPrefix(fmt.Sprint(stats[0]["start"]), "2026-12-12T07:00:00") {
		t.Errorf("the hours were sent as %v", stats)
	}
	got := s.Call(t, "statistic_get", map[string]any{"statistics": []string{"Meter"}, "start": "2026-12-12T07:00:00Z", "end": "2026-12-12T10:00:00Z"})
	if values := acctest.Rows(t, acctest.Rows(t, got["statistics"], "statistics")[0]["values"], "values"); len(values) != 3 || values[0]["sum"] != 22.0 || values[1]["sum"] != 28.0 || values[2]["sum"] != 35.5 {
		t.Errorf("after bringing in the meter was read as %v", values)
	}

	made := s.Call(t, "statistic_import", map[string]any{"statistic": "suite:water", "name": "Water", "unit": "L", "unit_class": "volume", "values": []any{hour("08:00", map[string]any{"mean": 4, "min": 3, "max": 5})}})
	if said := changesSaid(t, made); said != "brought in 1 hour of Water, from 2026-12-12T08:00:00Z to 2026-12-12T09:00:00Z, which is new" {
		t.Errorf("a new one said %q", said)
	}
	if meta = objectOf(sentLast(t, home.Home, "recorder/import_statistics")["metadata"]); meta["source"] != "suite" || meta["name"] != "Water" || !acctest.IsBool(meta["has_mean"], true) || !acctest.IsBool(meta["has_sum"], false) || meta["mean_type"] != 1.0 || meta["unit_class"] != "volume" {
		t.Errorf("the new one was described as %v", meta)
	}
	if kept := objectOf(made["statistic"]); kept["statistic"] != "suite:water" || kept["name"] != "Water" || kept["kind"] != "mean" || kept["source"] != "suite" || kept["unit"] != "L" {
		t.Errorf("the new one answered %v", made)
	}
}
