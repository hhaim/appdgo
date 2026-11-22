package heatapp_test

import (
	"appdgo/apps/heatapp"
	"appdgo/internal/testsupport"
	"strings"
	"testing"
	"time"
)

const coolingConfig = `{
	"switch":"switch.ac","input":"input_boolean.manual","enable":"input_boolean.enabled","sensor_inside":"sensor.indoor",
	"default":"a","mode":"cool","half_band":1,"cool_a":26,"cool_b":25,"cool_c":24,"heat_a":22,"heat_b":21,"heat_c":20
}`

func TestConfigRejectsZeroHysteresisBand(t *testing.T) {
	bad := strings.Replace(coolingConfig, `"half_band":1`, `"half_band":0`, 1)
	if _, err := heatapp.Type().New("heat", []byte(bad)); err == nil {
		t.Fatal("accepted a zero-width hysteresis band")
	}
}

func TestCoolingSwitchUsesBothHysteresisEdges(t *testing.T) {
	testsupport.RunHebcalScenarios(t, heatapp.Type(), coolingConfig, map[string]string{
		"switch.ac": "off", "input_boolean.manual": "off", "input_boolean.enabled": "on", "sensor.indoor": "27",
	}, func(t *testing.T, h *testsupport.SystemHarness, _ string) {
		h.SetObservedState("input_boolean.manual", "on")
		h.Advance(5*time.Second+200*time.Millisecond, true)
		if n := h.HA.ServiceCount.Load(); n != 0 {
			t.Fatalf("cooling started at the exact upper boundary: %d calls", n)
		}
		h.SetObservedState("sensor.indoor", "28")
		h.RequireService("switch", "turn_on", "switch.ac")
		h.WaitForState("switch.ac", "on")
		h.SetObservedState("sensor.indoor", "25")
		h.Advance(5*time.Second+200*time.Millisecond, true)
		h.WaitForState("switch.ac", "on")
		if n := h.HA.ServiceCount.Load(); n != 1 {
			t.Fatalf("cooling stopped at the exact lower boundary: %d calls", n)
		}
		h.SetObservedState("sensor.indoor", "24.9")
		h.RequireService("switch", "turn_off", "switch.ac")
		h.WaitForState("switch.ac", "off")
	})
}
