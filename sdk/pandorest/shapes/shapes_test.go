package shapes

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

// shaped is the shape of an answer, or the test fails.
func shaped(t *testing.T, method, answer string) *Shape {
	t.Helper()

	s, err := Of(method, []byte(answer))
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func TestAShapeSaysWhatKindOfValueEachPlaceHolds(t *testing.T) {
	t.Parallel()

	s := shaped(t, "some.list", `[{"id": "a", "count": 2, "ratio": 0.5, "on": true, "gone": null, "tags": ["x"], "empty": []}]`)

	if s.Kind() != Array || s.Items.Kind() != Object {
		t.Fatalf("a list of records is seen as %+v", s)
	}
	for field, want := range map[string]string{"id": String, "count": Integer, "ratio": Number, "on": Boolean, "tags": Array, "empty": Array, "gone": ""} {
		if got := s.Items.Fields[field].Kind(); got != want {
			t.Errorf("%s is seen as %q, want %q", field, got, want)
		}
	}
	if !s.Items.Fields["gone"].Null || s.Items.Fields["id"].Null {
		t.Error("only the field that was null is marked as ever null")
	}
	if s.Items.Fields["tags"].Items.Kind() != String || s.Items.Fields["empty"].Items != nil {
		t.Error("a list's items are what was in it, and nothing when it was empty")
	}
}

func TestMergingKeepsWhatEitherAnswerSaw(t *testing.T) {
	t.Parallel()

	a := shaped(t, "m", `{"name": null, "level": 1, "only_a": "x"}`)
	b := shaped(t, "m", `{"name": "kitchen", "level": 1.5, "only_b": true}`)

	for _, merged := range []*Shape{Merge(a, b), Merge(b, a)} {
		if name := merged.Fields["name"]; name.Kind() != String || !name.Null {
			t.Errorf("a field null once and text once is %+v, want text that may be null", name)
		}
		if merged.Fields["level"].Kind() != Number {
			t.Errorf("a whole number once and a fraction once is %+v, want a number", merged.Fields["level"])
		}
		if !reflect.DeepEqual(merged.Optional, []string{"only_a", "only_b"}) {
			t.Errorf("the fields one answer came without are %v", merged.Optional)
		}
	}

	if mixed := Merge(shaped(t, "m", `"text"`), shaped(t, "m", `{"a": 1}`)); mixed.Kind() != "" {
		t.Errorf("a place seen as text and as a record has the one kind %q, want none", mixed.Kind())
	}
	if Merge(nil, a) != a || Merge(a, nil) != a {
		t.Error("merging with nothing seen is the shape that was")
	}
}

func TestARecordKeptByKeyIsNotARecordOfFields(t *testing.T) {
	t.Parallel()

	for name, answer := range map[string]string{
		"an entity id": `{"light.kitchen": {"on": true}, "light.hall": {"on": false}}`,
		"a 32 hex id":  `{"73fcc272ef3fdda6e5e6dbd6e9e3602b": {"on": true}}`,
		"a capital":    `{"01M9C44GSAPQY3WZEH2T25T88P": {"on": true}}`,
	} {
		s := shaped(t, "m", answer)
		if s.Keyed == nil || s.Fields != nil || s.Keyed.Fields["on"].Kind() != Boolean {
			t.Errorf("%s: %+v, want a record kept by key", name, s)
		}
	}

	// a place named as kept by key is, whatever its keys look like, and even with nothing in it
	if s := shaped(t, "get_states", `[{"attributes": {"friendly_name": "x", "brightness": 3}}, {"attributes": {}}]`); s.Items.Fields["attributes"].Keyed == nil || s.Items.Fields["attributes"].Keyed.Kind() != "" {
		t.Errorf("an entity's attributes are seen as %+v", s.Items.Fields["attributes"])
	}

	// a place named as a record of fields is one, though a name has a dot in it
	if s := shaped(t, "backup/info", `{"backups": [{"extra_metadata": {"instance_id": "x", "supervisor.backup_request_date": "2026-12-11T18:47:08+00:00"}}]}`); s.Fields["backups"].Items.Fields["extra_metadata"].Fields["supervisor.backup_request_date"].Kind() != Date {
		t.Errorf("what the Supervisor adds to a backup is seen as %+v", s.Fields["backups"].Items.Fields["extra_metadata"])
	}

	// seen once by field and once by key, a record is kept by key, with every value's shape
	merged := Merge(shaped(t, "m", `{"a": "x"}`), shaped(t, "m", `{"light.kitchen": "y"}`))
	if merged.Keyed == nil || merged.Keyed.Kind() != String || merged.Fields != nil {
		t.Errorf("a record seen both ways is %+v", merged)
	}
}

func TestShapesAreSavedAndReadBackTheSame(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "answers.json")

	if empty, err := Load(path); err != nil || len(empty) != 0 {
		t.Fatalf("no file yet is %v, %v", empty, err)
	}

	f := File{"some.list": shaped(t, "some.list", `[{"id": "a", "labels": []}]`)}
	if err := f.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}

	before, _ := json.Marshal(f)
	after, _ := json.Marshal(back)
	if !bytes.Equal(before, after) {
		t.Errorf("saved %s and read back %s", before, after)
	}

	if _, err := Of("m", []byte("{not json")); err == nil {
		t.Error("an answer that is not JSON has a shape")
	}
}

func TestAFieldOnlyEverEmptyBorrowsItsKindFromTheSameFieldElsewhere(t *testing.T) {
	t.Parallel()

	f := File{
		"one.list": shaped(t, "one.list", `[{"area_id": "kitchen", "labels": ["a"], "size": 1, "odd": "text"}]`),
		"one.get":  shaped(t, "one.get", `{"area_id": null, "labels": [], "size": null, "odd": null, "never": null}`),
		"two.get":  shaped(t, "two.get", `{"odd": 3}`),
	}
	got := f.Borrowed()["one.get"]

	if got.Fields["area_id"].Kind() != String || !got.Fields["area_id"].Null {
		t.Errorf("a field only ever null is %+v, want the text it is elsewhere and still null at times", got.Fields["area_id"])
	}
	if got.Fields["labels"].Items.Kind() != String {
		t.Errorf("a list only ever empty holds %+v, want the text it holds elsewhere", got.Fields["labels"].Items)
	}
	if got.Fields["size"].Kind() != Integer {
		t.Errorf("size is %+v, want the whole number it is elsewhere", got.Fields["size"])
	}
	// seen as text in one place and a number in another, so no one kind to borrow; and never seen as anything
	if got.Fields["odd"].Kind() != "" || got.Fields["never"].Kind() != "" {
		t.Errorf("odd = %+v and never = %+v, want both left as whatever they hold", got.Fields["odd"], got.Fields["never"])
	}

	if f["one.get"].Fields["area_id"].Kind() != "" {
		t.Error("the shapes kept were changed, where only the copy borrows")
	}
}

// A place that holds whatever it is given borrows nothing, though a field of its name elsewhere is always one kind: the value the frontend
// keeps is no more a yes or no than the value of a switch's setting is.
func TestAPlaceThatHoldsWhateverBorrowsNothing(t *testing.T) {
	t.Parallel()

	f := File{
		"frontend/get_system_data": shaped(t, "frontend/get_system_data", `{"value": null}`),
		"switch/setting":           shaped(t, "switch/setting", `{"value": true}`),
	}
	got := f.Borrowed()["frontend/get_system_data"].Fields["value"]
	if !got.Any || got.Kind() != "" {
		t.Errorf("the frontend's value is %+v, want whatever it is given", got)
	}

	// seen as text before it was known to hold whatever, and as a record after: whatever
	merged := Merge(&Shape{Kinds: []string{String}}, shaped(t, "manifest/list", `[{"zeroconf": [{"type": "_http._tcp.local."}]}]`).Items.Fields["zeroconf"].Items)
	if !merged.Any || merged.Kind() != "" || merged.Fields != nil {
		t.Errorf("a way to find devices is %+v, want whatever it is given", merged)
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
	if s.Fields["name"].Kind() != String {
		t.Error("a field beside them is still the kind it was seen as")
	}
}

func TestWhatTheSupervisorAnswersIsNoKindWhateverWasAsked(t *testing.T) {
	t.Parallel()

	if s := shaped(t, "supervisor/api", `{"name": "Tools Suite App", "state": "started"}`); !s.Any || s.Fields != nil {
		t.Errorf("an answer of the Supervisor = %+v, want it holding anything", s)
	}
	if s := shaped(t, "supervisor/ingress/session", `{"session": "abc"}`); s.Any || s.Fields["session"].Kind() != String {
		t.Errorf("an answer of a command beside it = %+v, want its fields noted", s)
	}
}

func TestATextThatIsADateEveryTimeIsADateAndOnceNotIsText(t *testing.T) {
	t.Parallel()

	always := Merge(shaped(t, "some.get", `{"at": "2026-12-08T03:07:38.448123+00:00"}`), shaped(t, "some.get", `{"at": "2026-12-08T03:07:38Z"}`))
	if got := always.Fields["at"].Kind(); got != Date {
		t.Errorf("a date with and without a fraction is seen as %q, want a date", got)
	}

	once := Merge(always, shaped(t, "some.get", `{"at": "unknown"}`))
	if got := once.Fields["at"].Kind(); got != String {
		t.Errorf("a date that was once another text is seen as %q, want text", got)
	}

	// no zone, so no moment in time: text
	if got := shaped(t, "some.get", `{"at": "2026-12-08T03:07:38"}`).Fields["at"].Kind(); got != String {
		t.Errorf("a date with no zone is seen as %q, want text", got)
	}
}

func TestTheWebAPIsAnswersKeepTheirListsByNameToo(t *testing.T) {
	t.Parallel()

	services := shaped(t, "GET /api/services", `[{"domain": "light", "services": {"turn_on": {"name": "Turn on", "fields": {"brightness": {"selector": {"number": {"min": 0}}}}, "target": {"entity": [{}]}}}}]`)
	turnOn := services.Items.Fields["services"].Keyed
	if turnOn == nil || turnOn.Fields["name"].Kind() != String || turnOn.Fields["fields"].Keyed == nil || turnOn.Fields["fields"].Keyed.Keyed == nil {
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
	if got := shaped(t, "GET /api/diagnostics/{d_type}/{d_id}", `{"data": {"anything": 1}, "home_assistant": {"version": "1"}}`); got.Fields["data"].Kind() != "" || got.Fields["home_assistant"].Fields["version"].Kind() != String {
		t.Errorf("diagnostics = %+v, want the integration's own part as anything and the rest as seen", got)
	}
}

// A record answered at several places is one shape at all of them, under one name: a field empty in one answer and set in another may be
// empty in both, and a list only ever seen empty holds the record all the same.
func TestARecordSeveralPlacesAnswerIsOneShapeAtEachOfThem(t *testing.T) {
	t.Parallel()

	f := File{
		"thing/create":  shaped(t, "thing/create", `{"id": "a", "icon": null}`),
		"thing/update":  shaped(t, "thing/update", `{"id": "a", "icon": "mdi:x", "floor": "up"}`),
		"thing/list":    shaped(t, "thing/list", `[]`),
		"thing/wrapped": shaped(t, "thing/wrapped", `{"found": null}`),
		"thing/by_key":  shaped(t, "thing/by_key", `{"count": 1}`),
		// a web address has a space and braces of its own
		"GET /api/things/{thing_id}": shaped(t, "GET /api/things/{thing_id}", `{"id": "b", "icon": null}`),
	}
	places := []string{"thing/create", "thing/update", "thing/list []", "thing/wrapped .found", "thing/by_key .things{}", "GET /api/things/{thing_id}"}
	if err := f.Joined(map[string][]string{"Thing": places}); err != nil {
		t.Fatal(err)
	}

	for _, place := range places {
		s := f.at(place)
		if s == nil || s.Record != "Thing" || s.Kind() != Object {
			t.Fatalf("%s is not the record: %+v", place, s)
		}
		if icon := s.Fields["icon"]; icon == nil || icon.Kind() != String || !icon.Null {
			t.Errorf("%s: icon is %+v, want text that may be null", place, icon)
		}
		if !reflect.DeepEqual(s.Optional, []string{"floor"}) {
			t.Errorf("%s: optional fields are %v, want floor alone", place, s.Optional)
		}
	}

	// whether the place itself may be empty is the place's own, and what else an answer holds is kept
	if !f.at("thing/wrapped .found").Null || f.at("thing/create").Null {
		t.Error("a place's own emptiness was not kept apart")
	}
	if f["thing/list"].Kind() != Array || f["thing/by_key"].Fields["count"].Kind() != Integer {
		t.Errorf("what holds the record changed: %+v, %+v", f["thing/list"], f["thing/by_key"])
	}

	// the name is for the document and is not kept in the file
	if data, err := json.Marshal(f["thing/create"]); err != nil || bytes.Contains(data, []byte("Thing")) {
		t.Errorf("the record's name is kept in the file: %s, %v", data, err)
	}
}

func TestARecordIsNotJoinedByHalves(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		f      File
		places []string
	}{
		"a place never answered":         {File{"thing/create": shaped(t, "thing/create", `{"id": "a"}`)}, []string{"thing/create", "thing/update"}},
		"a place that is no place":       {File{"thing/create": shaped(t, "thing/create", `{"id": "a"}`)}, []string{"thing/create", "thing/create [x]"}},
		"nothing answered a record":      {File{"thing/list": shaped(t, "thing/list", `[]`), "thing/other": shaped(t, "thing/other", `[]`)}, []string{"thing/list []", "thing/other []"}},
		"what was answered is no record": {File{"thing/create": shaped(t, "thing/create", `"text"`), "thing/update": shaped(t, "thing/update", `"text"`)}, []string{"thing/create", "thing/update"}},
	} {
		if err := c.f.Joined(map[string][]string{"Thing": c.places}); err == nil {
			t.Errorf("%s: joined without an error", name)
		}
	}
}
