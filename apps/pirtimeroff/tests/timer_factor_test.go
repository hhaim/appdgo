package pirtimeroff_test

import (
	"appdgo/apps/pirtimeroff"
	"context"
	"testing"
	"time"
)

func TestSimulationFactorSpeedsCountdownAndOffVerification(t *testing.T) {
	start := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, start, config, "off", "off")
	if err := h.Runtime.SetSimulationTimerFactor(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	h.HA.HoldServiceState.Store(true)
	h.SetObservedState(config.Entity, "on")
	if status := pirStatus(t, h.Runtime); status.Config.DurationMinutes != 15 || status.Timer == nil || !status.Timer.Deadline.Equal(start.Add(90*time.Second)) {
		t.Fatal("countdown speed changed the config or used the wrong delay", status)
	}
	h.Advance(90*time.Second+200*time.Millisecond, true)
	status := pirStatus(t, h.Runtime)
	if status.Phase != "verifying_off" || status.VerificationTimer == nil || !status.VerificationTimer.Deadline.Before(start.Add(91*time.Second)) {
		t.Fatal("five-second verification was not scaled to half a second", status)
	}
	h.Advance(3*time.Second, true)
	status = pirStatus(t, h.Runtime)
	if status.Phase != "failed" || status.Attempts != 4 || h.HA.ServiceCount.Load() != 4 || status.Config.DurationMinutes != 15 {
		t.Fatal("scaled verification did not retain its bounded retry policy", status)
	}
}
