package main

// commands.go finds every command Home Assistant takes over its socket, by reading the source: each is a function marked with
// websocket_command and the fields the command takes. What a command answers is not written there, so it is not read here.

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/katbyte/pandorest/python"
)

// marker is the decorator that makes a function a socket command.
const marker = "websocket_command"

// command is one socket command as the source declares it.
type command struct {
	Name   string  // as it is sent, config/device_registry/list
	Source string  // the file and line it is declared at, under the source's root
	Admin  bool    // only an administrator may send it
	Fields []field // what it takes beside its name, in the order written
}

// field is one named value a command, or a record inside one, takes.
type field struct {
	Name     string
	Required bool
	Schema   *shape
}

// shape is what a value may be, as far as the source says. One with nothing set is a value the source does not describe.
type shape struct {
	Type   string   // string, integer, number, boolean, object, array or null; "" when it is one of several or not known
	Format string   // date-time for a text that is a date and a time
	Enum   []string // the only texts it may be
	Items  *shape   // what a list holds
	Fields []field  // what a record holds by name
	Open   *shape   // what a record holds under any other name, nil when it holds nothing else
	AnyOf  []*shape // the shapes it may be one of
}

// known reports whether the source said anything of the value.
func (s *shape) known() bool {
	return s != nil && (s.Type != "" || len(s.Enum) > 0 || len(s.AnyOf) > 0)
}

// module is one file of the source, as far as commands need it.
type module struct {
	path    string                  // under the source's root
	dotted  string                  // as Python names it, homeassistant.components.zha.websocket_api
	pack    string                  // the package it is in, which a relative import starts from
	values  map[string]*python.Expr // what each name is given at the top of the file
	classes map[string]*python.Stmt // the classes at the top of the file
	imports map[string]imported     // where each imported name comes from
	body    []*python.Stmt
}

// imported is where a name a file imports comes from: a name of another module, or with no name the module itself.
type imported struct {
	module string
	name   string
}

// scan is one reading of a source tree.
type scan struct {
	root     string
	modules  map[string]*module // by dotted name; nil for one that is not in the tree or could not be read
	commands []command
	problems []string
	unread   map[string]int  // validators the scan knows nothing of, with how often each was met
	answered int             // commands whose answer a real Home Assistant was seen to give
	skipped  map[string]bool // the views left out as perSetup says, by class
}

// readCommands reads every socket command under a checkout of Home Assistant. A file it cannot read, or a command it cannot name, is an
// error naming each, never a command left out.
func readCommands(root string) (*scan, error) {
	s := &scan{root: root, modules: map[string]*module{}, unread: map[string]int{}}

	var files []string
	//nolint:gosec // G703: the checkout to read, named by whoever runs the generator
	if err := filepath.WalkDir(filepath.Join(root, "homeassistant"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".py") {
			files = append(files, path)
		}

		return err
	}); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s holds no homeassistant package: it is not a checkout of Home Assistant", root)
	}

	for _, file := range files {
		src, err := os.ReadFile(file) //nolint:gosec // G304: the files of a checkout the caller names
		if err != nil {
			return nil, err
		}

		// only the files that declare commands are read here, and what they import as it is asked for: the rest is most of the tree
		// the marker's own definition is not a command
		declared := strings.Count(string(src), marker+"(") - strings.Count(string(src), "def "+marker+"(")

		rel, err := filepath.Rel(root, file)
		if err != nil {
			return nil, err
		}
		// and the files that set up a list of things, each of which is several commands (collections.go)
		lists := filepath.ToSlash(rel) != collectionHelper && collectionCall.Match(src)
		if declared == 0 && !lists {
			continue
		}

		m := s.load(dottedName(filepath.ToSlash(rel)))
		if m == nil {
			continue
		}
		if declared > 0 {
			s.read(m, declared)
		}
		if lists {
			s.collections(m, string(src))
		}
	}

	slices.SortFunc(s.commands, func(a, b command) int { return cmp.Compare(a.Name, b.Name) })
	for i := 1; i < len(s.commands); i++ {
		if s.commands[i].Name == s.commands[i-1].Name {
			s.problems = append(s.problems, fmt.Sprintf("%s is declared twice: %s and %s", s.commands[i].Name, s.commands[i-1].Source, s.commands[i].Source))
		}
	}
	if len(s.problems) > 0 {
		slices.Sort(s.problems)

		return nil, fmt.Errorf("the source could not be read whole:\n  %s", strings.Join(s.problems, "\n  "))
	}

	return s, nil
}

// dottedName is a file's name as Python has it: homeassistant/components/zha/__init__.py is homeassistant.components.zha.
func dottedName(rel string) string {
	rel = strings.TrimSuffix(strings.TrimSuffix(rel, ".py"), "/__init__")

	return strings.ReplaceAll(rel, "/", ".")
}

// imports finds the lines a file imports names with: from somewhere import a, b as c, on one line or in brackets over several.
var imports = regexp.MustCompile(`(?m)^[ \t]*from[ \t]+([.\w]+)[ \t]+import[ \t]+(\([^)]*\)|[^\n]+)`)

// load reads a module by its dotted name, once. It is nil for one that is not in the tree, as a library's is not.
func (s *scan) load(dotted string) *module {
	if m, ok := s.modules[dotted]; ok {
		return m
	}
	s.modules[dotted] = nil

	rel := strings.ReplaceAll(dotted, ".", "/")
	pack := dotted
	src, err := os.ReadFile(filepath.Join(s.root, rel, "__init__.py")) //nolint:gosec // G304: the files of a checkout the caller names
	if err == nil {
		rel += "/__init__.py"
	} else {
		if src, err = os.ReadFile(filepath.Join(s.root, rel+".py")); err != nil { //nolint:gosec // G304: as above
			return nil
		}
		rel += ".py"
		pack, _, _ = strings.Cut(dotted, ".")
		if before, _, ok := strings.CutLast(dotted, "."); ok {
			pack = before
		}
	}

	body, err := python.Parse(string(src))
	if err != nil {
		s.problems = append(s.problems, fmt.Sprintf("%s: %v", rel, err))

		return nil
	}

	m := &module{path: rel, dotted: dotted, pack: pack, values: map[string]*python.Expr{}, classes: map[string]*python.Stmt{}, imports: map[string]imported{}, body: body}
	for _, st := range body {
		switch {
		case st.Kind == python.StmtClass:
			m.classes[st.Name] = st
		case (st.Kind == python.StmtAssign || st.Kind == python.StmtAnnotated) && st.Name != "" && st.Value != nil:
			m.values[st.Name] = st.Value
		}
	}

	for _, found := range imports.FindAllStringSubmatch(string(src), -1) {
		from := found[1]
		if dots := len(from) - len(strings.TrimLeft(from, ".")); dots > 0 {
			base := strings.Split(pack, ".")
			if dots-1 > len(base) {
				continue
			}
			from = strings.Join(append(base[:len(base)-(dots-1)], strings.Fields(strings.ReplaceAll(from[dots:], ".", " "))...), ".")
		}

		for name := range strings.SplitSeq(strings.Trim(found[2], "()"), ",") {
			// a comment after a name is not part of it
			name, _, _ = strings.Cut(name, "#")
			words := strings.Fields(name)
			switch {
			case len(words) == 1:
				m.imports[words[0]] = imported{module: from, name: words[0]}
			case len(words) == 3 && words[1] == "as":
				m.imports[words[2]] = imported{module: from, name: words[0]}
			}
		}
	}

	s.modules[dotted] = m

	return m
}

// lookup is what a name stands for in a file and the file that gives it its value, following what the file imports.
func (s *scan) lookup(m *module, name string, depth int) (*python.Expr, *module) {
	if depth > depthLimit {
		return nil, nil
	}
	if value, ok := m.values[name]; ok {
		return value, m
	}

	if from, ok := m.imports[name]; ok {
		if target := s.load(from.module); target != nil {
			return s.lookup(target, from.name, depth+1)
		}
		if text, ok := libraries[from.module][from.name]; ok {
			return &python.Expr{Kind: python.ExprText, Text: text}, m
		}
	}

	return nil, nil
}

// class is the class a name stands for in a file, following what the file imports.
func (s *scan) class(m *module, name string, depth int) (*python.Stmt, *module) {
	if depth > depthLimit {
		return nil, nil
	}
	if class, ok := m.classes[name]; ok {
		return class, m
	}

	if from, ok := m.imports[name]; ok {
		if target := s.load(from.module); target != nil {
			return s.class(target, from.name, depth+1)
		}
	}

	return nil, nil
}

// moduleOf is the module an expression names, const or websocket_api.const, or nil when it names something else.
func (s *scan) moduleOf(m *module, e *python.Expr) *module {
	switch e.Kind { //nolint:exhaustive // only a name and a dotted name can be a module
	case python.ExprName:
		from, ok := m.imports[e.Name]
		if !ok {
			return nil
		}
		if _, isValue := s.lookup(m, e.Name, 0); isValue != nil {
			return nil
		}

		return s.load(from.module + "." + from.name)

	case python.ExprAttribute:
		if parent := s.moduleOf(m, e.Of); parent != nil {
			return s.load(parent.dotted + "." + e.Name)
		}
	}

	return nil
}

// read finds the commands a file declares. declared is how often the file writes the marker, which is how many it must find.
func (s *scan) read(m *module, declared int) {
	found := 0
	for todo := slices.Clone(m.body); len(todo) > 0; {
		st := todo[0]
		todo = append(todo[1:], st.Children()...)

		if st.Kind != python.StmtDef {
			continue
		}

		for _, d := range st.Decorators {
			if d.Kind != python.ExprCall || python.NameOf(d.Of) != marker {
				continue
			}
			found++

			c, err := s.command(m, st, d)
			if err != nil {
				s.problems = append(s.problems, fmt.Sprintf("%s:%d: %v", m.path, st.Line, err))

				continue
			}
			s.commands = append(s.commands, c)
		}
	}

	if found != declared {
		s.problems = append(s.problems, fmt.Sprintf("%s: writes %s( %d times and %d commands were found", m.path, marker, declared, found))
	}
}

// command reads one command from the function it is declared on and the marker that declares it.
func (s *scan) command(m *module, def *python.Stmt, mark *python.Expr) (command, error) {
	c := command{Source: fmt.Sprintf("%s:%d", m.path, def.Line)}
	if len(mark.Parts) != 1 {
		return c, fmt.Errorf("%s is given %d values where it takes the command's fields", marker, len(mark.Parts))
	}

	for _, d := range def.Decorators {
		if python.NameOf(d) == "require_admin" {
			c.Admin = true
		}
	}

	entries, err := s.entries(m, mark.Parts[0], 0)
	if err != nil {
		return c, err
	}

	for _, e := range entries {
		switch e.name {
		case "id", "":
			// id is the number a message is answered by, which the connection gives it; a value under any name has no place among a command's
			// own fields, which are the named ones the client sends

		case "type":
			name, ok := s.text(e.in, e.value, 0)
			if !ok {
				return c, errors.New("the command's name is not a text the source gives")
			}
			c.Name = name

		default:
			// a command's field written under a bare name is one its handler reads without asking whether it came: left out, Home Assistant
			// answers "unknown error", so it is needed whatever the schema would let through
			c.Fields = append(c.Fields, field{Name: e.name, Required: e.required || e.bare, Schema: s.shape(e.in, e.value, 0)})
		}
	}
	if c.Name == "" {
		return c, errors.New("the command has no name")
	}

	return c, nil
}

// entry is one named value of a record as the source writes it.
type entry struct {
	name     string
	required bool
	bare     bool // written as "name": value, with no word on whether it is needed
	value    *python.Expr
	in       *module // the file the value is written in, which its names are looked up in
	open     bool    // the name is a kind of name, str, and not one name: the record takes any name
}

// depthLimit is how many names are followed to what they are given before the scan stops, so that two names given each other end.
const depthLimit = 16

// entries are the named values of a record: a dictionary, a name given one, or a schema made of one.
func (s *scan) entries(m *module, e *python.Expr, depth int) ([]entry, error) {
	if depth > depthLimit {
		return nil, errors.New("names that are given each other without end")
	}

	switch e.Kind { //nolint:exhaustive // anything else is not a record
	case python.ExprName:
		value, in := s.lookup(m, e.Name, 0)
		if value == nil {
			return nil, fmt.Errorf("the fields are %s, which nothing the scan can follow gives a value", e.Name)
		}

		return s.entries(in, value, depth+1)

	case python.ExprAttribute:
		// SOMETHING.schema is what the schema SOMETHING was made of
		if e.Name == "schema" {
			return s.entries(m, e.Of, depth+1)
		}
		if from := s.moduleOf(m, e.Of); from != nil {
			return s.entries(from, &python.Expr{Kind: python.ExprName, Name: e.Name}, depth+1)
		}

	case python.ExprCall:
		switch python.NameOf(e.Of) {
		case "Schema":
			if len(e.Parts) > 0 {
				return s.entries(m, e.Parts[0], depth+1)
			}

		case "extend":
			// SOMETHING.extend({...}) adds to what SOMETHING has
			if e.Of.Kind == python.ExprAttribute && len(e.Parts) > 0 {
				base, err := s.entries(m, e.Of.Of, depth+1)
				if err != nil {
					return nil, err
				}
				more, err := s.entries(m, e.Parts[0], depth+1)

				return append(base, more...), err
			}

		case "All":
			// the record and then what narrows it: the first that is a record is the record
			var first error
			for _, part := range e.Parts {
				entries, err := s.entries(m, part, depth+1)
				if err == nil {
					return entries, nil
				}
				first = cmp.Or(first, err)
			}

			return nil, first
		}

	case python.ExprOr:
		// one record | another is the fields of both. A side the scan cannot follow, as one written as a loop is, is counted and left out:
		// the other side's fields are still the record's
		var out []entry
		for _, part := range e.Parts {
			more, err := s.entries(m, part, depth+1)
			if err != nil {
				s.unread["half of a record joined with |: "+cmp.Or(python.NameOf(part), "an expression")]++

				continue
			}
			out = append(out, more...)
		}

		return out, nil

	case python.ExprDict:
		var out []entry
		for _, item := range e.Inside {
			if item.Kind == python.ExprSpread {
				more, err := s.entries(m, item.Of, depth+1)
				if err != nil {
					return nil, err
				}
				out = append(out, more...)

				continue
			}

			one, err := s.entry(m, item.Parts[0], item.Parts[1])
			if err != nil {
				return nil, err
			}
			out = append(out, one)
		}

		return out, nil
	}

	return nil, errors.New("the fields are not written as a dictionary")
}

// entry reads one named value: Required("name"): value, Optional("name"): value, "name": value, or str: value for any name.
func (s *scan) entry(m *module, key, value *python.Expr) (entry, error) {
	out := entry{value: value, in: m}

	name := key
	if key.Kind == python.ExprCall && len(key.Parts) > 0 {
		switch python.NameOf(key.Of) {
		case "Required":
			out.required = true
			name = key.Parts[0]
		case "Optional", "Inclusive", "Exclusive", "Remove":
			name = key.Parts[0]
		}
	}

	// Secret("name") marks a value that is not to be shown, and is the name all the same
	if name.Kind == python.ExprCall && python.NameOf(name.Of) == "Secret" && len(name.Parts) > 0 {
		name = name.Parts[0]
	}

	if text, ok := s.text(m, name, 0); ok {
		out.name, out.bare = text, name == key

		return out, nil
	}
	// str: value, and the like, is a value under any name
	kind := python.NameOf(name)
	if name.Kind == python.ExprCall {
		kind = python.NameOf(name.Of)
	}
	if plain[kind] == "string" {
		out.open = true

		return out, nil
	}

	return out, fmt.Errorf("a field's name is %s, which is not a text the scan can follow: a name from a library goes in libraries.go", cmp.Or(kind, "an expression"))
}

// placeholder finds each {NAME} of a formatted string. A doubled brace is a brace.
var placeholder = regexp.MustCompile(`\{\{|\}\}|\{([^{}]*)\}`)

// text is the text an expression stands for: a string, a name given one, an enum's member, or a formatted string of those.
func (s *scan) text(m *module, e *python.Expr, depth int) (string, bool) {
	if depth > depthLimit {
		return "", false
	}

	switch e.Kind { //nolint:exhaustive // anything else is not a text
	case python.ExprText:
		return e.Text, true

	case python.ExprFormatted:
		ok := true
		text := placeholder.ReplaceAllStringFunc(e.Text, func(found string) string {
			switch found {
			case "{{":
				return "{"
			case "}}":
				return "}"
			}

			inner, err := python.ParseExpr(found[1 : len(found)-1])
			if err != nil {
				ok = false

				return ""
			}

			part, good := s.text(m, inner, depth+1)
			ok = ok && good

			return part
		})

		return text, ok

	case python.ExprName:
		if value, in := s.lookup(m, e.Name, 0); value != nil {
			return s.text(in, value, depth+1)
		}

	case python.ExprAttribute:
		// an enum's member's .value is the text the member is given
		if e.Name == "value" {
			return s.text(m, e.Of, depth+1)
		}
		if from := s.moduleOf(m, e.Of); from != nil {
			return s.text(from, &python.Expr{Kind: python.ExprName, Name: e.Name}, depth+1)
		}

		// Class.MEMBER
		if e.Of.Kind == python.ExprName || e.Of.Kind == python.ExprAttribute {
			if class, in := s.classOf(m, e.Of); class != nil {
				for _, st := range class.Body {
					if st.Kind == python.StmtAssign && st.Name == e.Name && st.Value != nil {
						return s.text(in, st.Value, depth+1)
					}
				}
			}
		}
	}

	return "", false
}

// classOf is the class an expression names, Class or module.Class.
func (s *scan) classOf(m *module, e *python.Expr) (*python.Stmt, *module) {
	if e.Kind == python.ExprName {
		return s.class(m, e.Name, 0)
	}
	if from := s.moduleOf(m, e.Of); from != nil {
		return s.class(from, e.Name, 0)
	}

	return nil, nil
}

// members are the texts an enum's members are given, or nil for a class that is not an enum of texts.
func (s *scan) members(m *module, e *python.Expr) []string {
	class, in := s.classOf(m, e)
	if class == nil || !slices.ContainsFunc(class.Bases, func(b *python.Expr) bool { return strings.HasSuffix(python.NameOf(b), "Enum") }) {
		return nil
	}

	var texts []string
	for _, st := range class.Body {
		if st.Kind != python.StmtAssign || st.Value == nil || strings.HasPrefix(st.Name, "_") {
			continue
		}

		text, ok := s.text(in, st.Value, 0)
		if !ok {
			return nil
		}
		texts = append(texts, text)
	}

	return texts
}

// plain are the validators that say only what kind of value a field is.
var plain = map[string]string{
	"str": "string", "string": "string", "string_with_no_html": "string", "entity_id": "string", "entity_id_or_uuid": "string", "slug": "string", "icon": "string", "url": "string", "template": "string", "matches_regex": "string", "Match": "string", "language": "string", "time_zone": "string", "date": "string", "datetime": "string", "time": "string", "isoformat": "string", "parse_datetime": "string", "color_hex": "string", "domain_key": "string", "is_regex": "string", "path": "string", "FqdnUrl": "string", "Url": "string", "Email": "string", "strict_entity_id": "string", "entity_domain": "string", "url_no_path": "string",
	"int": "integer", "positive_int": "integer", "port": "integer", "byte": "integer", "Port": "integer",
	"float": "number", "positive_float": "number", "small_float": "number", "latitude": "number", "longitude": "number", "Number": "number", "Latitude": "number", "Longitude": "number",
	"bool": "boolean", "boolean": "boolean", "Boolean": "boolean",
	"dict": "object",
	"list": "array", "ensure_list": "array", "ensure_list_csv": "array", "EnsureList": "array",
}

// formats are the validators of a text that is a date and a time, which the client holds as a time and not as text.
var formats = map[string]string{"datetime": "date-time", "parse_datetime": "date-time"}

// lists are the validators that take a list of one kind of value.
var lists = map[string]string{"entity_ids": "string", "entities_domain": "string", "comp_entity_ids": "string"}

// limits are the validators that narrow a value without saying what kind it is, which the document has no place for.
var limits = map[string]bool{"Range": true, "Length": true, "Clamp": true, "Msg": true, "Strip": true, "Lower": true, "Upper": true, "Unique": true}

// shape is what a field's validator says its value is.
func (s *scan) shape(m *module, e *python.Expr, depth int) *shape {
	if depth > depthLimit {
		return &shape{}
	}

	switch e.Kind { //nolint:exhaustive // anything else is told by its name below
	case python.ExprText:
		return &shape{Type: "string", Enum: []string{e.Text}}

	case python.ExprConstant:
		switch {
		case e.Written == "None":
			return &shape{Type: "null"}
		case e.Written == "True", e.Written == "False":
			return &shape{Type: "boolean"}
		case strings.ContainsAny(e.Written, ".eE") && !strings.HasPrefix(strings.ToLower(e.Written), "0x"):
			return &shape{Type: "number"}
		case e.Written != "":
			return &shape{Type: "integer"}
		}

	case python.ExprList:
		out := &shape{Type: "array"}
		switch len(e.Inside) {
		case 0:
		case 1:
			out.Items = s.shape(m, e.Inside[0], depth+1)
		default:
			out.Items = s.anyOf(m, e.Inside, depth)
		}

		return out

	case python.ExprDict:
		return s.record(m, e, depth)

	case python.ExprName:
		if value, in := s.lookup(m, e.Name, 0); value != nil {
			return s.shape(in, value, depth+1)
		}

	case python.ExprAttribute:
		if from := s.moduleOf(m, e.Of); from != nil {
			if value, in := s.lookup(from, e.Name, 0); value != nil {
				return s.shape(in, value, depth+1)
			}
		}
	}

	name := python.NameOf(e)
	if e.Kind == python.ExprCall {
		name = python.NameOf(e.Of)
	}

	if kind, ok := plain[name]; ok {
		return &shape{Type: kind, Format: formats[name]}
	}
	if of, ok := lists[name]; ok {
		return &shape{Type: "array", Items: &shape{Type: of}}
	}

	if e.Kind == python.ExprCall {
		switch name {
		case "Any":
			return s.anyOf(m, e.Parts, depth)

		case "Maybe":
			return s.anyOf(m, append(slices.Clone(e.Parts), &python.Expr{Kind: python.ExprConstant, Written: "None"}), depth)

		case "All":
			// each narrows the one before, so the last that says a kind is the kind: All(ensure_list, [str]) is a list of texts
			out := &shape{}
			for _, part := range e.Parts {
				if next := s.shape(m, part, depth+1); next.known() {
					out = next
				}
			}

			return out

		case "Schema":
			if len(e.Parts) > 0 {
				return s.shape(m, e.Parts[0], depth+1)
			}

		case "In":
			if len(e.Parts) > 0 {
				return s.oneOfTexts(m, e.Parts[0], depth)
			}

		case "Coerce":
			if len(e.Parts) > 0 {
				if kind, ok := plain[python.NameOf(e.Parts[0])]; ok {
					return &shape{Type: kind}
				}
				if texts := s.members(m, e.Parts[0]); texts != nil {
					return &shape{Type: "string", Enum: texts}
				}
			}

		case "extend":
			return s.record(m, e, depth)
		}
	}

	// an enum's member, Something.MEMBER.value, is the text it is given, where the scan can tell
	if text, ok := s.text(m, e, 0); ok {
		return &shape{Type: "string", Enum: []string{text}}
	}

	if !limits[name] {
		s.unread[cmp.Or(name, "an expression")]++
	}

	return &shape{}
}

// record is a dictionary of fields as a shape.
func (s *scan) record(m *module, e *python.Expr, depth int) *shape {
	out := &shape{Type: "object"}

	entries, err := s.entries(m, e, depth+1)
	if err != nil {
		s.unread["a record: "+err.Error()]++

		return out
	}

	for _, entry := range entries {
		value := s.shape(entry.in, entry.value, depth+1)
		if entry.open {
			out.Open = value

			continue
		}
		out.Fields = append(out.Fields, field{Name: entry.name, Required: entry.required, Schema: value})
	}

	return out
}

// anyOf is a value that may be any of several: texts written out fold into one set of texts, and one choice alone is that choice.
func (s *scan) anyOf(m *module, parts []*python.Expr, depth int) *shape {
	var texts []string
	var others []*shape
	for _, part := range parts {
		next := s.shape(m, part, depth+1)
		if next.Type == "string" && len(next.Enum) > 0 {
			texts = append(texts, next.Enum...)

			continue
		}
		if !next.known() {
			// one choice the source does not describe leaves the whole value not described
			return &shape{}
		}
		if !slices.ContainsFunc(others, func(o *shape) bool {
			return o.Type == next.Type && o.Type != "object" && o.Type != "array" && len(o.Enum) == 0
		}) {
			others = append(others, next)
		}
	}

	if len(texts) > 0 {
		others = append([]*shape{{Type: "string", Enum: texts}}, others...)
	}
	if len(others) == 1 {
		return others[0]
	}

	return &shape{AnyOf: others}
}

// oneOfTexts is In(...): the texts a value may be, where they are written out or are an enum's, and not described where they are not.
func (s *scan) oneOfTexts(m *module, e *python.Expr, depth int) *shape {
	if depth > depthLimit {
		return &shape{}
	}

	if e.Kind == python.ExprName {
		if value, in := s.lookup(m, e.Name, 0); value != nil {
			return s.oneOfTexts(in, value, depth+1)
		}
		if texts := s.members(m, e); texts != nil {
			return &shape{Type: "string", Enum: texts}
		}
	}

	if e.Kind != python.ExprList && e.Kind != python.ExprSet && e.Kind != python.ExprTuple {
		return &shape{}
	}

	items := e.Inside
	if e.Kind == python.ExprTuple {
		items = e.Parts
	}

	out := &shape{Type: "string"}
	for _, item := range items {
		text, ok := s.text(m, item, 0)
		if !ok {
			return &shape{}
		}
		out.Enum = append(out.Enum, text)
	}

	return out
}
