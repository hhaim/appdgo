package pirtimeroff_test

import (
	"appdgo"
	"appdgo/apps/pirtimeroff"
	"appdgo/internal/testsupport"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestPIRTimerOffScenarios(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Jerusalem")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 22, 12, 0, 0, 0, zone)
	const interval = 15 * time.Minute
	const tick = 100 * time.Millisecond
	// Allow the wheel to dispatch a timer that is due on a tick boundary.
	const dispatchWindow = 2 * tick
	config := pirtimeroff.Config{
		Entity: "switch.room", PIREntities: []string{"binary_sensor.room_motion"}, DurationMinutes: 15,
	}
	motion := config.PIREntities[0]
	assertRearmed := func(t *testing.T, h *testsupport.SystemHarness, previous time.Time) time.Time {
		t.Helper()
		status := pirStatus(t, h.Runtime)
		earliest := previous.Add(interval)
		if status.Timer == nil || status.Timer.Deadline.Before(earliest) || status.Timer.Deadline.After(earliest.Add(dispatchWindow)) {
			t.Fatalf("expected a full interval after %s, got timer %+v", previous, status.Timer)
		}
		assertPIRScenarioCountdown(t, h, status.Timer.Deadline, false)
		return status.Timer.Deadline
	}

	t.Run("AutoOff", func(t *testing.T) {
		h := newPIRTimerHarness(t, start, config, "off", "off")
		h.SetObservedState(config.Entity, "on")
		deadline := start.Add(interval)
		assertPIRScenarioCountdown(t, h, deadline, false)

		h.Advance(interval-tick, true)
		assertPIRScenarioCountdown(t, h, deadline, false)
		h.Advance(tick+dispatchWindow, true)
		assertPIRScenarioOff(t, h)
		t.Logf("%s output OFF → ON; observed OFF after the %s deadline and one turn_off request", start.Format(time.TimeOnly), deadline.Format(time.TimeOnly))
	})

	t.Run("LongPulseExtendsThroughItsFallingEdge", func(t *testing.T) {
		h := newPIRTimerHarness(t, start, config, "off", "off")
		h.SetObservedState(config.Entity, "on")
		firstDeadline := start.Add(interval)
		motionDelay := 5 * time.Minute
		h.Advance(motionDelay, true)
		h.SetObservedState(motion, "on")
		assertPIRScenarioCountdown(t, h, firstDeadline, true)

		h.Advance(interval-motionDelay+dispatchWindow, true)
		secondDeadline := assertRearmed(t, h, firstDeadline)
		h.Advance(interval-dispatchWindow-tick, true)
		assertPIRScenarioCountdown(t, h, secondDeadline, false)
		h.Advance(tick+dispatchWindow, true)
		thirdDeadline := assertRearmed(t, h, secondDeadline)

		h.SetObservedState(motion, "off")
		assertPIRScenarioCountdown(t, h, thirdDeadline, true)
		h.Advance(interval+dispatchWindow, true)
		assertRearmed(t, h, thirdDeadline)
		h.Advance(interval+dispatchWindow, true)
		assertPIRScenarioOff(t, h)
	})

	t.Run("CrashRecovery", func(t *testing.T) {
		ha := testsupport.NewHA(t, map[string]string{config.Entity: "off", motion: "off", appdgo.HebcalEntity: "off"})
		db := filepath.Join(t.TempDir(), "pir.sqlite")
		boot := func(at time.Time) (*testsupport.SystemHarness, func()) {
			h, stop := testsupport.StartSystemHarness(t, db, at, ha)
			if err := h.Runtime.RegisterType(context.Background(), pirtimeroff.Type()); err != nil {
				t.Fatal(err)
			}
			return h, stop
		}

		h, stop := boot(start)
		testsupport.Configure(t, h.Runtime, ha)
		raw, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		input := appdgo.InstanceInput{ID: "motion", Type: "pir-timer-off", Name: "Motion timer", Enabled: true, Config: raw}
		op, err := h.Runtime.SaveInstance(context.Background(), input, true)
		if err != nil {
			t.Fatal(err)
		}
		if result := testsupport.WaitOperation(t, h.Runtime, op); result.Status != "completed" {
			t.Fatal(result)
		}
		testsupport.WaitAppReady(t, h.Runtime, input.ID)
		h.SuspendKeepalive()
		h.SetObservedState(config.Entity, "on")
		crashAt := start.Add(5 * time.Minute)
		h.Advance(crashAt.Sub(start), true)
		h.SetObservedState(motion, "on")
		oldDeadline := start.Add(interval)
		assertPIRScenarioCountdown(t, h, oldDeadline, true)
		// Discard the runtime and its in-memory app state. HA stays online.
		stop()

		restartAt := crashAt.Add(5 * time.Minute)
		h, _ = boot(restartAt)
		testsupport.WaitAppReady(t, h.Runtime, input.ID)
		h.SuspendKeepalive()
		newDeadline := restartAt.Add(interval)
		assertPIRScenarioCountdown(t, h, newDeadline, false)
		h.Advance(oldDeadline.Sub(restartAt), true)
		assertPIRScenarioCountdown(t, h, newDeadline, false)
		h.Advance(newDeadline.Sub(oldDeadline)-tick, true)
		assertPIRScenarioCountdown(t, h, newDeadline, false)
		h.Advance(tick+dispatchWindow, true)
		rearmedDeadline := assertRearmed(t, h, newDeadline)
		h.SetObservedState(motion, "off")
		h.Advance(interval+dispatchWindow, true)
		assertRearmed(t, h, rearmedDeadline)
		h.Advance(interval+dispatchWindow, true)
		assertPIRScenarioOff(t, h)
	})
}

func assertPIRScenarioCountdown(t *testing.T, h *testsupport.SystemHarness, deadline time.Time, activity bool) {
	t.Helper()
	status := pirStatus(t, h.Runtime)
	if status.Phase != "countdown" || status.Timer == nil || !status.Timer.Deadline.Equal(deadline) || status.Activity != activity ||
		len(status.States) == 0 || status.States[0].Value != "on" || h.HA.ServiceCount.Load() != 0 {
		t.Fatalf("want output ON, countdown until %s, activity=%t and zero service calls; got %+v, calls=%d", deadline, activity, status, h.HA.ServiceCount.Load())
	}
}

func assertPIRScenarioOff(t *testing.T, h *testsupport.SystemHarness) {
	t.Helper()
	status := pirStatus(t, h.Runtime)
	if status.Phase != "idle" || len(status.States) == 0 || status.States[0].Value != "off" || status.Timer != nil || status.VerificationTimer != nil || h.HA.ServiceCount.Load() != 1 {
		t.Fatalf("want idle with observed output OFF, no timers and one service call; got %+v, calls=%d", status, h.HA.ServiceCount.Load())
	}
	call := <-h.HA.ServiceCalls
	if call.Domain != "switch" || call.Service != "turn_off" || call.Target["entity_id"] != status.Config.Entity {
		t.Fatalf("unexpected service call: %+v", call)
	}
}
