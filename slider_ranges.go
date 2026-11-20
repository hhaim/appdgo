package appdgo

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
)

// Slider ranges are instance presentation preferences, never app schema edits.
// Paths name schema fields (limits.threshold, zones[].level); array items share
// the range for their field and every configured item must fit within it.
func (t AppType) validateSliderRanges(ranges map[string]SliderRange, config json.RawMessage) error {
	if len(ranges) == 0 {
		return nil
	}
	if len(ranges) > 256 {
		return errors.New("at most 256 slider ranges are supported")
	}
	var values map[string]any
	if err := json.Unmarshal(config, &values); err != nil {
		return err
	}
	seen := map[string]bool{}
	var visit func(ConfigField, string, any) error
	visit = func(field ConfigField, path string, value any) error {
		if bounds, ok := ranges[path]; ok && field.UI.Widget == "slider" {
			seen[path] = true
			if math.IsNaN(bounds.Min) || math.IsNaN(bounds.Max) || math.IsInf(bounds.Min, 0) || math.IsInf(bounds.Max, 0) || bounds.Min >= bounds.Max {
				return fmt.Errorf("%s: slider minimum must be less than maximum and both must be finite", path)
			}
			if field.Min == nil || field.Max == nil {
				return fmt.Errorf("%s: app slider limits are missing", path)
			}
			if bounds.Min < *field.Min {
				return fmt.Errorf("%s: slider minimum cannot be below %g %s", path, *field.Min, field.Unit)
			}
			if bounds.Max > *field.Max {
				return fmt.Errorf("%s: slider maximum cannot exceed %g %s", path, *field.Max, field.Unit)
			}
			if field.Type == "integer" && (math.Trunc(bounds.Min) != bounds.Min || math.Trunc(bounds.Max) != bounds.Max) {
				return fmt.Errorf("%s: integer sliders require whole-number limits", path)
			}
			if number, ok := value.(float64); ok && (number < bounds.Min || number > bounds.Max) {
				return fmt.Errorf("%s: slider range must include its configured value", path)
			}
		}
		if field.Type == "array" {
			items, _ := value.([]any)
			if len(items) == 0 {
				return visit(*field.Items, path+"[]", nil)
			}
			for _, item := range items {
				if err := visit(*field.Items, path+"[]", item); err != nil {
					return err
				}
			}
			return nil
		}
		children := field.Fields
		if typ, ok := t.Types[field.Type]; ok {
			children = typ.Fields
		}
		object, _ := value.(map[string]any)
		for _, child := range children {
			if err := visit(child, path+"."+child.Name, object[child.Name]); err != nil {
				return err
			}
		}
		return nil
	}
	for _, field := range t.Fields {
		if err := visit(field, field.Name, values[field.Name]); err != nil {
			return err
		}
	}
	for path := range ranges {
		if !seen[path] {
			return fmt.Errorf("%s: range does not refer to a slider field", path)
		}
	}
	return nil
}
