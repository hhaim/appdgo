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

func TestBoilerShutoffWithUnavailableTemperature(t *testing.T) {
	const check = time.Minute + 200*time.Millisecond
	testsupport.RunHebcalScenarios(t, boilerautomation.Type(), boilerConfig, map[string]string{
		"switch.boiler": "on", "sensor.temperature": "unavailable", "input_boolean.auto": "on",
		"input_number.min": "65", "input_number.max": "75", "sensor.solar": "1000", "sun.sun": "above_horizon",
		"variable.efficiency": "unset",
	}, func(t *testing.T, h *testsupport.SystemHarness, hebcal string) {
		h.RequireService("homeassistant", "turn_off", "switch.boiler")
		h.WaitForState("switch.boiler", "off")
		h.Advance(check, true)
		if n := h.HA.ServiceCount.Load(); n != 1 {
			t.Fatalf("unexpected heating request with unavailable temperature: got %d service calls, want 1", n)
		}

		if hebcal == "off" {
			h.SetObservedState("switch.boiler", "on")
			h.EmitObservedEvent("hebcal.event", map[string]any{"state": "pre"})
			h.RequireService("homeassistant", "turn_off", "switch.boiler")
			h.WaitForState("switch.boiler", "off")

			h.SetObservedState("switch.boiler", "on")
			h.SetObservedState(appdgo.HebcalEntity, "on")
			h.EmitObservedEvent("hebcal.event", map[string]any{"state": "on"})
			h.RequireService("homeassistant", "turn_off", "switch.boiler")
			h.WaitForState("switch.boiler", "off")
		}

		h.SetObservedState("switch.boiler", "on")
		h.Advance(check, true)
		h.RequireService("homeassistant", "turn_off", "switch.boiler")
		h.WaitForState("switch.boiler", "off")
	})
}

func TestBoilerWatchdogWithUnavailableSwitch(t *testing.T) {
	const runtimeLimit = 4 * time.Hour
	for _, tc := range []struct {
		name         string
		confirmedOff bool
	}{
		{name: "unavailable preserves runtime"},
		{name: "confirmed off starts a fresh runtime", confirmedOff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := boilerautomation.Type().New("boiler", []byte(boilerConfig))
			if err != nil {
				t.Fatal(err)
			}
			h := testsupport.NewSystemHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), "UTC", map[string]string{
				"switch.boiler": "on", "sensor.temperature": "40", "input_boolean.auto": "off",
				"input_number.min": "45", "input_number.max": "60", "sensor.solar": "1000", "sun.sun": "above_horizon",
				"variable.efficiency": "unset", appdgo.HebcalEntity: "off",
			}, spec)
			h.SuspendKeepalive()
			h.RequireService("homeassistant", "turn_off", "switch.boiler")
			h.WaitForState("switch.boiler", "off")
			h.SetObservedState("switch.boiler", "on")
			h.SetObservedState("switch.boiler", "unavailable")
			h.Advance(runtimeLimit-time.Minute, true)
			if n := h.HA.ServiceCount.Load(); n != 1 {
				t.Fatalf("watchdog fired before the limit: got %d service calls, want 1", n)
			}
			if tc.confirmedOff {
				h.SetObservedState("switch.boiler", "off")
				h.SetObservedState("switch.boiler", "on")
				h.Advance(runtimeLimit-time.Minute, true)
				if n := h.HA.ServiceCount.Load(); n != 1 {
					t.Fatalf("watchdog carried time over after confirmed OFF: got %d service calls, want 1", n)
				}
			}
			// Allow the first periodic check at or after the four-hour limit.
			h.Advance(2*time.Minute, true)
			h.RequireService("notify", "notify", "")
			h.RequireService("homeassistant", "turn_off", "switch.boiler")
			h.WaitForState("switch.boiler", "off")
		})
	}
}
