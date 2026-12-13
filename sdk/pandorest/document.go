package main

// document.go writes what the scan found as the list of methods pandorest reads for a server that is talked to over a socket.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/workarounds"
	"github.com/katbyte/pandorest/python"
	"github.com/katbyte/pandorest/shapes"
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

// methods is every command the scan found as the list of methods. What each answers is left to the import, which types it from what a real
// Home Assistant was seen to answer (workarounds/answers.go).
func (s *scan) methods() (map[string]*method, error) {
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

		out[c.Name] = m
	}

	return out, nil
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

	methods, err := s.methods()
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
