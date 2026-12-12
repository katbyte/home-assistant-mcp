package main

// views.go finds the web API in Home Assistant's source: each address it answers at, which is a class with a url and a method per verb.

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

// viewBase is the class every address of the web API is a kind of.
const viewBase = "HomeAssistantView"

// verbs are the methods a view answers a request with, by the HTTP verb each is named for.
var verbs = []string{"get", "post", "put", "patch", "delete"}

// declaresView matches a file that may declare a view: a class of something whose name ends in View.
var declaresView = regexp.MustCompile(`(?m)^class \w+\([^)]*View\b`)

// view is one address of the web API and what it takes.
type view struct {
	Path   string // /api/states/{entity_id}
	Name   string // the view's own name, api:entity-state
	Class  string
	Source string
	Open   bool // anyone may ask, logged in or not
	Verbs  []verb
}

// verb is one HTTP verb a view answers.
type verb struct {
	Verb   string
	Admin  bool
	Body   bool     // the source says what the body holds
	Fields []field  // the body's fields, when it does
	More   bool     // the body may hold fields beside those
	Query  []string // the names it reads from the address's query, which no schema declares

	JSONBody bool // it reads a body of JSON by hand
	Upload   bool // it reads a file sent to it
	Form     bool // it reads a form's fields, which no schema declares
	Raw      bool // it reads the body as it comes: sound, or whatever a webhook is sent
	Headers  []header
	Also     []int // the statuses it answers with when all is well, beside 200
	JSON     bool  // what it answers is JSON, as far as its own lines say
}

// header is a header of Home Assistant's own a verb reads.
type header struct {
	Name     string
	Required bool
}

// queried matches a name a function reads from the query: request.query.get("name"), request.query["name"], "name" in request.query.
var queried = regexp.MustCompile(`\bquery(?:\.get\(|\.getall\(|\.getone\(|\[)\s*"(\w+)"|"(\w+)"\s+(?:not\s+)?in\s+(?:request\.)?query\b`)

// What a function's lines say of the body it reads and the answer it gives.
var (
	readsJSON  = regexp.MustCompile(`request\.json\(|json_loads\(|request\.text\(`)
	readsFile  = regexp.MustCompile(`request\.multipart\(`)
	readsForm  = regexp.MustCompile(`request\.post\(`)
	saysJSON   = regexp.MustCompile(`self\.json\(|self\.json_message\(|json_response\(|CONTENT_TYPE_JSON|json_fragment`)
	saysOthers = regexp.MustCompile(`FileResponse\(|StreamResponse\(|web\.Response\(|WebSocketResponse\(`)
	succeeds   = regexp.MustCompile(`HTTPStatus\.(CREATED|ACCEPTED|NO_CONTENT)\b|status=(201|202|204)\b`)
	readsRaw   = regexp.MustCompile(`request\.content\b|request\.read\(`)
	headed     = regexp.MustCompile(`request\.headers(\.get\(|\[)\s*(?:istr\()?"((?:X|HA)-[\w-]+)"`)
	passes     = regexp.MustCompile(`(?:^|[^.\w])(\w+)\([^()]*\brequest\b`)
	calls      = regexp.MustCompile(`\b(self|super\(\))\.(\w+)\(`)
)

// lines is a function's own lines in the file it is in: from its own to the next line indented no further than it is.
func (s *scan) lines(m *module, def *python.Stmt) string {
	src, err := os.ReadFile(filepath.Join(s.root, m.path))
	if err != nil {
		return ""
	}

	lines := strings.Split(string(src), "\n")
	indent := func(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }
	first := max(def.Line-1, 0)
	for first < len(lines) && !strings.Contains(lines[first], "def "+def.Name+"(") {
		first++
	}
	if first >= len(lines) {
		return ""
	}

	// what it takes may run over several lines, the last of them ending in a colon
	last := first
	for last < len(lines) && !strings.HasSuffix(strings.TrimSpace(lines[last]), ":") {
		last++
	}
	last++
	for last < len(lines) && (strings.TrimSpace(lines[last]) == "" || indent(lines[last]) > indent(lines[first])) {
		last++
	}

	return strings.Join(lines[first:min(last, len(lines))], "\n")
}

// place is a class and the file it is in.
type place struct {
	m     *module
	class *python.Stmt
}

// reach is what answering a verb runs through: each function of the view it reaches, with the file it is in, and all their lines.
type reach struct {
	defs []*python.Stmt
	in   []*module
	text string
}

// follow adds a function to what a verb reaches, and every function of its view it calls: on itself, which is the view's own or the nearest
// base's, or on the class its own class is a kind of, and every function of its own file it hands the request to. What every view has from
// HomeAssistantView is not followed.
func (s *scan) follow(view, owner place, def *python.Stmt, r *reach) {
	if slices.Contains(r.defs, def) || len(r.defs) > 4*depthLimit {
		return
	}
	text := s.lines(owner.m, def)
	r.defs, r.in, r.text = append(r.defs, def), append(r.in, owner.m), r.text+"\n"+text

	for _, found := range calls.FindAllStringSubmatch(text, -1) {
		var next, from *python.Stmt
		var in *module
		if found[1] == "self" {
			next, in, from = s.owned(view.m, view.class, found[2], 0)
		} else {
			next, in, from = s.inherited(owner.m, owner.class, found[2], 0)
		}
		if next == nil || from.Name == viewBase {
			continue
		}

		s.follow(view, place{in, from}, next, r)
	}

	// and every function of its own file it hands the request to
	for _, found := range passes.FindAllStringSubmatch(text, -1) {
		for _, st := range owner.m.body {
			if st.Kind == python.StmtDef && st.Name == found[1] {
				s.follow(view, owner, st, r)
			}
		}
	}
}

// refusal reports whether the answer made at text[at:] is one made with a status that is not the usual one, and so no part of what the
// address answers when all is well.
func refusal(text string, at int) bool {
	depth := 0
	for end := at; end < len(text); end++ {
		switch text[end] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				made := text[at:end]

				return strings.Contains(made, "status=") && !strings.Contains(made, "HTTPStatus.OK")
			}
		}
	}

	return false
}

// uses fills in what a verb's function reads and answers, from its lines and those of the view's functions it calls: the names it reads from
// the query, whether it reads a body of JSON or an upload, whether it answers JSON, and what the decorators on any of them say. It reports
// whether the function answers at all, which one that only says the verb is not allowed does not. What a function outside the view does is
// not seen.
func (s *scan) uses(view, owner place, def *python.Stmt, source string, v *verb) (answers bool) {
	// one that only says the verb is not allowed, by raising that or answering it, is no verb of the view
	own := s.lines(owner.m, def)
	refuses := strings.Count(own, "return web.Response(status=HTTPStatus.METHOD_NOT_ALLOWED)")
	if strings.Count(own, "return ") == refuses && (refuses > 0 || strings.Contains(own, "HTTPMethodNotAllowed")) {
		return false
	}

	var r reach
	s.follow(view, owner, def, &r)
	for i, reached := range r.defs {
		s.decorated(r.in[i], reached, source, v)
	}
	text := r.text

	if strings.Contains(text, "request.query") {
		for _, found := range queried.FindAllStringSubmatch(text, -1) {
			if name := cmp.Or(found[1], found[2]); !slices.Contains(v.Query, name) {
				v.Query = append(v.Query, name)
			}
		}
		slices.Sort(v.Query)
	}

	v.JSONBody, v.Upload, v.Form, v.Raw = readsJSON.MatchString(text), readsFile.MatchString(text), readsForm.MatchString(text), readsRaw.MatchString(text)

	// a header of Home Assistant's own it reads, which it has to be sent when it is read without asking whether it is there
	for _, found := range headed.FindAllStringSubmatch(text, -1) {
		if !slices.ContainsFunc(v.Headers, func(h header) bool { return h.Name == found[2] }) {
			v.Headers = append(v.Headers, header{Name: found[2], Required: found[1] == "["})
		}
	}

	// one that answers JSON when it refuses and a file otherwise answers a file
	other := false
	for _, at := range saysOthers.FindAllStringIndex(text, -1) {
		other = other || !refusal(text, at[0]) && !strings.Contains(text[at[0]:min(at[1]+200, len(text))], "CONTENT_TYPE_JSON")
	}
	v.JSON = saysJSON.MatchString(text) && !other

	// the statuses it answers with when all is well, beside the usual one
	for _, found := range succeeds.FindAllStringSubmatch(text, -1) {
		status := map[string]int{"CREATED": 201, "ACCEPTED": 202, "NO_CONTENT": 204, "201": 201, "202": 202, "204": 204}[cmp.Or(found[1], found[2])]
		if !slices.Contains(v.Also, status) {
			v.Also = append(v.Also, status)
		}
	}
	slices.Sort(v.Also)

	return true
}

// parent is the class a base names, with or without the types it is given in brackets, and the file it is in.
func (s *scan) parent(m *module, base *python.Expr) (*python.Stmt, *module) {
	if base.Kind == python.ExprSubscript {
		base = base.Of
	}

	return s.classOf(m, base)
}

// madeAt are the views given their address when they are made and not by their class: by the class they are all kinds of, the address with a
// %s for each text they are made with, in order.
var madeAt = map[string]string{
	"BaseEditConfigView": "/api/config/%s/%s/{config_key}",
}

// perSetup are the views with an address for each thing a home sets up, which no reading of the source can list: by class, why.
var perSetup = map[string]string{
	"LocalMediaView": "one address for each folder of media the home names",
	"RssView":        "one address for each feed the home writes a template for",
	"PushBotView":    "one address for each Telegram bot the home sets up",
}

// otherServers are the integrations whose views are served by a web server of their own, on a port of their own, and so are no part of Home
// Assistant's web API: by module, why.
var otherServers = map[string]string{
	"homeassistant.components.emulated_hue.hue_api": "a pretend Hue bridge, served on a port of its own",
	"homeassistant.components.emulated_hue.upnp":    "the pretend Hue bridge's description of itself, served with it",
}

// attribute is what a class gives a name, its own or the nearest base's that gives one, and the file that says so.
func (s *scan) attribute(m *module, class *python.Stmt, name string, depth int) (*python.Expr, *module) {
	if depth > depthLimit {
		return nil, nil
	}

	for _, st := range class.Body {
		if (st.Kind == python.StmtAssign || st.Kind == python.StmtAnnotated) && st.Name == name && st.Value != nil {
			return st.Value, m
		}
	}

	for _, base := range class.Bases {
		if parent, in := s.parent(m, base); parent != nil {
			if value, from := s.attribute(in, parent, name, depth+1); value != nil {
				return value, from
			}
		}
	}

	return nil, nil
}

// isView reports whether a class is a kind of view, however many classes lie between.
func (s *scan) isView(m *module, class *python.Stmt, depth int) bool {
	if depth > depthLimit {
		return false
	}

	return s.kindOf(m, class, viewBase, depth)
}

// kindOf reports whether a class is a kind of the class named, however many classes lie between.
func (s *scan) kindOf(m *module, class *python.Stmt, name string, depth int) bool {
	if depth > depthLimit {
		return false
	}

	for _, base := range class.Bases {
		if base.Kind == python.ExprSubscript {
			base = base.Of
		}
		if python.NameOf(base) == name {
			return true
		}
		if parent, in := s.classOf(m, base); parent != nil && s.kindOf(in, parent, name, depth+1) {
			return true
		}
	}

	return false
}

// owned is the function a class answers a verb with, its own or the nearest base's, the file it is in and the class it was found in.
func (s *scan) owned(m *module, class *python.Stmt, name string, depth int) (def *python.Stmt, in *module, owner *python.Stmt) {
	if depth > depthLimit {
		return nil, nil, nil
	}

	for _, st := range class.Body {
		if st.Kind == python.StmtDef && st.Name == name {
			return st, m, class
		}
		// get = _handle: the verb is answered by another of the class's functions
		if st.Kind == python.StmtAssign && st.Name == name && st.Value != nil && st.Value.Kind == python.ExprName {
			if def, from, owner := s.owned(m, class, st.Value.Name, depth+1); def != nil {
				return def, from, owner
			}
		}
	}

	return s.inherited(m, class, name, depth)
}

// inherited is the function the nearest base of a class answers a verb with.
func (s *scan) inherited(m *module, class *python.Stmt, name string, depth int) (def *python.Stmt, in *module, owner *python.Stmt) {
	for _, base := range class.Bases {
		if parent, in := s.parent(m, base); parent != nil {
			if def, from, owner := s.owned(in, parent, name, depth+1); def != nil {
				return def, from, owner
			}
		}
	}

	return nil, nil, nil
}

// readViews reads every view under a checkout of Home Assistant. One it cannot place is a problem named, never one left out.
func readViews(root string) ([]view, error) {
	s := &scan{root: root, modules: map[string]*module{}, unread: map[string]int{}, skipped: map[string]bool{}}

	var views []view
	var found []declared
	// the classes other views are kinds of, which need no address of their own
	parents := map[string]bool{}
	//nolint:gosec // G703: the checkout to read, named by whoever runs the generator
	err := filepath.WalkDir(filepath.Join(root, "homeassistant"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".py") {
			return err
		}

		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !declaresView.Match(src) {
			return nil
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		m := s.load(dottedName(filepath.ToSlash(rel)))
		if m == nil {
			return nil
		}

		for _, class := range python.Classes(m.body) {
			if !s.isView(m, class, 0) {
				continue
			}
			if _, other := otherServers[m.dotted]; other {
				s.skipped[m.dotted] = true

				continue
			}
			found = append(found, declared{m, class, string(src)})

			for _, base := range class.Bases {
				if base.Kind == python.ExprSubscript {
					base = base.Of
				}
				parents[python.NameOf(base)] = true
			}
		}

		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	for _, d := range found {
		views = append(views, s.view(d, parents[d.class.Name])...)
	}

	// a view named as one with no address to read, that was not met or was read after all, is a list gone stale
	for name := range perSetup {
		if !s.skipped[name] {
			s.problems = append(s.problems, fmt.Sprintf("perSetup names %s, which the source no longer has or now gives an address: remove it", name))
		}
	}
	for name := range otherServers {
		if !s.skipped[name] {
			s.problems = append(s.problems, fmt.Sprintf("otherServers names %s, which declares no view any more: remove it", name))
		}
	}
	if len(s.problems) > 0 {
		slices.Sort(s.problems)

		return nil, fmt.Errorf("%d views could not be read:\n  %s", len(s.problems), strings.Join(s.problems, "\n  "))
	}
	if len(views) == 0 {
		return nil, fmt.Errorf("%s declares no view: it is not a checkout of Home Assistant", root)
	}

	slices.SortFunc(views, func(a, b view) int { return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Class, b.Class)) })

	return views, nil
}

// declared is a view's class, the file it is in, and that file as written.
type declared struct {
	m     *module
	class *python.Stmt
	src   string
}

// made is the address of a view that is given it when it is made: the texts its file makes it with, put into the address its kind has.
func (s *scan) made(d declared) (string, bool) {
	for kind, address := range madeAt {
		if !s.kindOf(d.m, d.class, kind, 0) {
			continue
		}

		lines, err := python.Tokenize(d.src)
		if err != nil {
			return "", false
		}
		for _, l := range lines {
			for i, word := range l.Tokens {
				if word.Kind != python.TokenName || word.Text != d.class.Name || l.Tokens[0].Text == "class" || i+1 >= len(l.Tokens) || l.Tokens[i+1].Text != "(" {
					continue
				}

				call, err := python.ParseTokens(l.Tokens[i:i+1+python.Closing(l.Tokens[i+1:])+1], l.Number)
				if err != nil {
					return "", false
				}

				var texts []any
				for _, part := range call.Parts[:min(len(call.Parts), strings.Count(address, "%s"))] {
					text, ok := s.text(d.m, part, 0)
					if !ok {
						return "", false
					}
					texts = append(texts, text)
				}
				if len(texts) != strings.Count(address, "%s") {
					return "", false
				}

				return fmt.Sprintf(address, texts...), true
			}
		}
	}

	return "", false
}

// address is a second address as a text: one written out, or two texts joined with a +, where url is the view's first address.
func (s *scan) address(m *module, e *python.Expr, first string) (string, bool) {
	if e.Kind == python.ExprName && e.Name == "url" {
		return first, true
	}
	if text, ok := s.text(m, e, 0); ok {
		return text, true
	}
	if e.Kind != python.ExprOther || len(e.Inside) != 2 {
		return "", false
	}

	left, ok := s.address(m, e.Inside[0], first)
	right, also := s.address(m, e.Inside[1], first)

	return left + right, ok && also
}

// decorated fills in what the decorators on a verb's function say: that it is for administrators only, and what its body holds.
func (s *scan) decorated(m *module, def *python.Stmt, source string, v *verb) {
	for _, d := range def.Decorators {
		called := d
		if d.Kind == python.ExprCall {
			called = d.Of
		}

		switch python.NameOf(called) {
		case "require_admin":
			v.Admin = true
		case "RequestDataValidator":
			v.Body = true
			// a body checked only to be a record holds whatever it is given
			if len(d.Parts) == 0 || python.NameOf(d.Parts[0]) == "dict" || d.Parts[0].Kind == python.ExprCall && len(d.Parts[0].Parts) == 1 && python.NameOf(d.Parts[0].Parts[0]) == "dict" {
				continue
			}

			fields, err := s.fields(m, d.Parts[0])
			if err != nil {
				s.problems = append(s.problems, fmt.Sprintf("%s: the body of %s: %v", source, v.Verb, err))
			}
			if len(v.Fields) == 0 {
				v.Fields = fields
			}

			// a body that may hold more than the fields named: a step of logging in takes the login's own fields beside these
			for _, keyword := range d.Parts[0].Keywords {
				v.More = v.More || keyword.Name == "extra" && python.NameOf(keyword.Value) == "ALLOW_EXTRA"
			}
		}
	}
}

// view is a class as the addresses it answers at: its url and any extra ones. A class with no url of its own is one other views are kinds of
// (parent), or one given its url when it is made; any other that answers a verb is said as a problem.
func (s *scan) view(d declared, parent bool) []view {
	m, class := d.m, d.class
	source := fmt.Sprintf("%s:%d", m.path, class.Line)

	var answered []verb
	for _, name := range verbs {
		def, in, owner := s.owned(m, class, name, 0)
		if def == nil {
			continue
		}

		v := verb{Verb: name}
		if !s.uses(place{m, class}, place{in, owner}, def, source, &v) {
			continue
		}
		answered = append(answered, v)
	}

	// every view starts with no address, which is what one that is never given one still has
	url, in := s.attribute(m, class, "url", 0)
	var path string
	var ok bool
	if url != nil && (url.Kind != python.ExprConstant || url.Written != "None") {
		path, ok = s.text(in, url, 0)
	} else {
		path, ok = s.made(d)
	}
	if !ok {
		if _, known := perSetup[class.Name]; known {
			s.skipped[class.Name] = true

			return nil
		}
		if !parent && len(answered) > 0 {
			s.problems = append(s.problems, fmt.Sprintf("%s: %s answers %d verbs at an address the source does not give as a text", source, class.Name, len(answered)))
		}

		return nil
	}

	out := view{Path: path, Class: class.Name, Source: source, Verbs: answered}
	if name, from := s.attribute(m, class, "name", 0); name != nil {
		out.Name, _ = s.text(from, name, 0)
	}
	if auth, _ := s.attribute(m, class, "requires_auth", 0); auth != nil && auth.Kind == python.ExprConstant && !auth.Truthy {
		out.Open = true
	}

	views := []view{out}
	if extra, from := s.attribute(m, class, "extra_urls", 0); extra != nil {
		for _, part := range append(slices.Clone(extra.Parts), extra.Inside...) {
			path, ok := s.address(from, part, out.Path)
			if !ok {
				s.problems = append(s.problems, fmt.Sprintf("%s: a second address of %s is not a text the source gives", source, class.Name))

				continue
			}

			more := out
			more.Path = path
			views = append(views, more)
		}
	}

	return views
}
