package appdgo

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

type solarSchedule struct {
	event          string
	offset         time.Duration
	base, lastBase time.Time
}

func (c *AppContext) sunState() (StateSnapshot, error) {
	if err := c.check(); err != nil {
		return StateSnapshot{}, err
	}
	if a := c.runtime.apps[c.owner]; a != nil && !slices.Contains(a.spec.ReadDependencies, "sun.sun") {
		return StateSnapshot{}, errors.New("declare sun.sun in this app's ReadDependencies")
	}
	s, err := c.GetState("sun.sun")
	if err != nil {
		return StateSnapshot{}, err
	}
	if !s.Usable || (s.Value != "above_horizon" && s.Value != "below_horizon") {
		return StateSnapshot{}, ErrNotReady
	}
	return s, nil
}

// SunDown and SunUp read only HA's explicitly registered sun.sun cache entry.
func (c *AppContext) SunDown() (bool, error) {
	s, err := c.sunState()
	if err != nil {
		return false, err
	}
	return s.Value == "below_horizon", nil
}
func (c *AppContext) SunUp() (bool, error) {
	down, err := c.SunDown()
	if err != nil {
		return false, err
	}
	return !down, nil
}
func (c *AppContext) Sunset() (time.Time, error)  { return c.nextSun("setting") }
func (c *AppContext) Sunrise() (time.Time, error) { return c.nextSun("rising") }
func (c *AppContext) nextSun(event string) (time.Time, error) {
	if _, err := c.sunState(); err != nil {
		return time.Time{}, err
	}
	value, err := c.runtime.sunEvent(event)
	if err != nil {
		return time.Time{}, err
	}
	if !value.After(c.runtime.now()) {
		return time.Time{}, errors.New("cached next sun event is stale; waiting for HA update")
	}
	return value, nil
}
func (r *Runtime) sunEvent(event string) (time.Time, error) {
	s, ok := r.cache["sun.sun"]
	if !ok || !s.Usable || (s.Value != "above_horizon" && s.Value != "below_horizon") {
		return time.Time{}, ErrNotReady
	}
	raw, ok := s.Attributes["next_"+event].(string)
	if !ok {
		return time.Time{}, fmt.Errorf("sun.sun is missing next_%s", event)
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, errors.New("invalid cached sun-event timestamp")
	}
	return at.In(r.location), nil
}

// RunAtSunset/RunAtSunrise recur using actual HA predictions. A negative
// offset fires before the event; a positive offset fires after it.
func (c *AppContext) RunAtSunset(offset time.Duration, callback TimerCallback) (TimerHandle, error) {
	return c.runSolar("setting", offset, callback)
}
func (c *AppContext) RunAtSunrise(offset time.Duration, callback TimerCallback) (TimerHandle, error) {
	return c.runSolar("rising", offset, callback)
}
func (c *AppContext) runSolar(event string, offset time.Duration, callback TimerCallback) (TimerHandle, error) {
	if _, err := c.sunState(); err != nil {
		return "", err
	}
	if callback == nil {
		return "", errors.New("timer callback required")
	}
	if offset <= -24*time.Hour || offset >= 24*time.Hour {
		return "", errors.New("sun offset must be strictly between -24h and +24h")
	}
	r := c.runtime
	if _, err := r.sunEvent(event); err != nil {
		return "", err
	}
	owner, generation := c.owner, c.generation
	var h TimerHandle
	h, err := r.after(0, owner, generation, func() {
		r.invoke(owner, generation, func(ctx *AppContext) { ctx.count("timer"); callback(ctx, TimerEvent{h}) })
	})
	if err != nil {
		return "", err
	}
	t := r.timers[h]
	t.solar = &solarSchedule{event: event, offset: offset}
	r.waitForEventTimer(t)
	r.refreshSunTimer(h, t, c.runtime.now())
	return h, nil
}

func (r *Runtime) waitForEventTimer(t *timerRecord) {
	r.wheel.Stop(&t.wheel)
	t.version++
	t.calendarQueued = false
	t.info.Waiting = true
	t.info.Deadline = time.Time{}
}

func (r *Runtime) refreshSunTimer(h TimerHandle, t *timerRecord, now time.Time) {
	base, err := r.sunEvent(t.solar.event)
	if err != nil {
		return
	}
	if !t.solar.lastBase.IsZero() && base.In(r.location).Format("2006-01-02") <= t.solar.lastBase.In(r.location).Format("2006-01-02") {
		return
	}
	target := base.Add(t.solar.offset)
	if !t.info.Waiting {
		// HA advances next_setting at sunset. Keep today's positive-offset
		// timer until it fires; then use the now-known next occurrence.
		if base.In(r.location).Format("2006-01-02") > t.solar.base.In(r.location).Format("2006-01-02") {
			return
		}
		if target.Equal(t.info.Deadline) {
			t.info.Deadline = target
			return
		}
	} else if !target.After(now) {
		// Do not invent tomorrow by adding 24h to today's sunset. The next
		// HA prediction will activate this waiting handle when available.
		return
	}
	r.wheel.Stop(&t.wheel)
	t.version++
	t.calendarQueued = false
	t.solar.base = base
	t.info.Waiting = false
	t.info.Deadline = target
	if err := r.arm(h, t); err != nil {
		r.log("cannot arm sun timer: %v", err)
		r.cancelTimer(h)
	}
}
func (r *Runtime) refreshSunTimers(now time.Time) {
	for h, t := range r.timers {
		if t.solar != nil {
			r.refreshSunTimer(h, t, now)
		}
	}
}
