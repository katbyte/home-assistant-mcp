package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/shapes"
)

// as is a value as the kind asked for, or that kind's zero value when it is another.
func as[T any](v any) T {
	got, ok := v.(T)
	if !ok {
		var none T

		return none
	}

	return got
}

// at is the value at a path of keys in a document, or nil.
func at(doc any, keys ...string) any {
	for _, key := range keys {
		doc = as[map[string]any](doc)[key]
	}

	return doc
}

// yes reports whether the value at a path of keys in a document is true.
func yes(doc any, keys ...string) bool {
	return as[bool](at(doc, keys...))
}

// written is a document as it is read back from the file it is written to.
func written(t *testing.T, views []view, answers shapes.File) map[string]any {
	t.Helper()

	doc, err := webDocument(views, "2026.12.1", answers)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}

	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}

	return out
}

func TestAnAddressIsWrittenAsADocumentWritesOne(t *testing.T) {
	t.Parallel()

	for path, want := range map[string][2]string{
		"/api/states/{entity_id}":                            {"/api/states/{entity_id}", "states"},
		"/api/hassio_ingress/{token}/{path:.*}":              {"/api/hassio_ingress/{token}/{path}", "hassio_ingress"},
		"/api/esphome/ffmpeg_proxy/{device_id}/{filename}":   {"/api/esphome/ffmpeg_proxy/{device_id}/{filename}", "esphome"},
		"/api/image/serve/{image_id}/{filename:[a-f0-9]{4}}": {"/api/image/serve/{image_id}/{filename}", "image"},
		"/auth/token":    {"/auth/token", "auth"},
		"/manifest.json": {"/manifest.json", "manifest_json"},
		"/.well-known/oauth-authorization-server": {"/.well-known/oauth-authorization-server", "well_known"},
		"/api/":           {"/api/", "api"},
		"/api/{username}": {"/api/{username}", "api"},
	} {
		if got := [2]string{webPath(path), webGroup(webPath(path))}; got != want {
			t.Errorf("%s is written %q in group %q, want %q in %q", path, got[0], got[1], want[0], want[1])
		}
	}
}

func TestTheDocumentSaysWhatEachVerbTakesAndAnswers(t *testing.T) {
	t.Parallel()

	doc := written(t, []view{
		{Path: "/api/things/{thing_id:\\d+}", Class: "ThingView", Source: "thing.py:3", Verbs: []verb{
			{Verb: "get", Query: []string{"since"}, JSON: true},
			{Verb: "post", Admin: true, Body: true, Fields: []field{{Name: "name", Required: true, Schema: &shape{Type: "string"}}, {Name: "size", Schema: &shape{Type: "integer"}}}},
			{Verb: "put", Body: true, More: true, Fields: []field{{Name: "client_id", Required: true, Schema: &shape{Type: "string"}}}},
			{Verb: "patch", Body: true, JSON: true, Also: []int{201, 204}},
			{Verb: "delete", Upload: true},
		}},
		{Path: "/auth/token", Class: "TokenView", Source: "auth.py:9", Open: true, Verbs: []verb{{Verb: "post", Form: true, JSON: true}}},
		{Path: "/api/things/files/{folder}/{path:.+}", Class: "FilesView", Source: "thing.py:40", Verbs: []verb{{Verb: "get", Raw: true}, {Verb: "post", Raw: true, Headers: []header{{Name: "X-Thing-Content", Required: true}}}}},
	}, shapes.File{
		"GET /api/things/{thing_id}": {Kinds: []string{shapes.Object}, Fields: map[string]*shapes.Shape{"name": {Kinds: []string{shapes.String}}}},
		// the source reads as if this one answers JSON, and a real server was seen to answer a file
		"POST /auth/token": {Kinds: []string{shapes.NotJSON}},
	})

	thing := at(doc, "paths", "/api/things/{thing_id}")
	if thing == nil {
		t.Fatalf("the document has paths %v, want the thing's without what its id may hold", at(doc, "paths"))
	}

	// a seen answer is described, and a name read from the query is a parameter beside the one in the address
	if got := at(thing, "get", "responses", "200", "content", "application/json", "schema", "title"); got != "GetThingsThingIdAnswer" {
		t.Errorf("the answer's record is named %v", got)
	}
	if got := at(thing, "get", "responses", "200", "content", "application/json", "schema", "properties", "name", "type"); got != "string" {
		t.Errorf("the answer seen from a real server is described as %v", at(thing, "get", "responses", "200"))
	}
	parameters := as[[]any](at(thing, "get", "parameters"))
	if len(parameters) != 2 || at(parameters[0], "in") != "path" || at(parameters[0], "name") != "thing_id" || at(parameters[1], "in") != "query" || at(parameters[1], "name") != "since" {
		t.Errorf("get takes %v, want the id in the address and since in the query", parameters)
	}

	// fields the source names are a record with them, and the ones it requires are required
	body := at(thing, "post", "requestBody", "content", "application/json", "schema")
	if required := as[[]any](at(body, "required")); len(required) != 1 || required[0] != "name" || at(body, "properties", "size", "type") != "integer" {
		t.Errorf("post takes %v, want name required and size a whole number", body)
	}
	if !yes(thing, "post", "x-admin") || !strings.Contains(as[string](at(thing, "post", "description")), "administrators only") {
		t.Errorf("post is not marked as for administrators only: %v", at(thing, "post"))
	}

	// a body that may hold more is a record of anything that says what it has to hold
	if body := at(thing, "put", "requestBody", "content", "application/json", "schema"); !yes(body, "additionalProperties") || at(body, "properties") != nil {
		t.Errorf("put takes %v, want a record of anything", body)
	}
	if said := as[string](at(thing, "put", "description")); !strings.Contains(said, "has to hold client_id") {
		t.Errorf("put is described as %q, want what its body has to hold", said)
	}
	if body := at(thing, "patch", "requestBody", "content", "application/json", "schema"); !yes(body, "additionalProperties") {
		t.Errorf("patch takes %v, want a record of anything", body)
	}

	// made answers what the usual status does, and done with nothing to say answers nothing
	if at(thing, "patch", "responses", "201", "content", "application/json") == nil || at(thing, "patch", "responses", "204") == nil || at(thing, "patch", "responses", "204", "content") != nil {
		t.Errorf("patch answers %v, want 201 as 200 and 204 with nothing", at(thing, "patch", "responses"))
	}

	// an upload is a file, a form is a form, and an answer nothing says is JSON is bytes
	if at(thing, "delete", "requestBody", "content", "multipart/form-data") == nil || at(thing, "delete", "responses", "200", "content", "application/octet-stream") == nil {
		t.Errorf("delete is %v, want an upload answered with bytes", at(thing, "delete"))
	}
	token := at(doc, "paths", "/auth/token", "post")
	if at(token, "requestBody", "content", "application/x-www-form-urlencoded") == nil || at(token, "responses", "200", "content", "application/octet-stream") == nil {
		t.Errorf("the token address is %v, want a form answered with the file a real server was seen to answer", token)
	}

	// the part of an address that takes the rest of a path is marked as one, and the part before it is not
	files := as[[]any](at(doc, "paths", "/api/things/files/{folder}/{path}", "get", "parameters"))
	if len(files) != 2 || at(files[0], "x-rest-of-path") != nil || !yes(files[1], "x-rest-of-path") {
		t.Errorf("the files address takes %v, want its last part marked as the rest of the path", files)
	}

	// a body read as it comes is bytes, and a header of Home Assistant's own is a parameter
	sound := at(doc, "paths", "/api/things/files/{folder}/{path}", "post")
	headers := as[[]any](at(sound, "parameters"))
	if at(sound, "requestBody", "content", "application/octet-stream") == nil || len(headers) != 3 || at(headers[2], "in") != "header" || at(headers[2], "name") != "X-Thing-Content" || !yes(headers[2], "required") {
		t.Errorf("the address that takes sound is %v, want bytes and a header it has to be sent", sound)
	}

	if at(doc, "paths", "/api/things/files/{folder}/{path}", "get", "requestBody") != nil {
		t.Error("a GET was given a body, which the function it shares with the other verbs reads")
	}

	// one anyone may ask needs no login, and the rest need the token
	if open, isList := at(token, "security").([]any); !isList || len(open) != 0 {
		t.Errorf("the token address needs %v, want no login", at(token, "security"))
	}
	if at(thing, "get", "security") != nil || at(doc, "components", "securitySchemes", "bearerAuth", "scheme") != "bearer" {
		t.Error("the rest of the document does not need a bearer token")
	}
	if tags := as[[]any](at(doc, "tags")); len(tags) != 2 || at(tags[0], "name") != "auth" || at(tags[1], "name") != "things" {
		t.Errorf("the groups are %v, want auth and things", at(doc, "tags"))
	}
}

func TestTwoViewsAtOneAddressAndVerbAreRefused(t *testing.T) {
	t.Parallel()

	_, err := webDocument([]view{
		{Path: "/api/thing/{id}", Class: "OneView", Source: "a.py:1", Verbs: []verb{{Verb: "get"}}},
		{Path: "/api/thing/{id:.+}", Class: "OtherView", Source: "b.py:1", Verbs: []verb{{Verb: "get"}}},
	}, "2026.12.1", nil)
	if err == nil || !strings.Contains(err.Error(), "GET /api/thing/{id} is answered by two views, the second OtherView at b.py:1") {
		t.Fatalf("the document = %v, want it refused naming the second view", err)
	}
}
