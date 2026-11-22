package cwbirrigation_test

import (
	"appdgo/apps/cwbirrigation"
	"appdgo/internal/testsupport"
	"testing"
	"time"
)

func TestIrrigationRequestsOFFAfterUnconfirmedON(t *testing.T) {
	spec, err := cwbirrigation.Type().New("irrigation", []byte(`{
		"enabled":"input_boolean.irrigation",
		"m_temp_celsius":31,"m_temp_hours":13,"minimum_run_minutes":0.2,
		"taps":[{"name":"garden","switch":"switch.test","start_time":"12:01","days":[1],"queue_sensor":"sensor.queue"}],
		"duration_overrides":[{"tap":"garden","manual_minutes":1,"weekly_minutes":20}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	h := testsupport.NewSystemHarness(t, start, "UTC", map[string]string{
		"switch.test": "off", "input_boolean.irrigation": "on", "sensor.queue": "-40",
	}, spec)
	h.SuspendKeepalive()
	h.HA.HoldServiceState.Store(true)
	h.Advance(time.Minute+200*time.Millisecond, true)
	if h.HA.ServiceCount.Load() != 1 || (<-h.HA.ServiceCalls).Service != "turn_on" {
		t.Fatal("scheduled tap did not request ON")
	}
	h.Advance(5*time.Second, true)
	if h.HA.ServiceCount.Load() != 2 || (<-h.HA.ServiceCalls).Service != "turn_off" {
		t.Fatal("irrigation did not request OFF while an earlier ON was unconfirmed")
	}
	h.SetObservedState("switch.test", "on")
	h.Advance(5*time.Second, true)
	if h.HA.ServiceCount.Load() != 3 || (<-h.HA.ServiceCalls).Service != "turn_off" {
		t.Fatal("irrigation did not retry OFF after the late ON")
	}
	h.SetObservedState("switch.test", "off")
	h.Advance(15*time.Second, true)
	if h.HA.ServiceCount.Load() != 3 {
		t.Fatal("irrigation retried after OFF was confirmed")
	}
	h.SetObservedState("switch.test", "on")
	h.Advance(time.Minute+200*time.Millisecond, true)
	if h.HA.ServiceCount.Load() != 4 || (<-h.HA.ServiceCalls).Service != "turn_off" {
		t.Fatal("irrigation did not verify OFF after the next manual run")
	}
}
