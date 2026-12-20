package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
	"github.com/katbyte/pandorest/client"
)

// A flow is how Home Assistant sets something up a step at a time, as the app's dialogs do: it asks questions, offers a menu, and ends in a
// setup made, options changed, or stopped. What is here is what the integration tools share to start one, read it, and answer it.

// questionOut is one question a step asks.
type questionOut struct {
	Name        string         `json:"name"                  jsonschema:"what its answer is given by"`
	Label       string         `json:"label,omitempty"       jsonschema:"what the app calls it"`
	Description string         `json:"description,omitempty" jsonschema:"what the app says of it"`
	Required    bool           `json:"required,omitempty"`
	Kind        string         `json:"kind"                  jsonschema:"what it takes, as Home Assistant names it: text, number, boolean, entity, select, template, duration, section and more"`
	Choices     []choiceOut    `json:"choices,omitempty"     jsonschema:"what it may be, when it is one of a few"`
	Settings    map[string]any `json:"settings,omitempty"    jsonschema:"the rest of what it takes: a number's min, max and unit, the kind of entity, whether several may be given"`
	Default     any            `json:"default,omitempty"     jsonschema:"what it is if not answered; a suggestion is sent as it is unless answered \"\", which clears it"`
	Secret      bool           `json:"secret,omitempty"      jsonschema:"a password or a key: what it is now is never shown"`

	// defaulted is whether it has a default, shown or not, so that it need not be answered
	defaulted bool

	// suggestion is what the form fills its box with, shown or not, and sends when it is left alone; suggested is whether it has one
	suggestion any
	suggested  bool
}

// fieldOut is one question a step asks, or a section of more questions.
type fieldOut struct {
	questionOut

	Fields []questionOut `json:"fields,omitempty" jsonschema:"a section's own questions, answered as an object under the section's name"`
}

// choiceOut is one thing a question or a menu offers.
type choiceOut struct {
	Value any    `json:"value"`
	Label string `json:"label,omitempty"`
}

// stepOut is where a flow has got to.
type stepOut struct {
	FlowID      string      `json:"flow_id,omitempty"     jsonschema:"what integration_flow goes on with it by"`
	Integration string      `json:"integration"           jsonschema:"the integration, by domain"`
	Kind        string      `json:"kind"                  jsonschema:"form: questions to answer; menu: one to pick; done: it was set up or changed; stopped: it ended with nothing changed, as reason says; progress: it is busy, so read it again shortly; external: it waits on something done in a browser, such as signing in, which only the app can do"`
	Step        string      `json:"step,omitempty"`
	Title       string      `json:"title,omitempty"`
	Description string      `json:"description,omitempty"`
	Fields      []fieldOut  `json:"fields,omitempty"      jsonschema:"a form's questions"`
	Menu        []choiceOut `json:"menu,omitempty"        jsonschema:"a menu's options"`
	Errors      []string    `json:"errors,omitempty"      jsonschema:"what was wrong with the answers last given, to put right and answer again"`
	LastStep    bool        `json:"last_step,omitempty"   jsonschema:"answering this form finishes it"`
	Reason      string      `json:"reason,omitempty"      jsonschema:"why it stopped, or what came of it"`
	Setup       *entryOut   `json:"setup,omitempty"       jsonschema:"the setup made or changed"`

	// doing is what the flow does, as a change says it: setting up template, changing the options of Kitchen
	doing string
}

// flowWords are what an integration's flows say in English, read for one answer: each step's title, each question's label, why it stopped.
type flowWords struct {
	texts        map[string]string
	domain       string
	category     string
	placeholders map[string]string
}

// wordsFor reads what a flow's integration says of it. They are a help, not the step itself: what the server cannot give leaves the
// questions named only by their names.
func (r *registry) wordsFor(ctx context.Context, f *homeassistantweb.FlowResult, domain string, options bool) *flowWords {
	w := &flowWords{texts: map[string]string{}, domain: domain, category: "config", placeholders: f.DescriptionPlaceholders}
	if options {
		w.category = "options"
	}

	domains := []string{domain}
	if f.TranslationDomain != "" && f.TranslationDomain != domain {
		domains = append(domains, f.TranslationDomain)
	}
	for _, category := range []string{w.category, "selector"} {
		if got, err := r.ha.Frontend.GetTranslations(ctx, homeassistant.FrontendGetTranslationsFields{Category: category, Integration: domains, Language: "en"}); err == nil && got.Answer != nil {
			maps.Copy(w.texts, got.Answer.Resources)
		}
	}

	return w
}

// say is the text under a key, with the step's placeholders filled in; "" when there is none.
func (w *flowWords) say(key string) string {
	text := w.texts[key]
	for name, value := range w.placeholders {
		text = strings.ReplaceAll(text, "{"+name+"}", value)
	}

	return strings.TrimSpace(text)
}

// generic is a value as JSON reads it, whatever type the client gave it: lists are []any, records map[string]any.
func generic(v any) any {
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out any
	if json.Unmarshal(data, &out) != nil {
		return nil
	}

	return out
}

// step is a step as the tools answer it.
func (w *flowWords) step(f *homeassistantweb.FlowResult) stepOut {
	prefix := "component." + w.domain + "." + w.category + ".step." + f.StepId
	out := stepOut{FlowID: f.FlowId, Integration: w.domain, Step: f.StepId, Title: w.say(prefix + ".title"), Description: w.say(prefix + ".description")}

	switch f.Type {
	case "form":
		out.Kind, out.Fields, out.Errors, out.LastStep = "form", w.fields(f.DataSchema, prefix), w.errors(f.Errors), f.LastStep != nil && *f.LastStep
	case "menu":
		out.Kind, out.Menu = "menu", w.menu(f.MenuOptions, prefix)
	case "create_entry":
		out.Kind, out.Title, out.Description = "done", f.Title, ""
		if res := f.Result; res != nil {
			out.Setup = &entryOut{
				EntryID: homeassistant.ConfigEntryID(res.EntryId), Domain: res.Domain, Title: res.Title, State: res.State, Reason: res.Reason, Source: res.Source,
				DisabledBy: disabledBy(res.DisabledBy), NewEntities: !res.PrefDisableNewEntities, Polling: !res.PrefDisablePolling, Options: res.SupportsOptions, Reconfigure: res.SupportsReconfigure,
			}
		}
	case "abort":
		out.Kind, out.Title, out.Description = "stopped", "", ""
		out.Reason = cmp.Or(w.say("component."+cmp.Or(f.TranslationDomain, w.domain)+"."+w.category+".abort."+f.Reason), f.Reason)
		// a change of what it was set up with, or signing in again, ends this way when it worked
		if f.Reason == "reconfigure_successful" || f.Reason == "reauth_successful" {
			out.Kind = "done"
		}
	case "show_progress", "show_progress_done", "external_done":
		out.Kind = "progress"
	default:
		out.Kind = f.Type
	}

	return out
}

// disabledBy is who disabled a setup a flow made, "" for no one.
func disabledBy(by any) string {
	if s, ok := by.(string); ok {
		return s
	}

	return ""
}

// textIn is the text a record holds under a name, "" when it holds none.
func textIn(record map[string]any, name string) string {
	if s, ok := record[name].(string); ok {
		return s
	}

	return ""
}

// isTrue is whether a value read from JSON is true.
func isTrue(v any) bool {
	b, ok := v.(bool)

	return ok && b
}

// fields is a form's questions.
func (w *flowWords) fields(schema any, prefix string) []fieldOut {
	items, ok := generic(schema).([]any)
	if !ok {
		return nil
	}
	out := make([]fieldOut, 0, len(items))
	for _, it := range items {
		if item, ok := it.(map[string]any); ok {
			out = append(out, w.field(item, prefix))
		}
	}

	return out
}

// field is one question, or a section of them.
func (w *flowWords) field(item map[string]any, prefix string) fieldOut {
	name := textIn(item, "name")
	f := fieldOut{Name: name, Required: isTrue(item["required"]), Label: w.say(prefix + ".data." + name), Description: w.say(prefix + ".data_description." + name)}

	if selector, ok := item["selector"].(map[string]any); ok && len(selector) == 1 {
		for kind, settings := range selector {
			f.Kind = kind
			if s, ok := settings.(map[string]any); ok {
				f.Settings = s
			}
		}
		if f.Kind == "select" {
			f.Choices = w.choices(f.Settings["options"], textIn(f.Settings, "translation_key"))
			delete(f.Settings, "options")
			delete(f.Settings, "translation_key")
		}
		f.Secret = f.Kind == "text" && f.Settings["type"] == "password"
	} else {
		f.Kind = textIn(item, "type")
		switch f.Kind {
		case "select", "multi_select":
			f.Choices = w.choices(item["options"], "")
		case "expandable":
			section := prefix + ".sections." + name
			f.Kind, f.Label, f.Description = "section", w.say(section+".name"), w.say(section+".description")
			for _, inner := range w.fields(item["schema"], section) {
				f.Fields = append(f.Fields, inner.questionOut)
			}
		}
	}
	if len(f.Settings) == 0 {
		f.Settings = nil
	}
	f.Secret = f.Secret || secretNamed(name)

	value, has := item["default"]
	if described, ok := item["description"].(map[string]any); ok && described["suggested_value"] != nil {
		value, has = described["suggested_value"], true
		f.suggestion, f.suggested = value, true
	}
	f.defaulted = has
	if !f.Secret {
		f.Default = value
	}

	return f
}

// secretNamed is whether a question's name says it is a password or a key, whose answer is never shown back.
func secretNamed(name string) bool {
	name = strings.ToLower(name)

	return name == "key" || strings.HasSuffix(name, "_key") || strings.Contains(name, "password") || strings.Contains(name, "token") || strings.Contains(name, "secret")
}

// choices is what a question offers: values, values with labels, or pairs of the two; key names the integration's own labels for them.
func (w *flowWords) choices(options any, key string) []choiceOut {
	var out []choiceOut
	switch o := options.(type) {
	case []any:
		for _, c := range o {
			switch c := c.(type) {
			case []any:
				if len(c) == 2 {
					out = append(out, choiceOut{Value: c[0], Label: fmt.Sprint(c[1])})
				}
			case map[string]any:
				out = append(out, choiceOut{Value: c["value"], Label: textIn(c, "label")})
			default:
				out = append(out, choiceOut{Value: c})
			}
		}
	case map[string]any:
		for _, value := range slices.Sorted(maps.Keys(o)) {
			out = append(out, choiceOut{Value: value, Label: fmt.Sprint(o[value])})
		}
	}

	for i := range out {
		if key != "" {
			out[i].Label = cmp.Or(w.say(fmt.Sprintf("component.%s.selector.%s.options.%v", w.domain, key, out[i].Value)), out[i].Label)
		}
		// a label that only repeats its value says nothing
		if out[i].Label == fmt.Sprint(out[i].Value) {
			out[i].Label = ""
		}
	}

	return out
}

// menu is what a menu offers, in its order: a list of names, or names with labels.
func (w *flowWords) menu(options any, prefix string) []choiceOut {
	var out []choiceOut
	switch o := generic(options).(type) {
	case []any:
		for _, name := range o {
			out = append(out, choiceOut{Value: name, Label: w.say(fmt.Sprintf("%s.menu_options.%v", prefix, name))})
		}
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(o)) {
			out = append(out, choiceOut{Value: name, Label: cmp.Or(w.say(prefix+".menu_options."+name), fmt.Sprint(o[name]))})
		}
	}

	return out
}

// errors is what was wrong with the answers last given, each in the integration's words.
func (w *flowWords) errors(errs map[string]any) []string {
	out := make([]string, 0, len(errs))
	for _, field := range slices.Sorted(maps.Keys(errs)) {
		key := fmt.Sprint(errs[field])
		text := cmp.Or(w.say("component."+w.domain+"."+w.category+".error."+key), key)
		if field != "base" {
			text = field + ": " + text
		}
		out = append(out, text)
	}

	return out
}

// answerable refuses answers a step would: a question it does not ask, one it needs left out, a choice it does not offer. It fills them in as
// the app's form does: an answer of "" or null is left out, which clears what was suggested, and a question left out is sent its suggestion,
// named in what it answers. A section left out is answered empty, so that its own defaults hold.
func answerable(fields []fieldOut, answers map[string]any) ([]string, error) {
	asks := make([]string, 0, len(fields))
	for _, f := range fields {
		asks = append(asks, f.Name)
	}
	cleared := map[string]bool{}
	for name, value := range answers {
		if value == nil || value == "" {
			delete(answers, name)
			cleared[name] = true
		}
	}

	var kept, wrong []string
	for _, name := range slices.Sorted(maps.Keys(answers)) {
		if !slices.Contains(asks, name) {
			wrong = append(wrong, fmt.Sprintf("%s is not one of its questions, which are %s", name, strings.Join(asks, ", ")))
		}
	}
	for _, f := range fields {
		value, given := answers[f.Name]
		switch {
		case f.Kind == "section":
			inner, ok := value.(map[string]any)
			if given && !ok {
				wrong = append(wrong, f.Name+" is a section: answer it with an object of its own questions")

				continue
			}
			if inner == nil {
				inner = map[string]any{}
				answers[f.Name] = inner
			}
			questions := make([]fieldOut, 0, len(f.Fields))
			for _, q := range f.Fields {
				questions = append(questions, fieldOut{questionOut: q})
			}
			filled, err := answerable(questions, inner)
			for _, name := range filled {
				kept = append(kept, f.Name+"."+name)
			}
			if err != nil {
				wrong = append(wrong, f.Name+": "+err.Error())
			}
		case !given:
			switch {
			case f.suggested && !cleared[f.Name]:
				answers[f.Name] = f.suggestion
				kept = append(kept, f.Name)
			case f.Required && !f.defaulted:
				wrong = append(wrong, f.Name+" is required")
			}
		case len(f.Choices) > 0 && !isTrue(f.Settings["custom_value"]):
			values, several := value.([]any)
			if !several {
				values = []any{value}
			}
			for _, v := range values {
				if !slices.ContainsFunc(f.Choices, func(c choiceOut) bool { return fmt.Sprint(c.Value) == fmt.Sprint(v) }) {
					offered := make([]string, 0, len(f.Choices))
					for _, c := range f.Choices {
						offered = append(offered, fmt.Sprint(c.Value))
					}
					wrong = append(wrong, fmt.Sprintf("%s cannot be %v: it is one of %s", f.Name, v, strings.Join(offered, ", ")))
				}
			}
		}
	}
	if len(wrong) == 0 {
		return kept, nil
	}

	return nil, errors.New(strings.Join(wrong, "; "))
}

// answered is what was answered, named but not shown, since an answer may be a password.
func answered(answers map[string]any) string {
	if len(answers) == 0 {
		return "nothing"
	}

	return strings.Join(slices.Sorted(maps.Keys(answers)), ", ")
}

// flowAt is where a flow has got to, and whether it changes a setup's options rather than setting one up. Reading it is what the app does
// when it opens one.
func (r *registry) flowAt(ctx context.Context, id string) (*homeassistantweb.FlowResult, bool, error) {
	setup, err := r.web.Config.GetConfigConfigEntriesFlowByFlowId(ctx, id)
	if err == nil && setup.Answer != nil {
		return setup.Answer, false, nil
	}
	if err != nil && !client.IsNotFound(err) {
		return nil, false, fmt.Errorf("reading the flow %s: %w", id, err)
	}

	options, err := r.web.Config.GetConfigConfigEntriesOptionsFlowByFlowId(ctx, id)
	switch {
	case client.IsNotFound(err):
		return nil, false, fmt.Errorf("nothing is being set up or changed as %s: it finished or was stopped; integration_discovered lists what waits", id)
	case err != nil:
		return nil, false, fmt.Errorf("reading the flow %s: %w", id, err)
	case options.Answer == nil:
		return nil, false, fmt.Errorf("no answer came of reading the flow %s", id)
	}

	return options.Answer, true, nil
}

// flowAnswer sends a step its answers, or the menu option picked, and is where it went next.
func (r *registry) flowAnswer(ctx context.Context, id string, options bool, body map[string]any) (*homeassistantweb.FlowResult, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	var got *homeassistantweb.FlowResult
	if options {
		answered, e := r.web.Config.PostConfigConfigEntriesOptionsFlowByFlowId(ctx, id, data)
		got, err = answered.Answer, e
	} else {
		answered, e := r.web.Config.PostConfigConfigEntriesFlowByFlowId(ctx, id, data)
		got, err = answered.Answer, e
	}
	if err != nil {
		if client.StatusCode(err) == http.StatusBadRequest {
			if said := client.Messages(err); len(said) > 0 {
				return nil, fmt.Errorf("the answers were refused: %s", strings.Join(said, "; "))
			}
		}

		return nil, fmt.Errorf("answering the flow %s: %w", id, err)
	}
	if got == nil {
		return nil, fmt.Errorf("no answer came of answering the flow %s", id)
	}

	return got, nil
}

// flowStop stops a flow, so that nothing it was setting up or changing is.
func (r *registry) flowStop(ctx context.Context, id string, options bool) error {
	var err error
	if options {
		_, err = r.web.Config.DeleteConfigConfigEntriesOptionsFlowByFlowId(ctx, id)
	} else {
		_, err = r.web.Config.DeleteConfigConfigEntriesFlowByFlowId(ctx, id)
	}
	if err != nil {
		return fmt.Errorf("stopping the flow %s: %w", id, err)
	}

	return nil
}

// stepped is a flow's step as the tools answer it, in its integration's words, with a line saying what came of it when it ended in a setup
// made or changed; "" when it has not.
func (r *registry) stepped(ctx context.Context, f *homeassistantweb.FlowResult, options bool) (stepOut, string, error) {
	handler, ok := f.Handler.(string)
	if !ok {
		return stepOut{}, "", fmt.Errorf("the flow %s does not say what it sets up", f.FlowId)
	}
	domain, title := handler, ""
	if options {
		entry, err := r.setup(ctx, homeassistant.ConfigEntryID(handler))
		if err != nil {
			return stepOut{}, "", err
		}
		domain, title = entry.Domain, entry.Title
	}

	step := r.wordsFor(ctx, f, domain, options).step(f)
	step.doing = "setting up " + domain
	if options {
		step.doing = "changing the options of " + title
	}
	if step.Kind != "done" {
		return step, "", nil
	}

	switch {
	case options:
		entry, err := r.setup(ctx, homeassistant.ConfigEntryID(handler))
		if err != nil {
			return step, "", err
		}
		step.Setup = new(entryOf(entry))

		return step, "changed the options of " + title, nil
	case f.Type == "abort":
		return step, domain + ": " + step.Reason, nil
	}

	if f.Title == "" {
		return step, "set up " + domain, nil
	}

	return step, fmt.Sprintf("set up %s as %q", domain, f.Title), nil
}
