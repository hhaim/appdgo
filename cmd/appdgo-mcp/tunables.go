package main

import (
	"appdgo"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

type tunable struct {
	Path     string   `json:"path"`
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Context  string   `json:"context,omitempty"`
	Help     string   `json:"help,omitempty"`
	Type     string   `json:"type"`
	Widget   string   `json:"widget,omitempty"`
	Unit     string   `json:"unit,omitempty"`
	Options  []string `json:"options,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	Step     *float64 `json:"step,omitempty"`
	Apply    string   `json:"apply"`
	HasValue bool     `json:"has_value"`
	Value    any      `json:"value"`
}

type tunableRef struct {
	tunable
	required bool
	set      func(any)
}

func (a catalogueEntry) tunables() (map[string]any, []tunableRef, error) {
	if a.typ.ID == "" || a.typ.SchemaVersion != a.SchemaVersion {
		return nil, nil, errors.New("the saved app configuration schema is unavailable")
	}
	var config map[string]any
	d := json.NewDecoder(bytes.NewReader(a.Config))
	d.UseNumber()
	if err := d.Decode(&config); err != nil {
		return nil, nil, err
	}

	refs := []tunableRef{}
	var walk func(appdgo.ConfigField, tunable, string, string, func(any))
	walk = func(field appdgo.ConfigField, current tunable, rangePath, inheritedApply string, set func(any)) {
		typ, named := a.typ.Types[field.Type]
		current.Name, current.Label, current.Help = field.Name, field.Label, field.Help
		current.Type, current.Widget, current.Unit = field.Type, field.UI.Widget, field.Unit
		if current.Label == "" {
			current.Label = current.Name
		}
		if current.Widget == "" {
			current.Widget = typ.UI.Widget
		}
		current.Min, current.Max, current.Step, current.Options = field.Min, field.Max, field.UI.Step, field.Options
		if bounds, ok := a.SliderRanges[rangePath]; ok && current.Widget == "slider" {
			current.Min, current.Max = &bounds.Min, &bounds.Max
		}
		policy := inheritedApply
		if policy == "" {
			policy = field.Apply
		}
		obj, hasObject := current.Value.(map[string]any)
		if policy == "" && (field.Type != "object" || !hasObject) {
			policy = "restart"
		}
		current.Apply = policy
		if current.Apply == "" {
			current.Apply = "depends_on_fields"
		}
		refs = append(refs, tunableRef{tunable: current, required: field.Required, set: set})

		children := field.Fields
		if named {
			children = typ.Fields
		}
		context := strings.TrimSpace(strings.Join([]string{current.Context, current.Label}, " "))
		if hasObject {
			for _, child := range children {
				value, present := obj[child.Name]
				walk(child, tunable{
					Path: pointerField(current.Path, child.Name), Context: context, HasValue: present, Value: value,
				}, rangePath+"."+child.Name, policy, func(value any) { obj[child.Name] = value })
			}
		}
		if items, ok := current.Value.([]any); ok && field.Items != nil {
			for i, item := range items {
				itemField := *field.Items
				itemField.Required = true
				itemField.Label = fmt.Sprintf("Item %d", i+1)
				if itemObj, ok := item.(map[string]any); ok {
					if name, ok := itemObj["name"].(string); ok && name != "" {
						itemField.Label = name
					}
				}
				walk(itemField, tunable{
					Path: pointerField(current.Path, strconv.Itoa(i)), Context: context, HasValue: true, Value: item,
				}, rangePath+"[]", policy, func(value any) { items[i] = value })
			}
		}
	}

	for _, field := range a.typ.Fields {
		section := field.UI.Section
		if section == "" {
			section = a.typ.Types[field.Type].UI.Section
		}
		// Match the top-level Tunables section in the instance editor.
		if section == "fixed" || (section == "" && (field.Apply != "live" || field.Type == "entity" || field.Type == "entity_list")) {
			continue
		}
		value, present := config[field.Name]
		walk(field, tunable{Path: pointerField("", field.Name), HasValue: present, Value: value},
			field.Name, "", func(value any) { config[field.Name] = value })
	}
	return config, refs, nil
}

var pointerEscapes = strings.NewReplacer("~", "~0", "/", "~1")

func pointerField(path, key string) string { return path + "/" + pointerEscapes.Replace(key) }

func (t tunable) matches(query string) bool {
	return matchesWords(query, t.Path, t.Name, t.Label, t.Context, t.Help, t.Unit, t.Widget)
}

func selectTunable(refs []tunableRef, query string, pathOnly bool) (tunableRef, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return tunableRef{}, errors.New("provide a tunable path or name")
	}
	var exact, partial []tunableRef
	for _, ref := range refs {
		if ref.Path == query {
			return ref, nil
		}
		if pathOnly {
			continue
		}
		if strings.EqualFold(ref.Name, query) || strings.EqualFold(ref.Label, query) {
			exact = append(exact, ref)
		} else if ref.matches(query) {
			partial = append(partial, ref)
		}
	}
	if len(exact) > 0 {
		partial = exact
	}
	if len(partial) == 1 {
		return partial[0], nil
	}
	if len(partial) > 1 {
		choices := make([]string, 0, min(8, len(partial)))
		for _, ref := range partial[:min(8, len(partial))] {
			choices = append(choices, fmt.Sprintf("%s %s (%s)", ref.Context, ref.Label, ref.Path))
		}
		return tunableRef{}, fmt.Errorf("multiple tunables match %q. Use a specific path: %s", query, strings.Join(choices, ", "))
	}
	return tunableRef{}, fmt.Errorf("no tunable matches %q. Use list_tunables to find the path", query)
}

func validateTunableValue(field tunableRef, value any) error {
	bad := fmt.Errorf("%s requires a value of type %s", field.Path, field.Type)
	switch field.Type {
	case "number", "integer":
		n, ok := value.(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) ||
			(field.Type == "integer" && (n != math.Trunc(n) || math.Abs(n) > 9007199254740991)) {
			return bad
		}
		if (field.Min != nil && n < *field.Min) || (field.Max != nil && n > *field.Max) {
			return fmt.Errorf("%s is outside its configured range", field.Path)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return bad
		}
	case "string", "time", "entity", "select":
		s, ok := value.(string)
		if !ok || (field.required && strings.TrimSpace(s) == "") {
			return bad
		}
		if field.Type == "select" && !slices.Contains(field.Options, s) {
			return fmt.Errorf("%s must be one of: %s", field.Path, strings.Join(field.Options, ", "))
		}
	case "array", "entity_list":
		if _, ok := value.([]any); !ok {
			return bad
		}
	case "json":
	default:
		if _, ok := value.(map[string]any); !ok {
			return bad
		}
	}
	return nil
}

type previewTunableInput struct {
	App   string `json:"app" jsonschema:"Instance ID, name, room or tag"`
	Field string `json:"field" jsonschema:"Exact path from list_tunables, or an unambiguous tunable name or label"`
	Value any    `json:"value" jsonschema:"The proposed absolute JSON value in the tunable's units"`
}

type applyTunableInput struct {
	AppID    string `json:"app_id" jsonschema:"Exact instance ID from preview_tunable"`
	Path     string `json:"path" jsonschema:"Exact JSON Pointer path from preview_tunable"`
	Value    any    `json:"value" jsonschema:"Exact after value from preview_tunable"`
	Revision int64  `json:"expected_revision" jsonschema:"Exact saved revision from preview_tunable"`
}

type tunablePlan struct {
	AppID    string `json:"app_id"`
	AppName  string `json:"app_name"`
	Field    string `json:"path"`
	Label    string `json:"label"`
	Context  string `json:"context,omitempty"`
	Help     string `json:"help,omitempty"`
	Before   any    `json:"before"`
	After    any    `json:"after"`
	Unit     string `json:"unit,omitempty"`
	Apply    string `json:"apply"`
	Effect   string `json:"effect"`
	Revision int64  `json:"expected_revision"`
	CanTune  bool   `json:"can_tune"`
}

type savedTunable struct {
	tunablePlan
	saveResult
	Message string `json:"message"`
}

func (b *bridge) planTunable(app catalogueEntry, query string, value any, pathOnly bool) (tunablePlan, json.RawMessage, error) {
	config, refs, err := app.tunables()
	if err != nil {
		return tunablePlan{}, nil, err
	}
	field, err := selectTunable(refs, query, pathOnly)
	if err != nil {
		return tunablePlan{}, nil, err
	}
	if err := validateTunableValue(field, value); err != nil {
		return tunablePlan{}, nil, err
	}
	effect := "Metadata marks this change for live apply."
	if field.Apply != "live" {
		effect = "The saved change may require an app restart."
	}
	if field.Apply == "restart" {
		effect = "The saved change requires an app restart."
	}
	if !app.Enabled {
		effect = "The saved setting takes effect when the app is enabled."
	}
	out := tunablePlan{
		AppID: app.ID, AppName: app.Name, Field: field.Path, Label: field.Label, Context: field.Context, Help: field.Help,
		Before: field.Value, After: value,
		Unit: field.Unit, Apply: field.Apply, Effect: effect, Revision: app.Revision, CanTune: b.canTune(app.ID),
	}
	before, err := json.Marshal(field.Value)
	if err != nil {
		return tunablePlan{}, nil, err
	}
	after, err := json.Marshal(value)
	if err != nil {
		return tunablePlan{}, nil, err
	}
	if field.HasValue && bytes.Equal(before, after) {
		return out, nil, nil
	}
	field.set(value)
	updated, err := json.Marshal(config)
	return out, updated, err
}

func (b *bridge) applyTunable(ctx context.Context, in applyTunableInput) (savedTunable, error) {
	if !b.canTune(in.AppID) {
		return savedTunable{}, errors.New("tuning is disabled for this instance")
	}
	app, err := b.findConfiguredApp(ctx, in.AppID, true)
	if err != nil {
		return savedTunable{}, err
	}
	if app.Revision != in.Revision {
		return savedTunable{}, errors.New("the automation changed after the preview. Preview again before applying")
	}
	plan, updated, err := b.planTunable(app, in.Path, in.Value, true)
	if err != nil {
		return savedTunable{}, err
	}
	out := savedTunable{tunablePlan: plan}
	if updated == nil {
		out.Status, out.SavedRevision = "unchanged", app.Revision
		out.Message = "The saved setting already has the requested value."
		return out, nil
	}
	out.saveResult, err = b.saveConfig(ctx, app.AppConfig, updated)
	if err != nil {
		return savedTunable{}, err
	}
	if out.Status == "restart_required" {
		out.Effect = "The saved setting takes effect after the app restarts."
	} else if out.Status == "saved" && out.SavedRevision == out.AppliedRevision {
		out.Effect = "The new configuration is applied."
	}
	out.Message = out.saveResult.message("Saved " + out.Label + ". " + out.Effect)
	return out, nil
}
