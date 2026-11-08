package appdgo

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"appdgo/ada"
	"appdgo/internal/hass"
)

func sdkFixture(t *testing.T) (*Runtime, *AppContext) {
	t.Helper()
	r, err := New(filepath.Join(t.TempDir(), "sdk.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.store.Close() })
	r.location = time.UTC
	r.status.Ready, r.status.Authenticated = true, true
	r.wsOut = make(chan hass.Command, 128)
	r.sessionContext = context.Background()
	return r, &AppContext{r, "ui", r.targetGeneration, true, r.epoch}
}

func TestScheduleReconcilesModesAndFencesCallbacks(t *testing.T) {
	r, c := sdkFixture(t)
	config := ada.ScheduleConfig{DisableStartup: true, Rules: []ada.Rule{
		{Start: ada.Point{Time: "10:00", Day: 1}, End: ada.Point{Time: "12:00", Day: 1}, Mode: "first"},
		{Start: ada.Point{Time: "11:00", Day: 1}, End: ada.Point{Time: "14:00", Day: 1}, Mode: "second"},
	}}
	var got []ScheduleEvent
	h, err := c.RegisterSchedule(config, func(_ *AppContext, event ScheduleEvent) { got = append(got, event) })
	if err != nil {
		t.Fatal(err)
	}
	r.dispatchDeferred(64)
	if len(got) != 0 {
		t.Fatal("disabled startup emitted a callback")
	}
	config.Rules[0].Mode = "mutated"
	base := time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)
	for _, at := range []int{9, 10, 11, 12, 14} {
		r.evaluateSchedule(h, base.Add(time.Duration(at)*time.Hour), false)
		r.dispatchDeferred(64)
	}
	if len(got) != 4 || got[0].State != "off" || got[1].Mode != "first" || got[2].Mode != "second" || got[3].State != "off" {
		t.Fatalf("effective phases: %+v", got)
	}
	info, err := c.InfoSchedule(h)
	if err != nil {
		t.Fatal(err)
	}
	info.Config.Rules[0].Mode = "bad"
	if r.schedules[h].config.Rules[0].Mode != "first" {
		t.Fatal("InfoSchedule exposed mutable config")
	}
	foreign := &AppContext{r, "system", 0, true, r.epoch}
	if _, err := foreign.CancelSchedule(h); err == nil {
		t.Fatal("foreign cancellation allowed")
	}
	if _, err := foreign.InfoSchedule(h); err == nil {
		t.Fatal("foreign inspection allowed")
	}
	// A delayed start boundary must not turn an already-ended window back on.
	r.evaluateSchedule(h, base.Add(10*time.Hour), true)
	r.evaluateSchedule(h, base.Add(15*time.Hour), true)
	r.dispatchDeferred(64)
	if len(got) != 5 || got[4].State != "off" {
		t.Fatalf("stale delivery leaked: %+v", got)
	}
	r.evaluateSchedule(h, base.Add(10*time.Hour), true)
	if ok, err := c.CancelSchedule(h); !ok || err != nil {
		t.Fatal(ok, err)
	}
	r.dispatchDeferred(64)
	if len(got) != 5 || len(r.timers) != 0 {
		t.Fatal("cancelled schedule retained callbacks/timers")
	}
}

func TestScheduleStartupAndQuotaRollback(t *testing.T) {
	r, c := sdkFixture(t)
	called := 0
	config := ada.ScheduleConfig{Rules: []ada.Rule{{Start: ada.Point{Time: "10:00", Day: 1}, End: ada.Point{Time: "12:00", Day: 1}}}}
	h, err := c.RegisterSchedule(config, func(*AppContext, ScheduleEvent) { called++ })
	if err != nil {
		t.Fatal(err)
	}
	if called != 0 {
		t.Fatal("startup called inline")
	}
	r.dispatchDeferred(64)
	if called != 1 {
		t.Fatal("startup missing")
	}
	r.removeOwned("ui")
	if _, ok := r.schedules[h]; ok || len(r.timers) != 0 {
		t.Fatal("owner cleanup leaked schedule")
	}
	for i := 0; i < 1791; i++ {
		if _, err := c.RunIn(time.Hour, func(*AppContext, TimerEvent) {}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.RegisterSchedule(config, func(*AppContext, ScheduleEvent) {}); err != ErrBusy {
		t.Fatalf("quota error: %v", err)
	}
	if len(r.timers) != 1791 || len(r.schedules) != 0 {
		t.Fatal("failed registration leaked resources")
	}
}

func TestScheduleHebcalUsesSuppliedDatesAndClosesWindows(t *testing.T) {
	r, c := sdkFixture(t)
	zone, _ := time.LoadLocation("Asia/Jerusalem")
	r.location = zone
	var got []ScheduleEvent
	h, err := c.RegisterSchedule(ada.ScheduleConfig{DisableStartup: true, Rules: []ada.Rule{{Start: ada.Point{Time: "18:00"}, End: ada.Point{Time: "20:00"}, Mode: "holiday"}}}, func(_ *AppContext, e ScheduleEvent) { got = append(got, e) })
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(zone)
	date := ada.CivilDate(now).AddDate(0, 0, 5)
	start, _ := ada.ClockOnDate(date, 17*time.Hour, zone)
	end := start.Add(26 * time.Hour)
	if err := r.installSchedulePeriod(c, h, start, end, now); err != nil {
		t.Fatal(err)
	}
	record := r.schedules[h]
	if len(record.windows) != 2 || record.windows[0].start.Day() != date.Day() || !record.windows[1].end.Equal(end) {
		t.Fatalf("wrong dated windows: %+v", record.windows)
	}
	key, count := record.periodKey, len(r.timers)
	if err := r.installSchedulePeriod(c, h, start, end, now); err != nil {
		t.Fatal(err)
	}
	if len(r.timers) != count {
		t.Fatal("duplicate pre event installed duplicate timers")
	}
	if err := r.installSchedulePeriod(c, h, start.AddDate(0, 0, -1), end.AddDate(0, 0, -1), now); err != nil {
		t.Fatal(err)
	}
	if record.periodKey != key {
		t.Fatal("older pre replaced newer period")
	}
	r.evaluateSchedule(h, record.windows[0].start, false)
	r.dispatchDeferred(64)
	if len(got) != 1 || got[0].State != "on" {
		t.Fatalf("dated on missing: %+v", got)
	}
	r.handleScheduleEvent(c, h, Event{Data: map[string]any{"state": "off"}})
	r.dispatchDeferred(64)
	if len(got) != 2 || got[1].State != "off" || len(record.windows) != 0 || len(record.dated) != 0 {
		t.Fatal("off did not close dates")
	}
	if err := r.installSchedulePeriod(c, h, start, end, now); err != nil {
		t.Fatal(err)
	}
	if len(record.windows) != 0 {
		t.Fatal("closed period resurrected by duplicate pre")
	}
	parsed, err := parsePeriodTime("2026-11-10T18:00:00+03:00", zone)
	if err != nil || parsed.UTC().Format(time.RFC3339) != "2026-11-10T15:00:00Z" {
		t.Fatalf("offset lost: %s %v", parsed, err)
	}
	if _, err := parsePeriodTime("bad date", zone); err == nil {
		t.Fatal("invalid date accepted")
	}
	ny, _ := time.LoadLocation("America/New_York")
	if _, err := parsePeriodTime("2026-03-08T02:30:00", ny); err == nil {
		t.Fatal("nonexistent naive local time accepted")
	}
	parsed, err = parsePeriodTime("2026-11-01T01:30:00", ny)
	if err != nil || parsed.Format(time.RFC3339) != "2026-11-01T01:30:00-04:00" {
		t.Fatal("ambiguous naive time did not use first occurrence", parsed, err)
	}
}

func TestScheduleLateTemplateAndTimezoneReconciliation(t *testing.T) {
	r, c := sdkFixture(t)
	h, err := c.RegisterSchedule(ada.ScheduleConfig{DisableStartup: true, Rules: []ada.Rule{{Start: ada.Point{Time: "10:00"}, End: ada.Point{Time: "14:00"}}}}, func(*AppContext, ScheduleEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	now := ada.CivilDate(time.Now()).Add(12 * time.Hour)
	if err := r.installSchedulePeriod(c, h, now.Add(-time.Hour), now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	record := r.schedules[h]
	if len(record.windows) != 1 || !record.windows[0].start.Equal(now.Add(30*time.Second)) {
		t.Fatalf("late start policy: %+v", record.windows)
	}
	r.recalculateSchedules(now.Add(2 * time.Hour))
	if len(record.windows) != 0 || len(record.dated) != 0 {
		t.Fatal("expired period survived recalculation")
	}
}

func TestWeekdayAndAbsoluteTimers(t *testing.T) {
	r, c := sdkFixture(t)
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC) // Thursday
	next, err := nextCalendarTime(now, time.UTC, &calendarSchedule{clock: 10 * time.Hour, daily: true, days: 1 << uint(time.Sunday)})
	if err != nil || next.Format(time.RFC3339) != "2026-11-08T10:00:00Z" {
		t.Fatalf("weekday: %s %v", next, err)
	}
	at := time.Now().Add(time.Hour)
	h, err := c.RunAtTime(at, func(*AppContext, TimerEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	r.location = time.FixedZone("other", 5*3600)
	r.recalculateCalendar(time.Now())
	if !r.timers[h].info.Deadline.Equal(at) {
		t.Fatal("timezone edit moved absolute instant")
	}
	if _, err := c.RunAtTime(time.Now().Add(-time.Second), func(*AppContext, TimerEvent) {}); err == nil {
		t.Fatal("past absolute time accepted")
	}
}
