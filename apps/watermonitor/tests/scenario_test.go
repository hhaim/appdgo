package watermonitor_test

import (
	"appdgo/apps/watermonitor"
	"appdgo/internal/testsupport"
	"testing"
	"time"
)

func TestConfigRejectsSharedBurstAndLeakOutput(t *testing.T) {
	raw := []byte(`{"sensor_water_total":"sensor.water","sensor_water_bursts":"variable.water","sensor_water_leak_detector":"variable.water"}`)
	if _, err := watermonitor.Type().New("water", raw); err == nil {
		t.Fatal("accepted identical burst and leak outputs")
	}
}

func TestQuietReadingCompletesBurstAndPulsesOutput(t *testing.T) {
	testsupport.RunHebcalScenarios(t, watermonitor.Type(), `{
		"sensor_water_total":"sensor.water","sensor_water_bursts":"variable.burst",
		"sensor_water_leak_detector":"variable.leak","presence_entity":"person.resident","flow_quiet_seconds":30
	}`, map[string]string{"sensor.water": "100", "person.resident": "home", "sun.sun": "above_horizon"},
		func(t *testing.T, h *testsupport.SystemHarness, _ string) {
			h.SetObservedState("sensor.water", "102")
			h.Advance(29900*time.Millisecond, true)
			h.SetObservedState("sensor.water", "102")
			h.Advance(300*time.Millisecond, true)
			if n := h.HA.ServiceCount.Load(); n != 0 {
				t.Fatalf("burst completed without a fresh quiet reading: %d calls", n)
			}
			h.SetObservedState("sensor.water", "102")
			pulse := h.RequireService("variable", "set_variable", "")
			if pulse.Data["variable"] != "burst" || pulse.Data["value"] != float64(2) {
				t.Fatalf("unexpected burst pulse: %+v", pulse)
			}
			h.Advance(200*time.Millisecond, true)
			h.Advance(1200*time.Millisecond, true)
			clear := h.RequireService("variable", "set_variable", "")
			if clear.Data["variable"] != "burst" || clear.Data["value"] != float64(0) {
				t.Fatalf("unexpected pulse reset: %+v", clear)
			}
		})
}
