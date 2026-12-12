package main

// collections.go finds the commands Home Assistant makes several at a time for a list of things it keeps: the helpers, people, zones, tags and
// dashboards. They are declared by naming the list (input_boolean) and what one of its items takes, not command by command.

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/katbyte/pandorest/python"
)

// collectionCall matches where a file sets one of those lists up: SomethingCollectionWebsocket( with the list's name and fields.
var collectionCall = regexp.MustCompile(`\w*CollectionWeb[Ss]ocket\(`)

// collectionHelper is the file that says what commands a list gets, which sets none up itself.
const collectionHelper = "homeassistant/helpers/collection.py"

// extra is a command a kind of list has beyond the five every list has.
type extra struct {
	name   string // after the list's name, "" for the list's name on its own
	admin  bool
	item   bool // it takes the id of one item
	needed bool // and must be given it
}

// collectionExtras are the commands each kind of list adds to the five, by the class that adds them. A class that sets up commands of its
// own and is not here stops the scan, so that none is left out.
var collectionExtras = map[string][]extra{
	"PipelineStorageCollectionWebsocket": {{name: "get", item: true}, {name: "set_preferred", admin: true, item: true, needed: true}},
	// the list under its own name, kept from before the lists had /list
	"ResourceStorageCollectionWebsocket": {{}},
}

// collections finds the lists a file sets up and adds each one's commands.
func (s *scan) collections(m *module, src string) {
	lines, err := python.Tokenize(src)
	if err != nil {
		s.problems = append(s.problems, fmt.Sprintf("%s: %v", m.path, err))

		return
	}

	for _, l := range lines {
		for i, word := range l.Tokens {
			if word.Kind != python.TokenName || !strings.HasSuffix(strings.ToLower(word.Text), "collectionwebsocket") || i+1 >= len(l.Tokens) || l.Tokens[i+1].Text != "(" {
				continue
			}
			// class SomethingCollectionWebsocket(Base): is the kind of list, not one set up
			if l.Tokens[0].Text == "class" {
				s.knownKind(m, l, word.Text)

				continue
			}

			call, err := python.ParseTokens(l.Tokens[i:i+1+python.Closing(l.Tokens[i+1:])+1], l.Number)
			if err != nil {
				s.problems = append(s.problems, fmt.Sprintf("%s:%d: %v", m.path, l.Number, err))

				continue
			}
			if err := s.collection(m, word.Text, call, l.Number); err != nil {
				s.problems = append(s.problems, fmt.Sprintf("%s:%d: %v", m.path, l.Number, err))
			}
		}
	}
}

// knownKind stops the scan at a kind of list that sets up commands of its own which collectionExtras does not list.
func (s *scan) knownKind(m *module, l python.Line, name string) {
	class := m.classes[name]
	if class == nil {
		return
	}

	for _, st := range class.Body {
		if _, known := collectionExtras[name]; st.Kind == python.StmtDef && st.Name == "async_setup" && !known {
			s.problems = append(s.problems, fmt.Sprintf("%s:%d: %s sets up commands of its own, which collectionExtras does not list", m.path, l.Number, name))
		}
	}
}

// collection adds the commands of one list: list, create, subscribe, update and delete, and whatever its kind adds. call is the list being
// set up: what it keeps, its name (input_boolean), what one item is called (input_boolean), and what making and changing one takes.
func (s *scan) collection(m *module, kind string, call *python.Expr, line int) error {
	if len(call.Parts) < 5 {
		return fmt.Errorf("%s is given %d values where it takes the list, its name, an item's name and the fields to make and change one", kind, len(call.Parts))
	}

	prefix, ok := s.text(m, call.Parts[1], 0)
	item, ok2 := s.text(m, call.Parts[2], 0)
	if !ok || !ok2 {
		return fmt.Errorf("the name of the list %s sets up is not a text the source gives", kind)
	}
	id := field{Name: item + "_id", Required: true, Schema: &shape{Type: "string"}}

	adminOnly := false
	for _, k := range call.Keywords {
		adminOnly = adminOnly || k.Name == "admin_only" && k.Value.Kind == python.ExprConstant && k.Value.Truthy
	}

	create, err := s.fields(m, call.Parts[3])
	if err != nil {
		return fmt.Errorf("%s/create: %w", prefix, err)
	}
	update, err := s.fields(m, call.Parts[4])
	if err != nil {
		return fmt.Errorf("%s/update: %w", prefix, err)
	}

	source := fmt.Sprintf("%s:%d", m.path, line)
	s.commands = append(s.commands,
		command{Name: prefix + "/list", Source: source, Admin: adminOnly},
		command{Name: prefix + "/create", Source: source, Admin: true, Fields: create},
		command{Name: prefix + "/subscribe", Source: source, Admin: adminOnly},
		command{Name: prefix + "/update", Source: source, Admin: true, Fields: append(update, id)},
		command{Name: prefix + "/delete", Source: source, Admin: true, Fields: []field{id}},
	)

	for _, more := range collectionExtras[kind] {
		c := command{Name: strings.TrimSuffix(prefix+"/"+more.name, "/"), Source: source, Admin: more.admin}
		if more.item {
			c.Fields = []field{{Name: id.Name, Required: more.needed, Schema: id.Schema}}
		}
		s.commands = append(s.commands, c)
	}

	return nil
}

// fields are the named fields a record written in the source takes.
func (s *scan) fields(m *module, e *python.Expr) ([]field, error) {
	entries, err := s.entries(m, e, 0)
	if err != nil {
		return nil, err
	}

	var out []field
	for _, e := range entries {
		if e.name != "" {
			out = append(out, field{Name: e.name, Required: e.required, Schema: s.shape(e.in, e.value, 0)})
		}
	}

	return out, nil
}
