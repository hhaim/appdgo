package inverteracapp_test

import (
	"appdgo"
	"appdgo/apps/inverteracapp"
	"appdgo/internal/testsupport"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const inverterConfig = `{
	"climate_entity":"climate.ac","input":"input_boolean.manual","enable":"input_boolean.enabled",
	"sensor_inside":"sensor.indoor","sensor_outside":"sensor.outdoor","default":"comfort",
	"recheck_minutes":1,"off_pause_minutes":1,"sensor_max_age_minutes":10,
	"profiles":[{"name":"comfort","cool":{"midpoint":25,"half_band":1,"setpoint":23},
		"heat":{"midpoint":20,"half_band":1,"setpoint":21}}]
}`

func TestConfigRejectsUnknownManualProfile(t *testing.T) {
	bad := strings.Replace(inverterConfig, `"default":"comfort"`, `"default":"missing"`, 1)
	if _, err := inverteracapp.Type().New("inverter", []byte(bad)); err == nil {
		t.Fatal("accepted a manual profile absent from profiles")
	}
}

func TestCoolingRequiresFreshInputsAndStopsAfterConfirmedRun(t *testing.T) {
	testsupport.RunHebcalScenarios(t, inverteracapp.Type(), inverterConfig, map[string]string{
		"climate.ac": "off", "input_boolean.manual": "off", "input_boolean.enabled": "on",
		"sensor.indoor": "31", "sensor.outdoor": "32",
	}, func(t *testing.T, h *testsupport.SystemHarness, _ string) {
		h.SetObservedState("input_boolean.manual", "on")
		h.SetObservedState("sensor.indoor", "31")
		h.Advance(time.Second, true)
		if n := h.HA.ServiceCount.Load(); n != 0 {
			t.Fatalf("cooling started with a restored outdoor sample: %d calls", n)
		}
		h.SetObservedState("sensor.outdoor", "32")
		call := h.RequireService("climate", "set_temperature", "climate.ac")
		if call.Data["hvac_mode"] != "cool" || call.Data["temperature"] != float64(23) {
			t.Fatalf("unexpected cooling request: %+v", call)
		}
		h.SetObservedState("climate.ac", "cool")
		response, err := h.Runtime.RequestApp(t.Context(), "inverter-ac-app", appdgo.AppRequest{Method: "GET", Path: "tuning-context"})
		if err != nil || response.Status != 200 {
			t.Fatalf("read tuning context: %+v, %v", response, err)
		}
		var tuning struct{ Mode, Profile string }
		if err := json.Unmarshal(response.Body, &tuning); err != nil || tuning.Mode != "cool" || tuning.Profile != "comfort" {
			t.Fatalf("unexpected tuning context: %+v, %v", tuning, err)
		}
		h.Advance(time.Minute-100*time.Millisecond, true)
		h.WaitForState("climate.ac", "cool")
		if n := h.HA.ServiceCount.Load(); n != 1 {
			t.Fatalf("cooling stopped before its run limit: %d calls", n)
		}
		h.Advance(300*time.Millisecond, true)
		h.RequireService("climate", "turn_off", "climate.ac")
		h.WaitForState("climate.ac", "off")
	})
}
