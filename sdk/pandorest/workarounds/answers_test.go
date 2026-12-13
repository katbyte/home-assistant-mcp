package workarounds_test

import (
	"testing"

	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/workarounds"
	"github.com/katbyte/pandorest/shapes"
)

// shaped is the shape of an answer under the rules for the socket and the web API, which name their places apart, or the test fails.
func shaped(t *testing.T, place, answer string) *shapes.Shape {
	t.Helper()

	rules := workarounds.Answers
	if place[0] >= 'A' && place[0] <= 'Z' {
		rules = workarounds.WebAnswers
	}
	s, err := rules.Of(place, []byte(answer))
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func TestARecordKeptByKeyIsNotARecordOfFields(t *testing.T) {
	t.Parallel()

	for name, answer := range map[string]string{
		"an entity id": `{"light.kitchen": {"on": true}, "light.hall": {"on": false}}`,
		"a 32 hex id":  `{"73fcc272ef3fdda6e5e6dbd6e9e3602b": {"on": true}}`,
		"a capital":    `{"01M9C44GSAPQY3WZEH2T25T88P": {"on": true}}`,
	} {
		s := shaped(t, "m", answer)
		if s.Keyed == nil || s.Fields != nil || s.Keyed.Fields["on"].Kind() != shapes.Boolean {
			t.Errorf("%s: %+v, want a record kept by key", name, s)
		}
	}

	// a place named as kept by key is, whatever its keys look like, and even with nothing in it
	if s := shaped(t, "get_states", `[{"attributes": {"friendly_name": "x", "brightness": 3}}, {"attributes": {}}]`); s.Items.Fields["attributes"].Keyed == nil || s.Items.Fields["attributes"].Keyed.Kind() != "" {
		t.Errorf("an entity's attributes are seen as %+v", s.Items.Fields["attributes"])
	}

	// a place named as a record of fields is one, though a name has a dot in it
	if s := shaped(t, "backup/info", `{"backups": [{"extra_metadata": {"instance_id": "x", "supervisor.backup_request_date": "2026-12-11T18:47:08+00:00"}}]}`); s.Fields["backups"].Items.Fields["extra_metadata"].Fields["supervisor.backup_request_date"].Kind() != shapes.Date {
		t.Errorf("what the Supervisor adds to a backup is seen as %+v", s.Fields["backups"].Items.Fields["extra_metadata"])
	}
}

func TestWhatAnIntegrationKeepsOfItsOwnIsNoKindHoweverAlikeTheOnesSeen(t *testing.T) {
	t.Parallel()

	s := shaped(t, "config/entity_registry/get", `{"capabilities": {"min": 1, "max": 2}, "options": {"light": {"on": true}}, "name": "x"}`)

	if got := s.Fields["capabilities"]; got.Keyed == nil || got.Keyed.Kind() != "" {
		t.Errorf("capabilities = %+v, want kept by key and holding anything", got)
	}
	if got := s.Fields["options"].Keyed; got == nil || got.Keyed == nil || got.Keyed.Kind() != "" {
		t.Errorf("an integration's options = %+v, want kept by key and holding anything", got)
	}
	if s.Fields["name"].Kind() != shapes.String {
		t.Error("a field beside them is still the kind it was seen as")
	}
}

func TestWhatTheSupervisorAnswersIsNoKindWhateverWasAsked(t *testing.T) {
	t.Parallel()

	if s := shaped(t, "supervisor/api", `{"name": "Tools Suite App", "state": "started"}`); !s.Any || s.Fields != nil {
		t.Errorf("an answer of the Supervisor = %+v, want it holding anything", s)
	}
	if s := shaped(t, "supervisor/ingress/session", `{"session": "abc"}`); s.Any || s.Fields["session"].Kind() != shapes.String {
		t.Errorf("an answer of a command beside it = %+v, want its fields noted", s)
	}
}

func TestTheWebAPIsAnswersKeepTheirListsByNameToo(t *testing.T) {
	t.Parallel()

	services := shaped(t, "GET /api/services", `[{"domain": "light", "services": {"turn_on": {"name": "Turn on", "fields": {"brightness": {"selector": {"number": {"min": 0}}}}, "target": {"entity": [{}]}}}}]`)
	turnOn := services.Items.Fields["services"].Keyed
	if turnOn == nil || turnOn.Fields["name"].Kind() != shapes.String || turnOn.Fields["fields"].Keyed == nil || turnOn.Fields["fields"].Keyed.Keyed == nil {
		t.Errorf("a domain's services = %+v, want kept by name, and each one's fields kept by name", services.Items.Fields["services"])
	}

	// a state's attributes are each integration's own, wherever a state is answered
	for _, place := range []string{"GET /api/states", "GET /api/states/{entity_id}", "POST /api/states/{entity_id}", "GET /api/history/period/{datetime}", "GET /api/logbook"} {
		if s := shaped(t, place, `{"entity_id": "light.a", "attributes": {"brightness": 3}}`); s.Fields["attributes"].Keyed == nil {
			t.Errorf("%s: attributes = %+v, want kept by name", place, s.Fields["attributes"])
		}
	}

	// what a question of a flow takes depends on its kind, and what an integration says of itself for a bug report is its own
	flow := shaped(t, "POST /api/config/config_entries/flow", `{"flow_id": "a", "data_schema": [{"name": "source", "selector": {"entity": {"multiple": false}}}], "description_placeholders": {"url": "x"}}`)
	if got := flow.Fields["data_schema"].Items.Fields["selector"]; got.Keyed == nil || got.Keyed.Kind() != "" {
		t.Errorf("a question's selector = %+v, want kept by kind and holding anything", got)
	}
	if flow.Fields["description_placeholders"].Keyed == nil {
		t.Error("a flow's placeholders are not kept by name")
	}

	// the kinds of part an integration takes are its own, over the socket and the web alike
	for _, place := range []string{"config_entries/get", "GET /api/config/config_entries/entry"} {
		if s := shaped(t, place, `[{"domain": "mqtt", "supported_subentry_types": {"device": {"supports_reconfigure": true}}}]`); s.Items.Fields["supported_subentry_types"].Keyed == nil {
			t.Errorf("%s: the kinds of part = %+v, want kept by kind", place, s.Items.Fields["supported_subentry_types"])
		}
	}
	if got := shaped(t, "GET /api/diagnostics/{d_type}/{d_id}", `{"data": {"anything": 1}, "home_assistant": {"version": "1"}}`); got.Fields["data"].Kind() != "" || got.Fields["home_assistant"].Fields["version"].Kind() != shapes.String {
		t.Errorf("diagnostics = %+v, want the integration's own part as anything and the rest as seen", got)
	}
}
