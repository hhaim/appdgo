package appdgo

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestSimulationFactorScalesOnlyAppRelativeStartsAndResets(t *testing.T) {
	r, c := sdkFixture(t)
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	r.timerFactor = 10
	callback := func(*AppContext, TimerEvent) {}
	h, err := c.RunIn(10*time.Minute, callback)
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := c.InfoTimer(h); !info.Deadline.Equal(now.Add(time.Minute)) {
		t.Fatal("ten-minute app timer was not scaled to one minute", info)
	}
	if err := c.ResetTimer(h, 20*time.Minute); err != nil {
		t.Fatal(err)
	}
	if info, _ := c.InfoTimer(h); !info.Deadline.Equal(now.Add(2 * time.Minute)) {
		t.Fatal("reset did not scale the new delay", info)
	}
	system, err := r.after(10*time.Minute, "system", 0, func() {})
	if err != nil || !r.supervisor.timers[system].info.Deadline.Equal(now.Add(10*time.Minute)) {
		t.Fatal("simulation scaled a system deadline", err)
	}
	absolute, err := c.RunAtTime(now.Add(10*time.Minute), callback)
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := c.InfoTimer(absolute); !info.Deadline.Equal(now.Add(10 * time.Minute)) {
		t.Fatal("simulation scaled a wall-clock deadline", info)
	}
	r.timerFactor = 1
	if info, _ := c.InfoTimer(h); !info.Deadline.Equal(now.Add(2 * time.Minute)) {
		t.Fatal("factor edit moved an existing deadline", info)
	}
	if current, err := c.Now(); err != nil || !current.Equal(now) {
		t.Fatal("simulation changed wall time", current, err)
	}
	r.timerFactor = 10
	if _, err := c.RunIn(-time.Nanosecond, callback); err == nil {
		t.Fatal("negative delay became zero after scaling")
	}
	if err := c.ResetTimer(h, -time.Nanosecond); err == nil {
		t.Fatal("negative reset delay became zero after scaling")
	}
	r.timerFactor = 0.5
	if _, err := c.RunIn(maxTimerDelay, callback); err == nil {
		t.Fatal("scaled duration overflow was accepted")
	}
}

func TestSimulationTimerFactorRejectsInvalidNumbers(t *testing.T) {
	r, _ := sdkFixture(t)
	for _, factor := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := r.SetSimulationTimerFactor(context.Background(), factor); err == nil {
			t.Fatal("invalid simulation factor accepted", factor)
		}
	}
}
