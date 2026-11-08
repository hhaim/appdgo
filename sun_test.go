package appdgo

import (
	"encoding/json"
	"testing"
	"time"

	"appdgo/ada"
)

func setSunCache(r *Runtime, base time.Time) {
	r.cache["sun.sun"] = StateSnapshot{EntityID: "sun.sun", Value: "above_horizon", Usable: true, Attributes: map[string]any{
		"next_setting": base.Format(time.RFC3339Nano), "next_rising": base.Add(12 * time.Hour).Format(time.RFC3339Nano),
	}}
}

func TestSunQueriesAndExplicitDependencies(t *testing.T) {
	r, c := sdkFixture(t)
	if _, err := c.SunDown(); err == nil {
		t.Fatal("missing sun cache accepted")
	}
	base := time.Now().Add(time.Hour)
	setSunCache(r, base)
	if up, err := c.SunUp(); !up || err != nil {
		t.Fatal(up, err)
	}
	if at, err := c.Sunset(); err != nil || !at.Equal(base) {
		t.Fatal(at, err)
	}
	if at, err := c.Sunrise(); err != nil || !at.Equal(base.Add(12*time.Hour)) {
		t.Fatal(at, err)
	}
	r.apps["sun-app"] = &appInstance{spec: AppSpec{ID: "sun-app"}, generation: 1, initialized: true}
	owner := &AppContext{r, "sun-app", 1, true, r.epoch}
	if _, err := owner.SunDown(); err == nil {
		t.Fatal("sun helper silently expanded dependency filter")
	}
	r.apps["sun-app"].spec.ReadDependencies = []string{"sun.sun"}
	if _, err := owner.SunDown(); err != nil {
		t.Fatal(err)
	}
	setSunCache(r, time.Now().Add(-time.Minute))
	if _, err := c.Sunset(); err == nil {
		t.Fatal("past next_setting accepted as next sunset")
	}
	s := r.cache["sun.sun"]
	s.Usable = false
	r.cache["sun.sun"] = s
	if _, err := c.SunUp(); err == nil {
		t.Fatal("unusable sun cache accepted")
	}
}

func TestSunPositiveOffsetRetainsOccurrenceAndWaitsForRealPrediction(t *testing.T) {
	r, c := sdkFixture(t)
	base := ada.CivilDate(time.Now()).AddDate(0, 0, 1).Add(12 * time.Hour)
	setSunCache(r, base)
	fired := 0
	h, err := c.RunAtSunset(30*time.Minute, func(c *AppContext, e TimerEvent) {
		fired++
		if _, err := c.InfoTimer(e.Handle); err != nil {
			t.Error(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	record := r.timers[h]
	original, version := record.info.Deadline, record.version
	setSunCache(r, base.Add(time.Minute))
	r.refreshSunTimers(time.Now())
	if record.version == version || !record.info.Deadline.Equal(original.Add(time.Minute)) {
		t.Fatal("updated HA prediction did not rearm")
	}
	base = base.Add(time.Minute)
	target := record.info.Deadline
	setSunCache(r, base.AddDate(0, 0, 1))
	r.refreshSunTimers(time.Now())
	if !record.info.Deadline.Equal(target) {
		t.Fatal("tomorrow prediction replaced today's positive offset")
	}
	// Simulate the due instant without waiting for tomorrow.
	record.info.Deadline = time.Now().Add(-time.Second)
	r.queueCalendarDue(time.Now())
	r.dispatchDue(64)
	if fired != 1 || record.info.Waiting || !record.info.Deadline.Equal(base.AddDate(0, 0, 1).Add(30*time.Minute)) {
		t.Fatalf("next occurrence: fired=%d %+v", fired, record.info)
	}
	// Fire the next occurrence with no later prediction available.
	record.info.Deadline = time.Now().Add(-time.Second)
	r.queueCalendarDue(time.Now())
	r.dispatchDue(64)
	if fired != 2 || !record.info.Waiting || !record.info.Deadline.IsZero() {
		t.Fatal("missing prediction should wait")
	}
	r.refreshSunTimers(time.Now())
	r.queueCalendarDue(time.Now())
	r.dispatchDue(64)
	if fired != 2 || !record.info.Waiting {
		t.Fatal("same occurrence ran twice")
	}
	setSunCache(r, base.AddDate(0, 0, 2))
	r.refreshSunTimers(time.Now())
	if record.info.Waiting {
		t.Fatal("new prediction did not wake timer")
	}
	r.removeOwned("ui")
	if len(r.timers) != 0 {
		t.Fatal("owner stop retained sun timer")
	}
}

func TestSunMissedNegativeOffsetDoesNotGuessTomorrow(t *testing.T) {
	r, c := sdkFixture(t)
	base := time.Now().Add(10 * time.Minute)
	setSunCache(r, base)
	h, err := c.RunAtSunset(-30*time.Minute, func(*AppContext, TimerEvent) { t.Error("missed offset fired") })
	if err != nil {
		t.Fatal(err)
	}
	if !r.timers[h].info.Waiting {
		t.Fatal("already-missed offset was scheduled")
	}
	setSunCache(r, base.AddDate(0, 0, 1))
	r.refreshSunTimers(time.Now())
	if r.timers[h].info.Waiting || !r.timers[h].info.Deadline.Equal(base.AddDate(0, 0, 1).Add(-30*time.Minute)) {
		t.Fatal("did not use actual next HA prediction")
	}
	if err := c.ResetTimer(h, time.Second); err == nil {
		t.Fatal("relative reset changed solar schedule semantics")
	}
	if _, err := c.RunAtSunrise(24*time.Hour, func(*AppContext, TimerEvent) {}); err == nil {
		t.Fatal("24h solar offset accepted")
	}
}

func TestSunAttributeOnlyDeltaRearmsAndFencesQueuedPrediction(t *testing.T) {
	r, c := sdkFixture(t)
	base := time.Now().Add(time.Hour)
	setSunCache(r, base)
	r.trackedEntities["sun.sun"] = true
	fired := 0
	h, err := c.RunAtSunset(0, func(*AppContext, TimerEvent) { fired++ })
	if err != nil {
		t.Fatal(err)
	}
	oldVersion := r.timers[h].version
	r.due = append(r.due, dueRecord{h, oldVersion})
	updated := base.Add(time.Minute)
	delta, _ := json.Marshal(map[string]any{"c": map[string]any{"sun.sun": map[string]any{"+": map[string]any{"a": map[string]any{"next_setting": updated.Format(time.RFC3339Nano)}}}}})
	if err := r.applyDelta(delta, false); err != nil {
		t.Fatal(err)
	}
	r.dispatchDue(64)
	if fired != 0 || r.timers[h].version == oldVersion || !r.timers[h].info.Deadline.Equal(updated) {
		t.Fatal("attribute-only prediction update failed to supersede old firing")
	}
}
