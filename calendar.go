package appdgo

import (
	"appdgo/ada"
	"errors"
	"time"
)

type calendarSchedule struct {
	clock    time.Duration
	daily    bool
	lastDate string
	days     uint8
}

// RunAt runs once at the next HH:MM or HH:MM:SS in the configured timezone.
func (c *AppContext) RunAt(clock string, callback TimerCallback) (TimerHandle, error) {
	return c.runCalendar(clock, false, nil, callback)
}

// RunIt repeats daily at HH:MM or HH:MM:SS in the configured timezone. The
// stable handle can be cancelled from its own callback with CancelTimer.
func (c *AppContext) RunIt(clock string, callback TimerCallback) (TimerHandle, error) {
	return c.RunDaily(clock, nil, callback)
}

// RunDaily repeats on the selected weekdays in the configured timezone. Nil
// or empty weekdays means every day. Go's time.Sunday is zero.
func (c *AppContext) RunDaily(clock string, weekdays []time.Weekday, callback TimerCallback) (TimerHandle, error) {
	return c.runCalendar(clock, true, weekdays, callback)
}

// Now returns the configured local time without I/O.
func (c *AppContext) Now() (time.Time, error) {
	if err := c.check(); err != nil {
		return time.Time{}, err
	}
	return c.runtime.now().In(c.runtime.location), nil
}

// RunAtTime installs a one-shot wall-clock instant. Timezone edits do not move
// its instant; use RunAt for the next occurrence of a local clock time.
func (c *AppContext) RunAtTime(at time.Time, callback TimerCallback) (TimerHandle, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	if callback == nil {
		return "", errors.New("timer callback required")
	}
	deadline := at.Round(0)
	now := c.runtime.now()
	if !deadline.After(now) {
		return "", errors.New("absolute timer must be in the future")
	}
	return c.runAtInstant(deadline, callback)
}

// Internal schedule boundaries may become due while their controller is being
// rebuilt. Admit those at the next tick and reconcile the current phase.
func (c *AppContext) runAtInstant(deadline time.Time, callback TimerCallback) (TimerHandle, error) {
	r, owner, generation := c.runtime, c.owner, c.generation
	delay := deadline.Sub(r.now())
	if delay < 0 {
		delay = 0
	}
	var h TimerHandle
	h, err := r.after(delay, owner, generation, func() {
		r.invoke(owner, generation, func(ctx *AppContext) { ctx.count("timer"); callback(ctx, TimerEvent{h}) })
	})
	if err != nil {
		return "", err
	}
	r.timers[h].wallClock = true
	r.timers[h].info.Deadline = deadline
	return h, nil
}

func (c *AppContext) runCalendar(clock string, daily bool, weekdays []time.Weekday, callback TimerCallback) (TimerHandle, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	if callback == nil {
		return "", errors.New("timer callback required")
	}
	at, err := ada.ParseClock(clock)
	if err != nil {
		return "", errors.New("time of day must be HH:MM or HH:MM:SS")
	}
	var days uint8
	for _, day := range weekdays {
		if day < time.Sunday || day > time.Saturday {
			return "", errors.New("invalid weekday")
		}
		days |= 1 << uint(day)
	}
	schedule := &calendarSchedule{clock: at, daily: daily, days: days}
	r := c.runtime
	owner, generation := c.owner, c.generation
	now := c.runtime.now()
	deadline, err := nextCalendarTime(now, r.location, schedule)
	if err != nil {
		return "", err
	}
	var h TimerHandle
	h, err = r.after(deadline.Sub(now), owner, generation, func() {
		r.invoke(owner, generation, func(ctx *AppContext) { ctx.count("timer"); callback(ctx, TimerEvent{h}) })
	})
	if err != nil {
		return "", err
	}
	t := r.timers[h]
	t.calendar = schedule
	t.info.Deadline = deadline
	return h, nil
}

// InfoTimer returns a copied deadline for an owned timer, without I/O.
func (c *AppContext) InfoTimer(h TimerHandle) (TimerInfo, error) {
	if err := c.check(); err != nil {
		return TimerInfo{}, err
	}
	t, ok := c.runtime.timers[h]
	if !ok {
		return TimerInfo{}, ErrNotFound
	}
	if t.owner != c.owner || t.generation != c.generation {
		return TimerInfo{}, errors.New("timer belongs to another app")
	}
	return t.info, nil
}

// Resolve each civil date using the zone offsets around that date. Checking
// the round trip skips nonexistent times; choosing the earliest valid instant
// makes an ambiguous clock time fire once, at its first occurrence.
func nextCalendarTime(now time.Time, location *time.Location, schedule *calendarSchedule) (time.Time, error) {
	local := now.In(location)
	year, month, day := local.Date()
	date := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	if schedule.lastDate >= date.Format("2006-01-02") {
		previous, err := time.Parse("2006-01-02", schedule.lastDate)
		if err != nil {
			return time.Time{}, err
		}
		date = previous.AddDate(0, 0, 1)
	}
	for i := 0; i < 370; i++ {
		if schedule.days != 0 && schedule.days&(1<<uint(date.Weekday())) == 0 {
			date = date.AddDate(0, 0, 1)
			continue
		}
		earliest, valid := ada.ClockOnDate(date, schedule.clock, location)
		if valid && earliest.After(now) {
			return earliest, nil
		}
		date = date.AddDate(0, 0, 1)
	}
	return time.Time{}, errors.New("no calendar occurrence within the next year")
}

func (r *Runtime) rescheduleCalendar(h TimerHandle, t *timerRecord, now time.Time) error {
	deadline, err := nextCalendarTime(now, r.location, t.calendar)
	if err != nil {
		return err
	}
	r.wheel.Stop(&t.wheel)
	t.version++
	t.calendarQueued = false
	t.info.Deadline = deadline
	return r.arm(h, t)
}

func (r *Runtime) recalculateCalendar(now time.Time) {
	for h, t := range r.timers {
		if t.calendar != nil {
			if err := r.rescheduleCalendar(h, t, now); err != nil {
				r.log("cannot recalculate calendar timer: %v", err)
				r.cancelTimer(h)
			}
		}
	}
	r.refreshSunTimers(now)
	r.recalculateSchedules(now)
}

// Calendar schedules also check wall time on each owner tick, so clock jumps
// cannot leave them waiting for the old elapsed delay in the wheel. Relative
// timers retain the existing one-wheel-advance-per-tick policy.
func (r *Runtime) queueCalendarDue(now time.Time) {
	for h, t := range r.timers {
		if (t.calendar != nil || t.wallClock || t.solar != nil) && !t.info.Waiting && !t.calendarQueued && !now.Before(t.info.Deadline) {
			r.wheel.Stop(&t.wheel)
			t.calendarQueued = true
			r.due = append(r.due, dueRecord{h, t.version})
		}
	}
}
