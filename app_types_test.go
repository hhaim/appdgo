package appdgo

import (
	"encoding/json"
	"testing"
)

func TestTypedConfigurationDefaultsAndValidation(t *testing.T) {
	min, max := 1.0, 5.0
	definition := AppType{Fields: []ConfigField{
		{Name: "enabled", Label: "Enabled", Type: "boolean", Default: false},
		{Name: "count", Label: "Count", Type: "integer", Required: true, Min: &min, Max: &max},
		{Name: "clock", Label: "Clock", Type: "time"},
		{Name: "choice", Label: "Choice", Type: "select", Options: []string{"a", "b"}, Default: "a"},
		{Name: "entities", Label: "Entities", Type: "entity_list", Required: true},
	}}
	for _, test := range []struct {
		raw   string
		valid bool
	}{
		{`{"count":3,"entities":["light.desk"]}`, true},
		{`{"count":3,"clock":"07:30:00","entities":["light.desk"]}`, true},
		{`{"count":3,"enabled":false,"entities":["light.desk"]}`, true},
		{`{"count":3.5,"entities":["light.desk"]}`, false},
		{`{"count":8,"entities":["light.desk"]}`, false},
		{`{"count":3,"clock":"25:00","entities":["light.desk"]}`, false},
		{`{"count":3,"choice":"unknown","entities":["light.desk"]}`, false},
		{`{"count":3,"entities":["wrong"]}`, false},
		{`{"count":3,"entities":[]}`, false},
		{`{"count":3,"entities":["light.desk"],"extra":true}`, false},
		{`{"entities":["light.desk"]}`, false},
	} {
		normalized, err := definition.normalize([]byte(test.raw))
		if (err == nil) != test.valid {
			t.Fatalf("%s: %v", test.raw, err)
		}
		if test.valid {
			var values map[string]any
			json.Unmarshal(normalized, &values)
			if values["enabled"] != false || values["choice"] != "a" {
				t.Fatal("defaults were not applied")
			}
		}
	}
}
