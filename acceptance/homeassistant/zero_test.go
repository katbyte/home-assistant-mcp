//go:build acceptance

package homeassistant_test

import (
	"testing"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// A number sent as 0 arrives as 0. One that starts at 0 says 0, where one with no start given says its lowest value, so a 0 left out on the way
// would show.
func TestAZeroThatMeansSomethingIsSent(t *testing.T) {
	_, ha := live(t)
	ctx := t.Context()

	for name, c := range map[string]struct {
		initial *float64
		want    string
	}{
		"Suite Zero Number":    {new(0.0), "0.0"},
		"Suite Unset Number":   {nil, "-5.0"},
		"Suite Started Number": {new(3.0), "3.0"},
	} {
		made, err := ha.InputNumber.Create(ctx, homeassistant.InputNumberCreateFields{Name: name, Min: -5, Max: 10, Initial: c.initial})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = ha.InputNumber.Delete(ktenv.CleanupContext(t), homeassistant.InputNumberDeleteFields{InputNumberId: made.Answer.Id})
		})

		if got := stateOf(ctx, t, ha, homeassistant.EntityID("input_number."+made.Answer.Id)); got != c.want {
			t.Errorf("%s says %q, want %q", name, got, c.want)
		}
	}
}

// A counter made with no limits answers none, which is not a limit of 0.
func TestACounterWithNoLimitsAnswersNone(t *testing.T) {
	_, ha := live(t)
	ctx := t.Context()

	made, err := ha.Counter.Create(ctx, homeassistant.CounterCreateFields{Name: "Suite Unlimited Counter"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = ha.Counter.Delete(ktenv.CleanupContext(t), homeassistant.CounterDeleteFields{CounterId: made.Answer.Id})
	})

	if made.Answer.Maximum != nil || made.Answer.Minimum != nil {
		t.Errorf("the counter has limits it was not given: %+v", made.Answer)
	}

	limited, err := ha.Counter.Update(ctx, homeassistant.CounterUpdateFields{CounterId: made.Answer.Id, Name: "Suite Unlimited Counter", Minimum: client.NullableOf(0), Maximum: client.NullableOf(5)})
	if err != nil {
		t.Fatal(err)
	}
	if got := limited.Answer; got.Minimum == nil || *got.Minimum != 0 || got.Maximum == nil || *got.Maximum != 5 {
		t.Errorf("the counter's limits read back as %+v, want 0 and 5", got)
	}
}
