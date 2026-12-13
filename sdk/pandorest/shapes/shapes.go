// Package shapes works out what an answer looks like from answers a real Home Assistant gave, because its source says what a command takes
// and never what it answers. The live suites note the shape of every answer they hear, and the list of commands is written with them.
//
// Only the shape is kept, never what was answered: which fields a record has, what kind of value each holds, and whether it was ever null or
// left out. Shapes from many answers merge into one, in any order, so the file they are kept in only changes when an answer does.
package shapes

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The kinds of value a shape holds.
const (
	Boolean = "boolean"
	Integer = "integer"
	Number  = "number"
	String  = "string"
	Array   = "array"
	Object  = "object"
	// Date is a text that was a date and a time with its zone every time it was seen, which the client then holds as a time. Seen once as
	// any other text, the place is text.
	Date = "date"
	// NotJSON is an answer that is no JSON at all: a picture, a log, a download. Only a whole answer of the web API is one.
	NotJSON = "file"
)

// keyedAfter is how many names a record has before it is taken for a list kept by name: no record Home Assistant answers with has this
// many fields.
const keyedAfter = 40

// keyedPlaces are the places in an answer that are kept by key whatever the keys look like, where a key reads like a field's name: the
// services of a domain, the panels, an entity's attributes. A place is a method and the way down from its answer: .name into a field, []
// into a list's items, {} into the values kept by key.
var keyedPlaces = map[string]bool{
	"application_credentials/config.integrations":                true,
	"automation/config.config":                                   true,
	"blueprint/list{}.metadata.input":                            true,
	"blueprint/import.blueprint.metadata.input":                  true,
	"frontend/get_icons.resources":                               true,
	"frontend/get_icons.resources{}":                             true,
	"frontend/get_icons.resources{}{}.state_attributes":          true,
	"frontend/get_translations.resources":                        true,
	"integration/descriptions.core.helper":                       true,
	"integration/descriptions.core.integration":                  true,
	"integration/descriptions.core.integration{}.integrations":   true,
	"integration/descriptions.custom.helper":                     true,
	"integration/descriptions.custom.integration":                true,
	"script/config.config":                                       true,
	"trace/get.config":                                           true,
	"backup/info.agent_errors":                                   true,
	"config_entries/get[].error_reason_translation_placeholders": true,
	"get_panels":                true,
	"get_panels{}.config":       true,
	"get_services":              true,
	"get_services{}":            true,
	"get_services{}{}.fields":   true,
	"get_services{}{}.fields{}": true,
	"get_services{}{}.target":   true,
	"get_services{}{}.response": true,
	// text to put in a service's description, by the name the description uses for it
	"get_services{}{}.description_placeholders":             true,
	"get_states[].attributes":                               true,
	"frontend/get_themes.themes":                            true,
	"repairs/list_issues.issues[].translation_placeholders": true,

	// the web API's, by verb and address
	"GET /api/services[].services":                                                 true,
	"GET /api/services[].services{}.fields":                                        true,
	"GET /api/services[].services{}.fields{}":                                      true,
	"GET /api/services[].services{}.target":                                        true,
	"GET /api/services[].services{}.response":                                      true,
	"GET /api/config/config_entries/entry[].error_reason_translation_placeholders": true,
}

// keyedEnds are the places kept by key wherever they sit in the answers of a group of commands, by the group's name and how the place ends.
// An entity's capabilities, categories and options are each integration's own, and the options are kept by integration.
var keyedEnds = map[string][]string{
	"config/entity_registry/": {".capabilities", ".categories", ".options", ".options{}"},
	// the kinds of part an integration takes are its own, and so are the names a flow fills into its title: a device's name, model, serial
	"config_entries/": {".supported_subentry_types", ".context.title_placeholders"},
	// what an integration matches over SSDP, and the features it lets people try early, are named by the integration
	"manifest/": {".ssdp[]", ".preview_features"},
	// a state's attributes as the history keeps them, under a
	"history/": {".a"},

	// the web API's: a state's attributes wherever a state is answered, and what a flow's question is made of
	"GET /api/states":                  {".attributes"},
	"POST /api/states":                 {".attributes"},
	"POST /api/services/":              {".attributes"},
	"GET /api/history/":                {".attributes"},
	"GET /api/logbook":                 {".attributes"},
	"GET /api/config/config_entries/":  {".description_placeholders", ".selector", ".errors", ".supported_subentry_types"},
	"POST /api/config/config_entries/": {".description_placeholders", ".selector", ".errors", ".supported_subentry_types"},
	"GET /api/repairs/":                {".description_placeholders", ".selector", ".errors"},
	"POST /api/repairs/":               {".description_placeholders", ".selector", ".errors"},
	"POST /auth/login_flow":            {".description_placeholders", ".selector", ".errors"},
	"GET /api/diagnostics/":            {".setup_times", ".custom_components"},
}

// fieldEnds are the places that are records of fields wherever they sit in the answers of a group of commands, though a name reads like a key:
// the Supervisor names what it adds to a backup with a dot.
var fieldEnds = map[string][]string{
	"backup/": {".extra_metadata"},
}

// whateverEnds are the places that hold whatever an integration put there, so no kind is noted for them however alike the ones seen were: what
// one light can do says nothing of what a thermostat can.
var whateverEnds = map[string][]string{
	"config/entity_registry/": {".capabilities{}", ".options{}{}"},
	// what a panel is set up with is its own, and the frontend keeps whatever it likes for everyone and for each person
	"get_panels": {".config{}"},
	// what one step of a run did and the variables it set are that step's own: a call's settings, a condition's verdict, a light's state
	"trace/get": {".trace{}[].result", ".trace{}[].changed_variables", ".trace{}[].variables"},
	// what a blueprint's input starts as is whatever its selector picks: a number of seconds, a text, a list of entities; and the selector is
	// one of dozens of kinds, each with settings of its own
	"blueprint/": {".input{}.default", ".input{}.selector"},
	// what an action answers is its own: a script's response variable, a weather forecast, a calendar's events
	"call_service": {".response"},
	// an attribute is whatever the integration set it to: a light's brightness, a list of effects, a colour
	"history/": {".a{}"},
	// what a schedule's state carries while one of its times is on is whatever its owner gave it: a mode, a temperature, a flag
	"schedule/": {".data"},
	// what a repair puts in its text is usually text, but the statistics repair puts a number
	"repairs/list_issues":      {".issues[].translation_placeholders{}"},
	"frontend/get_system_data": {".value"},
	"frontend/get_user_data":   {".value"},
	// a way to find an integration's devices on the network is a name, or a record of what to match, and a LoRaWAN network's id is a number or
	// text; typed once pandorest types a choice between text and something else
	"manifest/": {".zeroconf[]", ".lorawan[][]"},
	// what the Supervisor answers is whatever it was asked for: an app's details, the host's disks, nothing at all
	"supervisor/api": {""},

	// the web API's: what an integration says of itself for a bug report, and what each kind of question takes
	"GET /api/diagnostics/": {".data"},
	// a saved automation, script or scene is whatever its owner wrote, read whole so that it can be written back with nothing lost
	"GET /api/config/automation/config/": {"{config_key}"},
	"GET /api/config/script/config/":     {"{config_key}"},
	"GET /api/config/scene/config/":      {"{config_key}"},
	// what a setup asks is its integration's own: choices of numbers or of texts, a section of more questions, a menu named by a list or by
	// labels; and the options one was set up with are whatever it keeps
	"GET /api/config/config_entries/":  {".selector{}", ".data_schema[].options", ".data_schema[].schema", ".menu_options", ".options"},
	"POST /api/config/config_entries/": {".selector{}", ".data_schema[].options", ".data_schema[].schema", ".menu_options", ".options"},
	"GET /api/repairs/":                {".selector{}"},
	"POST /api/repairs/":               {".selector{}"},
	"POST /auth/login_flow":            {".selector{}"},
}

// endsIn reports whether a place is in one of the groups of commands named and ends one of the ways named for it.
func endsIn(ends map[string][]string, place string) bool {
	for group, ends := range ends {
		if !strings.HasPrefix(place, group) {
			continue
		}
		for _, end := range ends {
			if strings.HasSuffix(place, end) {
				return true
			}
		}
	}

	return false
}

// keptByKey reports whether a place is kept by key whatever its keys look like.
func keptByKey(place string) bool {
	return keyedPlaces[place] || endsIn(keyedEnds, place)
}

// Shape is what was seen at one place in an answer.
type Shape struct {
	// Kinds is every kind of value seen there, sorted. None is a place only ever null or empty; more than one is a place that holds whatever
	// it is given, except integer beside number, which is number.
	Kinds []string `json:"kinds,omitempty"`
	// Null is whether it was ever null.
	Null bool `json:"null,omitempty"`
	// Items is what a list holds, from every item seen.
	Items *Shape `json:"items,omitempty"`
	// Fields is what a record holds, by name, and Optional the fields some record came without.
	Fields   map[string]*Shape `json:"fields,omitempty"`
	Optional []string          `json:"optional,omitempty"`
	// Keyed is what a record holds when its names are not fields but keys, such as one entry per device: the shape of every value.
	Keyed *Shape `json:"keyed,omitempty"`
	// Any is a place that holds whatever it is given: no kind is noted for it, and none is borrowed from a field of its name elsewhere.
	Any bool `json:"any,omitempty"`
	// Record is the name of the record this is, for one that several places answer (see Joined). It is not kept in the file.
	Record string `json:"-"`
}

// Kind is the one kind of value the shape holds, or "" when it holds none or several.
func (s *Shape) Kind() string {
	if s == nil || len(s.Kinds) != 1 {
		return ""
	}

	return s.Kinds[0]
}

// notField matches a name no field has: one with a capital, a dot, a space or a colon in it, or a 32-character id.
var notField = regexp.MustCompile(`[A-Z. :/-]|^\d|^[0-9a-f]{32}$`)

// Of is the shape of one answer to a method as Home Assistant sent it.
func Of(method string, answer []byte) (*Shape, error) {
	d := json.NewDecoder(bytes.NewReader(answer))
	d.UseNumber()

	var v any
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("reading an answer: %w", err)
	}

	return shapeAt(method, v), nil
}

// shapeAt is the shape of the value at one place in an answer.
func shapeAt(place string, v any) *Shape {
	if endsIn(whateverEnds, place) {
		return &Shape{Any: true, Null: v == nil}
	}

	switch v := v.(type) {
	case nil:
		return &Shape{Null: true}
	case bool:
		return &Shape{Kinds: []string{Boolean}}
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			return &Shape{Kinds: []string{Number}}
		}

		return &Shape{Kinds: []string{Integer}}
	case string:
		if _, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return &Shape{Kinds: []string{Date}}
		}

		return &Shape{Kinds: []string{String}}
	case []any:
		s := &Shape{Kinds: []string{Array}}
		for _, item := range v {
			s.Items = Merge(s.Items, shapeAt(place+"[]", item))
		}

		return s
	case map[string]any:
		s := &Shape{Kinds: []string{Object}}
		if keptByKey(place) || (keyed(v) && !endsIn(fieldEnds, place)) {
			// a record with nothing in it is still one kept by key, of values not seen yet
			s.Keyed = &Shape{}
			for _, value := range v {
				s.Keyed = Merge(s.Keyed, shapeAt(place+"{}", value))
			}

			return s
		}

		s.Fields = map[string]*Shape{}
		for name, value := range v {
			s.Fields[name] = shapeAt(place+"."+name, value)
		}

		return s
	default:
		return &Shape{}
	}
}

// keyed reports whether a record's names are keys and not fields: any of them is a name no field has, or there are a great many of them.
func keyed(record map[string]any) bool {
	if len(record) > keyedAfter {
		return true
	}

	for name := range record {
		if notField.MatchString(name) {
			return true
		}
	}

	return false
}

// Merge is the one shape two were both seen as. Either may be nil, for nothing seen yet.
func Merge(a, b *Shape) *Shape {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}

	// a place that holds whatever it is given still does after a sighting of one kind, noted before it was known to
	if a.Any || b.Any {
		return &Shape{Any: true, Null: a.Null || b.Null}
	}

	out := &Shape{Kinds: kinds(a.Kinds, b.Kinds), Null: a.Null || b.Null, Items: Merge(a.Items, b.Items)}

	// a record seen once by name and once by key is kept by key: its names were never fields
	if a.Keyed != nil || b.Keyed != nil {
		out.Keyed = Merge(Merge(a.Keyed, b.Keyed), Merge(folded(a), folded(b)))

		return out
	}

	if a.Fields == nil && b.Fields == nil {
		return out
	}

	out.Fields = map[string]*Shape{}
	optional := map[string]bool{}
	for _, name := range append(slices.Clone(a.Optional), b.Optional...) {
		optional[name] = true
	}

	for name := range a.Fields {
		out.Fields[name] = Merge(a.Fields[name], b.Fields[name])
	}
	for name := range b.Fields {
		out.Fields[name] = Merge(a.Fields[name], b.Fields[name])
	}

	// a field one of two records came without is optional; a record not seen at all yet says nothing of it
	if a.Fields != nil && b.Fields != nil {
		for name := range out.Fields {
			if a.Fields[name] == nil || b.Fields[name] == nil {
				optional[name] = true
			}
		}
	}
	out.Optional = slices.Sorted(maps.Keys(optional))

	return out
}

// folded is the one shape of every field of a record, for a record that turns out to be kept by key.
func folded(s *Shape) *Shape {
	var out *Shape
	for _, name := range slices.Sorted(maps.Keys(s.Fields)) {
		out = Merge(out, s.Fields[name])
	}

	return out
}

// kinds is two sets of kinds as one, sorted, with integer dropped beside number and date beside any other text.
func kinds(a, b []string) []string {
	set := map[string]bool{}
	for _, kind := range append(slices.Clone(a), b...) {
		set[kind] = true
	}
	if set[Number] {
		delete(set, Integer)
	}
	if set[String] {
		delete(set, Date)
	}

	return slices.Sorted(maps.Keys(set))
}

// File is the shapes seen so far, by the method that was answered.
type File map[string]*Shape

// Borrowed is the shapes with each field that was only ever null, and each list that was only ever empty, given the kind the field of the same
// name has everywhere else it was seen: an entity's area_id is text wherever one has an area, so it is text where none had. Only a plain value or
// a list of them is borrowed, and only when every sighting agrees. The shapes kept in the file are not changed.
func (f File) Borrowed() File {
	// what each field name was seen as: "" for no sighting yet, a kind, a kind of list ("[]string"), or "?" for more than one
	seen := map[string]string{}
	var note func(s *Shape)
	note = func(s *Shape) {
		for name, field := range s.Fields {
			if kind := plainKind(field); kind != "" {
				if was, ok := seen[name]; ok && was != kind {
					kind = "?"
				}
				seen[name] = kind
			}
			note(field)
		}
		for _, inner := range []*Shape{s.Items, s.Keyed} {
			if inner != nil {
				note(inner)
			}
		}
	}
	for _, s := range f {
		note(s)
	}

	var fill func(s *Shape) *Shape
	fill = func(s *Shape) *Shape {
		if s == nil {
			return nil
		}

		out := &Shape{Kinds: s.Kinds, Null: s.Null, Optional: s.Optional, Items: fill(s.Items), Keyed: fill(s.Keyed), Any: s.Any, Record: s.Record}
		if s.Fields == nil {
			return out
		}

		out.Fields = map[string]*Shape{}
		for name, field := range s.Fields {
			field = fill(field)
			kind, list := strings.CutPrefix(seen[name], "[]")

			switch {
			case kind == "" || kind == "?" || field.Any:
			case !list && len(field.Kinds) == 0:
				field.Kinds = []string{kind}
			case list && field.Kind() == Array && (field.Items == nil || len(field.Items.Kinds) == 0):
				field.Items = &Shape{Kinds: []string{kind}}
			}
			out.Fields[name] = field
		}

		return out
	}

	out := File{}
	for method, s := range f {
		out[method] = fill(s)
	}

	return out
}

// plainKind is the kind of a plain value, or of a list of plain values as "[]kind", and "" for anything else or nothing seen.
func plainKind(s *Shape) string {
	switch kind := s.Kind(); kind {
	case Boolean, Integer, Number, String, Date:
		return kind
	case Array:
		if s.Items != nil {
			if inner := s.Items.Kind(); inner == Boolean || inner == Integer || inner == Number || inner == String || inner == Date {
				return "[]" + inner
			}
		}
	}

	return ""
}

// Load reads the shapes kept in a file, none when there is no file yet.
func Load(path string) (File, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the file of answers, named by whoever runs the generator or the suites
	if os.IsNotExist(err) {
		return File{}, nil
	}
	if err != nil {
		return nil, err
	}

	f := File{}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	return f, nil
}

// Save writes the shapes to a file, the same bytes for the same shapes.
func (f File) Save(path string) error {
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(path, append(data, '\n'), 0o644) //nolint:gosec // G306: a file checked into the repository, read by anyone
}

// placeParts splits what follows a method's name in a place into its steps: "[]" into a list, "{}" into a record kept by key, ".name" into a field.
var placeParts = regexp.MustCompile(`\[\]|\{\}|\.[a-z_0-9]+`)

// placed is a place as the method answered and the steps into its answer, which follow it after a space: "config/area_registry/list []" is
// an item of the list, "config_entries/get_single .config_entry" the field, and "GET /api/states" the whole answer.
func placed(place string) (method string, steps []string) {
	before, after, found := strings.CutLast(place, " ")
	if !found {
		return place, nil
	}

	steps = placeParts.FindAllString(after, -1)
	if len(steps) == 0 || strings.Join(steps, "") != after {
		return place, nil
	}

	return before, steps
}

// child is the shape one step into another, and nil when nothing was seen there.
func child(in *Shape, step string) *Shape {
	switch {
	case in == nil:
		return nil
	case step == "[]":
		return in.Items
	case step == "{}":
		return in.Keyed
	default:
		return in.Fields[step[1:]]
	}
}

// adopt puts a shape one step into another, which becomes a list or a record if it was seen as nothing yet.
func adopt(in *Shape, step string, s *Shape) {
	switch step {
	case "[]":
		in.Kinds, in.Items = kinds(in.Kinds, []string{Array}), s
	case "{}":
		in.Kinds, in.Keyed = kinds(in.Kinds, []string{Object}), s
	default:
		if in.Fields == nil {
			in.Fields = map[string]*Shape{}
		}
		in.Kinds, in.Fields[step[1:]] = kinds(in.Kinds, []string{Object}), s
	}
}

// at is the shape at a place, nil when nothing was seen there.
func (f File) at(place string) *Shape {
	method, steps := placed(place)

	s := f[method]
	for _, step := range steps {
		s = child(s, step)
	}

	return s
}

// put sets the shape at a place, making the steps to it that were not seen yet: a list only ever seen empty still holds the record the other
// places answer.
func (f File) put(place string, s *Shape) {
	method, steps := placed(place)
	if len(steps) == 0 {
		f[method] = s

		return
	}

	in := f[method]
	for _, step := range steps[:len(steps)-1] {
		next := child(in, step)
		if next == nil {
			next = &Shape{}
			adopt(in, step, next)
		}
		in = next
	}
	adopt(in, steps[len(steps)-1], s)
}

// Joined gives every record that several places answer, at each of them, the one shape all of them were seen as, under the record's name: an
// area is the same record made, listed or changed, so a field seen empty in one answer and set in another may be empty in all three. Each
// record is its places, as placed reads them. A place whose method was never answered is an error, so that a record is not half joined. The file's shapes are changed.
func (f File) Joined(records map[string][]string) error {
	for _, name := range slices.Sorted(maps.Keys(records)) {
		var one *Shape
		for _, place := range records[name] {
			if method, _ := placed(place); f[method] == nil {
				return fmt.Errorf("%s: %s was never answered, so the record cannot be joined: answer it in a live test", name, place)
			}

			if seen := f.at(place); seen != nil {
				one = Merge(one, &Shape{Kinds: seen.Kinds, Fields: seen.Fields, Optional: seen.Optional, Items: seen.Items, Keyed: seen.Keyed, Any: seen.Any})
			}
		}
		if one == nil || one.Kind() != Object || one.Fields == nil {
			return fmt.Errorf("%s: no place answered a record with fields", name)
		}

		for _, place := range records[name] {
			joined := *one
			joined.Record = name
			// whether the place itself may be empty is the place's own
			if seen := f.at(place); seen != nil {
				joined.Null = seen.Null
			}
			f.put(place, &joined)
		}
	}

	return nil
}
