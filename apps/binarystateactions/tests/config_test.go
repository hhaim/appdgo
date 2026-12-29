package binarystateactions_test

import (
	"appdgo"
	"appdgo/apps/binarystateactions"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestConfigValidation(t *testing.T) {
	typ := binarystateactions.Type()
	for _, tc := range []struct {
		name   string
		config string
		want   string
	}{
		{"invalid input", `{"trigger_entity":"trigger","transition":"any"}`, "trigger_entity"},
		{"invalid transition", `{"trigger_entity":"binary_sensor.trigger","transition":"toggle"}`, "transition"},
		{"duplicate target", `{"trigger_entity":"binary_sensor.trigger","transition":"any",
			"turn_off_entities":["light.test","light.test"]}`, "appears more than once"},
		{"conflicting actions", `{"trigger_entity":"binary_sensor.trigger","transition":"any",
			"turn_off_entities":["light.test"],"turn_on_entities":["light.test"]}`, "appears more than once"},
		{"invalid notification", `{"trigger_entity":"binary_sensor.trigger","transition":"any",
			"notify_if":{"entity_id":"group.shutters","state":"off","message":" "}}`, "notify_if"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := typ.New("test", json.RawMessage(tc.config))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestReadDependencies(t *testing.T) {
	typ := binarystateactions.Type()
	for _, tc := range []struct {
		name   string
		config string
		want   []string
	}{
		{"default calendar and shared trigger observation", `{
			"trigger_entity":"binary_sensor.trigger","transition":"any",
			"notify_if":{"entity_id":"binary_sensor.trigger","state":"on","message":"Triggered"}}`,
			[]string{"binary_sensor.trigger", appdgo.HebcalEntity}},
		{"calendar opt out and output observation", `{
			"trigger_entity":"binary_sensor.trigger","transition":"any","pause_for_hebcal":false,
			"turn_on_entities":["group.shutters","light.room"],
			"notify_if":{"entity_id":"group.shutters","state":"off","message":"Shutters open"}}`,
			[]string{"binary_sensor.trigger", "group.shutters"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := typ.New("test", json.RawMessage(tc.config))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(spec.ReadDependencies, tc.want) {
				t.Fatalf("read dependencies = %v, want %v", spec.ReadDependencies, tc.want)
			}
		})
	}
}
