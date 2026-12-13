package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// savedKind is a kind of thing Home Assistant keeps in a file of its own and runs as entities: automations, scripts and scenes, each saved under
// a key in automations.yaml, scripts.yaml or scenes.yaml, which the web API reads and writes one at a time.
type savedKind struct {
	// domain is the entities' domain, and the word a tool says
	domain string
	// file is where the web API saves them
	file string
	// keyIn is the key the one with a state is saved under: an automation's or a scene's id, a script's part of its entity_id
	keyIn func(s *homeassistant.State) string
}

// the three kinds, each the key of its own in the web API
var (
	automations = &savedKind{domain: "automation", file: "automations.yaml", keyIn: idAttribute}
	scripts     = &savedKind{domain: "script", file: "scripts.yaml", keyIn: func(s *homeassistant.State) string { return objectID(s.EntityId) }}
	scenes      = &savedKind{domain: "scene", file: "scenes.yaml", keyIn: idAttribute}
)

// idAttribute is the id an automation or a scene says it has, "" for one given none.
func idAttribute(s *homeassistant.State) string { return text(s.Attributes["id"]) }

// objectID is the part of an entity_id after its domain: kitchen for light.kitchen.
func objectID(entity homeassistant.EntityID) string {
	_, id, _ := strings.Cut(string(entity), ".")

	return id
}

// saved is one automation, script or scene as Home Assistant runs it.
type saved struct {
	kind   *savedKind
	entity homeassistant.EntityID
	// key is what it is saved under, "" for one written without an id, which can be read but never saved or kept runs of apart
	key string
	// state is its state, nil when it is disabled
	state *homeassistant.State
}

// name is what it is called: its friendly name, or its entity_id.
func (s *saved) name() string {
	if s.state != nil {
		if name := text(s.state.Attributes["friendly_name"]); name != "" {
			return name
		}
	}

	return string(s.entity)
}

// findSaved is the automation, script or scene asked for by its entity_id or the key it is saved under.
func (r *registry) findSaved(ctx context.Context, k *savedKind, asked string) (*saved, error) {
	asked = strings.TrimSpace(asked)
	if asked == "" {
		return nil, fmt.Errorf("name the %s by its entity_id (%s.kitchen) or the id it is saved under", k.domain, k.domain)
	}

	states, err := r.ha.Core.GetStates(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the states: %w", err)
	}
	for i := range states.Answer {
		s := &states.Answer[i]
		if domainOf(s.EntityId) != k.domain {
			continue
		}
		if key := k.keyIn(s); string(s.EntityId) == asked || (key != "" && key == asked) {
			return &saved{kind: k, entity: s.EntityId, key: key, state: s}, nil
		}
	}

	// one that is disabled has no state, and only its record says what it is saved under
	entities, err := r.ha.ConfigEntityRegistry.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the entities: %w", err)
	}
	for _, e := range entities.Answer {
		if e.Platform == k.domain && (string(e.EntityId) == asked || e.UniqueId == asked) {
			return &saved{kind: k, entity: e.EntityId, key: e.UniqueId}, nil
		}
	}

	return nil, fmt.Errorf("no %s is %s or is saved under that id: entity_list with domain %s lists them", k.domain, asked, k.domain)
}

// configOf is what a saved automation, script or scene is set up as. When it is in the file the web API writes, that is what the file holds and
// editable is true; otherwise it is what Home Assistant read from wherever it is written, which no tool can change, or nil when it says nothing.
func (r *registry) configOf(ctx context.Context, s *saved) (config map[string]any, editable bool, err error) {
	if s.key != "" {
		raw, err := r.readSaved(ctx, s.kind, s.key)
		switch {
		case err == nil:
			config, readErr := asRecord(raw)

			return config, true, readErr
		case client.StatusCode(err) != http.StatusNotFound:
			return nil, false, err
		}
	}

	switch s.kind {
	case automations:
		got, err := r.ha.Automation.Config(ctx, homeassistant.AutomationConfigFields{EntityId: s.entity})
		if err != nil || got.Answer == nil {
			return nil, false, err
		}

		return got.Answer.Config, false, nil
	case scripts:
		got, err := r.ha.Script.Config(ctx, homeassistant.ScriptConfigFields{EntityId: s.entity})
		if err != nil || got.Answer == nil {
			return nil, false, err
		}

		return got.Answer.Config, false, nil
	}

	return nil, false, nil
}

// asRecord is an answer read as a record.
func asRecord(raw json.RawMessage) (map[string]any, error) {
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("reading what was saved: %w", err)
	}

	return out, nil
}

// readSaved is what the file holds under a key.
func (r *registry) readSaved(ctx context.Context, k *savedKind, key string) (json.RawMessage, error) {
	var answer json.RawMessage
	var err error
	switch k {
	case automations:
		got, e := r.web.Config.GetConfigAutomationConfigByConfigKey(ctx, key)
		answer, err = got.Answer, e
	case scripts:
		got, e := r.web.Config.GetConfigScriptConfigByConfigKey(ctx, key)
		answer, err = got.Answer, e
	default:
		got, e := r.web.Config.GetConfigSceneConfigByConfigKey(ctx, key)
		answer, err = got.Answer, e
	}

	return answer, err
}

// writeSaved writes a config to the file under a key, and Home Assistant reads the file again before it answers.
func (r *registry) writeSaved(ctx context.Context, k *savedKind, key string, config map[string]any) error {
	if err := r.keepSaved(ctx, k, key, config); err != nil {
		return err
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return err
	}

	switch k {
	case automations:
		_, err = r.web.Config.PostConfigAutomationConfigByConfigKey(ctx, key, raw)
	case scripts:
		_, err = r.web.Config.PostConfigScriptConfigByConfigKey(ctx, key, raw)
	default:
		_, err = r.web.Config.PostConfigSceneConfigByConfigKey(ctx, key, raw)
	}
	if err != nil {
		return refusedSaving(k, err)
	}

	return nil
}

// refusedSaving is Home Assistant's refusal to save, with what it said was wrong.
func refusedSaving(k *savedKind, err error) error {
	if client.StatusCode(err) == http.StatusBadRequest {
		if said := client.Messages(err); len(said) > 0 {
			return fmt.Errorf("the %s was refused: %s", k.domain, strings.Join(said, "; "))
		}
	}

	return fmt.Errorf("saving the %s: %w", k.domain, err)
}

// dropSaved removes what the file holds under a key, and Home Assistant stops running it before it answers.
func (r *registry) dropSaved(ctx context.Context, k *savedKind, key string) error {
	if err := r.keepSaved(ctx, k, key, nil); err != nil {
		return err
	}

	var err error
	switch k {
	case automations:
		_, err = r.web.Config.DeleteConfigAutomationConfigByConfigKey(ctx, key)
	case scripts:
		_, err = r.web.Config.DeleteConfigScriptConfigByConfigKey(ctx, key)
	default:
		_, err = r.web.Config.DeleteConfigSceneConfigByConfigKey(ctx, key)
	}

	return err
}

// editable refuses a change to one that is not in the file the web API writes, saying where it is written instead.
func editable(s *saved, isEditable bool) error {
	switch {
	case s.key == "":
		return fmt.Errorf("%s was written without an id, in configuration.yaml or a file it includes: only that file can change it", s.entity)
	case !isEditable:
		return fmt.Errorf("%s is written in configuration.yaml or a file it includes, not %s: only that file can change it", s.entity, s.kind.file)
	}

	return nil
}

// runningAs waits for Home Assistant to run what was saved under a key, under the name it was saved with, and answers its state. A script
// runs as script.<key>; an automation or a scene by the id it is saved under, as whatever entity_id its name made. While Home Assistant reads
// the file again the old one may show as unavailable under its old name for a moment, so that is waited out; one still unavailable a few
// seconds on is one Home Assistant took and cannot set up.
func (r *registry) runningAs(ctx context.Context, k *savedKind, key, name string) (*homeassistant.State, error) {
	start := time.Now()
	var seen *homeassistant.State
	for {
		states, err := r.ha.Core.GetStates(ctx)
		if err != nil {
			return nil, fmt.Errorf("reading the states: %w", err)
		}
		if i := slices.IndexFunc(states.Answer, func(s homeassistant.State) bool { return domainOf(s.EntityId) == k.domain && k.keyIn(&s) == key }); i >= 0 {
			seen = &states.Answer[i]
			settled := seen.State != "unavailable" && (name == "" || text(seen.Attributes["friendly_name"]) == name)
			if settled || time.Since(start) > 3*time.Second {
				return seen, nil
			}
		}
		if time.Since(start) > 10*time.Second {
			return nil, fmt.Errorf("the %s saved under %s was written, and Home Assistant is not running it ten seconds later: log_list may say why", k.domain, key)
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// gone waits for Home Assistant to stop running an entity that was removed.
func (r *registry) gone(ctx context.Context, entity homeassistant.EntityID) error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		states, err := r.ha.Core.GetStates(ctx)
		if err != nil {
			return fmt.Errorf("reading the states: %w", err)
		}
		if !slices.ContainsFunc(states.Answer, func(s homeassistant.State) bool { return s.EntityId == entity }) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s was removed from its file, and Home Assistant still runs it ten seconds later", entity)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// newKey is a key for something new, as the frontend makes one: the moment, in milliseconds.
func newKey() string { return strconv.FormatInt(time.Now().UnixMilli(), 10) }

// errNoConfig is a save with nothing to save.
var errNoConfig = errors.New("give the config to save")
