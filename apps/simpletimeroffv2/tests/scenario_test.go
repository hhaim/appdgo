package simpletimeroffv2_test

import (
	"appdgo/apps/simpletimeroffv2"
	"appdgo/internal/testsupport"
	"testing"
	"time"
)

func TestConfigRejectsNonStringDurationEntity(t *testing.T) {
	if _, err := simpletimeroffv2.Type().New("timer", []byte(`{"switch":"switch.room","input_time":42}`)); err == nil {
		t.Fatal("accepted a duration helper without an entity ID")
	}
}

func TestSwitchOffAfterObservedOn(t *testing.T) {
	testsupport.RunHebcalScenarios(t, simpletimeroffv2.Type(),
		`{"switch":"switch.room","input_time":"input_number.minutes"}`,
		map[string]string{"switch.room": "off", "input_number.minutes": "1"},
		func(t *testing.T, h *testsupport.SystemHarness, _ string) {
			h.SetObservedState("switch.room", "on")
			h.Advance(time.Minute-100*time.Millisecond, true)
			h.WaitForState("switch.room", "on")
			if n := h.HA.ServiceCount.Load(); n != 0 {
				t.Fatalf("early OFF requests: %d", n)
			}
			h.Advance(300*time.Millisecond, true)
			h.RequireService("homeassistant", "turn_off", "switch.room")
			h.WaitForState("switch.room", "off")
			h.Advance(6*time.Second, true)
			if n := h.HA.ServiceCount.Load(); n != 1 {
				t.Fatalf("service calls after observed OFF: %d", n)
			}
		})
}
