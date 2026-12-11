package alarm_test

import (
	"appdgo/internal/testsupport"
	"testing"
	"time"
)

const (
	backDoorPIR = "binary_sensor.alarm_example_z4_1"
	stairsPIR   = "binary_sensor.alarm_example_z4_2"
)

type confirmationCount struct {
	Pending       int
	LastConfirmed int `json:"last_confirmed"`
}

func requireMotionCounts(t *testing.T, h *scenario, required int, day, night confirmationCount) {
	t.Helper()
	got := testsupport.ReadAppStatus[struct {
		Counts struct {
			Required   int
			Day, Night confirmationCount
		} `json:"motion_confirmation"`
	}](t, h.Runtime, instance).Counts
	if got.Required != required || got.Day != day || got.Night != night {
		t.Fatalf("PIR confirmation = %+v, want threshold %d, Day=%+v, Night=%+v", got, required, day, night)
	}
}

func TestUnexpectedMotionConfirmation(t *testing.T) {
	startDay := func(t *testing.T) *scenario {
		t.Helper()
		h := newScenario(t, date(t, 8, 0, 0), func(cfg map[string]any) {
			cfg["unexpected_motion_min_sensors"] = 2
			cfg["timers"].(map[string]any)["unexpected_motion_window_seconds"] = 30
			cfg["notifications"] = map[string]bool{}
		})
		h.leave()
		return h
	}

	t.Run("different PIRs in the same zone confirm the fallback", func(t *testing.T) {
		h := startDay(t)
		h.SetObservedState(backDoorPIR, "on")
		h.expect(t, "Armed_day", "idle", 0)
		requireMotionCounts(t, h, 2, confirmationCount{Pending: 1}, confirmationCount{})
		h.Advance(20*time.Second, true)
		h.SetObservedState(stairsPIR, "on")
		h.expect(t, "Armed_day", "delay", 3)
		requireMotionCounts(t, h, 2, confirmationCount{LastConfirmed: 2}, confirmationCount{})
		h.Advance(29*time.Second, true)
		if h.HA.State(bell) != "off" {
			t.Fatal("L3 silent delay elapsed before 30 seconds from confirmation")
		}
		h.Advance(1200*time.Millisecond, true)
		h.WaitForState(bell, "on")
	})

	t.Run("repeats count once and the original deadline clears the window", func(t *testing.T) {
		h := startDay(t)
		h.SetObservedState(backDoorPIR, "on")
		h.Advance(20*time.Second, true)
		h.SetObservedState(backDoorPIR, "off")
		h.SetObservedState(backDoorPIR, "on")
		h.expect(t, "Armed_day", "idle", 0)
		requireMotionCounts(t, h, 2, confirmationCount{Pending: 1}, confirmationCount{})
		h.Advance(11*time.Second, true)
		h.expect(t, "Armed_day", "idle", 0)
		requireMotionCounts(t, h, 2, confirmationCount{}, confirmationCount{})
		h.SetObservedState(stairsPIR, "on")
		h.expect(t, "Armed_day", "idle", 0)
		requireMotionCounts(t, h, 2, confirmationCount{Pending: 1}, confirmationCount{})
	})

	t.Run("Day and Night windows count independently", func(t *testing.T) {
		h := newScenario(t, date(t, 1, 0, 0), func(cfg map[string]any) {
			cfg["unexpected_motion_min_sensors"] = 2
			cfg["policy"].(map[string]any)["overnight_entry"] = map[string]any{"path": []string{"z1", "z2"}, "window_seconds": 300}
			cfg["notifications"] = map[string]bool{}
		})
		h.Advance(30*time.Minute+time.Second, true)
		requireAlarmPolicies(t, h, true, true, "idle")
		h.SetObservedState(backDoorPIR, "on")
		h.Advance(10*time.Second, true)
		h.motion("z3")
		requireAlarmPolicies(t, h, true, true, "idle")
		requireMotionCounts(t, h, 2, confirmationCount{Pending: 1}, confirmationCount{Pending: 1})
		h.Advance(10*time.Second, true)
		h.SetObservedState(stairsPIR, "on")
		requireAlarmPolicies(t, h, true, true, "delay")
		requireMotionCounts(t, h, 2, confirmationCount{Pending: 1}, confirmationCount{LastConfirmed: 2})
	})

	t.Run("a legacy config applies the fallback immediately", func(t *testing.T) {
		h := newScenario(t, date(t, 8, 0, 0), nil)
		h.leave()
		h.SetObservedState(backDoorPIR, "on")
		h.expect(t, "Armed_day", "delay", 3)
		requireMotionCounts(t, h, 1, confirmationCount{LastConfirmed: 1}, confirmationCount{})
	})
}
