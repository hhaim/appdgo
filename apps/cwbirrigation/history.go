package cwbirrigation

import (
	"appdgo"
	"appdgo/ada"
	"encoding/json"
	"maps"
	"time"
)

const historyDays = 7

type tapHistory struct {
	watering observedHistory
	queue    queueHistory
	lastRun  *dashboardRun
	decision scheduledDecision
}

func (h *tapHistory) recordRun(tap *tapState, now time.Time) {
	if h.watering.since.IsZero() || h.watering.since.After(tap.openedAt) {
		if tap.scheduled {
			h.decision.state = "run_unobserved"
		}
		return
	}
	minutes := now.Sub(tap.openedAt).Minutes()
	if minutes < 0 {
		return
	}
	forRecentDays(tap.openedAt, now, func(day string, elapsed time.Duration) {
		h.watering.add(now, day, elapsed.Minutes())
	})
	h.lastRun = &dashboardRun{StartedAt: tap.openedAt, Minutes: minutes}
	if tap.scheduled {
		h.decision.state, h.decision.minutes = "completed", minutes
	}
}

type rainHistory struct {
	observedHistory
	baseline *float64
	lastRain time.Time
}

type dayTotal struct {
	Value   float64       `json:"value"`
	Covered time.Duration `json:"covered"`
}

// Keep completed observation intervals and totals by local date. An open
// interval accounts for unchanged sensor states without polling Home Assistant.
type observedHistory struct {
	since time.Time
	days  map[string]dayTotal
}

func (h *observedHistory) observe(now time.Time, available bool) {
	if available {
		if h.since.IsZero() {
			h.since = now
		}
		return
	}
	if !h.since.IsZero() {
		forRecentDays(h.since, now, func(day string, elapsed time.Duration) {
			total := h.days[day]
			total.Covered += elapsed
			h.save(day, total, now)
		})
		h.since = time.Time{}
	}
}

func (h *observedHistory) save(day string, total dayTotal, now time.Time) {
	if h.days == nil {
		h.days = make(map[string]dayTotal)
	}
	pruneDays(h.days, now)
	h.days[day] = total
}

func (h *observedHistory) add(now time.Time, day string, value float64) {
	total := h.days[day]
	total.Value += value
	h.save(day, total, now)
}

func (h *observedHistory) samples(now time.Time, days [historyDays]time.Time) [historyDays]dashboardSample {
	var samples [historyDays]dashboardSample
	for i, day := range days {
		start := localMidnight(day, now.Location())
		end := localMidnight(day.AddDate(0, 0, 1), now.Location())
		if end.After(now) {
			end = now
		}
		total := h.days[day.Format(time.DateOnly)]
		if !h.since.IsZero() {
			open := h.since
			if open.Before(start) {
				open = start
			}
			if end.After(open) {
				total.Covered += end.Sub(open)
			}
		}
		if total.Covered > 0 || total.Value > 0 || (i == historyDays-1 && !h.since.IsZero()) {
			samples[i] = dashboardSample{Value: &total.Value, Partial: total.Covered < end.Sub(start)}
		}
	}
	return samples
}

// Checkpoint observation coverage through now. A restored history starts a
// fresh coverage interval with the next HA observation.
func (h *observedHistory) checkpoint(now time.Time) map[string]dayTotal {
	days := make(map[string]dayTotal, len(h.days))
	maps.Copy(days, h.days)
	pruneDays(days, now)
	if !h.since.IsZero() {
		forRecentDays(h.since, now, func(day string, elapsed time.Duration) {
			total := days[day]
			total.Covered += elapsed
			days[day] = total
		})
	}
	return days
}

type queueHistory struct {
	since      time.Time
	value      *float64
	days       map[string]float64
	rainCredit bool
}

func (h *queueHistory) observe(now time.Time, value *float64, lastRain time.Time) {
	if h.value != nil {
		if value != nil && *h.value == *value {
			return
		}
		if h.days == nil {
			h.days = make(map[string]float64)
		}
		pruneDays(h.days, now)
		forRecentDays(h.since, now, func(day string, _ time.Duration) { h.days[day] = *h.value })
	}
	switch {
	case value == nil || *value <= 0 || h.value == nil:
		h.rainCredit = false
	case *value > *h.value:
		// The integration normally updates the queue once a day after gathering rain.
		h.rainCredit = !lastRain.IsZero() && now.Sub(lastRain) <= 26*time.Hour
	}
	h.since, h.value = now, value
}

func (h *queueHistory) samples(days [historyDays]time.Time) [historyDays]*float64 {
	var samples [historyDays]*float64
	for i, day := range days {
		if h.value != nil && day.Format(time.DateOnly) >= h.since.Format(time.DateOnly) {
			samples[i] = h.value
		} else if value, ok := h.days[day.Format(time.DateOnly)]; ok {
			samples[i] = &value
		}
	}
	return samples
}

type savedTapHistory struct {
	Watering map[string]dayTotal `json:"watering"`
	Queue    map[string]float64  `json:"queue"`
	LastRun  *dashboardRun       `json:"last_run,omitempty"`
}

type savedHistory struct {
	Rain     map[string]dayTotal `json:"rain"`
	LastRain time.Time           `json:"last_rain,omitzero"`
	Taps     []savedTapHistory   `json:"taps"`
}

func (a *app) snapshotHistory(now time.Time) (json.RawMessage, error) {
	saved := savedHistory{Rain: a.rain.checkpoint(now), LastRain: a.rain.lastRain}
	for i := range a.history {
		tap := &a.history[i]
		queue := make(map[string]float64, len(tap.queue.days))
		maps.Copy(queue, tap.queue.days)
		pruneDays(queue, now)
		if tap.queue.value != nil {
			forRecentDays(tap.queue.since, now, func(day string, _ time.Duration) { queue[day] = *tap.queue.value })
			queue[now.Format(time.DateOnly)] = *tap.queue.value
		}
		saved.Taps = append(saved.Taps, savedTapHistory{tap.watering.checkpoint(now), queue, tap.lastRun})
	}
	return json.Marshal(saved)
}

func (a *app) restoreHistory(now, _ time.Time, payload json.RawMessage) error {
	var saved savedHistory
	if err := json.Unmarshal(payload, &saved); err != nil {
		return err
	}
	if len(saved.Taps) != len(a.config.Taps) {
		return nil
	}
	pruneDays(saved.Rain, now)
	a.rain.days, a.rain.lastRain = saved.Rain, saved.LastRain
	a.history = make([]tapHistory, len(saved.Taps))
	for i, tap := range saved.Taps {
		pruneDays(tap.Watering, now)
		pruneDays(tap.Queue, now)
		a.history[i].watering.days = tap.Watering
		a.history[i].queue.days = tap.Queue
		a.history[i].lastRun = tap.LastRun
	}
	return nil
}

func (a *app) initializeHistory(c *appdgo.AppContext) error {
	now, err := c.Now()
	if err != nil {
		return err
	}
	if a.history == nil {
		a.history = make([]tapHistory, len(a.config.Taps))
	}
	rain, _ := c.GetState(a.config.RainSensor)
	a.rain.observeRain(now, rain)
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.RainSensor, Attribute: "all"}, func(c *appdgo.AppContext, event appdgo.StateChange) {
		now, _ := c.Now()
		a.rain.observeRain(now, event.New)
	}); err != nil {
		return err
	}
	for i, cfg := range a.config.Taps {
		state := switchState(c, cfg.Switch)
		a.history[i].watering.observe(now, state == "on" || state == "off")
		queue, _ := c.GetState(cfg.Queue)
		a.history[i].queue.observe(now, sensorNumber(queue, ""), a.rain.lastRain)
		if _, err := c.ListenState(appdgo.StateSpec{Entity: cfg.Queue}, func(c *appdgo.AppContext, event appdgo.StateChange) {
			now, _ := c.Now()
			a.history[i].queue.observe(now, sensorNumber(event.New, ""), a.rain.lastRain)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (h *rainHistory) observeRain(now time.Time, state appdgo.StateSnapshot) {
	// wb_irrigation clears this attribute when its weather day rolls over.
	// The entity state can still contain the previous day's total.
	value := sensorNumber(state, "")
	if _, hasTotal := state.Attributes["rain_total"]; hasTotal {
		value = sensorNumber(state, "rain_total")
	}
	if value != nil && *value < 0 {
		value = nil
	}
	h.observe(now, value != nil)
	if value != nil && h.baseline != nil && *value > *h.baseline {
		h.add(now, now.Format(time.DateOnly), *value-*h.baseline)
		h.lastRain = now
	}
	h.baseline = value
}

func localMidnight(day time.Time, loc *time.Location) time.Time {
	if at, ok := ada.ClockOnDate(day, 0, loc); ok {
		return at
	}
	// A forward clock change can skip midnight. Start at the transition.
	y, m, d := day.Date()
	at := time.Date(y, m, d, 0, 0, 0, 0, loc)
	if ada.CivilDate(at).Before(day) {
		if _, end := at.ZoneBounds(); !end.IsZero() {
			return end
		}
	}
	return at
}

func forRecentDays(start, end time.Time, fn func(string, time.Duration)) {
	last := ada.CivilDate(end)
	for day := last.AddDate(0, 0, 1-historyDays); !day.After(last); day = day.AddDate(0, 0, 1) {
		from := localMidnight(day, end.Location())
		to := localMidnight(day.AddDate(0, 0, 1), end.Location())
		if start.After(from) {
			from = start
		}
		if end.Before(to) {
			to = end
		}
		if to.After(from) {
			fn(day.Format(time.DateOnly), to.Sub(from))
		}
	}
}

func pruneDays[T any](days map[string]T, now time.Time) {
	first := now.AddDate(0, 0, 1-historyDays).Format(time.DateOnly)
	for date := range days {
		if date < first {
			delete(days, date)
		}
	}
}
