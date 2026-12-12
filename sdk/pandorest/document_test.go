package main

import (
	"testing"

	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/shapes"
)

// A record several places answer is titled the same at each, so they share a type; any other is titled for where it sits.
func TestARecordIsTitledForItsNameWhereItHasOneAndForItsPlaceWhereNot(t *testing.T) {
	t.Parallel()

	answer, err := shapes.Of("thing/list", []byte(`[{"id": "a", "owner": {"name": "x"}}]`))
	if err != nil {
		t.Fatal(err)
	}

	if got := answered(answer, "ThingListResult"); got.Items.Title != "ThingListResultItem" || got.Items.Properties["owner"].Title != "ThingListResultItemOwner" {
		t.Errorf("titled %q and %q", got.Items.Title, got.Items.Properties["owner"].Title)
	}

	answer.Items.Record = "Thing"
	if got := answered(answer, "ThingListResult"); got.Items.Title != "Thing" || got.Items.Properties["owner"].Title != "ThingOwner" {
		t.Errorf("titled %q and %q, want the record's name", got.Items.Title, got.Items.Properties["owner"].Title)
	}
}
