package appdgo

import (
	"encoding/json"
	"math"
	"testing"
)

func TestSliderRangesRequireOnlyFiniteOrderedEndpointsAndSliderPaths(t *testing.T) {
	zero, hundred := 0.0, 100.0
	level := ConfigField{Name: "level", Type: "integer", Min: &zero, Max: &hundred, UI: ConfigUI{Widget: "slider"}}
	typ := AppType{Fields: []ConfigField{
		{Name: "level", Type: "integer", Min: &zero, Max: &hundred, UI: ConfigUI{Widget: "slider"}},
		{Name: "limits", Type: "Tuning"},
		{Name: "zones", Type: "array", Items: &ConfigField{Type: "object", Fields: ConfigFields{level}}},
		{Name: "count", Type: "integer"},
	}, Types: map[string]ConfigType{"Tuning": {Fields: ConfigFields{level}}}}
	config := json.RawMessage(`{"level":600,"limits":{"level":-50},"zones":[{"level":400},{"level":700}],"count":4}`)
	for _, test := range []struct {
		name, path string
		bounds     SliderRange
		valid      bool
	}{
		{"top level", "level", SliderRange{Min: 10, Max: 90}, true},
		{"named object", "limits.level", SliderRange{Min: 10, Max: 90}, true},
		{"array field", "zones[].level", SliderRange{Min: 30, Max: 80}, true},
		{"array excludes a value", "zones[].level", SliderRange{Min: 30, Max: 60}, true},
		{"below hard minimum", "level", SliderRange{Min: -1, Max: 90}, true},
		{"above hard maximum", "level", SliderRange{Min: 10, Max: 101}, true},
		{"inverted", "level", SliderRange{Min: 90, Max: 10}, false},
		{"equal", "level", SliderRange{Min: 60, Max: 60}, false},
		{"fractional integer limit", "level", SliderRange{Min: 10.5, Max: 90}, true},
		{"excludes configured value", "level", SliderRange{Min: 70, Max: 90}, true},
		{"nonfinite", "level", SliderRange{Min: 0, Max: math.Inf(1)}, false},
		{"not a slider", "count", SliderRange{Min: 0, Max: 10}, false},
		{"unknown path", "unknown", SliderRange{Min: 0, Max: 10}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := typ.validateSliderRanges(map[string]SliderRange{test.path: test.bounds})
			if (err == nil) != test.valid {
				t.Fatalf("valid=%v: %v", test.valid, err)
			}
		})
	}
	if _, err := typ.normalize(config); err != nil {
		t.Fatal("slider defaults still capped nested values", err)
	}
	if err := typ.validateSliderRanges(map[string]SliderRange{"zones[].level": {Min: 10, Max: 90}}); err != nil {
		t.Fatal("empty arrays lost their schema paths", err)
	}
}
