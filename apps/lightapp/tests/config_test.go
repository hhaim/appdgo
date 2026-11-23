package lightapp_test

import (
	"appdgo/ada"
	"appdgo/apps/lightapp"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

const (
	instanceID = "light-app"
	luxSensor  = "sensor.room_lux"
	output     = "group.room_lamps"
)

func lightConfig(t *testing.T, schedule ada.ScheduleConfig, overrides map[string]any) json.RawMessage {
	t.Helper()
	cfg := map[string]any{
		"lux_sensor": luxSensor, "output": output, "schedule": schedule,
		"turn_on_below_lux": 700, "turn_off_above_lux": 950,
	}
	for field, value := range overrides {
		cfg[field] = value
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func weeklyWindow(end string) ada.ScheduleConfig {
	return ada.ScheduleConfig{DisableStartup: true, Rules: []ada.Rule{{
		Start: ada.Point{Day: 1, Time: "12:01"}, End: ada.Point{Day: 1, Time: end},
	}}}
}

func TestLightConfigRegistersSelectedInputs(t *testing.T) {
	typ := lightapp.Type()
	for _, target := range []string{output, "light.room", "switch.room"} {
		t.Run(target, func(t *testing.T) {
			raw := lightConfig(t, weeklyWindow("19:00"), map[string]any{"output": target, "turn_on_below_lux": 0})
			spec, err := typ.New(instanceID, raw)
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{luxSensor, target}; !slices.Equal(spec.ReadDependencies, want) {
				t.Fatalf("read dependencies = %v, want %v", spec.ReadDependencies, want)
			}
			if !spec.AllowUnavailableInputs || spec.PrepareConfig == nil {
				t.Fatal("expected unavailable-input handling and live configuration")
			}
		})
	}
}

func TestLightConfigRejectsInvalidValuesOnCreateAndEdit(t *testing.T) {
	typ := lightapp.Type()
	schedule := weeklyWindow("19:00")
	spec, err := typ.New(instanceID, lightConfig(t, schedule, nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, field string
		value       any
		want        string
	}{
		{"sensor domain", "lux_sensor", "binary_sensor.motion", "lux_sensor"},
		{"output domain", "output", "climate.room", "output"},
		{"invalid output ID", "output", "group.bad.name", "output"},
		{"empty schedule", "schedule", nil, "schedule"},
		{"equal thresholds", "turn_on_below_lux", 950, "lux thresholds"},
		{"reversed thresholds", "turn_off_above_lux", 600, "lux thresholds"},
		{"negative threshold", "turn_on_below_lux", -1, "lux thresholds"},
		{"fractional threshold", "turn_off_above_lux", 950.5, "turn_off_above_lux"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := lightConfig(t, schedule, map[string]any{tc.field: tc.value})
			if _, err := typ.New(instanceID, raw); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("create validation error = %v, want %q", err, tc.want)
			}
			if apply, err := spec.PrepareConfig(raw); apply != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("edit returned installer=%t, error=%v, want no installer and %q", apply != nil, err, tc.want)
			}
		})
	}
}
