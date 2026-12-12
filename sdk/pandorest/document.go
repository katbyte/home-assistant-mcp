package main

// document.go writes what the scan found as the list of methods pandorest reads for a server that is talked to over a socket.

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/katbyte/pandorest/python"

	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/shapes"
	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/workarounds"
)

// service is the name the documents and the generated package go by.
const service = workarounds.Service

// ungrouped is the group a command with no group of its own is generated under, get_states as c.Core.GetStates. No command of Home
// Assistant's is in a group of that name.
const ungrouped = workarounds.Ungrouped

// described is a value as the list of methods describes one: JSON Schema, with the name and whether it is needed marked on a parameter and
// on a record's field.
type described struct {
	Type                 string                `json:"type,omitempty"`
	Format               string                `json:"format,omitempty"`
	Title                string                `json:"title,omitempty"`
	Enum                 []string              `json:"enum,omitempty"`
	Items                *described            `json:"items,omitempty"`
	Properties           map[string]*described `json:"properties,omitempty"`
	AdditionalProperties *described            `json:"additionalProperties,omitempty"`
	AnyOf                []*described          `json:"anyOf,omitempty"`
	Name                 string                `json:"_name_,omitempty"`
	Required             *bool                 `json:"_required_,omitempty"`
	// shared marks a record several places answer, which the web API's document writes once under its title and refers to
	shared bool
}

// method is one command in the list of methods.
type method struct {
	Description *string      `json:"description"`
	Roles       []string     `json:"roles"`
	Accepts     []*described `json:"accepts"`
	Returns     []*described `json:"returns"`
	// Source is where the command is declared, for whoever reads the list. pandorest does not read it.
	Source string `json:"source"`
}

// className is a command's name as a type's: config/device_registry/list is ConfigDeviceRegistryList and get_states is GetStates, which is
// what the client names each one's call and answer.
func className(command string) string {
	var out strings.Builder
	for word := range strings.FieldsFuncSeq(command, func(r rune) bool { return r == '/' || r == '.' || r == '_' || r == '-' }) {
		out.WriteString(strings.ToUpper(word[:1]) + word[1:])
	}

	return out.String()
}

// fieldName is a field's name as part of a type's: area_id is AreaId.
func fieldName(field string) string {
	var out strings.Builder
	for word := range strings.FieldsFuncSeq(field, func(r rune) bool { return r == '/' || r == '_' || r == '-' || r == '.' }) {
		out.WriteString(strings.ToUpper(word[:1]) + word[1:])
	}

	return out.String()
}

// methods is every command the scan found as the list of methods, each answering what a real Home Assistant was seen to answer it with,
// where one was.
func (s *scan) methods(answers shapes.File) (map[string]*method, error) {
	out := map[string]*method{}
	for _, c := range s.commands {
		if strings.HasPrefix(c.Name, ungrouped+"/") {
			return nil, fmt.Errorf("%s (%s): a command in a group called %s, which is where the commands with no group are generated", c.Name, c.Source, ungrouped)
		}

		m := &method{Roles: []string{"user"}, Accepts: []*described{}, Returns: []*described{{Title: "result"}}, Source: c.Source}
		if c.Admin {
			m.Roles = []string{"admin"}
		}

		// a command takes its fields by name, so they are one record: the one parameter the method has
		if len(c.Fields) > 0 {
			needed := false
			fields := describe(&shape{Type: "object", Fields: c.Fields})
			for _, f := range c.Fields {
				needed = needed || f.Required
			}
			// the record is titled for its command, so that two commands that take the same fields each have a record of their own
			fields.Title, fields.Name, fields.Required = className(c.Name)+"Fields", "fields", &needed
			m.Accepts = append(m.Accepts, fields)
		}

		if seen := answers[c.Name]; seen != nil {
			m.Returns = []*described{answered(seen, className(c.Name)+"Result")}
		}

		out[c.Name] = m
	}

	return out, nil
}

// answered is a shape seen in answers as the list of methods describes it. A record is titled for where it sits, so each has a type of its
// own name, unless it is a record several places answer, which is titled the same at each so that they share one type. A place seen as
// nothing, or as more than one kind of value, is left untyped.
func answered(seen *shapes.Shape, title string) *described {
	out := &described{}
	if seen.Any {
		return out
	}
	if seen.Record != "" {
		title, out.shared = seen.Record, true
	}

	switch seen.Kind() {
	case shapes.Array:
		out.Type = "array"
		if seen.Items != nil {
			out.Items = answered(seen.Items, title+"Item")
		}

	case shapes.Object:
		out.Type = "object"
		switch {
		case seen.Keyed != nil:
			out.AdditionalProperties = answered(seen.Keyed, title+"Value")
		case len(seen.Fields) > 0:
			out.Title, out.Properties = title, map[string]*described{}
			for _, name := range slices.Sorted(maps.Keys(seen.Fields)) {
				needed := !slices.Contains(seen.Optional, name)
				property := answered(seen.Fields[name], title+fieldName(name))
				property.Name, property.Required = name, &needed
				out.Properties[name] = property
			}
		}

	case shapes.Date:
		out.Type, out.Format = shapes.String, "date-time"

	default:
		out.Type = seen.Kind()
	}

	if !seen.Null {
		return out
	}

	// a value that was null at least once is that value or null
	if out.Type == "" {
		return out
	}

	return &described{AnyOf: []*described{out, {Type: "null"}}}
}

// answersFile is where the shapes of a release's answers are kept under dir.
func answersFile(dir, release string) string {
	return filepath.Join(dir, service+"-answers-"+release+".json")
}

// describe is a shape as the list of methods describes it.
func describe(s *shape) *described {
	out := &described{Type: s.Type, Format: s.Format, Enum: s.Enum}
	if s.Items != nil && s.Items.known() {
		out.Items = describe(s.Items)
	}
	if s.Open != nil {
		out.AdditionalProperties = describe(s.Open)
	}
	for _, choice := range s.AnyOf {
		out.AnyOf = append(out.AnyOf, describe(choice))
	}

	for _, f := range s.Fields {
		if out.Properties == nil {
			out.Properties = map[string]*described{}
		}

		needed := f.Required
		property := describe(f.Schema)
		property.Title, property.Name, property.Required = f.Name, f.Name, &needed
		out.Properties[f.Name] = property
	}

	return out
}

// release is the Home Assistant release a checkout is of, as its own const.py says.
func (s *scan) release() (string, error) {
	m := s.load("homeassistant.const")
	if m == nil {
		return "", errors.New("the checkout has no homeassistant/const.py to say which release it is")
	}

	var parts []string
	for _, name := range []string{"MAJOR_VERSION", "MINOR_VERSION", "PATCH_VERSION"} {
		value := m.values[name]
		switch {
		case value != nil && value.Kind == python.ExprText:
			parts = append(parts, value.Text)
		case value != nil && value.Kind == python.ExprConstant && value.Written != "":
			parts = append(parts, value.Written)
		default:
			return "", fmt.Errorf("homeassistant/const.py does not give %s as a number or a text", name)
		}
	}

	return strings.Join(parts, "."), nil
}

// write saves the list of methods under dir, named for the release it was read from, and answers the file's name.
func (s *scan) write(dir string) (string, error) {
	release, err := s.release()
	if err != nil {
		return "", err
	}

	answers, err := shapes.Load(answersFile(dir, release))
	if err != nil {
		return "", err
	}
	s.answered = len(answers)

	if err := answers.Joined(workarounds.Records); err != nil {
		return "", err
	}

	methods, err := s.methods(answers.Borrowed())
	if err != nil {
		return "", err
	}

	data, err := json.MarshalIndent(methods, "", "  ")
	if err != nil {
		return "", err
	}

	file := filepath.Join(dir, service+"-methods-"+release+".json")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}

	return file, os.WriteFile(file, append(data, '\n'), 0o600) //nolint:gosec // G703: under the folder whoever runs the generator named
}
