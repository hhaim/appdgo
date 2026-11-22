package appdgo

import (
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPowerListenersKeepRawAndUsableTransitionsSeparate(t *testing.T) {
	r, c := sdkFixture(t)
	const entity = "climate.room"
	r.trackedEntities[entity] = true
	var raw, usable, both, on, off int
	for _, registration := range []struct {
		edge  PowerEdge
		count *int
	}{{PowerBothEdges, &both}, {PowerOnEdge, &on}, {PowerOffEdge, &off}} {
		if _, err := c.ListenPower(entity, registration.edge, func(_ *AppContext, _ StateChange) { (*registration.count)++ }); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.ListenState(StateSpec{Entity: entity}, func(_ *AppContext, _ StateChange) { raw++ }); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListenState(StateSpec{Entity: entity, UsableOnly: true}, func(_ *AppContext, _ StateChange) { usable++ }); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"off", "cool", "heat", "unavailable", "heat", "off"} {
		applyPowerTestState(r, entity, value)
	}
	if raw != 6 || usable != 3 || both != 2 || on != 1 || off != 1 {
		t.Fatalf("raw=%d usable=%d both=%d on=%d off=%d", raw, usable, both, on, off)
	}
}

func TestEnsureOffConfirmationAndCleanup(t *testing.T) {
	for _, immediate := range []bool{false, true} {
		name := "check after recovery"
		if immediate {
			name = "confirm on recovery"
		}
		t.Run(name, func(t *testing.T) {
			r, c := sdkFixture(t)
			const entity = "switch.room"
			r.trackedEntities[entity] = true
			applyPowerTestState(r, entity, "on")
			var results []EnsureOffResult
			v, err := c.EnsureOff(entity, EnsureOffOptions{
				MaxAttempts: 4, RetryDelay: time.Second, ConfirmOnRecovery: immediate,
				Request: func(_ *AppContext, check OffCheck) {
					if check.Attempts != 1 {
						t.Errorf("unexpected OFF retry %d", check.Attempts)
					}
				},
			}, func(_ *AppContext, result EnsureOffResult) { results = append(results, result) })
			if err != nil || v == nil {
				t.Fatalf("start verification: %v", err)
			}
			info, err := v.Info(c)
			if err != nil {
				t.Fatal(err)
			}
			applyPowerTestState(r, entity, "unavailable")
			applyPowerTestState(r, entity, "off")
			if !immediate {
				if len(results) != 0 {
					t.Fatal("strict listener confirmed a recovery edge")
				}
				firePowerTestTimer(r, info)
			}
			if len(results) != 1 || !results[0].Confirmed || results[0].Attempts != 1 || results[0].Err != nil {
				t.Fatalf("unexpected results: %+v", results)
			}
			if len(r.listeners) != 0 || len(r.timers) != 0 {
				t.Fatal("confirmation retained a listener or timer")
			}
		})
	}
}

func TestEnsureOffForcesFirstRequestAndHonorsGuard(t *testing.T) {
	r, c := sdkFixture(t)
	const entity = "switch.room"
	r.trackedEntities[entity] = true
	applyPowerTestState(r, entity, "off")
	var requests []int
	var results []EnsureOffResult
	allowed := true
	v, err := NewOffVerification(entity, EnsureOffOptions{
		MaxAttempts: 4, RetryDelay: time.Second,
		BeforeRetry: func(*AppContext) (bool, error) { return allowed, nil },
		Request:     func(_ *AppContext, check OffCheck) { requests = append(requests, check.Attempts) },
	}, func(_ *AppContext, result EnsureOffResult) { results = append(results, result) })
	if err != nil {
		t.Fatal(err)
	}
	err = v.ForceTurnOff(c)
	if err != nil || !v.Active() || !slices.Equal(requests, []int{1}) || len(results) != 0 {
		t.Fatalf("initial OFF must be requested before confirming: requests=%v results=%+v err=%v", requests, results, err)
	}
	applyPowerTestState(r, entity, "on")
	info, _ := v.Info(c)
	firePowerTestTimer(r, info)
	allowed = false
	info, _ = v.Info(c)
	firePowerTestTimer(r, info)
	if !slices.Equal(requests, []int{1, 2}) || len(results) != 1 || results[0].Confirmed || results[0].Err != nil {
		t.Fatalf("guard did not stop the retry cycle: requests=%v results=%+v", requests, results)
	}
	if len(r.listeners) != 0 || len(r.timers) != 0 {
		t.Fatal("guard stop retained a listener or timer")
	}
}

func TestOffVerificationReusesPolicyAndLogsOneResultPerCycle(t *testing.T) {
	r, c := sdkFixture(t)
	const entity = "switch.room"
	r.trackedEntities[entity] = true
	applyPowerTestState(r, entity, "on")
	var requests []int
	var results []EnsureOffResult
	v, err := NewOffVerification(entity, EnsureOffOptions{
		MaxAttempts: 2, RetryDelay: time.Second,
		Request: func(_ *AppContext, check OffCheck) { requests = append(requests, check.Attempts) },
	}, func(_ *AppContext, result EnsureOffResult) { results = append(results, result) })
	if err != nil {
		t.Fatal(err)
	}
	if len(r.listeners) != 0 || len(r.timers) != 0 {
		t.Fatal("construction registered verification work")
	}
	if err := v.TurnOff(c); err != nil {
		t.Fatal(err)
	}
	first, _ := v.Info(c)
	if err := v.TurnOff(c); err != nil {
		t.Fatal(err)
	}
	if current, _ := v.Info(c); current != first || v.Attempts() != 1 || len(r.listeners) != 1 {
		t.Fatal("repeat call restarted an active cycle")
	}
	firePowerTestTimer(r, first)
	last, _ := v.Info(c)
	firePowerTestTimer(r, last)
	if len(results) != 1 || v.Active() || !errors.Is(results[0].Err, ErrOffUnconfirmed) ||
		!strings.Contains(results[0].Err.Error(), `2 attempts (1 retry); last state="on" usable=true`) {
		t.Fatalf("unexpected exhaustion result: %+v", results)
	}
	applyPowerTestState(r, entity, "off")
	if err := v.TurnOff(c); err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || !results[1].Confirmed || v.Active() || v.Attempts() != 2 {
		t.Fatalf("immediate confirmation changed retained status: attempts=%d results=%+v", v.Attempts(), results)
	}
	applyPowerTestState(r, entity, "on")
	if err := v.TurnOff(c); err != nil {
		t.Fatal(err)
	}
	applyPowerTestState(r, entity, "off")
	if !slices.Equal(requests, []int{1, 2, 1}) || len(results) != 3 || !results[2].Confirmed || v.Active() {
		t.Fatalf("unexpected reused cycle: requests=%v results=%+v", requests, results)
	}
	for _, level := range []slog.Level{slog.LevelError, slog.LevelInfo, slog.LevelInfo} {
		select {
		case entry := <-r.logs:
			if entry.level != level || !strings.Contains(entry.message, entity) {
				t.Fatalf("unexpected OFF log: %+v", entry)
			}
		default:
			t.Fatal("missing OFF result log")
		}
	}
	if len(r.logs) != 0 || len(r.timers) != 0 || len(r.listeners) != 0 {
		t.Fatal("verification left extra logs or resources")
	}
}

func TestEnsureOffCancelStopsObservationAndRetry(t *testing.T) {
	r, c := sdkFixture(t)
	const entity = "switch.room"
	r.trackedEntities[entity] = true
	applyPowerTestState(r, entity, "on")
	v, err := c.EnsureOff(entity, EnsureOffOptions{
		MaxAttempts: 4, RetryDelay: time.Second,
		Request: func(_ *AppContext, check OffCheck) {
			if check.Attempts != 1 {
				t.Error("cancelled verification retried")
			}
		},
	}, func(_ *AppContext, _ EnsureOffResult) { t.Error("cancelled verification settled") })
	if err != nil || v == nil {
		t.Fatalf("start verification: %v", err)
	}
	info, _ := v.Info(c)
	r.due = append(r.due, dueRecord{info.Handle, r.timers[info.Handle].version})
	if err := v.Cancel(c); err != nil {
		t.Fatal(err)
	}
	applyPowerTestState(r, entity, "off")
	r.dispatchDue(1)
	if len(r.listeners) != 0 || len(r.timers) != 0 {
		t.Fatal("cancellation retained a listener or timer")
	}
}

func TestOffVerificationCanCancelDuringRequest(t *testing.T) {
	r, c := sdkFixture(t)
	const entity = "switch.room"
	r.trackedEntities[entity] = true
	applyPowerTestState(r, entity, "on")
	var v *OffVerification
	v, err := NewOffVerification(entity, EnsureOffOptions{
		MaxAttempts: 2, RetryDelay: time.Second,
		Request: func(c *AppContext, _ OffCheck) {
			if err := v.Cancel(c); err != nil {
				t.Error(err)
			}
		},
	}, func(_ *AppContext, _ EnsureOffResult) { t.Error("cancelled verification settled") })
	if err != nil {
		t.Fatal(err)
	}
	if err := v.TurnOff(c); err != nil {
		t.Fatal(err)
	}
	if v.Active() || len(r.timers) != 0 || len(r.listeners) != 0 {
		t.Fatal("request callback cancellation left verification work")
	}
}

func TestOneShotTimerReplacesAndClearsBeforeCallback(t *testing.T) {
	r, c := sdkFixture(t)
	var timer OneShotTimer
	if err := timer.Start(c, time.Second, func(*AppContext) { t.Error("replaced timer fired") }); err != nil {
		t.Fatal(err)
	}
	old, _ := timer.Info(c)
	r.due = append(r.due, dueRecord{old.Handle, r.timers[old.Handle].version})
	fired := false
	if err := timer.Start(c, 2*time.Second, func(c *AppContext) {
		fired = true
		if _, err := timer.Info(c); timer.Active() || !errors.Is(err, ErrNotFound) {
			t.Errorf("timer not cleared before expiry callback: %v", err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	current, _ := timer.Info(c)
	r.dispatchDue(1)
	firePowerTestTimer(r, current)
	if !fired || len(r.timers) != 0 {
		t.Fatal("replacement timer did not fire and clean up")
	}
}

func applyPowerTestState(r *Runtime, entity, value string) {
	old := r.cache[entity]
	state := StateSnapshot{EntityID: entity, Value: value, Usable: value != "unavailable" && value != "unknown"}
	r.cache[entity] = state
	r.dispatchState(entity, old, state)
}

func firePowerTestTimer(r *Runtime, info TimerInfo) {
	r.now = func() time.Time { return info.Deadline }
	r.due = append(r.due, dueRecord{info.Handle, r.timers[info.Handle].version})
	r.dispatchDue(1)
}
