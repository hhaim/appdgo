package appdgo

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEmbeddedMetadataAndSharedSchedule(t *testing.T) {
	raw := []byte(`
id: schedule-test
label: Schedule test
description: Shared schema.
config_description: Configure rules.
fields:
  schedule: {type: Schedule@1, required: true, label: Schedule, help: Shared rules.}
  settings:
    type: object
    label: Settings
    help: Nested tuning.
    ui: {section: tunable}
    fields:
      count: {type: integer, label: Count, help: Threshold., default: 3, minimum: 1, maximum: 5, apply: live}
`)
	typ, err := LoadAppType(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	if typ.Fields[0].Name != "schedule" || typ.Fields[1].Name != "settings" {
		t.Fatal("metadata order lost")
	}
	if typ.Fields[1].UI.Section != "tunable" {
		t.Fatal("field presentation hint lost")
	}
	for _, test := range []struct {
		value string
		valid bool
	}{
		{`{"schedule":{"rules":[{"start":{"d":1,"t":"18:00"},"end":{"d":1,"t":"23:00"}}]},"settings":{}}`, true},
		{`{"schedule":[{"global_cfg":true,"disable_startup":true},{"start":{"d":1,"t":"18:00"},"end":{"d":2,"t":"07:00"}}]}`, true},
		{`{"schedule":{"rules":[{"start":{"d":0,"t":"18:00"},"end":{"d":1,"t":"23:00"}}]}}`, false},
		{`{"schedule":{"rules":[{"start":{"d":1,"t":"18:00"},"end":{"d":1,"t":"18:00"}}]}}`, false},
		{`{"schedule":{"rules":[]}}`, false},
		{`{"schedule":{"rules":[{"start":{"t":"18:00"},"end":{"t":"23:00"}}]}}`, false},
		{`{"schedule":{"rules":[{"start":{"d":1,"t":"18:00"},"end":{"d":1,"t":"23:00"},"extra":1}]}}`, false},
		{`{"schedule":{"rules":[{"start":{"d":1,"t":"18:00"},"end":{"d":1,"t":"23:00"}}]},"settings":{"count":8}}`, false},
	} {
		normalized, err := typ.normalize([]byte(test.value))
		if (err == nil) != test.valid {
			t.Fatalf("%s: %v", test.value, err)
		}
		if test.valid && !strings.Contains(string(normalized), `"event_type":"hebcal.event"`) {
			t.Fatal("shared defaults not materialized", string(normalized))
		}
	}
}
func TestMetadataRejectsUnknownFieldsCyclesAndInvalidDefaults(t *testing.T) {
	base := `id: test
label: Test
description: Test metadata.
config_description: Test fields.
fields:
  value: {type: integer, label: Value, help: Test., minimum: 1, maximum: 5, default: 3}
`
	for _, raw := range []string{
		strings.Replace(base, "minimum:", "minimumm:", 1),
		strings.Replace(base, "default: 3", "default: 8", 1),
		strings.Replace(base, "maximum: 5", "maximum: 0", 1),
		strings.Replace(base, "type: integer", "type: Missing@1", 1),
		base + "---\n" + base,
		base + "fields: {}\n",
		strings.Replace(base, "  value:", "  value: {type: string, label: Value, help: Test.}\n  value:", 1),
		strings.Replace(base, "type: integer", "type: integer, apply: typo", 1),
		strings.Replace(base, "type: integer", "type: integer, ui: {section: typo}", 1),
	} {
		if _, err := LoadAppType([]byte(raw), nil); err == nil {
			t.Fatalf("invalid metadata accepted: %s", raw)
		}
	}
	var typ AppType
	typ.SchemaVersion = 1
	typ.Fields = []ConfigField{{Name: "loop", Label: "Loop", Help: "Cycle", Type: "Loop"}}
	typ.Types = map[string]ConfigType{"Loop": {Fields: typ.Fields}}
	if err := typ.validateSchema(); err == nil {
		t.Fatal("cyclic schema accepted")
	}
}
func TestLiveComparisonUsesCompleteActiveConfiguration(t *testing.T) {
	typ := AppType{Fields: []ConfigField{{Name: "threshold", Type: "integer", Apply: "live"}, {Name: "entity", Type: "entity"}}}
	a := json.RawMessage(`{"threshold":2000,"entity":"sensor.first"}`)
	if !typ.canApplyLive(a, []byte(`{"threshold":1800,"entity":"sensor.first"}`)) {
		t.Fatal("live edit rejected")
	}
	if typ.canApplyLive(a, []byte(`{"threshold":1800,"entity":"sensor.second"}`)) {
		t.Fatal("pending structural change applied")
	}
}

func TestTunableWidgetCompatibility(t *testing.T) {
	for _, test := range []struct {
		field string
		valid bool
	}{
		{"{type: boolean, ui: {widget: toggle}, default: true}", true},
		{"{type: string, ui: {widget: text_input}, default: hello}", true},
		{"{type: select, ui: {widget: dropdown}, options: [eco, boost], default: eco}", true},
		{"{type: Schedule@1, ui: {widget: weekly_schedule}}", true},
		{"{type: string, ui: {widget: toggle}}", false},
		{"{type: boolean, ui: {widget: dropdown}}", false},
		{"{type: string, ui: {widget: weekly_schedule}}", false},
		{"{type: boolean, ui: {widget: number_input}}", false},
	} {
		raw := "id: test\nlabel: Test\ndescription: Test controls.\nconfig_description: Example values.\ntags: [testing]\nfields:\n  value: " + strings.Replace(test.field, "{type:", "{label: Value, help: Example., type:", 1) + "\n"
		typ, err := LoadAppType([]byte(raw), nil)
		if (err == nil) != test.valid {
			t.Fatalf("%s: %v", test.field, err)
		}
		if test.valid && (len(typ.Tags) != 1 || typ.Tags[0] != "testing") {
			t.Fatal("immutable type tags were lost")
		}
	}
}
