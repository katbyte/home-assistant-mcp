package main

// webdoc.go writes the web API the source declares as an OpenAPI document, which is what pandorest generates sdk/homeassistantweb from.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/shapes"
	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/workarounds"
)

// webService is the name the web API's documents and generated package go by.
const webService = workarounds.WebService

// constrained matches a part of an address that says what it may hold, {token:[a-f0-9]+}, which a document writes as {token}.
var constrained = regexp.MustCompile(`\{(\w+):[^{}]*(?:\{[^{}]*\}[^{}]*)*\}`)

// theRest matches a part of an address that takes the rest of a path, slashes and all: {path:.+}.
var theRest = regexp.MustCompile(`\{(\w+):\.[+*]\}`)

// inBraces matches a name in braces in an address as a document writes it.
var inBraces = regexp.MustCompile(`\{(\w+)\}`)

// notWord matches whatever a group's name cannot hold.
var notWord = regexp.MustCompile(`\W+`)

// webPath is a view's address as a document writes it.
func webPath(path string) string {
	return constrained.ReplaceAllString(path, "{$1}")
}

// webGroup is the group an address is put in: what comes after /api/, or the first part of an address that is not under it.
func webGroup(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if parts[0] == "api" && len(parts) > 1 {
		parts = parts[1:]
	}

	name := strings.Trim(notWord.ReplaceAllString(parts[0], "_"), "_")
	if name == "" || strings.HasPrefix(parts[0], "{") {
		return "api"
	}

	return name
}

// webTitle is what the records of an answer are named after: GetStatesEntityIdAnswer for GET /api/states/{entity_id}.
func webTitle(verb, path string) string {
	var out strings.Builder
	for _, word := range strings.FieldsFunc(verb+"_"+strings.TrimPrefix(path, "/api"), func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) || r == '_' }) {
		out.WriteString(strings.ToUpper(word[:1]) + word[1:])
	}

	return out.String() + "Answer"
}

// webKey is what a verb at an address is known by in the file of answers: GET /api/states/{entity_id}.
func webKey(verb, path string) string {
	return strings.ToUpper(verb) + " " + webPath(path)
}

// webAnswersFile is the file the shapes of the web API's answers are kept in.
func webAnswersFile(dir, release string) string {
	return filepath.Join(dir, webService+"-answers-"+release+".json")
}

// schema is a described value as an OpenAPI document writes it, with every record in it written where it sits.
func schema(d *described) map[string]any {
	return schemaIn(d, nil)
}

// schemaIn is a described value as an OpenAPI document writes it. A record several places answer is written once into shared, under its
// title, and referred to from each place; with no shared it is written where it sits like any other.
func schemaIn(d *described, shared map[string]any) map[string]any {
	out := map[string]any{}
	if d == nil {
		return out
	}

	if d.shared && shared != nil && len(d.Properties) > 0 {
		if _, written := shared[d.Title]; !written {
			// held before it is written, so a record that holds itself ends
			shared[d.Title] = map[string]any{}
			whole := *d
			whole.shared = false
			shared[d.Title] = schemaIn(&whole, shared)
		}

		return map[string]any{"$ref": "#/components/schemas/" + d.Title}
	}

	// a value or null is that value, marked as one that may be null
	var choices []*described
	nullable := false
	for _, choice := range d.AnyOf {
		if choice.Type == "null" {
			nullable = true

			continue
		}
		choices = append(choices, choice)
	}
	switch {
	case len(choices) == 1:
		out = schemaIn(choices[0], shared)
	case len(choices) > 1:
		anyOf := make([]any, 0, len(choices))
		for _, choice := range choices {
			anyOf = append(anyOf, schemaIn(choice, shared))
		}
		out["anyOf"] = anyOf
	}
	if nullable {
		out["nullable"] = true
	}

	if d.Type != "" && d.Type != "null" {
		out["type"] = d.Type
	}
	if d.Title != "" {
		out["title"] = d.Title
	}
	if d.Format != "" {
		out["format"] = d.Format
	}
	if len(d.Enum) > 0 {
		out["enum"] = d.Enum
	}
	if d.Items != nil {
		out["items"] = schemaIn(d.Items, shared)
	}
	if d.AdditionalProperties != nil {
		out["additionalProperties"] = schemaIn(d.AdditionalProperties, shared)
	}

	if len(d.Properties) > 0 {
		properties := map[string]any{}
		var required []string
		for name, property := range d.Properties {
			properties[name] = schemaIn(property, shared)
			if property.Required != nil && *property.Required {
				required = append(required, name)
			}
		}
		out["properties"] = properties
		if len(required) > 0 {
			slices.Sort(required)
			out["required"] = required
		}
	}

	return out
}

// webDocument is the views as an OpenAPI document. answers is what a real Home Assistant was seen to answer, by webKey.
func webDocument(views []view, release string, answers shapes.File) (map[string]any, error) {
	paths := map[string]any{}
	// the records several addresses answer, each written once
	shared := map[string]any{}
	groups := map[string]bool{}
	var clashes []string

	for _, v := range views {
		path := webPath(v.Path)
		at, known := paths[path].(map[string]any)
		if !known {
			at = map[string]any{}
			paths[path] = at
		}

		var rest []string
		for _, found := range theRest.FindAllStringSubmatch(v.Path, -1) {
			rest = append(rest, found[1])
		}

		var parameters []any
		for _, found := range inBraces.FindAllStringSubmatch(path, -1) {
			parameter := map[string]any{"name": found[1], "in": "path", "required": true, "schema": map[string]any{"type": "string"}}
			if slices.Contains(rest, found[1]) {
				parameter["description"] = "The rest of the path, which may hold slashes."
				parameter["x-rest-of-path"] = true
			}
			parameters = append(parameters, parameter)
		}

		for _, verb := range v.Verbs {
			if at[verb.Verb] != nil {
				clashes = append(clashes, fmt.Sprintf("%s is answered by two views, the second %s at %s", webKey(verb.Verb, v.Path), v.Class, v.Source))

				continue
			}

			group := webGroup(path)
			groups[group] = true

			described := "Declared by " + v.Class + " at " + v.Source + "."
			if verb.Admin {
				described += " For administrators only."
			}
			op := map[string]any{
				"operationId": strings.Trim(notWord.ReplaceAllString(verb.Verb+"_"+path, "_"), "_"),
				"tags":        []string{group},
				"description": described,
				"x-admin":     verb.Admin,
			}
			if v.Open {
				op["security"] = []any{}
			}

			all := slices.Clone(parameters)
			for _, name := range verb.Query {
				all = append(all, map[string]any{"name": name, "in": "query", "required": false, "schema": map[string]any{"type": "string"}})
			}
			for _, h := range verb.Headers {
				all = append(all, map[string]any{"name": h.Name, "in": "header", "required": h.Required, "schema": map[string]any{"type": "string"}})
			}
			if len(all) > 0 {
				op["parameters"] = all
			}

			switch {
			case verb.Body && len(verb.Fields) > 0 && verb.More:
				// a generated record would send only the fields it names, so this one is a record of anything, which says what it has to hold
				var must []string
				for _, f := range verb.Fields {
					if f.Required {
						must = append(must, f.Name)
					}
				}
				op["description"] = described + " The body takes any fields, and has to hold " + strings.Join(must, ", ") + "."
				op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object", "additionalProperties": true}}}}
			case verb.Body && len(verb.Fields) > 0:
				op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": schema(describe(&shape{Type: "object", Fields: verb.Fields}))}}}
			case verb.Body || verb.JSONBody:
				op["requestBody"] = map[string]any{"content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object", "additionalProperties": true}}}}
			// a function that answers several verbs reads the body for all of them, and a GET has none
			case verb.Raw && verb.Verb != "get" && !verb.JSONBody && !verb.Upload && !verb.Form:
				op["requestBody"] = map[string]any{"content": map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}}
			case verb.Form:
				op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"application/x-www-form-urlencoded": map[string]any{"schema": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}}}}
			case verb.Upload:
				op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"multipart/form-data": map[string]any{"schema": map[string]any{"type": "object", "properties": map[string]any{"file": map[string]any{"type": "string", "format": "binary"}}}}}}
			}

			answer := map[string]any{"description": "What Home Assistant answers."}
			// what a real Home Assistant was seen to answer settles it, and the source is gone by only for an address none was asked at
			file := map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}
			switch seen := answers[webKey(verb.Verb, v.Path)]; {
			case seen != nil && slices.Contains(seen.Kinds, shapes.NotJSON):
				answer["content"] = file
			case seen != nil:
				answer["content"] = map[string]any{"application/json": map[string]any{"schema": schemaIn(answered(seen, webTitle(verb.Verb, path)), shared)}}
			case verb.JSON:
				answer["content"] = map[string]any{"application/json": map[string]any{"schema": map[string]any{}}}
			default:
				answer["content"] = file
			}
			responses := map[string]any{"200": answer}
			for _, status := range verb.Also {
				// made, or taken to do later, answers what the usual status does; done with nothing to say answers nothing
				responses[strconv.Itoa(status)] = answer
				if status == http.StatusNoContent {
					responses[strconv.Itoa(status)] = map[string]any{"description": "Done, with nothing to say."}
				}
			}
			op["responses"] = responses

			at[verb.Verb] = op
		}

		if len(at) == 0 {
			delete(paths, path)
		}
	}

	if len(clashes) > 0 {
		slices.Sort(clashes)

		return nil, fmt.Errorf("%d addresses are declared twice:\n  %s", len(clashes), strings.Join(clashes, "\n  "))
	}

	tags := make([]any, 0, len(groups))
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for name := range groups {
			if !yield(name) {
				return
			}
		}
	}) {
		tags = append(tags, map[string]string{"name": name})
	}

	return map[string]any{
		"openapi":  "3.0.3",
		"info":     map[string]any{"title": "Home Assistant web API", "version": release, "description": "Every address of Home Assistant's web API, read from its source by make spec. Home Assistant publishes no such document."},
		"servers":  []any{map[string]string{"url": "/"}},
		"tags":     tags,
		"paths":    paths,
		"security": []any{map[string]any{"bearerAuth": []any{}}},
		"components": map[string]any{"schemas": shared, "securitySchemes": map[string]any{"bearerAuth": map[string]any{
			"type": "http", "scheme": "bearer", "description": "A long-lived access token, made on the profile page of whoever it is to act as.",
		}}},
	}, nil
}

// writeWeb saves the web API's document under dir, named for the release it was read from, and answers the file's name and how many of its
// answers a real Home Assistant was seen to give.
func writeWeb(views []view, release, dir string) (file string, typed int, err error) {
	answers, err := shapes.Load(webAnswersFile(dir, release))
	if err != nil {
		return "", 0, err
	}

	if err := answers.Joined(workarounds.WebRecords); err != nil {
		return "", 0, err
	}

	doc, err := webDocument(views, release, answers.Borrowed())
	if err != nil {
		return "", 0, err
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", 0, err
	}

	file = filepath.Join(dir, webService+"-openapi-"+release+".json")

	return file, len(answers), os.WriteFile(file, append(data, '\n'), 0o600) //nolint:gosec // G703: under the folder whoever runs the generator named
}
