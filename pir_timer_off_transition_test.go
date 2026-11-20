package appdgo_test

import (
	"appdgo/apps/pirtimeroff"
	"strings"
	"testing"
	"time"
)

func TestPIRTimerOffOutputRequiresKnownEdges(t *testing.T) {
	for _, tc := range []struct{ entity, active string }{
		{"light.room", "on"}, {"switch.room", "on"}, {"climate.room", "cool"},
	} {
		t.Run(tc.entity, func(t *testing.T) {
			config := pirtimeroff.Config{Entity: tc.entity, DurationMinutes: 15}
			h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "off", "off", nil)
			for _, missing := range []string{"unavailable", "unknown", "unavailable"} {
				setPIRState(t, h, config.Entity, missing)
				setPIRState(t, h, config.Entity, tc.active)
				if status := pirStatus(t, h.r); status.Phase != "idle" || status.Timer != nil {
					t.Fatal("network recovery was mistaken for an OFF-to-ON edge", status)
				}
			}
			setPIRState(t, h, "hebcal.hebcal", "unavailable")
			setPIRState(t, h, "hebcal.hebcal", "off")
			if status := pirStatus(t, h.r); status.Phase != "idle" || status.Timer != nil {
				t.Fatal("calendar refresh bypassed output edge validation", status)
			}
			setPIRState(t, h, config.Entity, "off")
			setPIRState(t, h, config.Entity, tc.active)
			waitPIRPhase(t, h.r, "countdown")
			deadline := pirStatus(t, h.r).Timer.Deadline
			h.advance(time.Minute, true)
			for _, missing := range []string{"unknown", "unavailable"} {
				setPIRState(t, h, config.Entity, missing)
				setPIRState(t, h, config.Entity, tc.active)
				if status := pirStatus(t, h.r); status.Timer == nil || !status.Timer.Deadline.Equal(deadline) {
					t.Fatal("recovery changed the existing deadline", status)
				}
			}
			setPIRState(t, h, config.Entity, "unavailable")
			setPIRState(t, h, config.Entity, "off")
			if status := pirStatus(t, h.r); status.Phase != "countdown" || status.Timer == nil || !status.Timer.Deadline.Equal(deadline) {
				t.Fatal("unavailable-to-OFF was mistaken for an ON-to-OFF edge", status)
			}
			// A subsequent genuine rising edge starts a new full interval, even
			// when an ignored recovery edge left an earlier timer installed.
			setPIRState(t, h, config.Entity, tc.active)
			if status := pirStatus(t, h.r); status.Timer == nil || !status.Timer.Deadline.Equal(deadline.Add(time.Minute)) {
				t.Fatal("genuine OFF-to-ON did not start a fresh interval", status)
			}
			setPIRState(t, h, config.Entity, "off")
			if status := pirStatus(t, h.r); status.Phase != "idle" || status.Timer != nil {
				t.Fatal("genuine ON-to-OFF did not cancel the countdown", status)
			}
			h.advance(16*time.Minute, true)
			if h.ha.serviceCount.Load() != 0 {
				t.Fatal("cancelled countdown issued an OFF command")
			}
		})
	}
}

func TestPIRTimerOffRecoveryDoesNotClearShutdownFailure(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off", nil)
	h.ha.holdServiceState.Store(true)
	h.advance(15*time.Minute+21*time.Second, true)
	waitPIRPhase(t, h.r, "failed")
	for _, missing := range []string{"unavailable", "unknown"} {
		setPIRState(t, h, config.Entity, missing)
		setPIRState(t, h, config.Entity, "off")
		if status := pirStatus(t, h.r); status.Phase != "failed" || !strings.Contains(status.LastError, "3 retries") {
			t.Fatal("recovery-to-OFF cleared a shutdown failure", status)
		}
	}
	setPIRState(t, h, config.Entity, "on")
	if pirStatus(t, h.r).Phase != "failed" {
		t.Fatal("a rising edge bypassed the failure latch")
	}
	setPIRState(t, h, config.Entity, "off")
	if status := pirStatus(t, h.r); status.Phase != "idle" || status.LastError != "" {
		t.Fatal("genuine ON-to-OFF did not clear the failure", status)
	}
}
