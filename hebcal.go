package appdgo

import (
	"errors"
	"slices"
	"time"
)

// HebcalEntity is the retained calendar entity supplied by the reference HA
// Hebcal integration. Apps using IsSaturday must declare this read dependency.
const HebcalEntity = "hebcal.hebcal"

type hebcalSchedule struct {
	offset           time.Duration
	start, lastStart time.Time
}

func (c *AppContext) requireHebcal() error {
	if err := c.check(); err != nil {
		return err
	}
	if app := c.runtime.apps[c.owner]; app != nil && !slices.Contains(app.spec.ReadDependencies, HebcalEntity) {
		return errors.New("declare hebcal.hebcal in this app's ReadDependencies")
	}
	return nil
}

// IsSaturday reads the SDK's cached Shabbat/holiday flag, not the civil weekday.
// The flag follows hebcal.hebcal's on/off state. It does not parse dates,
// register timers, publish events or control devices.
func (c *AppContext) IsSaturday() (bool, error) {
	if err := c.requireHebcal(); err != nil {
		return false, err
	}
	state, err := c.GetState(HebcalEntity)
	if err != nil {
		return false, err
	}
	if !state.Usable || (state.Value != "on" && state.Value != "off") {
		return false, ErrNotReady
	}
	return c.runtime.saturday, nil
}

// RunAtHebcalStart follows the retained Hebcal start time for each period.
// It waits for a usable prediction and skips offsets already missed at registration.
func (c *AppContext) RunAtHebcalStart(offset time.Duration, callback TimerCallback) (TimerHandle, error) {
	if err := c.requireHebcal(); err != nil {
		return "", err
	}
	if offset <= -24*time.Hour || offset >= 24*time.Hour {
		return "", errors.New("Hebcal offset must be strictly between -24h and +24h")
	}
	h, err := c.RunIn(0, callback)
	if err != nil {
		return "", err
	}
	r := c.runtime
	t := r.timers[h]
	t.hebcal = &hebcalSchedule{offset: offset}
	r.waitForEventTimer(t)
	r.refreshHebcalTimer(h, t, r.hebcalStart(), r.now())
	return h, nil
}

func (r *Runtime) hebcalStart() time.Time {
	state := r.cache[HebcalEntity]
	if !state.Usable || (state.Value != "off" && state.Value != "on") {
		return time.Time{}
	}
	start, _ := parsePeriodTime(state.Attributes["start"], r.location)
	return start
}

func (r *Runtime) refreshHebcalTimers(now time.Time) {
	start := r.hebcalStart()
	for h, t := range r.timers {
		if t.hebcal != nil {
			r.refreshHebcalTimer(h, t, start, now)
		}
	}
}

func (r *Runtime) refreshHebcalTimer(h TimerHandle, t *timerRecord, start, now time.Time) {
	if !t.info.Waiting && start.Equal(t.hebcal.start) {
		return
	}
	if !t.info.Waiting {
		r.waitForEventTimer(t)
	}
	deadline := start.Add(t.hebcal.offset)
	if !start.After(t.hebcal.lastStart) || !deadline.After(now) {
		return
	}
	t.hebcal.start = start
	t.info.Waiting = false
	t.info.Deadline = deadline
	if err := r.arm(h, t); err != nil {
		r.log("cannot arm Hebcal timer: %v", err)
		r.cancelTimer(h)
	}
}
