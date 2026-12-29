package appdgo

import (
	"encoding/json"
	"testing"
	"time"
)

func TestIsSaturdayReadsCachedEntityFlag(t *testing.T) {
	r, c := sdkFixture(t)
	r.trackedEntities[HebcalEntity] = true
	// Dates are descriptive; the integration's state is authoritative.
	if err := r.applyDelta([]byte(`{"a":{"hebcal.hebcal":{"s":"on","a":{"start":"2099-01-01T00:00:00","end":"2099-01-02T00:00:00"}}}}`), true); err != nil {
		t.Fatal(err)
	}
	if active, err := c.IsSaturday(); err != nil || !active {
		t.Fatal(active, err)
	}
	if !r.saturday {
		t.Fatal("initial hydration did not populate SDK flag")
	}
	if err := r.applyDelta([]byte(`{"c":{"hebcal.hebcal":{"+":{"s":"off"}}}}`), false); err != nil {
		t.Fatal(err)
	}
	if active, err := c.IsSaturday(); err != nil || active {
		t.Fatal(active, err)
	}
	if r.saturday {
		t.Fatal("entity update did not refresh SDK flag")
	}
	if len(r.pending) != 0 || len(r.timers) != 0 || len(r.eventListeners) != 0 {
		t.Fatal("query generated external work")
	}
	if err := r.applyDelta([]byte(`{"a":{"hebcal.hebcal":{"s":"on"}}}`), true); err != nil {
		t.Fatal(err)
	}
	if err := r.applyDelta([]byte(`{"a":{"hebcal.hebcal":{"s":"off"}}}`), true); err != nil {
		t.Fatal(err)
	}
	if r.saturday {
		t.Fatal("resynchronization retained the prior flag")
	}
}

func TestIsSaturdayRequiresUsableDeclaredCalendar(t *testing.T) {
	r, c := sdkFixture(t)
	r.trackedEntities[HebcalEntity] = true
	if _, err := c.IsSaturday(); err == nil {
		t.Fatal("missing calendar reported an ordinary day")
	}
	for _, value := range []string{"unknown", "unavailable", "unexpected"} {
		raw := `{"a":{"hebcal.hebcal":{"s":"` + value + `"}}}`
		if err := r.applyDelta([]byte(raw), true); err != nil {
			t.Fatal(err)
		}
		if _, err := c.IsSaturday(); err == nil {
			t.Fatal("unusable calendar reported an ordinary day", value)
		}
	}
	if err := r.applyDelta([]byte(`{"a":{"hebcal.hebcal":{"s":"off"}}}`), true); err != nil {
		t.Fatal(err)
	}
	r.apps[c.owner] = &appInstance{spec: AppSpec{}}
	if _, err := c.IsSaturday(); err == nil {
		t.Fatal("undeclared calendar read was accepted")
	}
	r.apps[c.owner].spec.ReadDependencies = []string{HebcalEntity}
	if _, err := c.IsSaturday(); err != nil {
		t.Fatal(err)
	}
	c.active = false
	if _, err := c.IsSaturday(); err == nil {
		t.Fatal("expired callback context was accepted")
	}
}

func TestHebcalStartTimerFollowsRetainedForecast(t *testing.T) {
	r, c := sdkFixture(t)
	r.trackedEntities[HebcalEntity] = true
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	delivered := 0
	h, err := c.RunAtHebcalStart(-2*time.Hour, func(*AppContext, TimerEvent) { delivered++ })
	if err != nil {
		t.Fatal(err)
	}
	timer := r.timers[h]
	if !timer.info.Waiting {
		t.Fatal("timer armed without a Hebcal prediction")
	}

	publish := func(start string) {
		t.Helper()
		delta := map[string]any{"a": map[string]any{
			HebcalEntity: map[string]any{"s": "off", "a": map[string]any{"start": start}},
		}}
		raw, err := json.Marshal(delta)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.applyDelta(raw, false); err != nil {
			t.Fatal(err)
		}
	}
	publish("2026-11-22T13:00:00")
	if !timer.info.Waiting {
		t.Fatal("timer armed an already missed onset")
	}
	publish("2026-11-22T16:00:00")
	originalVersion := timer.version
	r.due = append(r.due, dueRecord{h, originalVersion})
	// The same Sunday period moves two hours later, expressed with an offset.
	publish("2026-11-22T20:00:00+02:00")
	now = now.Add(2 * time.Hour)
	r.dispatchDue(64)
	if delivered != 0 || timer.info.Waiting || !timer.info.Deadline.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("updated prediction did not replace old deadline: fired=%d, timer=%+v", delivered, timer.info)
	}

	now = timer.info.Deadline
	r.queueCalendarDue(now)
	r.dispatchDue(64)
	publish("2026-11-22T18:00:00")
	if delivered != 1 || !timer.info.Waiting {
		t.Fatalf("Sunday period did not fire exactly once: fired=%d, timer=%+v", delivered, timer.info)
	}

	publish("2026-11-23T18:00:00")
	if timer.info.Waiting || timer.info.Deadline.Weekday() != time.Monday || timer.info.Deadline.Hour() != 16 {
		t.Fatalf("Monday prediction did not arm: %+v", timer.info)
	}
	if err := r.applyDelta([]byte(`{"c":{"hebcal.hebcal":{"-":{"a":["start"]}}}}`), false); err != nil {
		t.Fatal(err)
	}
	if !timer.info.Waiting || !timer.info.Deadline.IsZero() {
		t.Fatalf("removed prediction left a timer armed: %+v", timer.info)
	}
}
