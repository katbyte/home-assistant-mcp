// Package python reads Python source far enough to pull an API out of it, for a server that publishes no document of its own. Nothing is run.
//
// It reads classes with their bases, keyword arguments, fields and decorators, the functions a module or class holds with their parameters,
// what they return and what each is decorated with, and the values given to names. Everything else is stepped over, read only far enough to know where it ends and which block it is in. Parse reads a
// file into its statements, Classes and Walk go through what was read, and Tokenize is for a search of the words themselves.
package python

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// TokenKind is which of the four kinds of word a Token is.
type TokenKind int

// The kinds of token.
const (
	TokenName TokenKind = iota
	TokenNumber
	TokenString
	TokenOperator
)

// Token is one word of Python: a name or keyword, a number, a string as written (quotes and all), or an operator or bracket.
type Token struct {
	Kind TokenKind
	Text string
	Line int
}

// Line is one statement as its tokens, however many lines of the file it was written across, with how far in it starts and the line it starts on.
type Line struct {
	Indent int
	Number int
	Tokens []Token
}

// operators are Python's operators and brackets, longest first, so that "**=" is read as one and not as "**" and "=".
var operators = []string{"**=", "//=", ">>=", "<<=", "...", "!=", "%=", "&=", "**", "*=", "+=", "-=", "->", "//", "/=", ":=", "<<", "<=", "==", ">=", ">>", "@=", "^=", "|=", "(", ")", "[", "]", "{", "}", ":", ",", ";", ".", "+", "-", "*", "/", "%", "|", "&", "^", "~", "<", ">", "=", "@", "!"}

// keywords are the names Python keeps for itself. The soft ones (match, case, type, _) are left out, as they are names everywhere but at the
// start of their own statements.
var keywords = map[string]bool{"False": true, "None": true, "True": true, "and": true, "as": true, "assert": true, "async": true, "await": true, "break": true, "class": true, "continue": true, "def": true, "del": true, "elif": true, "else": true, "except": true, "finally": true, "for": true, "from": true, "global": true, "if": true, "import": true, "in": true, "is": true, "lambda": true, "nonlocal": true, "not": true, "or": true, "pass": true, "raise": true, "return": true, "try": true, "while": true, "with": true, "yield": true}

// stringPrefixes are the letters a string may be started with, lowercased: raw, bytes, formatted, template, and unicode, which means nothing.
var stringPrefixes = map[string]bool{"r": true, "u": true, "b": true, "br": true, "rb": true, "f": true, "fr": true, "rf": true, "t": true, "tr": true, "rt": true}

// tokenizer splits Python source into its statements' lines.
type tokenizer struct {
	src  string
	at   int
	line int
}

// Tokenize splits Python source into the lines of its statements, each with the tokens it is written in.
func Tokenize(src string) ([]Line, error) {
	t := &tokenizer{src: src, line: 1}

	var lines []Line
	var current []Token
	indent, first, depth, starting := 0, 0, 0, true
	for t.at < len(src) {
		if starting {
			// how far in a statement starts says which block it is in; a line of nothing or only a comment says nothing
			column := 0
			for ; t.at < len(src) && strings.IndexByte(" \t\f", src[t.at]) >= 0; t.at++ {
				switch src[t.at] {
				case ' ':
					column++
				case '\t':
					column = column/8*8 + 8
				default:
					column = 0
				}
			}
			if t.at < len(src) && strings.IndexByte("\r\n#", src[t.at]) >= 0 {
				t.toLineEnd()
				t.at++
				t.line++

				continue
			}
			indent, first, starting = column, t.line, false
		}
		if t.at >= len(src) {
			break
		}

		c := src[t.at]
		switch {
		case c == ' ' || c == '\t' || c == '\f' || c == '\r':
			t.at++

		case c == '\n':
			t.at++
			t.line++
			if depth == 0 && len(current) > 0 {
				lines = append(lines, Line{Indent: indent, Number: first, Tokens: current})
				current, starting = nil, true
			}

		case c == '#':
			t.toLineEnd()

		case c == '\\':
			rest := strings.TrimPrefix(src[t.at+1:], "\r")
			if !strings.HasPrefix(rest, "\n") {
				return nil, fmt.Errorf("line %d: a backslash that does not end the line", t.line)
			}
			t.at = len(src) - len(rest) + 1
			t.line++

		case c == '"' || c == '\'':
			s, err := t.str()
			if err != nil {
				return nil, err
			}
			current = append(current, s)

		case isNameStart(src[t.at:]):
			start := t.at
			t.at = nameEnd(src, t.at)
			if t.at < len(src) && (src[t.at] == '"' || src[t.at] == '\'') && stringPrefixes[strings.ToLower(src[start:t.at])] {
				t.at = start
				s, err := t.str()
				if err != nil {
					return nil, err
				}
				current = append(current, s)

				continue
			}
			current = append(current, Token{Kind: TokenName, Text: src[start:t.at], Line: t.line})

		case isDigit(c) || c == '.' && t.at+1 < len(src) && isDigit(src[t.at+1]):
			current = append(current, t.number())

		default:
			i := slices.IndexFunc(operators, func(op string) bool { return strings.HasPrefix(src[t.at:], op) })
			if i < 0 {
				return nil, fmt.Errorf("line %d: %q is not Python", t.line, c)
			}
			op := operators[i]
			t.at += len(op)

			switch op {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				depth--
				if depth < 0 {
					return nil, fmt.Errorf("line %d: a %s that closes nothing", t.line, op)
				}
			}
			current = append(current, Token{Kind: TokenOperator, Text: op, Line: t.line})
		}
	}

	if depth != 0 {
		return nil, fmt.Errorf("line %d: a bracket that is never closed", t.line)
	}
	if len(current) > 0 {
		lines = append(lines, Line{Indent: indent, Number: first, Tokens: current})
	}

	return lines, nil
}

// toLineEnd steps to the end of the line, and no further.
func (t *tokenizer) toLineEnd() {
	if end := strings.IndexByte(t.src[t.at:], '\n'); end >= 0 {
		t.at += end
	} else {
		t.at = len(t.src)
	}
}

// number reads a number as written, in any of the ways Python has of writing one.
func (t *tokenizer) number() Token {
	start := t.at
	hex := strings.HasPrefix(strings.ToLower(t.src[t.at:]), "0x")
	for t.at < len(t.src) {
		c := t.src[t.at]
		exponent := !hex && (c == '+' || c == '-') && (t.src[t.at-1] == 'e' || t.src[t.at-1] == 'E')
		if !isDigit(c) && !isLetter(c) && c != '_' && c != '.' && !exponent {
			break
		}
		t.at++
	}

	return Token{Kind: TokenNumber, Text: t.src[start:t.at], Line: t.line}
}

// str reads a string, its prefix and quotes included, from where its prefix starts.
func (t *tokenizer) str() (Token, error) {
	start, line := t.at, t.line
	for isLetter(t.src[t.at]) {
		t.at++
	}
	prefix := strings.ToLower(t.src[start:t.at])

	quote := t.src[t.at : t.at+1]
	if strings.HasPrefix(t.src[t.at:], strings.Repeat(quote, 3)) {
		quote = strings.Repeat(quote, 3)
	}
	t.at += len(quote)

	if err := t.through(quote, strings.Contains(prefix, "r"), strings.ContainsAny(prefix, "ft")); err != nil {
		return Token{}, fmt.Errorf("line %d: %w", line, err)
	}

	return Token{Kind: TokenString, Text: t.src[start:t.at], Line: line}, nil
}

// through steps over the rest of a string, to and past the quote that ends it. A formatted string's values are stepped over as Python, so
// that a quote inside one does not end the string.
func (t *tokenizer) through(quote string, raw, formatted bool) error {
	for t.at < len(t.src) {
		c := t.src[t.at]
		switch {
		case strings.HasPrefix(t.src[t.at:], quote):
			t.at += len(quote)

			return nil

		case c == '\\':
			next := t.src[t.at+1:]
			switch {
			case formatted && !raw && strings.HasPrefix(next, "N{"):
				// a character by its name, whose braces hold no value
				end := strings.IndexByte(next, '}')
				if end < 0 {
					return errors.New("a character named and the name never ended")
				}
				t.at += end + 2
			case formatted && (strings.HasPrefix(next, "{") || strings.HasPrefix(next, "}")):
				t.at++
			default:
				if strings.HasPrefix(next, "\n") {
					t.line++
				}
				t.at += 2
			}

		case c == '\n':
			if len(quote) == 1 {
				return errors.New("a string that runs off the end of its line")
			}
			t.line++
			t.at++

		case formatted && c == '{':
			if strings.HasPrefix(t.src[t.at:], "{{") {
				t.at += 2

				continue
			}
			t.at++
			if err := t.value(); err != nil {
				return err
			}

		case formatted && strings.HasPrefix(t.src[t.at:], "}}"):
			t.at += 2

		default:
			t.at++
		}
	}

	return errors.New("a string that never ends")
}

// value steps over a value written in a formatted string, to and past the brace that ends it.
func (t *tokenizer) value() error {
	depth := 0
	for t.at < len(t.src) {
		c := t.src[t.at]
		switch {
		case c == '\n':
			t.line++
			t.at++

		case c == '#':
			t.toLineEnd()

		case c == '"' || c == '\'':
			if _, err := t.str(); err != nil {
				return err
			}

		case isNameStart(t.src[t.at:]):
			start := t.at
			t.at = nameEnd(t.src, t.at)
			if t.at < len(t.src) && (t.src[t.at] == '"' || t.src[t.at] == '\'') && stringPrefixes[strings.ToLower(t.src[start:t.at])] {
				t.at = start
				if _, err := t.str(); err != nil {
					return err
				}
			}

		case c == '(' || c == '[' || c == '{':
			depth++
			t.at++

		case c == ')' || c == ']':
			depth--
			t.at++

		case c == '}':
			t.at++
			if depth == 0 {
				return nil
			}
			depth--

		case c == ':' && depth == 0:
			// how the value is to be written, which may hold values of its own
			t.at++

			return t.spec()

		default:
			t.at++
		}
	}

	return errors.New("a value in a formatted string that never ends")
}

// spec steps over how a value in a formatted string is to be written, to and past the brace that ends the value.
func (t *tokenizer) spec() error {
	for t.at < len(t.src) {
		switch t.src[t.at] {
		case '{':
			t.at++
			if err := t.value(); err != nil {
				return err
			}
		case '}':
			t.at++

			return nil
		case '\n':
			t.line++
			t.at++
		default:
			t.at++
		}
	}

	return errors.New("a value in a formatted string that never ends")
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isLetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// isNameStart is whether a name starts here: a letter, an underscore, or a letter of another alphabet, which Python takes in names too.
func isNameStart(s string) bool {
	return isLetter(s[0]) || s[0] == '_' || s[0] >= utf8.RuneSelf
}

// nameEnd is where the name that starts at i ends.
func nameEnd(src string, i int) int {
	for i < len(src) && (isLetter(src[i]) || isDigit(src[i]) || src[i] == '_' || src[i] >= utf8.RuneSelf) {
		i++
	}

	return i
}

// StmtKind is which kind of statement a Stmt is, as far as reading an API goes.
type StmtKind int

// The kinds of statement.
const (
	StmtOther     StmtKind = iota // anything an API does not depend on: an import, a call, a return...
	StmtClass                     // class Name(Base): ...
	StmtDef                       // def name(...): ..., or async def
	StmtAssign                    // name = value, or a = b = value
	StmtAnnotated                 // name: annotation, or name: annotation = value
	StmtBlock                     // if, for, while, try, with, match and the clauses of each: only the statements inside matter
)

// Stmt is one statement, with the statements it holds.
type Stmt struct {
	Kind       StmtKind
	Line       int
	Name       string     // a class's or function's name, the name annotated, or the first name assigned ("" when that is not a plain name)
	Targets    int        // how many things a value is assigned to
	Bases      []*Expr    // a class's bases
	Keywords   []Argument // a class's keyword arguments, as total=False or metaclass=Meta
	Params     []Param    // a function's parameters
	Returns    *Expr      // what a function is annotated to return, nil when it is not
	Decorators []*Expr
	Annotation *Expr
	Value      *Expr // what is assigned, nil when nothing is

	// what a class, function or block holds. They are apart because Python's own reading visits them in this order: a try's handlers come
	// after its body, and its else and finally after them
	Body     []*Stmt
	Handlers []*Stmt
	Else     []*Stmt
	Final    []*Stmt
	chain    *Stmt // the last if of an if's elifs, which the next elif or else belongs to
}

// Param is one parameter of a function: its name, how it is given, and its annotation and default, nil where it has none.
type Param struct {
	Name       string
	Kind       ParamKind
	Annotation *Expr
	Default    *Expr
}

// ParamKind is how a parameter is given its value.
type ParamKind int

// The kinds of parameter.
const (
	ParamPositional     ParamKind = iota // by position or by name
	ParamPositionalOnly                  // by position alone: one before a /
	ParamKeywordOnly                     // by name alone: one after a * or a *args
	ParamArgs                            // *args, the positional arguments left over
	ParamKwargs                          // **kwargs, the keyword arguments left over
)

// Children are the statements a statement holds, in the order Python's own walk over them visits them.
func (s *Stmt) Children() []*Stmt {
	return slices.Concat(s.Body, s.Handlers, s.Else, s.Final)
}

// Classes is every class in a module, however deep, in the order Python's ast.walk meets them: all those of one depth before any deeper.
func Classes(module []*Stmt) []*Stmt {
	var classes []*Stmt
	for todo := slices.Clone(module); len(todo) > 0; {
		s := todo[0]
		todo = append(todo[1:], s.Children()...)
		if s.Kind == StmtClass {
			classes = append(classes, s)
		}
	}

	return classes
}

// Parse reads a file of Python into its statements.
func Parse(src string) ([]*Stmt, error) {
	lines, err := Tokenize(src)
	if err != nil {
		return nil, err
	}

	p := &statements{lines: lines}
	module, err := p.block(0, true)
	if err != nil {
		return nil, err
	}
	if p.at < len(lines) {
		return nil, fmt.Errorf("line %d: indented less than the block it ends", lines[p.at].Number)
	}

	return module, nil
}

// statements reads the statements of a file from its lines.
type statements struct {
	lines []Line
	at    int
}

// block reads the statements that start indent in. Their expressions are read only when read is set, which is for a module's own statements
// and a class's: the rest, inside functions and blocks, are only stepped over.
func (p *statements) block(indent int, read bool) ([]*Stmt, error) {
	var out []*Stmt
	var decorators []*Expr
	for p.at < len(p.lines) {
		l := p.lines[p.at]
		if l.Indent < indent {
			break
		}
		if l.Indent > indent {
			return nil, fmt.Errorf("line %d: indented where no block was started", l.Number)
		}
		p.at++

		words := l.Tokens
		lead := ""
		if words[0].Kind == TokenName || words[0].Kind == TokenOperator {
			lead = words[0].Text
		}
		if lead == "async" && len(words) > 1 {
			lead = words[1].Text
		}
		if decorators != nil && lead != "@" && lead != "class" && lead != "def" {
			return nil, fmt.Errorf("line %d: decorators with no class or function after them", l.Number)
		}

		switch {
		case lead == "@":
			d, err := ParseTokens(words[1:], l.Number)
			if err != nil {
				return nil, err
			}
			decorators = append(decorators, d)

		case lead == "class" || lead == "def":
			s, err := p.definition(l, lead, decorators)
			if err != nil {
				return nil, err
			}
			decorators = nil
			out = append(out, s)

		case lead == "elif" || lead == "else" || lead == "except" || lead == "finally":
			// a clause of the block before it
			if len(out) == 0 || out[len(out)-1].Kind != StmtBlock {
				return nil, fmt.Errorf("line %d: %s with no block before it", l.Number, lead)
			}
			last := out[len(out)-1]

			body, err := p.body(l, false)
			if err != nil {
				return nil, err
			}
			clause := &Stmt{Kind: StmtBlock, Line: l.Number, Body: body}

			switch {
			case lead == "elif" && last.chain != nil:
				// an elif is an if inside the else of the one before it
				clause.chain = clause
				last.chain.Else = []*Stmt{clause}
				last.chain = clause
			case lead == "else" && last.chain != nil:
				last.chain.Else = body
			case lead == "except":
				last.Handlers = append(last.Handlers, clause)
			case lead == "else":
				last.Else = body
			case lead == "finally":
				last.Final = body
			default:
				return nil, fmt.Errorf("line %d: elif with no if before it", l.Number)
			}

		case blockKeywords[lead] || (lead == "match" || lead == "case") && softBlock(words):
			body, err := p.body(l, false)
			if err != nil {
				return nil, err
			}
			s := &Stmt{Kind: StmtBlock, Line: l.Number, Body: body}
			if lead == "if" {
				s.chain = s
			}
			out = append(out, s)

		default:
			simple, err := simpleStatements(words, read)
			if err != nil {
				return nil, err
			}
			out = append(out, simple...)
		}
	}
	if decorators != nil {
		return nil, errors.New("decorators with no class or function after them, at the end of a block")
	}

	return out, nil
}

// blockKeywords start a statement that holds a block of others, besides class and def.
var blockKeywords = map[string]bool{"if": true, "for": true, "while": true, "try": true, "with": true}

// softBlock is whether a line that starts with match or case starts a block, and is not a statement that uses the word as a name.
func softBlock(words []Token) bool {
	if len(words) < 2 || slices.Contains([]string{":", "=", ".", ",", ";", ")", "]", "}", "+=", "-=", "*=", "/=", "|=", "&=", "^=", "%=", "@=", "//=", "**=", ">>=", "<<="}, words[1].Text) {
		return false
	}
	colon := topLevel(words, ":")
	if words[0].Text == "match" {
		// a match's cases are always on the lines after it
		return colon == len(words)-1
	}

	return colon > 0
}

// topLevel is where the first of an operator is in a run of tokens outside any brackets, or -1 when it is not there.
func topLevel(words []Token, op string) int {
	depth := 0
	for i, w := range words {
		if w.Kind != TokenOperator {
			continue
		}
		switch w.Text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		case op:
			if depth == 0 {
				return i
			}
		}
	}

	return -1
}

// body reads what a class, function or block holds: the rest of its line after the colon, or the lines indented under it.
func (p *statements) body(l Line, read bool) ([]*Stmt, error) {
	colon := topLevel(l.Tokens, ":")
	if colon < 0 {
		return nil, fmt.Errorf("line %d: a block with no colon to start it", l.Number)
	}
	if rest := l.Tokens[colon+1:]; len(rest) > 0 {
		return simpleStatements(rest, read)
	}

	if p.at >= len(p.lines) || p.lines[p.at].Indent <= l.Indent {
		return nil, fmt.Errorf("line %d: a block with nothing in it", l.Number)
	}

	return p.block(p.lines[p.at].Indent, read)
}

// definition reads a class or a function, with what it holds. A class's statements have their expressions read, a function's do not.
func (p *statements) definition(l Line, lead string, decorators []*Expr) (*Stmt, error) {
	words := l.Tokens
	if words[0].Text == "async" {
		words = words[1:]
	}
	if len(words) < 2 || words[1].Kind != TokenName {
		return nil, fmt.Errorf("line %d: %s with no name", l.Number, lead)
	}
	s := &Stmt{Kind: StmtDef, Line: l.Number, Name: words[1].Text, Decorators: decorators}

	// what follows the name: its type parameters, as Name[T], then what a class is made from or what a function takes
	rest := words[2:]
	if len(rest) > 0 && rest[0].Text == "[" {
		rest = rest[Closing(rest)+1:]
	}

	var err error
	switch {
	case lead == "class":
		s.Kind = StmtClass
		if len(rest) > 0 && rest[0].Text == "(" {
			s.Bases, s.Keywords, err = classArguments(rest[1:Closing(rest)], l.Number)
		}
	case len(rest) == 0 || rest[0].Text != "(":
		err = fmt.Errorf("line %d: a function with no brackets for its parameters", l.Number)
	default:
		end := Closing(rest)
		s.Params, err = parameters(rest[1:end], l.Number)
		if after := rest[end+1:]; err == nil && len(after) > 0 && after[0].Text == "->" {
			// to the colon its body follows, which body says is missing when it is
			annotation := after[1:]
			if colon := topLevel(annotation, ":"); colon >= 0 {
				annotation = annotation[:colon]
			}
			s.Returns, err = ParseTokens(annotation, l.Number)
		}
	}
	if err != nil {
		return nil, err
	}

	body, err := p.body(l, lead == "class")
	if err != nil {
		return nil, err
	}
	s.Body = body

	return s, nil
}

// classArguments reads what is between a class's brackets: its bases, and its keyword arguments, **value among them with no name. An unpacked
// list of bases is neither.
func classArguments(words []Token, line int) (bases []*Expr, keywords []Argument, err error) {
	for _, argument := range splitTopLevel(words, ",") {
		var value *Expr
		switch {
		case len(argument) == 0 || argument[0].Text == "*":
			continue
		case argument[0].Text == "**":
			if value, err = ParseTokens(argument[1:], line); err == nil {
				keywords = append(keywords, Argument{Value: value})
			}
		case len(argument) > 1 && argument[0].Kind == TokenName && argument[1].Text == "=":
			if value, err = ParseTokens(argument[2:], line); err == nil {
				keywords = append(keywords, Argument{Name: argument[0].Text, Value: value})
			}
		default:
			if value, err = ParseTokens(argument, line); err == nil {
				bases = append(bases, value)
			}
		}
		if err != nil {
			return nil, nil, err
		}
	}

	return bases, keywords, nil
}

// parameters reads what is between a function's brackets.
func parameters(words []Token, line int) ([]Param, error) {
	var params []Param
	kind := ParamPositional
	for _, part := range splitTopLevel(words, ",") {
		switch {
		case len(part) == 0:
			continue
		case len(part) == 1 && part[0].Text == "/":
			// the ones before it are given by position alone
			for i := range params {
				params[i].Kind = ParamPositionalOnly
			}

			continue
		case len(part) == 1 && part[0].Text == "*":
			kind = ParamKeywordOnly

			continue
		}

		p := Param{Kind: kind}
		switch part[0].Text {
		case "*":
			p.Kind, kind, part = ParamArgs, ParamKeywordOnly, part[1:]
		case "**":
			p.Kind, part = ParamKwargs, part[1:]
		}
		if len(part) == 0 || part[0].Kind != TokenName {
			return nil, fmt.Errorf("line %d: a parameter with no name", line)
		}
		p.Name = part[0].Text

		// name: annotation = default, either of them left out
		rest := part[1:]
		var err error
		if equals := topLevel(rest, "="); equals >= 0 {
			if p.Default, err = ParseTokens(rest[equals+1:], line); err != nil {
				return nil, err
			}
			rest = rest[:equals]
		}
		switch {
		case len(rest) > 0 && rest[0].Text == ":":
			if p.Annotation, err = ParseTokens(rest[1:], line); err != nil {
				return nil, err
			}
		case len(rest) > 0:
			return nil, fmt.Errorf("line %d: %q after the parameter %s", rest[0].Line, rest[0].Text, p.Name)
		}
		params = append(params, p)
	}

	return params, nil
}

// Closing is where the bracket that the first token opens is closed, counted from that token.
func Closing(words []Token) int {
	depth := 0
	for i, w := range words {
		if w.Kind != TokenOperator {
			continue
		}
		switch w.Text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
			if depth == 0 {
				return i
			}
		}
	}

	return len(words) - 1
}

// splitTopLevel splits a run of tokens at each of an operator outside any brackets.
func splitTopLevel(words []Token, op string) [][]Token {
	var parts [][]Token
	for {
		at := topLevel(words, op)
		if at < 0 {
			return append(parts, words)
		}
		parts = append(parts, words[:at])
		words = words[at+1:]
	}
}

// simpleStatements reads the statements of one line, which semicolons part. Only assignments are told apart, and only when read is set.
func simpleStatements(words []Token, read bool) ([]*Stmt, error) { //nolint:revive // flag-parameter: a line is split the same way read or stepped over, which two functions would each have to do
	var out []*Stmt
	for _, part := range splitTopLevel(words, ";") {
		if len(part) == 0 {
			continue
		}
		s := &Stmt{Kind: StmtOther, Line: part[0].Line}
		out = append(out, s)
		if !read {
			continue
		}

		named := part[0].Kind == TokenName && !keywords[part[0].Text]
		if named && len(part) > 1 && part[1].Text == ":" {
			// name: annotation, and = value when it has one
			s.Kind, s.Name = StmtAnnotated, part[0].Text
			annotation := part[2:]
			if equals := topLevel(annotation, "="); equals >= 0 {
				value, err := parseValue(annotation[equals+1:], s.Line)
				if err != nil {
					return nil, err
				}
				s.Value, annotation = value, annotation[:equals]
			}

			var err error
			if s.Annotation, err = ParseTokens(annotation, s.Line); err != nil {
				return nil, err
			}

			continue
		}

		// a = b = value: the equals signs before any lambda, whose own defaults come after one
		var equals []int
		depth := 0
		for i, w := range part {
			if w.Kind == TokenName && w.Text == "lambda" && depth == 0 {
				break
			}
			if w.Kind != TokenOperator {
				continue
			}
			switch w.Text {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				depth--
			case "=":
				if depth == 0 {
					equals = append(equals, i)
				}
			}
		}
		if len(equals) == 0 {
			continue
		}

		s.Kind, s.Targets = StmtAssign, len(equals)
		if named && equals[0] == 1 {
			s.Name = part[0].Text
		}
		value, err := parseValue(part[equals[len(equals)-1]+1:], s.Line)
		if err != nil {
			return nil, err
		}
		s.Value = value
	}

	return out, nil
}

// ExprKind is which kind of expression an Expr is, as far as reading an API goes.
type ExprKind int

// The kinds of expression.
const (
	ExprOther     ExprKind = iota // anything an API does not depend on: a sum, a lambda, a comprehension...
	ExprName                      // a name
	ExprAttribute                 // something.name
	ExprSubscript                 // something[slice]
	ExprCall                      // something(arguments)
	ExprOr                        // a | b
	ExprTuple                     // a, b
	ExprText                      // a string that is text, not bytes, and not formatted
	ExprConstant                  // any other constant: a number, bytes, None, True, False or ...
	ExprList                      // [a, b]
	ExprSet                       // {a, b}
	ExprDict                      // {a: b}, each entry an ExprPair or an ExprSpread
	ExprPair                      // one entry of a dictionary: its key and its value, in Parts
	ExprSpread                    // **value inside a dictionary: every entry of another one
	ExprFormatted                 // a formatted string, f"{DOMAIN}/list": its text as written, braces and all
)

// Expr is one expression, with the expressions it is made of.
type Expr struct {
	Kind     ExprKind
	Name     string     // a name, or the last part of an attribute
	Text     string     // what a string that is text holds
	Truthy   bool       // whether a constant counts as true
	Written  string     // a constant as it is written: a number, None, True or False, and "" for ... and bytes
	Of       *Expr      // what an attribute, subscript or call is of
	Parts    []*Expr    // a subscript's slice, a call's positional arguments, the two sides of a |, a tuple's elements
	Keywords []Argument // a call's keyword arguments
	Inside   []*Expr    // whatever else an expression holds, so that a walk over everything meets it
}

// Argument is a keyword argument of a call: name=value, or **value with no name.
type Argument struct {
	Name  string
	Value *Expr
}

// NameOf is the plain name an expression refers to: a name, or the last part of a dotted one. It is "" for anything else.
func NameOf(e *Expr) string {
	if e != nil && (e.Kind == ExprName || e.Kind == ExprAttribute) {
		return e.Name
	}

	return ""
}

// ParseTokens reads an expression from its tokens, which may be a tuple written without brackets. The line is the statement's, for an error to
// name when there are no tokens to say where.
func ParseTokens(words []Token, line int) (*Expr, error) {
	p := &exprParser{words: words, line: line}
	e, err := p.list()
	if err != nil {
		return nil, err
	}
	if !p.done() {
		return nil, p.wrong("where the expression should end")
	}

	return e, nil
}

// parseValue reads what is assigned to something, an expression or a yield, from the statement on line.
func parseValue(words []Token, line int) (*Expr, error) {
	if len(words) > 0 && words[0].Kind == TokenName && words[0].Text == "yield" {
		p := &exprParser{words: words, line: line}
		e, err := p.yield()
		if err == nil && !p.done() {
			err = p.wrong("where the yield should end")
		}

		return e, err
	}

	return ParseTokens(words, line)
}

// ParseExpr reads one expression written as text, as a type that is named before it is made is: "PoolEntry".
func ParseExpr(text string) (*Expr, error) {
	lines, err := Tokenize(text)
	if err != nil {
		return nil, err
	}
	if len(lines) != 1 {
		return nil, errors.New("not one expression")
	}

	return ParseTokens(lines[0].Tokens, 1)
}

// exprParser reads an expression from its tokens.
type exprParser struct {
	words []Token
	at    int
	line  int // the statement's, for an error where there are no tokens to say where
}

func (p *exprParser) done() bool {
	return p.at >= len(p.words)
}

// is says whether the next token is this operator or keyword.
func (p *exprParser) is(texts ...string) bool {
	return !p.done() && (p.words[p.at].Kind == TokenOperator || p.words[p.at].Kind == TokenName) && slices.Contains(texts, p.words[p.at].Text)
}

// take steps over the next token when it is this operator or keyword, and says whether it was.
func (p *exprParser) take(text string) bool {
	if p.is(text) {
		p.at++

		return true
	}

	return false
}

func (p *exprParser) expect(text string) error {
	if !p.take(text) {
		return p.wrong("where " + text + " should be")
	}

	return nil
}

// wrong is an error at the next token.
func (p *exprParser) wrong(what string) error {
	if p.done() {
		if len(p.words) == 0 {
			return fmt.Errorf("line %d: nothing %s", p.line, what)
		}

		return fmt.Errorf("line %d: the end %s", p.words[len(p.words)-1].Line, what)
	}

	return fmt.Errorf("line %d: %q %s", p.words[p.at].Line, p.words[p.at].Text, what)
}

// ends is whether the next token ends a list of expressions: the end, a closing bracket, or what an assignment or slice goes on with.
func (p *exprParser) ends() bool {
	return p.done() || p.is(")", "]", "}", "=", ":", "in")
}

// list reads expressions that commas part, as a tuple when there is more than one or a comma after the one.
func (p *exprParser) list() (*Expr, error) {
	first, err := p.starred()
	if err != nil {
		return nil, err
	}
	if !p.is(",") {
		return first, nil
	}

	tuple := &Expr{Kind: ExprTuple, Parts: []*Expr{first}}
	for p.take(",") && !p.ends() {
		e, err := p.starred()
		if err != nil {
			return nil, err
		}
		tuple.Parts = append(tuple.Parts, e)
	}

	return tuple, nil
}

// starred reads an expression that may be unpacked with *.
func (p *exprParser) starred() (*Expr, error) {
	if p.take("*") {
		e, err := p.or()
		if err != nil {
			return nil, err
		}

		return &Expr{Inside: []*Expr{e}}, nil
	}

	return p.named()
}

// named reads an expression that may be given a name as it is worked out: name := value.
func (p *exprParser) named() (*Expr, error) {
	if p.at+1 < len(p.words) && p.words[p.at].Kind == TokenName && p.words[p.at+1].Text == ":=" {
		p.at += 2
		e, err := p.expression()
		if err != nil {
			return nil, err
		}

		return &Expr{Inside: []*Expr{e}}, nil
	}

	return p.expression()
}

// expression reads one expression: a lambda, a conditional one, or anything less.
func (p *exprParser) expression() (*Expr, error) {
	if p.take("lambda") {
		// its parameters are stepped over, to the colon its body follows
		for depth := 0; !p.done() && (depth > 0 || !p.is(":")); p.at++ {
			switch {
			case p.is("(", "[", "{"):
				depth++
			case p.is(")", "]", "}"):
				depth--
			}
		}
		if err := p.expect(":"); err != nil {
			return nil, err
		}
		body, err := p.expression()
		if err != nil {
			return nil, err
		}

		return &Expr{Inside: []*Expr{body}}, nil
	}

	e, err := p.disjunction()
	if err != nil || !p.take("if") {
		return e, err
	}

	condition, err := p.disjunction()
	if err != nil {
		return nil, err
	}
	if err := p.expect("else"); err != nil {
		return nil, err
	}
	otherwise, err := p.expression()
	if err != nil {
		return nil, err
	}

	return &Expr{Inside: []*Expr{e, condition, otherwise}}, nil
}

// disjunction reads a or b, and anything less.
func (p *exprParser) disjunction() (*Expr, error) {
	return p.joined(p.conjunction, "or")
}

// conjunction reads a and b, and anything less.
func (p *exprParser) conjunction() (*Expr, error) {
	return p.joined(p.inversion, "and")
}

// inversion reads not a, and anything less.
func (p *exprParser) inversion() (*Expr, error) {
	if p.take("not") {
		e, err := p.inversion()
		if err != nil {
			return nil, err
		}

		return &Expr{Inside: []*Expr{e}}, nil
	}

	return p.comparison()
}

// comparison reads a < b, a in b, a is not b and the like, and anything less.
func (p *exprParser) comparison() (*Expr, error) {
	e, err := p.or()
	if err != nil {
		return nil, err
	}
	for p.is("<", ">", "==", ">=", "<=", "!=", "in", "not", "is") {
		switch {
		case p.take("not"):
			if err := p.expect("in"); err != nil {
				return nil, err
			}
		case p.take("is"):
			p.take("not")
		default:
			p.at++
		}

		right, err := p.or()
		if err != nil {
			return nil, err
		}
		e = &Expr{Inside: []*Expr{e, right}}
	}

	return e, nil
}

// or reads a | b, which is how a type that is one of several is written, and anything less.
func (p *exprParser) or() (*Expr, error) {
	e, err := p.xor()
	if err != nil {
		return nil, err
	}
	for p.take("|") {
		right, err := p.xor()
		if err != nil {
			return nil, err
		}
		e = &Expr{Kind: ExprOr, Parts: []*Expr{e, right}}
	}

	return e, nil
}

func (p *exprParser) xor() (*Expr, error) {
	return p.joined(p.and, "^")
}

func (p *exprParser) and() (*Expr, error) {
	return p.joined(p.shift, "&")
}

func (p *exprParser) shift() (*Expr, error) {
	return p.joined(p.sum, "<<", ">>")
}

func (p *exprParser) sum() (*Expr, error) {
	return p.joined(p.term, "+", "-")
}

func (p *exprParser) term() (*Expr, error) {
	return p.joined(p.factor, "*", "/", "//", "%", "@")
}

// joined reads expressions of one kind joined by any of these operators, which an API does not depend on.
func (p *exprParser) joined(next func() (*Expr, error), ops ...string) (*Expr, error) {
	e, err := next()
	if err != nil {
		return nil, err
	}
	for p.is(ops...) {
		p.at++
		right, err := next()
		if err != nil {
			return nil, err
		}
		e = &Expr{Inside: []*Expr{e, right}}
	}

	return e, nil
}

// factor reads -a, +a, ~a, a ** b, await a, and anything less.
func (p *exprParser) factor() (*Expr, error) {
	if p.is("-", "+", "~") {
		p.at++
		e, err := p.factor()
		if err != nil {
			return nil, err
		}

		return &Expr{Inside: []*Expr{e}}, nil
	}

	waited := p.take("await")
	e, err := p.primary()
	if err != nil {
		return nil, err
	}
	if waited {
		e = &Expr{Inside: []*Expr{e}}
	}
	if p.take("**") {
		power, err := p.factor()
		if err != nil {
			return nil, err
		}
		e = &Expr{Inside: []*Expr{e, power}}
	}

	return e, nil
}

// primary reads a value with what follows it: .name, a call, a subscript.
func (p *exprParser) primary() (*Expr, error) {
	e, err := p.atom()
	if err != nil {
		return nil, err
	}

	for {
		switch {
		case p.take("."):
			if p.done() || p.words[p.at].Kind != TokenName {
				return nil, p.wrong("where a name should follow a dot")
			}
			e = &Expr{Kind: ExprAttribute, Name: p.words[p.at].Text, Of: e}
			p.at++

		case p.take("("):
			call := &Expr{Kind: ExprCall, Of: e}
			if err := p.arguments(call); err != nil {
				return nil, err
			}
			e = call

		case p.take("["):
			slice, err := p.slices()
			if err != nil {
				return nil, err
			}
			if err := p.expect("]"); err != nil {
				return nil, err
			}
			e = &Expr{Kind: ExprSubscript, Of: e, Parts: []*Expr{slice}}

		default:
			return e, nil
		}
	}
}

// arguments reads a call's arguments, and the bracket that ends them.
func (p *exprParser) arguments(call *Expr) error {
	for !p.take(")") {
		switch {
		case p.take("**"):
			e, err := p.expression()
			if err != nil {
				return err
			}
			call.Keywords = append(call.Keywords, Argument{Value: e})

		case p.at+1 < len(p.words) && p.words[p.at].Kind == TokenName && p.words[p.at+1].Text == "=":
			name := p.words[p.at].Text
			p.at += 2
			e, err := p.expression()
			if err != nil {
				return err
			}
			call.Keywords = append(call.Keywords, Argument{Name: name, Value: e})

		default:
			e, err := p.starred()
			if err != nil {
				return err
			}
			if p.is("for", "async") {
				if e, err = p.comprehension(e); err != nil {
					return err
				}
			}
			call.Parts = append(call.Parts, e)
		}

		if !p.take(",") && !p.is(")") {
			return p.wrong("where a comma or ) should be")
		}
	}

	return nil
}

// slices reads what is between a subscript's brackets: one slice or expression, or several as a tuple.
func (p *exprParser) slices() (*Expr, error) {
	var items []*Expr
	trailing := false
	for !p.is("]") {
		item, err := p.slice()
		if err != nil {
			return nil, err
		}
		items = append(items, item)

		if trailing = p.take(","); !trailing {
			break
		}
	}

	switch {
	case len(items) == 0:
		return nil, p.wrong("where a subscript should be")
	case len(items) == 1 && !trailing:
		return items[0], nil
	default:
		return &Expr{Kind: ExprTuple, Parts: items}, nil
	}
}

// slice reads one slice, a:b:c with any part left out, or an expression.
func (p *exprParser) slice() (*Expr, error) {
	var parts []*Expr
	if !p.is(":") {
		e, err := p.starred()
		if err != nil {
			return nil, err
		}
		if !p.is(":") {
			return e, nil
		}
		parts = append(parts, e)
	}

	for range 2 {
		if !p.take(":") {
			break
		}
		if !p.is(":", ",", "]") {
			e, err := p.expression()
			if err != nil {
				return nil, err
			}
			parts = append(parts, e)
		}
	}

	return &Expr{Inside: parts}, nil
}

// comprehension reads the fors and ifs that follow the first expression of a comprehension.
func (p *exprParser) comprehension(first *Expr) (*Expr, error) {
	e := &Expr{Inside: []*Expr{first}}
	for p.is("for", "async") {
		p.take("async")
		if err := p.expect("for"); err != nil {
			return nil, err
		}

		for {
			target, err := p.starredOr()
			if err != nil {
				return nil, err
			}
			e.Inside = append(e.Inside, target)
			if !p.take(",") || p.is("in") {
				break
			}
		}
		if err := p.expect("in"); err != nil {
			return nil, err
		}
		iterable, err := p.disjunction()
		if err != nil {
			return nil, err
		}
		e.Inside = append(e.Inside, iterable)

		for p.take("if") {
			condition, err := p.disjunction()
			if err != nil {
				return nil, err
			}
			e.Inside = append(e.Inside, condition)
		}
	}

	return e, nil
}

// starredOr reads what a comprehension's for names: a | b and anything less, which stops before its in, or that unpacked with *.
func (p *exprParser) starredOr() (*Expr, error) {
	starred := p.take("*")
	e, err := p.or()
	if err != nil || !starred {
		return e, err
	}

	return &Expr{Inside: []*Expr{e}}, nil
}

// yield reads yield, yield value and yield from value.
func (p *exprParser) yield() (*Expr, error) {
	if err := p.expect("yield"); err != nil {
		return nil, err
	}
	if p.take("from") {
		e, err := p.expression()
		if err != nil {
			return nil, err
		}

		return &Expr{Inside: []*Expr{e}}, nil
	}
	if p.ends() {
		return &Expr{}, nil
	}
	e, err := p.list()
	if err != nil {
		return nil, err
	}

	return &Expr{Inside: []*Expr{e}}, nil
}

// atom reads a value on its own: a name, a constant, or something in brackets.
func (p *exprParser) atom() (*Expr, error) {
	if p.done() {
		return nil, p.wrong("where a value should be")
	}

	w := p.words[p.at]
	switch {
	case w.Kind == TokenNumber:
		p.at++

		return &Expr{Kind: ExprConstant, Written: w.Text, Truthy: nonZero(w.Text)}, nil

	case w.Kind == TokenString:
		return p.strings()

	case p.take("None"):
		return &Expr{Kind: ExprConstant, Written: "None"}, nil

	case p.take("False"):
		return &Expr{Kind: ExprConstant, Written: "False"}, nil

	case p.take("True"):
		return &Expr{Kind: ExprConstant, Written: "True", Truthy: true}, nil

	case w.Kind == TokenName && !keywords[w.Text]:
		p.at++

		return &Expr{Kind: ExprName, Name: w.Text}, nil

	case p.take("..."):
		return &Expr{Kind: ExprConstant, Truthy: true}, nil

	case p.take("("):
		if p.take(")") {
			return &Expr{Kind: ExprTuple}, nil
		}
		if p.is("yield") {
			e, err := p.yield()
			if err != nil {
				return nil, err
			}

			return e, p.expect(")")
		}

		first, err := p.starred()
		if err != nil {
			return nil, err
		}
		e := first
		switch {
		case p.is("for", "async"):
			if e, err = p.comprehension(first); err != nil {
				return nil, err
			}
		case p.is(","):
			e = &Expr{Kind: ExprTuple, Parts: []*Expr{first}}
			for p.take(",") && !p.is(")") {
				next, err := p.starred()
				if err != nil {
					return nil, err
				}
				e.Parts = append(e.Parts, next)
			}
		}

		return e, p.expect(")")

	case p.take("["):
		return p.collection("]")

	case p.take("{"):
		return p.collection("}")
	}

	return nil, p.wrong("where a value should be")
}

// nonZero is whether a number as written is anything but zero, which is whether Python counts it as true.
func nonZero(written string) bool {
	number := strings.ToLower(written)
	if hex, ok := strings.CutPrefix(number, "0x"); ok {
		return strings.ContainsAny(hex, "123456789abcdef")
	}

	// what follows an e is a power of ten, which makes nothing of a zero
	number, _, _ = strings.Cut(number, "e")

	return strings.ContainsAny(number, "123456789")
}

// collection reads a list, set or dictionary, or a comprehension of one, and the bracket that ends it. A comprehension is left as ExprOther,
// since what it holds is only known when it runs.
func (p *exprParser) collection(end string) (*Expr, error) {
	e := &Expr{Kind: ExprList}
	if end == "}" {
		e.Kind = ExprDict
	}

	for !p.take(end) {
		var item *Expr
		var err error
		spread := p.take("**")
		if spread {
			item, err = p.or()
		} else {
			item, err = p.starred()
		}
		if err != nil {
			return nil, err
		}

		switch {
		case spread:
			item = &Expr{Kind: ExprSpread, Of: item}
		case end == "}" && p.take(":"):
			var value *Expr
			if value, err = p.expression(); err != nil {
				return nil, err
			}
			item = &Expr{Kind: ExprPair, Parts: []*Expr{item, value}}
		case end == "}":
			e.Kind = ExprSet
		}
		if p.is("for", "async") {
			if item, err = p.comprehension(item); err != nil {
				return nil, err
			}
			e.Kind = ExprOther
		}
		e.Inside = append(e.Inside, item)

		if !p.take(",") && !p.is(end) {
			return nil, p.wrong("where a comma or " + end + " should be")
		}
	}

	return e, nil
}

// strings reads strings written one after another, which Python joins into one.
func (p *exprParser) strings() (*Expr, error) {
	joined := &Expr{Kind: ExprText}
	for !p.done() && p.words[p.at].Kind == TokenString {
		text, kind := stringValue(p.words[p.at].Text)
		p.at++

		switch {
		case kind == ExprOther || joined.Kind == ExprOther:
			joined.Kind = ExprOther
		case kind == ExprConstant:
			joined.Kind, joined.Truthy = ExprConstant, joined.Truthy || text != ""
		case kind == ExprFormatted || joined.Kind == ExprFormatted:
			// plain text joined to a formatted string has its braces doubled, as a formatted string writes a brace
			if joined.Kind == ExprText {
				joined.Text = doubleBraces(joined.Text)
			}
			if kind == ExprText {
				text = doubleBraces(text)
			}
			joined.Kind = ExprFormatted
			joined.Text += text
		default:
			joined.Text += text
		}
	}

	return joined, nil
}

// doubleBraces writes a text's braces as a formatted string writes them.
func doubleBraces(text string) string {
	return strings.NewReplacer("{", "{{", "}", "}}").Replace(text)
}

// stringValue is what a string as written holds, and whether it is text (ExprText), bytes (ExprConstant), formatted (ExprFormatted, its text
// kept as written) or a template, which is worked out only when it runs (ExprOther).
func stringValue(written string) (string, ExprKind) {
	prefixed := strings.IndexAny(written, `"'`)
	prefix := strings.ToLower(written[:prefixed])
	quote := 1
	if strings.HasPrefix(written[prefixed:], `"""`) || strings.HasPrefix(written[prefixed:], `'''`) {
		quote = 3
	}
	held := written[prefixed+quote : len(written)-quote]

	if strings.Contains(prefix, "t") {
		return "", ExprOther
	}
	if !strings.Contains(prefix, "r") {
		held = unescape(held)
	}
	if strings.Contains(prefix, "f") {
		return held, ExprFormatted
	}
	if strings.Contains(prefix, "b") {
		return held, ExprConstant
	}

	return held, ExprText
}

// unescape is what a string's backslashes stand for, for the ones a name or a type might be written with.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}

	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			out.WriteByte(s[i])

			continue
		}

		i++
		switch c := s[i]; c {
		case '\n':
		case 'n':
			out.WriteByte('\n')
		case 't':
			out.WriteByte('\t')
		case 'r':
			out.WriteByte('\r')
		case '\\', '\'', '"':
			out.WriteByte(c)
		default:
			out.WriteByte('\\')
			out.WriteByte(c)
		}
	}

	return out.String()
}

// Walk is every expression inside one, itself first, in the order Python's ast.walk meets them: all those of one depth before any deeper.
func Walk(e *Expr) []*Expr {
	var all []*Expr
	for todo := []*Expr{e}; len(todo) > 0; {
		e := todo[0]
		todo = todo[1:]
		if e == nil {
			continue
		}
		all = append(all, e)

		todo = append(todo, e.Of)
		todo = append(todo, e.Parts...)
		for _, k := range e.Keywords {
			todo = append(todo, k.Value)
		}
		todo = append(todo, e.Inside...)
	}

	return all
}
