package appdgo

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"appdgo/ada"
)

type ScheduleHandle string
type ScheduleCallback func(*AppContext, ScheduleEvent)
type ScheduleEvent struct {
	Handle    ScheduleHandle `json:"handle"`
	State     string         `json:"state"`
	Mode      string         `json:"mode,omitempty"`
	Rule      *ada.Rule      `json:"rule,omitempty"`
	RuleIndex int            `json:"rule_index"`
	At        time.Time      `json:"at"`
}
type ScheduleInfo struct {
	Handle ScheduleHandle     `json:"handle"`
	Config ada.ScheduleConfig `json:"config"`
	State  string             `json:"state"`
	Mode   string             `json:"mode,omitempty"`
	Timers []TimerInfo        `json:"timers"`
	Error  string             `json:"error,omitempty"`
}
type scheduleWindow struct {
	rule       int
	start, end time.Time
}
type scheduleRegistration struct {
	owner                             string
	generation, version, delivery     uint64
	config                            ada.ScheduleConfig
	callback                          ScheduleCallback
	weekly, dated                     []TimerHandle
	listener                          ListenerHandle
	windows                           []scheduleWindow
	periodStart, periodEnd, closedEnd time.Time
	periodKey                         string
	hasState                          bool
	current                           int
	err                               string
}

// RegisterSchedule installs a shared ada.schedule-style controller. Startup
// reconciliation is deferred until the current callback returns. The first
// configured matching rule wins; changes emit on/off plus the active mode.
func (c *AppContext) RegisterSchedule(config ada.ScheduleConfig, callback ScheduleCallback) (ScheduleHandle, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	if callback == nil {
		return "", errors.New("schedule callback required")
	}
	config, err := config.Validated()
	if err != nil {
		return "", err
	}
	r := c.runtime
	if len(r.schedules) >= 128 || len(r.deferred) >= 4096 {
		return "", ErrBusy
	}
	h := ScheduleHandle(r.id("schedule"))
	record := &scheduleRegistration{owner: c.owner, generation: c.generation, version: 1, config: config, callback: callback, current: -1}
	r.schedules[h] = record
	rollback := func(err error) (ScheduleHandle, error) { r.removeSchedule(h); return "", err }
	needsEvents := false
	for _, rule := range config.Rules {
		if rule.Start.Day == 0 {
			needsEvents = true
			continue
		}
		for _, point := range []ada.Point{rule.Start, rule.End} {
			day, _ := ada.DayOfWeek(point.Day)
			timer, err := c.RunDaily(point.Time, []time.Weekday{day}, func(c *AppContext, _ TimerEvent) {
				c.runtime.evaluateSchedule(h, c.runtime.now().In(c.runtime.location), false)
			})
			if err != nil {
				return rollback(err)
			}
			record.weekly = append(record.weekly, timer)
		}
	}
	if needsEvents {
		listener, err := c.ListenEvent(EventSpec{Type: config.EventType}, func(c *AppContext, event Event) { c.runtime.handleScheduleEvent(c, h, event) })
		if err != nil {
			return rollback(err)
		}
		record.listener = listener
	}
	if !config.DisableStartup {
		r.evaluateSchedule(h, c.runtime.now().In(r.location), true)
	}
	return h, nil
}

func (c *AppContext) CancelSchedule(h ScheduleHandle) (bool, error) {
	if err := c.check(); err != nil {
		return false, err
	}
	record, ok := c.runtime.schedules[h]
	if !ok {
		return false, nil
	}
	if record.owner != c.owner || record.generation != c.generation {
		return false, errors.New("schedule belongs to another app")
	}
	c.runtime.removeSchedule(h)
	return true, nil
}
func (r *Runtime) removeSchedule(h ScheduleHandle) {
	record, ok := r.schedules[h]
	if !ok {
		return
	}
	delete(r.schedules, h)
	for _, timer := range append(append([]TimerHandle(nil), record.weekly...), record.dated...) {
		r.cancelTimer(timer)
	}
	if record.listener != "" {
		delete(r.eventListeners, record.listener)
		r.pruneEventStreams()
	}
}
func (c *AppContext) InfoSchedule(h ScheduleHandle) (ScheduleInfo, error) {
	if err := c.check(); err != nil {
		return ScheduleInfo{}, err
	}
	record, ok := c.runtime.schedules[h]
	if !ok {
		return ScheduleInfo{}, ErrNotFound
	}
	if record.owner != c.owner || record.generation != c.generation {
		return ScheduleInfo{}, errors.New("schedule belongs to another app")
	}
	config := record.config
	config.Rules = append([]ada.Rule(nil), config.Rules...)
	info := ScheduleInfo{Handle: h, Config: config, State: "off", Timers: []TimerInfo{}, Error: record.err}
	if record.hasState && record.current >= 0 {
		info.State = "on"
		info.Mode = config.Rules[record.current].Mode
	}
	for _, handle := range append(append([]TimerHandle(nil), record.weekly...), record.dated...) {
		if timer, ok := c.runtime.timers[handle]; ok {
			info.Timers = append(info.Timers, timer.info)
		}
	}
	sort.Slice(info.Timers, func(i, j int) bool { return info.Timers[i].Deadline.Before(info.Timers[j].Deadline) })
	return info, nil
}

func (r *Runtime) evaluateSchedule(h ScheduleHandle, now time.Time, force bool) {
	record, ok := r.schedules[h]
	if !ok {
		return
	}
	current := -1
	for i, rule := range record.config.Rules {
		matched := rule.Matches(now)
		if rule.Start.Day == 0 {
			for _, window := range record.windows {
				if window.rule == i && !now.Before(window.start) && now.Before(window.end) {
					matched = true
					break
				}
			}
		}
		if matched {
			current = i
			break
		}
	}
	if !force && record.hasState && record.current == current {
		return
	}
	if len(r.deferred) >= 4096 {
		if a := r.apps[record.owner]; a != nil {
			a.err = "schedule callback queue exhausted"
			a.initialized = false
		}
		r.removeOwned(record.owner)
		return
	}
	record.hasState = true
	record.current = current
	record.delivery++
	version, delivery := record.version, record.delivery
	event := ScheduleEvent{Handle: h, State: "off", RuleIndex: current, At: now}
	if current >= 0 {
		rule := record.config.Rules[current]
		event.State = "on"
		event.Mode = rule.Mode
		event.Rule = &rule
	}
	var deliver func()
	deliver = func() {
		active, exists := r.schedules[h]
		if !exists || active != record || active.version != version || active.delivery != delivery {
			return
		}
		if !r.ownerDispatchReady(record.owner) {
			if len(r.deferred) < 4096 {
				r.deferred = append(r.deferred, deliver)
			}
			return
		}
		r.invoke(record.owner, record.generation, func(c *AppContext) { record.callback(c, event) })
	}
	r.deferred = append(r.deferred, deliver)
}

func parsePeriodTime(value any, location *time.Location) (time.Time, error) {
	raw, ok := value.(string)
	if !ok {
		return time.Time{}, errors.New("Hebcal start/end must be ISO date-time strings")
	}
	if at, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return at.In(location), nil
	}
	// Parse the civil components independently of the zone, then apply the
	// same gap/fold policy used by weekly and time-of-day schedules.
	civil, err := time.Parse("2006-01-02T15:04:05", raw)
	if err != nil {
		return time.Time{}, errors.New("invalid Hebcal date-time")
	}
	clock := time.Duration(civil.Hour())*time.Hour + time.Duration(civil.Minute())*time.Minute + time.Duration(civil.Second())*time.Second
	at, valid := ada.ClockOnDate(civil, clock, location)
	if !valid {
		return time.Time{}, errors.New("Hebcal date-time falls in a daylight-saving gap")
	}
	return at.Add(time.Duration(civil.Nanosecond())), nil
}

func (r *Runtime) handleScheduleEvent(c *AppContext, h ScheduleHandle, event Event) {
	record, ok := r.schedules[h]
	if !ok {
		return
	}
	now := r.now().In(r.location)
	switch event.Data["state"] {
	case "pre":
		start, err := parsePeriodTime(event.Data["start"], r.location)
		if err == nil {
			var end time.Time
			end, err = parsePeriodTime(event.Data["end"], r.location)
			if err == nil {
				err = r.installSchedulePeriod(c, h, start, end, now)
			}
		}
		if err != nil {
			record.err = err.Error()
			r.log("schedule %s ignored invalid event: %v", h, err)
		}
	case "off":
		if record.periodEnd.After(record.closedEnd) {
			record.closedEnd = record.periodEnd
		}
		for _, handle := range record.dated {
			r.cancelTimer(handle)
		}
		record.dated = nil
		record.windows = nil
		record.periodKey = ""
		record.err = ""
		r.evaluateSchedule(h, now, true)
	}
}

func (r *Runtime) installSchedulePeriod(c *AppContext, h ScheduleHandle, start, end, now time.Time) error {
	return r.buildSchedulePeriod(c, h, start, end, now, true)
}

func (r *Runtime) buildSchedulePeriod(c *AppContext, h ScheduleHandle, start, end, now time.Time, lateStart bool) error {
	record, ok := r.schedules[h]
	if !ok {
		return ErrNotFound
	}
	if !end.After(start) {
		return errors.New("Hebcal end must follow start")
	}
	if !end.After(now) || !end.After(record.closedEnd) {
		return nil
	}
	// Late delivery of an older period must not replace a newer one.
	if end.Before(record.periodEnd) {
		return nil
	}
	key := start.UTC().Format(time.RFC3339Nano) + "/" + end.UTC().Format(time.RFC3339Nano)
	if key == record.periodKey {
		return nil
	}
	first, last := ada.CivilDate(start.In(r.location)), ada.CivilDate(end.In(r.location))
	if last.Sub(first) > 30*24*time.Hour {
		return errors.New("Hebcal period may span at most 31 calendar dates")
	}
	var windows []scheduleWindow
	for date := first; !date.After(last); date = date.AddDate(0, 0, 1) {
		for index, rule := range record.config.Rules {
			if rule.Start.Day != 0 {
				continue
			}
			s, _ := ada.ParseClock(rule.Start.Time)
			e, _ := ada.ParseClock(rule.End.Time)
			begin, valid := ada.ClockOnDate(date, s, r.location)
			if !valid {
				continue
			}
			endDate := date
			if e < s {
				endDate = endDate.AddDate(0, 0, 1)
			}
			finish, valid := ada.ClockOnDate(endDate, e, r.location)
			if finish.After(end) {
				finish = end
			}
			if !valid || !finish.After(now) {
				continue
			}
			if lateStart && !begin.After(now) {
				if finish.Sub(now) <= 10*time.Minute {
					continue
				}
				begin = now.Add(30 * time.Second)
			}
			if !finish.After(begin) {
				continue
			}
			if finish.Sub(r.now()) > maxTimerDelay {
				return errors.New("Hebcal boundary exceeds timer horizon")
			}
			windows = append(windows, scheduleWindow{index, begin, finish})
		}
	}
	oldCount := 0
	for _, handle := range record.dated {
		if _, ok := r.timers[handle]; ok {
			oldCount++
		}
	}
	if len(r.timers)-oldCount+len(windows)*2 > 1792 {
		return ErrBusy
	}
	for _, handle := range record.dated {
		r.cancelTimer(handle)
	}
	record.dated = nil
	for _, window := range windows {
		for _, deadline := range []time.Time{window.start, window.end} {
			handle, err := c.runAtInstant(deadline, func(c *AppContext, _ TimerEvent) {
				c.runtime.evaluateSchedule(h, r.now().In(c.runtime.location), false)
			})
			if err != nil {
				return fmt.Errorf("cannot arm Hebcal boundary: %w", err)
			}
			record.dated = append(record.dated, handle)
		}
	}
	record.windows = windows
	record.periodStart = start
	record.periodEnd = end
	record.periodKey = key
	record.err = ""
	if record.hasState {
		r.evaluateSchedule(h, now, false)
	}
	return nil
}

func (r *Runtime) recalculateSchedules(now time.Time) {
	handles := make([]ScheduleHandle, 0, len(r.schedules))
	for h := range r.schedules {
		handles = append(handles, h)
	}
	for _, h := range handles {
		record, ok := r.schedules[h]
		if !ok {
			continue
		}
		r.invoke(record.owner, record.generation, func(c *AppContext) {
			record.version++
			reconcile := record.hasState || !record.config.DisableStartup
			record.hasState = false
			if !record.periodStart.IsZero() {
				record.periodKey = ""
				for _, handle := range record.dated {
					r.cancelTimer(handle)
				}
				record.dated = nil
				record.windows = nil
				if err := r.buildSchedulePeriod(c, h, record.periodStart, record.periodEnd, now.In(r.location), false); err != nil {
					record.err = err.Error()
				}
			}
			if reconcile {
				r.evaluateSchedule(h, now.In(r.location), true)
			}
		})
	}
}
