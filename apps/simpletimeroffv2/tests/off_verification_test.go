package simpletimeroffv2_test

import (
	"appdgo/apps/simpletimeroffv2"
	"appdgo/internal/testsupport"
	"testing"
	"time"
)

func TestSimpleTimerOffV2WaitsForUsableONAndConfirmsRecoveredOFF(t *testing.T) {
	spec, err := simpletimeroffv2.Type().New("timer", []byte(`{"switch":"switch.test","input_time":"input_number.minutes"}`))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	h := testsupport.NewSystemHarness(t, start, "UTC", map[string]string{"switch.test": "on", "input_number.minutes": "1"}, spec)
	h.SuspendKeepalive()
	h.HA.HoldServiceState.Store(true)
	h.SetObservedState("switch.test", "unavailable")
	h.Advance(time.Minute+200*time.Millisecond, true)
	if h.HA.ServiceCount.Load() != 0 {
		t.Fatal("V2 requested OFF while state was unavailable")
	}
	h.SetObservedState("switch.test", "on")
	h.Advance(5*time.Second, true)
	if h.HA.ServiceCount.Load() != 1 {
		t.Fatal("V2 did not request OFF on its next check")
	}
	h.SetObservedState("switch.test", "unavailable")
	h.SetObservedState("switch.test", "off")
	h.SetObservedState("switch.test", "on")
	const earlyCheck = 6 * time.Second
	h.Advance(earlyCheck, true)
	if h.HA.ServiceCount.Load() != 1 {
		t.Fatal("V2 kept retrying after OFF recovery and a new activation")
	}
	h.Advance(time.Minute-earlyCheck+200*time.Millisecond, true)
	if h.HA.ServiceCount.Load() != 2 {
		t.Fatal("V2 did not start verification for the next countdown")
	}
}
