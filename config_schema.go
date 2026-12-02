package appdgo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"appdgo/ada"
	"appdgo/internal/model"
	"gopkg.in/yaml.v3"
)

type ConfigUI struct {
	Widget          string   `json:"widget,omitempty" yaml:"widget"`
	Step            *float64 `json:"step,omitempty" yaml:"step"`
	ShowNumberInput bool     `json:"show_number_input,omitempty" yaml:"show_number_input"`
	Group           string   `json:"group,omitempty" yaml:"group"`
	Section         string   `json:"section,omitempty" yaml:"section"`
	Domains         []string `json:"domains,omitempty" yaml:"domains"`
}
type ConfigField struct {
	Name     string       `json:"name" yaml:"-"`
	Label    string       `json:"label" yaml:"label"`
	Type     string       `json:"type" yaml:"type"`
	Help     string       `json:"help" yaml:"help"`
	Required bool         `json:"required" yaml:"required"`
	Default  any          `json:"default,omitempty" yaml:"default"`
	Options  []string     `json:"options,omitempty" yaml:"options"`
	Min      *float64     `json:"min,omitempty" yaml:"minimum"`
	Max      *float64     `json:"max,omitempty" yaml:"maximum"`
	Unit     string       `json:"unit,omitempty" yaml:"unit"`
	Apply    string       `json:"apply,omitempty" yaml:"apply"`
	UI       ConfigUI     `json:"ui,omitempty" yaml:"ui"`
	Fields   ConfigFields `json:"fields,omitempty" yaml:"fields"`
	Items    *ConfigField `json:"items,omitempty" yaml:"items"`
	MinItems int          `json:"min_items,omitempty" yaml:"min_items"`
	MaxItems int          `json:"max_items,omitempty" yaml:"max_items"`
}

// ConfigFields preserves the order of a YAML field mapping.
type ConfigFields []ConfigField

func (fields *ConfigFields) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return errors.New("fields must be a mapping")
	}
	*fields = make(ConfigFields, 0, len(node.Content)/2)
	seen := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		name := node.Content[i].Value
		if seen[name] {
			return fmt.Errorf("duplicate configuration field %s", name)
		}
		seen[name] = true
		// A decoder with KnownFields also applies to each field definition.
		raw, err := yaml.Marshal(node.Content[i+1])
		if err != nil {
			return err
		}
		var field ConfigField
		d := yaml.NewDecoder(bytes.NewReader(raw))
		d.KnownFields(true)
		if err = d.Decode(&field); err != nil {
			return err
		}
		field.Name = name
		*fields = append(*fields, field)
	}
	return nil
}

type ConfigType struct {
	Fields    ConfigFields                                   `json:"fields" yaml:"fields"`
	UI        ConfigUI                                       `json:"ui,omitempty" yaml:"ui"`
	Normalize func(json.RawMessage) (json.RawMessage, error) `json:"-" yaml:"-"`
}

// LoadAppType parses embedded metadata. Factories and validators are registered
// Go functions; YAML cannot name or execute arbitrary code.
func LoadAppType(data []byte, factory func(string, json.RawMessage) (AppSpec, error)) (AppType, error) {
	var t AppType
	if len(data) > maxSDKPayload {
		return t, ErrBusy
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(&t); err != nil {
		return t, err
	}
	if d.Decode(new(any)) != io.EOF {
		return t, errors.New("one metadata document is required")
	}
	if t.Types == nil {
		t.Types = map[string]ConfigType{}
	}
	if _, exists := t.Types["Schedule@1"]; exists {
		return t, errors.New("Schedule@1 is reserved for the shared schedule type")
	}
	var schedule ConfigType
	d = yaml.NewDecoder(bytes.NewReader(ada.ScheduleMetadata))
	d.KnownFields(true)
	if err := d.Decode(&schedule); err != nil {
		return t, err
	}
	schedule.Normalize = func(raw json.RawMessage) (json.RawMessage, error) {
		var rows []json.RawMessage
		if len(raw) > 0 && raw[0] == '[' {
			if err := json.Unmarshal(raw, &rows); err != nil {
				return nil, err
			}
		} else {
			var object struct {
				Rules []json.RawMessage `json:"rules"`
			}
			if err := json.Unmarshal(raw, &object); err != nil {
				return nil, err
			}
			rows = object.Rules
		}
		for _, row := range rows {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(row, &fields); err != nil {
				return nil, err
			}
			if _, global := fields["global_cfg"]; global {
				continue
			}
			for _, key := range []string{"start", "end"} {
				var point map[string]json.RawMessage
				if err := json.Unmarshal(fields[key], &point); err != nil {
					return nil, fmt.Errorf("%s point is required", key)
				}
				if len(point["d"]) == 0 || len(point["t"]) == 0 || string(point["d"]) == "null" || string(point["t"]) == "null" {
					return nil, fmt.Errorf("%s day and time are required", key)
				}
			}
		}
		var cfg ada.ScheduleConfig
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, err
		}
		return json.Marshal(cfg)
	}
	t.Types["Schedule@1"] = schedule
	t.New = factory
	if t.SchemaVersion == 0 {
		t.SchemaVersion = 1
	}
	return t, t.validateSchema()
}
func (t AppType) validateSchema() error {
	if len(t.Tags) > 32 {
		return errors.New("app types support at most 32 tags")
	}
	for _, tag := range t.Tags {
		if strings.TrimSpace(tag) == "" || len(tag) > 64 {
			return errors.New("app type tags must contain 1 to 64 bytes")
		}
	}
	if t.SchemaVersion < 1 || len(t.Types) > 16 {
		return errors.New("invalid schema version or too many configuration types")
	}
	var check func(ConfigFields, int) error
	check = func(fields ConfigFields, depth int) error {
		if depth > 12 || len(fields) > 64 {
			return errors.New("configuration schema is too deep or too large")
		}
		seen := map[string]bool{}
		for _, f := range fields {
			if !appID.MatchString(f.Name) || seen[f.Name] || f.Label == "" || strings.TrimSpace(f.Help) == "" {
				return errors.New("configuration fields need unique names, labels and help")
			}
			seen[f.Name] = true
			if f.Apply != "" && f.Apply != "live" && f.Apply != "restart" {
				return fmt.Errorf("%s: apply must be live or restart", f.Name)
			}
			if f.UI.Section != "" && f.UI.Section != "tunable" && f.UI.Section != "fixed" {
				return fmt.Errorf("%s: UI section must be tunable or fixed", f.Name)
			}
			for _, n := range []*float64{f.Min, f.Max, f.UI.Step} {
				if n != nil && (math.IsNaN(*n) || math.IsInf(*n, 0)) {
					return errors.New("nonfinite schema bound")
				}
			}
			if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
				return errors.New("minimum exceeds maximum")
			}
			if f.UI.Step != nil && (*f.UI.Step <= 0 || (f.Type == "integer" && math.Trunc(*f.UI.Step) != *f.UI.Step)) {
				return errors.New("invalid UI step")
			}
			if f.UI.Widget != "" && !slices.Contains([]string{"slider", "number_input", "entity_picker", "entity_multi_picker", "time_picker", "weekday_picker", "schedule_editor", "weekly_schedule", "toggle", "text_input", "dropdown"}, f.UI.Widget) {
				return fmt.Errorf("unknown widget %s", f.UI.Widget)
			}
			for widget, kind := range map[string]string{"weekly_schedule": "Schedule@1", "toggle": "boolean", "text_input": "string", "dropdown": "select"} {
				if f.UI.Widget == widget && f.Type != kind {
					return fmt.Errorf("%s widget requires %s fields", widget, kind)
				}
			}
			if f.UI.Widget == "number_input" && f.Type != "number" && f.Type != "integer" {
				return errors.New("number_input requires a numeric field")
			}
			if f.UI.Widget == "slider" && ((f.Type != "integer" && f.Type != "number") || f.Min == nil || f.Max == nil) {
				return errors.New("sliders require a numeric type and bounds")
			}
			switch f.Type {
			case "string", "entity", "entity_list", "number", "integer", "boolean", "time", "json":
			case "select":
				if len(f.Options) == 0 {
					return errors.New("select field requires options")
				}
			case "object":
				if err := check(f.Fields, depth+1); err != nil {
					return err
				}
			case "array":
				if f.Items == nil || f.MinItems < 0 || f.MaxItems < 0 || (f.MaxItems > 0 && f.MaxItems < f.MinItems) {
					return errors.New("array requires items and valid bounds")
				}
				item := *f.Items
				item.Name = "item"
				item.Label = "Item"
				item.Help = "Array item"
				if err := check(ConfigFields{item}, depth+1); err != nil {
					return err
				}
			default:
				typ, ok := t.Types[f.Type]
				if !ok {
					return fmt.Errorf("unknown configuration type %s", f.Type)
				}
				if err := check(typ.Fields, depth+1); err != nil {
					return err
				}
			}
			if f.Default != nil {
				b, err := json.Marshal(f.Default)
				if err != nil {
					return err
				}
				var v any
				if err = json.Unmarshal(b, &v); err != nil {
					return err
				}
				if _, err = t.normalizeValue(f, v, depth); err != nil {
					return fmt.Errorf("%s default: %w", f.Name, err)
				}
			}
		}
		return nil
	}
	if err := check(t.Fields, 0); err != nil {
		return err
	}
	for _, typ := range t.Types {
		if typ.UI.Section != "" && typ.UI.Section != "tunable" && typ.UI.Section != "fixed" {
			return errors.New("type UI section must be tunable or fixed")
		}
		if err := check(typ.Fields, 0); err != nil {
			return err
		}
	}
	return nil
}
func (t AppType) normalize(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) > maxSDKPayload {
		return nil, errors.New("configuration exceeds 64 KiB")
	}
	var values map[string]any
	if err := json.Unmarshal(raw, &values); err != nil || values == nil {
		return nil, errors.New("configuration must be a JSON object")
	}
	values, err := t.normalizeFields(t.Fields, values, 0)
	if err != nil {
		return nil, err
	}
	result, err := json.Marshal(values)
	if len(result) > maxSDKPayload {
		return nil, ErrBusy
	}
	return result, err
}
func (t AppType) normalizeFields(fields ConfigFields, values map[string]any, depth int) (map[string]any, error) {
	if depth > 12 {
		return nil, errors.New("configuration is too deep")
	}
	known := map[string]bool{}
	for _, f := range fields {
		known[f.Name] = true
		v, present := values[f.Name]
		if !present && f.Default != nil {
			b, _ := json.Marshal(f.Default)
			json.Unmarshal(b, &v)
			present = true
		}
		if !present {
			if f.Required {
				return nil, fmt.Errorf("%s is required", f.Label)
			}
			continue
		}
		normalized, err := t.normalizeValue(f, v, depth)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Label, err)
		}
		values[f.Name] = normalized
	}
	for key := range values {
		if !known[key] {
			return nil, fmt.Errorf("unknown configuration field %s", key)
		}
	}
	return values, nil
}
func (t AppType) normalizeValue(f ConfigField, v any, depth int) (any, error) {
	bad := func() error { return fmt.Errorf("must have type %s", f.Type) }
	switch f.Type {
	case "string", "entity", "time", "select":
		s, ok := v.(string)
		if !ok {
			return nil, bad()
		}
		if f.Required && strings.TrimSpace(s) == "" {
			return nil, errors.New("is required")
		}
		if f.Type == "entity" && !model.ValidEntity(s) {
			return nil, errors.New("must be an entity ID")
		}
		if f.Type == "entity" && len(f.UI.Domains) > 0 && !slices.Contains(f.UI.Domains, strings.SplitN(s, ".", 2)[0]) {
			return nil, errors.New("entity domain is not allowed")
		}
		if f.Type == "time" && s != "" {
			if _, err := time.Parse("15:04:05", s); err != nil {
				if _, err = time.Parse("15:04", s); err != nil {
					return nil, errors.New("must be HH:MM or HH:MM:SS")
				}
			}
		}
		if f.Type == "select" && !slices.Contains(f.Options, s) {
			return nil, errors.New("is not one of its allowed choices")
		}
	case "number", "integer":
		n, ok := v.(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, bad()
		}
		if f.Type == "integer" && (math.Trunc(n) != n || math.Abs(n) > 9007199254740991) {
			return nil, bad()
		}
		if f.UI.Widget != "slider" && ((f.Min != nil && n < *f.Min) || (f.Max != nil && n > *f.Max)) {
			return nil, errors.New("is outside its allowed range")
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return nil, bad()
		}
	case "entity_list", "array":
		list, ok := v.([]any)
		if !ok {
			return nil, bad()
		}
		limit := 256
		if f.MaxItems > 0 {
			limit = f.MaxItems
		}
		if len(list) > limit || len(list) < f.MinItems || (f.Required && f.Type == "entity_list" && len(list) == 0) {
			return nil, errors.New("invalid number of items")
		}
		item := f.Items
		if f.Type == "entity_list" {
			item = &ConfigField{Type: "entity", UI: f.UI}
		}
		if item == nil {
			return nil, errors.New("array item schema is missing")
		}
		for i, value := range list {
			next, err := t.normalizeValue(*item, value, depth+1)
			if err != nil {
				return nil, fmt.Errorf("item %d: %w", i, err)
			}
			list[i] = next
		}
		return list, nil
	case "object":
		obj, ok := v.(map[string]any)
		if !ok || obj == nil {
			return nil, bad()
		}
		return t.normalizeFields(f.Fields, obj, depth+1)
	case "json":
	default:
		typ, ok := t.Types[f.Type]
		if !ok {
			return nil, bad()
		}
		if typ.Normalize != nil {
			raw, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			raw, err = typ.Normalize(raw)
			if err != nil {
				return nil, err
			}
			if err = json.Unmarshal(raw, &v); err != nil {
				return nil, err
			}
		}
		obj, ok := v.(map[string]any)
		if !ok || obj == nil {
			return nil, bad()
		}
		return t.normalizeFields(typ.Fields, obj, depth+1)
	}
	return v, nil
}

// Compare against the active configuration, including nested fields. The whole
// candidate remains pending when any changed field requires restart.
func (t AppType) canApplyLive(old, next json.RawMessage) bool {
	var a, b map[string]any
	json.Unmarshal(old, &a)
	json.Unmarshal(next, &b)
	var live func(ConfigFields, map[string]any, map[string]any) bool
	live = func(fields ConfigFields, x, y map[string]any) bool {
		for _, f := range fields {
			if reflect.DeepEqual(x[f.Name], y[f.Name]) {
				continue
			}
			if f.Type == "object" && f.Apply == "" {
				left, lok := x[f.Name].(map[string]any)
				right, rok := y[f.Name].(map[string]any)
				if lok && rok && live(f.Fields, left, right) {
					continue
				}
			}
			if f.Apply != "live" {
				return false
			}
		}
		return true
	}
	return live(t.Fields, a, b)
}
