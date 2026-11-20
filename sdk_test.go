package appdgo

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"
)

func TestAppLogsIncludeIdentitySeverityAndRedactSecrets(t *testing.T) {
	r, c := sdkFixture(t)
	r.settings.AccessToken = "private-test-token"
	c.Log("trigger entity=%s", "switch.boiler")
	c.LogError("OFF failed", errors.New("private-test-token rejected"))
	for _, want := range []logEntry{
		{message: "app=ui trigger entity=switch.boiler", level: slog.LevelInfo},
		{message: "app=ui OFF failed: [redacted] rejected", level: slog.LevelError},
	} {
		select {
		case got := <-r.logs:
			if got != want {
				t.Fatalf("log = %+v, want %+v", got, want)
			}
		default:
			t.Fatal("missing app log")
		}
	}
	c.active = false
	c.Log("outside callback")
	c.LogError("outside callback", errors.New("ignored"))
	if len(r.logs) != 0 {
		t.Fatal("inactive SDK context emitted logs")
	}
}

func TestRequestsDoNotAdvanceTimersOrDispatchDeferredWork(t *testing.T) {
	r, err := New(filepath.Join(t.TempDir(), "ticks.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.store.Close()
	timerFired, deferredFired := false, false
	_, err = r.after(0, "system", 0, func() { timerFired = true })
	if err != nil {
		t.Fatal(err)
	}
	r.deferred = append(r.deferred, func() { deferredFired = true })
	for i := 0; i < 100; i++ {
		r.handleRequest(request{run: func() (any, error) { return nil, nil }, reply: make(chan response, 1)})
	}
	if timerFired || deferredFired {
		t.Fatal("ordinary requests dispatched timer or deferred work")
	}
	for i := 0; i < 3; i++ {
		r.handleTick()
	}
	if !timerFired || !deferredFired {
		t.Fatal("tick events did not dispatch timer and deferred work")
	}
}

func TestRegisteredEntityFilterPrunesCacheWhenAppStops(t *testing.T) {
	r, err := New(filepath.Join(t.TempDir(), "entities.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	defer func() { cancel(); <-r.Done() }()
	for _, spec := range []AppSpec{
		{ID: "first", ReadDependencies: []string{"light.desk", "sensor.shared"}, Initialize: func(*AppContext) error { return nil }},
		{ID: "second", ReadDependencies: []string{"sensor.shared"}, Initialize: func(*AppContext) error { return nil }},
	} {
		if err := registerFixtureApp(r, ctx, spec); err != nil {
			t.Fatal(err)
		}
	}
	_, err = r.call(ctx, func() (any, error) {
		if err := r.applyDelta([]byte(`{"a":{"light.desk":{"s":"off"},"sensor.shared":{"s":"20"},"sensor.unregistered":{"s":123}}}`), true); err != nil {
			return nil, err
		}
		if err := r.applyDelta([]byte(`{"c":{"sensor.unregistered":{"+":{"s":123}}}}`), false); err != nil {
			return nil, err
		}
		if len(r.cache) != 2 || r.cache["light.desk"].Value != "off" || r.cache["sensor.shared"].Value != "20" {
			t.Errorf("cache contains unrelated states or is missing registered states: %+v", r.cache)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.StopApp(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	_, err = r.call(ctx, func() (any, error) {
		if len(r.cache) != 1 || !r.trackedEntities["sensor.shared"] || r.trackedEntities["light.desk"] {
			t.Errorf("stopping an app did not prune its entities while retaining shared dependencies: %+v", r.cache)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.StopApp(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	_, err = r.call(ctx, func() (any, error) {
		if len(r.cache) != 0 || len(r.trackedEntities) != 0 {
			t.Error("stopping the last app retained registered entities or cached states")
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCancelledAndResetQueuedTimersCannotFire(t *testing.T) {
	r, err := New(filepath.Join(t.TempDir(), "timer.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	defer func() { cancel(); <-r.Done() }()
	_, err = r.call(context.Background(), func() (any, error) {
		fired := false
		h, err := r.after(time.Hour, "ui", r.targetGeneration, func() { fired = true })
		if err != nil {
			return nil, err
		}
		record := r.timers[h]
		r.due = append(r.due, dueRecord{h, record.version})
		r.cancelTimer(h)
		r.dispatchDue(64)
		if fired {
			t.Error("cancelled queued timer fired")
		}
		h, err = r.after(time.Hour, "ui", r.targetGeneration, func() { fired = true })
		if err != nil {
			return nil, err
		}
		record = r.timers[h]
		r.due = append(r.due, dueRecord{h, record.version})
		c := &AppContext{r, "ui", r.targetGeneration, true, r.epoch}
		if err = c.ResetTimer(h, 2*time.Hour); err != nil {
			return nil, err
		}
		r.dispatchDue(64)
		if fired {
			t.Error("old generation fired after reset")
		}
		r.cancelTimer(h)
		if _, err := c.RunIn(maxTimerDelay+timerTick, func(*AppContext, TimerEvent) {}); err == nil {
			t.Error("timer horizon was silently clamped")
		}
		c.active = false
		if _, err := c.GetState("light.test"); err == nil {
			t.Error("expired callback context accepted a read")
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRelativeTimerDoesNotFireBeforeDeadline(t *testing.T) {
	r, err := New(filepath.Join(t.TempDir(), "timer.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	defer func() { cancel(); <-r.Done() }()
	fired := make(chan time.Time, 1)
	start := time.Now()
	_, err = r.call(context.Background(), func() (any, error) {
		r.status.Ready = true
		_, err := r.after(250*time.Millisecond, "ui", r.targetGeneration, func() { fired <- time.Now() })
		return nil, err
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case when := <-fired:
		if when.Sub(start) < 250*time.Millisecond {
			t.Fatal("timer fired early")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timer did not fire")
	}
}
