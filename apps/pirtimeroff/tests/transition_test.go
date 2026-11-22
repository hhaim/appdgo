package pirtimeroff_test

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
			h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "off", "off")
			for _, missing := range []string{"unavailable", "unknown", "unavailable"} {
				h.SetObservedState(config.Entity, missing)
				h.SetObservedState(config.Entity, tc.active)
				if status := pirStatus(t, h.Runtime); status.Phase != "idle" || status.Timer != nil {
					t.Fatal("network recovery was mistaken for an OFF-to-ON edge", status)
				}
			}
			h.SetObservedState("hebcal.hebcal", "unavailable")
			h.SetObservedState("hebcal.hebcal", "off")
			if status := pirStatus(t, h.Runtime); status.Phase != "idle" || status.Timer != nil {
				t.Fatal("calendar refresh bypassed output edge validation", status)
			}
			h.SetObservedState(config.Entity, "off")
			h.SetObservedState(config.Entity, tc.active)
			waitPIRPhase(t, h.Runtime, "countdown")
			deadline := pirStatus(t, h.Runtime).Timer.Deadline
			h.Advance(time.Minute, true)
			for _, missing := range []string{"unknown", "unavailable"} {
				h.SetObservedState(config.Entity, missing)
				h.SetObservedState(config.Entity, tc.active)
				if status := pirStatus(t, h.Runtime); status.Timer == nil || !status.Timer.Deadline.Equal(deadline) {
					t.Fatal("recovery changed the existing deadline", status)
				}
			}
			h.SetObservedState(config.Entity, "unavailable")
			h.SetObservedState(config.Entity, "off")
			if status := pirStatus(t, h.Runtime); status.Phase != "countdown" || status.Timer == nil || !status.Timer.Deadline.Equal(deadline) {
				t.Fatal("unavailable-to-OFF was mistaken for an ON-to-OFF edge", status)
			}
			// A subsequent genuine rising edge starts a new full interval, even
			// when an ignored recovery edge left an earlier timer installed.
			h.SetObservedState(config.Entity, tc.active)
			if status := pirStatus(t, h.Runtime); status.Timer == nil || !status.Timer.Deadline.Equal(deadline.Add(time.Minute)) {
				t.Fatal("genuine OFF-to-ON did not start a fresh interval", status)
			}
			h.SetObservedState(config.Entity, "off")
			if status := pirStatus(t, h.Runtime); status.Phase != "idle" || status.Timer != nil {
				t.Fatal("genuine ON-to-OFF did not cancel the countdown", status)
			}
			h.Advance(16*time.Minute, true)
			if h.HA.ServiceCount.Load() != 0 {
				t.Fatal("cancelled countdown issued an OFF command")
			}
		})
	}
}

func TestPIRTimerOffRecoveryDoesNotClearShutdownFailure(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off")
	h.HA.HoldServiceState.Store(true)
	h.Advance(15*time.Minute+21*time.Second, true)
	waitPIRPhase(t, h.Runtime, "failed")
	for _, missing := range []string{"unavailable", "unknown"} {
		h.SetObservedState(config.Entity, missing)
		h.SetObservedState(config.Entity, "off")
		if status := pirStatus(t, h.Runtime); status.Phase != "failed" || !strings.Contains(status.LastError, "3 retries") {
			t.Fatal("recovery-to-OFF cleared a shutdown failure", status)
		}
	}
	h.SetObservedState(config.Entity, "on")
	if pirStatus(t, h.Runtime).Phase != "failed" {
		t.Fatal("a rising edge bypassed the failure latch")
	}
	h.SetObservedState(config.Entity, "off")
	if status := pirStatus(t, h.Runtime); status.Phase != "idle" || status.LastError != "" {
		t.Fatal("genuine ON-to-OFF did not clear the failure", status)
	}
}

func TestPIRTimerOffVerificationTakesPriorityUntilConfirmed(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off")
	h.HA.HoldServiceState.Store(true)
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	waitPIRPhase(t, h.Runtime, "verifying_off")

	h.SetObservedState(config.Entity, "unavailable")
	h.SetObservedState(config.Entity, "off")
	h.SetObservedState(config.Entity, "on")
	if status := pirStatus(t, h.Runtime); status.Phase != "verifying_off" || status.Timer != nil {
		t.Fatal("activation started a countdown before OFF was confirmed", status)
	}
	h.Advance(5*time.Second+200*time.Millisecond, true)
	if got := h.HA.ServiceCount.Load(); got != 2 {
		t.Fatalf("OFF request count = %d, want 2", got)
	}
	h.SetObservedState(config.Entity, "off")
	waitPIRPhase(t, h.Runtime, "idle")
	h.SetObservedState(config.Entity, "on")
	if status := pirStatus(t, h.Runtime); status.Phase != "countdown" || status.Timer == nil || status.VerificationTimer != nil {
		t.Fatal("activation after confirmed OFF did not start a fresh countdown", status)
	}
}
