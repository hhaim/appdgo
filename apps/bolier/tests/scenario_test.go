package boilerautomation_test

import (
	"appdgo"
	boilerautomation "appdgo/apps/bolier"
	"appdgo/internal/testsupport"
	"strings"
	"testing"
	"time"
)

const boilerConfig = `{
	"switch":"switch.boiler","temp":"sensor.temperature","input_automation":"input_boolean.auto",
	"input_temp_min":"input_number.min","input_temp_max":"input_number.max",
	"sensor_eff_power":"variable.efficiency","input_sensor":"sensor.solar","input_min":3000
}`

func TestConfigRejectsSolarThresholdOutsideRange(t *testing.T) {
	bad := strings.Replace(boilerConfig, "3000", "999", 1)
	if _, err := boilerautomation.Type().New("boiler", []byte(bad)); err == nil {
		t.Fatal("accepted a threshold below 1000 W")
	}
}

func TestStartupHeatingAndShabbatGate(t *testing.T) {
	const check = time.Minute + 200*time.Millisecond
	testsupport.RunHebcalScenarios(t, boilerautomation.Type(), boilerConfig, map[string]string{
		"switch.boiler": "on", "sensor.temperature": "40", "input_boolean.auto": "on",
		"input_number.min": "45", "input_number.max": "60", "sensor.solar": "1000", "sun.sun": "above_horizon",
		"variable.efficiency": "unset",
	}, func(t *testing.T, h *testsupport.SystemHarness, hebcal string) {
		h.RequireService("homeassistant", "turn_off", "switch.boiler")
		h.WaitForState("switch.boiler", "off")
		testsupport.WaitFor(t, func() bool { return h.HA.State("variable.efficiency") == "0.0" })
		if hebcal == "on" {
			h.Advance(check, true)
			if n := h.HA.ServiceCount.Load(); n != 1 {
				t.Fatalf("heating was requested during retained Shabbat state: %d calls", n)
			}
			h.SetObservedState(appdgo.HebcalEntity, "off")
			h.EmitObservedEvent("hebcal.event", map[string]any{"state": "off"})
		}
		h.Advance(check, true)
		h.RequireService("homeassistant", "turn_on", "switch.boiler")
		h.WaitForState("switch.boiler", "on")
		h.SetObservedState("sensor.temperature", "61")
		h.Advance(check, true)
		h.RequireService("homeassistant", "turn_off", "switch.boiler")
		h.WaitForState("switch.boiler", "off")
		h.SetObservedState("sensor.temperature", "40")
		h.Advance(check, true)
		h.RequireService("homeassistant", "turn_on", "switch.boiler")
		h.WaitForState("switch.boiler", "on")
		h.SetObservedState(appdgo.HebcalEntity, "on")
		h.EmitObservedEvent("hebcal.event", map[string]any{"state": "on"})
		h.RequireService("homeassistant", "turn_off", "switch.boiler")
		h.WaitForState("switch.boiler", "off")
		h.Advance(check, true)
		if n := h.HA.ServiceCount.Load(); n != 5 {
			t.Fatalf("unexpected requests after Shabbat shutdown: %d calls", n)
		}
	})
}
