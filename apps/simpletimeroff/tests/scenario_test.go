package simpletimeroff_test

import (
	"appdgo/apps/simpletimeroff"
	"appdgo/internal/testsupport"
	"testing"
	"time"
)

const timerConfig = `{"input_start":"input_boolean.start","input_time":"input_number.minutes","switchs":["switch.room"]}`

func TestConfigRejectsNonListSwitches(t *testing.T) {
	if _, err := simpletimeroff.Type().New("timer", []byte(`{"switchs":"switch.room"}`)); err == nil {
		t.Fatal("accepted a scalar switch list")
	}
}

func TestStartedCountdownTurnsOffSwitchAndResetsTrigger(t *testing.T) {
	testsupport.RunHebcalScenarios(t, simpletimeroff.Type(), timerConfig,
		map[string]string{"input_boolean.start": "off", "input_number.minutes": "1", "switch.room": "on"},
		func(t *testing.T, h *testsupport.SystemHarness, _ string) {
			h.SetObservedState("input_boolean.start", "on")
			h.Advance(time.Minute-100*time.Millisecond, true)
			h.WaitForState("switch.room", "on")
			if n := h.HA.ServiceCount.Load(); n != 0 {
				t.Fatalf("early OFF requests: %d", n)
			}
			h.Advance(300*time.Millisecond, true)
			h.RequireService("homeassistant", "turn_off", "input_boolean.start")
			h.RequireService("homeassistant", "turn_off", "switch.room")
			h.WaitForState("input_boolean.start", "off")
			h.WaitForState("switch.room", "off")
		})
}
