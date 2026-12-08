// Package boilermonitor measures electric and solar water heating.
package boilermonitor

import (
	"appdgo"
	"strconv"
	"strings"
	"time"
)

const (
	electricDuration = 30 * time.Minute
	solarDuration    = time.Hour
	solarQuiet       = 30 * time.Minute
	meterGrace       = 2 * time.Minute
	meterMaxAge      = 5 * time.Minute
	tempEdgeMaxAge   = 5 * time.Minute
	tempMaxGap       = 15 * time.Minute
	sunEdgeMaxAge    = 15 * time.Minute
	sunMaxGap        = 25 * time.Minute
	weatherMaxAge    = 3 * time.Hour
	maxTempHighs     = 2048
)

type phase string

const (
	waiting    phase = "waiting"
	measuring  phase = "measuring"
	meterCheck phase = "checking_meter"
)

type monitor struct {
	config        config
	window        *window
	windowTimer   appdgo.TimerHandle
	solarTimer    appdgo.TimerHandle
	eveningTimer  appdgo.TimerHandle
	solarStart    time.Time
	solarDate     string
	offSince      time.Time
	lastRejection string

	restored   bool
	checkpoint checkpoint
	saveRetry  appdgo.TimerHandle
}

type temperaturePoint struct {
	at    time.Time
	value float64
}

type window struct {
	kind      mode
	start     time.Time
	end       time.Time
	phase     phase
	startTemp float64
	lastTemp  temperaturePoint
	highs     []temperaturePoint
	water     float64
	waterAt   time.Time
	sunAt     time.Time
	cloudAt   time.Time
}

func (a *monitor) initialize(c *appdgo.AppContext) error {
	for _, kind := range []mode{electric, solar} {
		if err := c.AddCount(string(kind)+"_windows_accepted_total", "Valid "+string(kind)+" boiler measurement windows."); err != nil {
			return err
		}
		if err := c.AddCount(string(kind)+"_windows_discarded_total", "Discarded "+string(kind)+" boiler measurement windows."); err != nil {
			return err
		}
	}
	if err := c.AddCount("evening_notifications_total", "Evening boiler notices acknowledged by Home Assistant."); err != nil {
		return err
	}
	if state, _ := c.GetState(a.config.Switch); appdgo.PowerState(state) == appdgo.PowerOff {
		a.offSince, _ = c.Now()
	}
	for _, entity := range []string{a.config.Switch, a.config.Temperature, a.config.WaterMeter, sunEntity, a.config.CloudCover} {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: entity, Attribute: "all"}, a.inputChanged); err != nil {
			return err
		}
	}
	var err error
	a.eveningTimer, err = c.RunDaily("20:00", nil, a.evening)
	if err != nil {
		return err
	}
	a.scheduleSolar(c)
	a.restore(c)
	c.Log("boiler monitor initialized switch=%s; waiting for a fresh heating window", a.config.Switch)
	return nil
}

func (a *monitor) scheduleSolar(c *appdgo.AppContext) {
	state, _ := c.GetState(sunEntity)
	if !state.Usable {
		return
	}
	prediction, _ := state.Attributes["next_noon"].(string)
	noon, err := time.Parse(time.RFC3339Nano, prediction)
	if err != nil {
		return
	}
	now, _ := c.Now()
	start := noon.Add(-solarDuration / 2).In(now.Location())
	if !start.After(now) || start.Sub(now) > 26*time.Hour || start.Equal(a.solarStart) || dateOf(start) == a.solarDate {
		return
	}
	if a.solarTimer != "" {
		_, _ = c.CancelTimer(a.solarTimer)
	}
	a.solarStart = time.Time{}
	a.solarTimer, err = c.RunAtTime(start, func(c *appdgo.AppContext, event appdgo.TimerEvent) {
		if event.Handle != a.solarTimer {
			return
		}
		a.solarTimer, a.solarStart = "", time.Time{}
		now, _ := c.Now()
		if now.Sub(start) <= 5*time.Second {
			a.solarDate = dateOf(start)
			a.begin(c, solar, now)
		}
		a.scheduleSolar(c)
	})
	if err != nil {
		c.LogError("boiler monitor scheduling solar window", err)
		return
	}
	a.solarStart = start
}

func (a *monitor) inputChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	now, _ := c.Now()
	if event.EntityID == sunEntity {
		a.scheduleSolar(c)
	}
	if event.EntityID == a.config.Switch {
		switch appdgo.PowerState(event.New) {
		case appdgo.PowerOff:
			if appdgo.PowerState(event.Old) != appdgo.PowerOff || a.offSince.IsZero() {
				a.offSince = now
			}
		default:
			a.offSince = time.Time{}
		}
	}
	if w := a.window; w != nil {
		if reason := w.observe(a.config, event); reason != "" {
			a.discard(c, w.kind, reason)
		}
	}
	if event.EntityID == a.config.Switch && appdgo.PowerState(event.Old) == appdgo.PowerOff &&
		appdgo.PowerState(event.New) == appdgo.PowerOn {
		a.begin(c, electric, now)
	}
}

func (a *monitor) begin(c *appdgo.AppContext, kind mode, now time.Time) {
	if !a.restored || a.window != nil {
		return
	}
	duration, maxStart := electricDuration, 45.0
	if kind == solar {
		duration, maxStart = solarDuration, 50
		power, _ := c.GetState(a.config.Switch)
		if appdgo.PowerState(power) != appdgo.PowerOff || a.offSince.IsZero() || now.Sub(a.offSince) < solarQuiet {
			a.discard(c, kind, "electric heat was not confirmed off for 30 minutes")
			return
		}
	}
	sun, _ := c.GetState(sunEntity)
	if !sunAllowed(kind, sun) || !fresh(now, sun, sunEdgeMaxAge) {
		a.discard(c, kind, "sun elevation is outside the window or stale")
		return
	}
	temperature, _ := c.GetState(a.config.Temperature)
	temp, valid := tankTemperature(temperature)
	if !valid || !fresh(now, temperature, tempEdgeMaxAge) || temp < 25 || temp > maxStart {
		a.discard(c, kind, "starting tank temperature is stale or outside range")
		return
	}
	meter, _ := c.GetState(a.config.WaterMeter)
	water, valid := numeric(meter)
	if !valid || water < 0 || !fresh(now, meter, meterMaxAge) {
		a.discard(c, kind, "water meter is stale or invalid")
		return
	}
	w := &window{
		kind: kind, phase: measuring, start: now, end: now.Add(duration), startTemp: temp,
		lastTemp: temperaturePoint{temperature.ReceivedAt, temp}, highs: []temperaturePoint{{now, temp}},
		water: water, waterAt: meter.ReceivedAt, sunAt: sun.ReceivedAt,
	}
	if kind == solar {
		cloud, _ := c.GetState(a.config.CloudCover)
		if !clearSky(cloud) || !fresh(now, cloud, weatherMaxAge) {
			a.discard(c, kind, "cloud cover exceeds 20% or is stale")
			return
		}
		w.cloudAt = cloud.ReceivedAt
	}
	a.window = w
	if a.armWindow(c, w.end) {
		c.Log("boiler monitor started %s window end=%s", kind, w.end.Format(time.RFC3339))
	}
}

func (a *monitor) armWindow(c *appdgo.AppContext, at time.Time) bool {
	handle, err := c.RunAtTime(at, a.windowElapsed)
	if err != nil {
		c.LogError("boiler monitor scheduling measurement deadline", err)
		a.discard(c, a.window.kind, "could not schedule measurement deadline")
		return false
	}
	a.windowTimer = handle
	return true
}

func (a *monitor) windowElapsed(c *appdgo.AppContext, event appdgo.TimerEvent) {
	w := a.window
	if w == nil || event.Handle != a.windowTimer {
		return
	}
	a.windowTimer = ""
	if w.phase == measuring {
		if !recent(w.end, w.lastTemp.at, tempEdgeMaxAge) || !recent(w.end, w.sunAt, sunEdgeMaxAge) ||
			(w.kind == solar && !recent(w.end, w.cloudAt, weatherMaxAge)) {
			a.discard(c, w.kind, "temperature, sun or weather was stale at the end")
			return
		}
		w.phase = meterCheck
		a.armWindow(c, w.end.Add(meterGrace))
		return
	}
	if w.waterAt.Before(w.end) || !recent(w.end.Add(meterGrace), w.waterAt, meterMaxAge) {
		a.discard(c, w.kind, "no fresh water meter report at the end")
		return
	}
	a.window = nil
	score := (w.lastTemp.value - w.startTemp) / w.end.Sub(w.start).Hours()
	at := w.end.In(w.start.Location())
	now, _ := c.Now()
	accepted := reading{Kind: w.kind, Month: w.start.Month(), Score: score, End: at, ReportDate: reportDate(now)}
	_ = c.Inc(string(w.kind)+"_windows_accepted_total", 1)
	c.Log("boiler monitor accepted %s window score=%.2f °C/h", w.kind, score)
	a.storeReading(c, accepted)
	a.publish(c, accepted, now)
}

func (a *monitor) discard(c *appdgo.AppContext, kind mode, reason string) {
	if a.window != nil {
		if a.windowTimer != "" {
			_, _ = c.CancelTimer(a.windowTimer)
		}
		a.window, a.windowTimer = nil, ""
	}
	a.lastRejection = string(kind) + ": " + reason
	_ = c.Inc(string(kind)+"_windows_discarded_total", 1)
	c.Log("boiler monitor discarded %s window reason=%s", kind, reason)
}

func (w *window) observe(cfg config, event appdgo.StateChange) string {
	state := event.New
	at := state.ReceivedAt
	if event.EntityID == cfg.WaterMeter && !at.After(w.end.Add(meterGrace)) {
		water, valid := numeric(state)
		if !valid || !recent(at, w.waterAt, meterMaxAge) {
			return "water meter lost continuity"
		}
		if water != w.water {
			return "water meter changed"
		}
		w.waterAt = at
	}
	if w.phase != measuring || at.After(w.end) {
		return ""
	}
	switch event.EntityID {
	case cfg.Switch:
		expected := appdgo.PowerOn
		if w.kind == solar {
			expected = appdgo.PowerOff
		}
		if appdgo.PowerState(state) != expected {
			return "heater state changed during measurement"
		}
	case cfg.Temperature:
		value, valid := tankTemperature(state)
		if !valid || !recent(at, w.lastTemp.at, tempMaxGap) {
			return "tank temperature lost continuity"
		}
		if w.abruptDrop(at, value) {
			return "tank temperature dropped abruptly"
		}
		if len(w.highs) > maxTempHighs {
			return "too many temperature observations"
		}
		w.lastTemp = temperaturePoint{at, value}
	case sunEntity:
		if !sunAllowed(w.kind, state) || !recent(at, w.sunAt, sunMaxGap) {
			return "sun elevation changed or lost continuity"
		}
		w.sunAt = at
	case cfg.CloudCover:
		if w.kind == solar {
			if !clearSky(state) || !recent(at, w.cloudAt, weatherMaxAge) {
				return "cloud cover exceeded 20% or lost continuity"
			}
			w.cloudAt = at
		}
	}
	return ""
}

func (w *window) abruptDrop(at time.Time, value float64) bool {
	for len(w.highs) > 0 && at.Sub(w.highs[0].at) > 5*time.Minute {
		w.highs = w.highs[1:]
	}
	if len(w.highs) > 0 && w.highs[0].value-value > 0.600000001 {
		return true
	}
	// Retain recent highs until a newer reading supersedes them.
	for len(w.highs) > 0 && w.highs[len(w.highs)-1].value <= value {
		w.highs = w.highs[:len(w.highs)-1]
	}
	w.highs = append(w.highs, temperaturePoint{at, value})
	return false
}

func recent(now, observed time.Time, maxAge time.Duration) bool {
	age := now.Sub(observed)
	return !observed.IsZero() && age >= 0 && age <= maxAge
}

func fresh(now time.Time, state appdgo.StateSnapshot, maxAge time.Duration) bool {
	// A hydrated cache value has a new receipt time even if the source stopped reporting.
	return state.Revision > 1 && recent(now, state.ReceivedAt, maxAge)
}

func numeric(state appdgo.StateSnapshot) (float64, bool) {
	value, err := strconv.ParseFloat(state.Value, 64)
	return value, state.Usable && err == nil && finite(value)
}

func tankTemperature(state appdgo.StateSnapshot) (float64, bool) {
	unit, _ := state.Attributes["unit_of_measurement"].(string)
	value, valid := numeric(state)
	return value, valid && value >= -50 && value <= 150 && (unit == "" || unit == "C" || unit == "°C")
}

func clearSky(state appdgo.StateSnapshot) bool {
	cloud, valid := numeric(state)
	return valid && cloud >= 0 && cloud <= 20
}

func sunAllowed(kind mode, state appdgo.StateSnapshot) bool {
	elevation, valid := state.Attributes["elevation"].(float64)
	if !state.Usable || !valid || !finite(elevation) || elevation < -90 || elevation > 90 {
		return false
	}
	if kind == electric {
		return state.Value == "below_horizon" && elevation <= -6
	}
	return state.Value == "above_horizon" && elevation >= 10
}

func (a *monitor) publish(c *appdgo.AppContext, sample reading, now time.Time) {
	mean, low := a.config.limits(sample.Kind, sample.Month)
	attrs := map[string]any{
		"unit_of_measurement": "°C/h", "state_class": "measurement",
		"measurement_at_seconds": sample.End.Unix(),
		"baseline_available":     0, "baseline_mean": 0,
		"low_limit_available": 0, "low_limit": 0,
	}
	if mean != nil {
		attrs["baseline_available"], attrs["baseline_mean"] = 1, *mean
	}
	if low != nil {
		attrs["low_limit_available"], attrs["low_limit"] = 1, *low
	}
	if entity := a.config.OutdoorTemperature; entity != "" {
		state, _ := c.GetState(entity)
		if fresh(now, state, weatherMaxAge) {
			value, valid := tankTemperature(state)
			if strings.HasPrefix(entity, "weather.") {
				value, valid = state.Attributes["temperature"].(float64)
				unit, _ := state.Attributes["temperature_unit"].(string)
				valid = valid && state.Usable && finite(value) && (unit == "°C" || unit == "C")
			}
			if valid {
				attrs["outdoor_temperature_c"] = value
			}
		}
	}
	if _, err := c.SetState(a.config.output(sample.Kind), appdgo.StateWrite{
		State: strconv.FormatFloat(sample.Score, 'f', -1, 64), Attributes: attrs, ForceUpdate: true,
	}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		logFailure(c, "publishing boiler measurement", result, "acknowledged")
	}); err != nil {
		c.LogError("publishing boiler measurement", err)
	}
}
