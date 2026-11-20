package appdgo

import (
	"errors"
	"fmt"
	"math"
)

// Instance slider ranges override presentation defaults, not value types.
// Endpoints only need to be finite numbers with minimum below maximum.
func (t AppType) validateSliderRanges(ranges map[string]SliderRange) error {
	if len(ranges) == 0 {
		return nil
	}
	if len(ranges) > 256 {
		return errors.New("at most 256 slider ranges are supported")
	}
	seen := map[string]bool{}
	var visit func(ConfigField, string) error
	visit = func(field ConfigField, path string) error {
		if bounds, ok := ranges[path]; ok && field.UI.Widget == "slider" {
			seen[path] = true
			if math.IsNaN(bounds.Min) || math.IsNaN(bounds.Max) || math.IsInf(bounds.Min, 0) || math.IsInf(bounds.Max, 0) || bounds.Min >= bounds.Max {
				return fmt.Errorf("%s: slider minimum must be less than maximum and both must be finite", path)
			}
		}
		if field.Type == "array" {
			return visit(*field.Items, path+"[]")
		}
		children := field.Fields
		if typ, ok := t.Types[field.Type]; ok {
			children = typ.Fields
		}
		for _, child := range children {
			if err := visit(child, path+"."+child.Name); err != nil {
				return err
			}
		}
		return nil
	}
	for _, field := range t.Fields {
		if err := visit(field, field.Name); err != nil {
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
