package cwbirrigation_test

import (
	"appdgo/apps/cwbirrigation"
	"appdgo/internal/testsupport"
	"strings"
	"testing"
	"time"
)

const manualConfig = `{
	"enabled":"input_boolean.irrigation","m_temp_celsius":31,"m_temp_hours":13,"minimum_run_minutes":0.2,
	"taps":[{"name":"garden","switch":"switch.tap","start_time":"12:30","days":[1],"queue_sensor":"sensor.queue"}],
	"duration_overrides":[{"tap":"garden","manual_minutes":1,"weekly_minutes":20}]
}`

func TestConfigRejectsUnknownTapOverride(t *testing.T) {
	bad := strings.Replace(manualConfig, `"tap":"garden"`, `"tap":"missing"`, 1)
	if _, err := cwbirrigation.Type().New("irrigation", []byte(bad)); err == nil {
		t.Fatal("accepted a duration override for a missing tap")
	}
}

func TestManualTapStopsAtRunLimit(t *testing.T) {
	testsupport.RunHebcalScenarios(t, cwbirrigation.Type(), manualConfig,
		map[string]string{"switch.tap": "off", "input_boolean.irrigation": "on", "sensor.queue": "-40"},
		func(t *testing.T, h *testsupport.SystemHarness, _ string) {
			h.SetObservedState("switch.tap", "on")
			h.Advance(time.Minute-100*time.Millisecond, true)
			h.WaitForState("switch.tap", "on")
			if n := h.HA.ServiceCount.Load(); n != 0 {
				t.Fatalf("early tap shutdown: %d calls", n)
			}
			h.Advance(300*time.Millisecond, true)
			h.RequireService("homeassistant", "turn_off", "switch.tap")
			h.WaitForState("switch.tap", "off")
		})
}
