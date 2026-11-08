package appdgo

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestCalendarTimeZonesAndDST(t *testing.T) {
	for _, tc := range []struct {
		name, zone, now, want string
		clock                 time.Duration
		lastDate              string
	}{
		{"next today", "Asia/Jerusalem", "2026-11-04T06:00:00Z", "2026-11-04T20:00:00+02:00", 20 * time.Hour, ""},
		{"next tomorrow", "Asia/Jerusalem", "2026-11-04T19:00:00Z", "2026-11-05T20:00:00+02:00", 20 * time.Hour, ""},
		{"spring gap", "America/New_York", "2026-03-08T05:00:00Z", "2026-03-09T02:30:00-04:00", 2*time.Hour + 30*time.Minute, ""},
		{"fall first occurrence", "America/New_York", "2026-11-01T04:00:00Z", "2026-11-01T01:30:00-04:00", time.Hour + 30*time.Minute, ""},
		{"fall second occurrence skipped", "America/New_York", "2026-11-01T05:45:00Z", "2026-11-02T01:30:00-05:00", time.Hour + 30*time.Minute, ""},
		{"half-hour DST gap", "Australia/Lord_Howe", "2026-10-03T14:00:00Z", "2026-10-05T02:15:00+11:00", 2*time.Hour + 15*time.Minute, ""},
		{"already fired date", "UTC", "2026-11-04T06:00:00Z", "2026-11-05T20:00:00Z", 20 * time.Hour, "2026-11-04"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zone, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			now, err := time.Parse(time.RFC3339, tc.now)
			if err != nil {
				t.Fatal(err)
			}
			got, err := nextCalendarTime(now, zone, &calendarSchedule{clock: tc.clock, lastDate: tc.lastDate})
			if err != nil {
				t.Fatal(err)
			}
			if got.Format(time.RFC3339) != tc.want {
				t.Fatalf("got %s, want %s", got.Format(time.RFC3339), tc.want)
			}
		})
	}
}

func TestCalendarSchedulesOwnershipAndTimezoneRecalculation(t *testing.T) {
	r, err := New(filepath.Join(t.TempDir(), "calendar.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.store.Close()
	r.status.Ready = true
	c := &AppContext{r, "ui", r.targetGeneration, true, r.epoch}
	fired := 0
	daily, err := c.RunIt("20:00", func(c *AppContext, event TimerEvent) {
		fired++
		info, err := c.InfoTimer(event.Handle)
		if err != nil || !info.Deadline.After(time.Now()) || info.Deadline.In(r.location).Hour() != 20 {
			t.Errorf("daily schedule did not retain its handle and next local deadline: %+v, %v", info, err)
		}
		if _, err := c.CancelTimer(event.Handle); err != nil {
			t.Error(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	oneShot, err := c.RunAt("20:00:00", func(*AppContext, TimerEvent) { fired++ })
	if err != nil {
		t.Fatal(err)
	}
	relative, err := c.RunIn(time.Hour, func(*AppContext, TimerEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	before := r.timers[relative].info.Deadline
	oldDeadline := r.timers[oneShot].info.Deadline
	oldVersion := r.timers[oneShot].version
	r.due = append(r.due, dueRecord{oneShot, oldVersion})
	r.location = time.FixedZone("UTC+3", 3*60*60)
	r.recalculateCalendar(time.Now())
	if r.timers[oneShot].info.Deadline.Equal(oldDeadline) {
		t.Fatal("timezone edit did not move clock schedule")
	}
	if !r.timers[relative].info.Deadline.Equal(before) {
		t.Fatal("timezone edit moved relative timer")
	}
	r.dispatchDue(64)
	if fired != 0 {
		t.Fatal("superseded calendar firing was delivered")
	}
	if err := c.ResetTimer(daily, time.Second); err == nil {
		t.Fatal("relative reset silently changed daily semantics")
	}
	for _, handle := range []TimerHandle{oneShot, daily} {
		r.wheel.Stop(&r.timers[handle].wheel)
		r.timers[handle].info.Deadline = time.Now().Add(-48 * time.Hour)
	}
	r.queueCalendarDue(time.Now())
	r.queueCalendarDue(time.Now())
	if len(r.due) != 2 {
		t.Fatal("calendar tick queued duplicate firings")
	}
	r.dispatchDue(64)
	if fired != 2 {
		t.Fatalf("got %d firings, want two", fired)
	}
	if _, exists := r.timers[daily]; exists {
		t.Fatal("daily timer cannot cancel itself")
	}
	if _, exists := r.timers[oneShot]; exists {
		t.Fatal("RunAt repeated")
	}
	for _, invalid := range []string{"25:00", "12:60", "tomorrow", ""} {
		if _, err := c.RunAt(invalid, func(*AppContext, TimerEvent) {}); err == nil {
			t.Fatalf("accepted invalid time %q", invalid)
		}
	}
}

func TestReusedAppIDCannotReceiveOldDeferredCompletion(t *testing.T) {
	r, err := New(filepath.Join(t.TempDir(), "apps.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	defer func() { cancel(); <-r.Done() }()
	spec := AppSpec{ID: "reused", Initialize: func(*AppContext) error { return nil }}
	if err := registerFixtureApp(r, ctx, spec); err != nil {
		t.Fatal(err)
	}
	_, err = r.call(ctx, func() (any, error) {
		a := r.apps[spec.ID]
		a.initialized = true
		generation := a.generation
		r.deferred = append(r.deferred, func() {
			r.invoke(spec.ID, generation, func(*AppContext) { t.Error("old completion reached replacement app") })
		})
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.StopApp(ctx, spec.ID); err != nil {
		t.Fatal(err)
	}
	if err := registerFixtureApp(r, ctx, spec); err != nil {
		t.Fatal(err)
	}
	_, err = r.call(ctx, func() (any, error) {
		r.apps[spec.ID].initialized = true
		r.dispatchDeferred(64)
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
