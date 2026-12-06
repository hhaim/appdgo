// Package solaredgemonitor monitors one inverter and its production.
package solaredgemonitor

import (
	"appdgo"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	diagnosticWindow = 5 * time.Second
	diagnosticMaxAge = 2 * time.Minute
)

type condition uint8

const (
	insufficient condition = iota
	normal
	abnormal
)

type monitor struct {
	config                                            config
	deps                                              []string
	history                                           issueHistory
	day                                               productionDay
	faultSince                                        time.Time
	faultEvidence                                     string
	lastProducing                                     appdgo.StateSnapshot
	cloudObservedAt                                   time.Time
	precipitationObservedAt                           time.Time
	sunsetTimer                                       appdgo.TimerHandle
	faultTimer, gridTimer, telemetryTimer, powerTimer appdgo.OneShotTimer
	powerReason                                       string
}

func (a *monitor) initialize(c *appdgo.AppContext) error {
	a.history.initialize()
	for _, counter := range []struct{ id, help string }{
		{"issues_detected_total", "SolarEdge issues and daily findings detected."},
		{"faults_escalated_total", "SolarEdge inverter faults that reached the persistence threshold."},
		{"issues_recovered_total", "SolarEdge incidents cleared by a usable observation."},
	} {
		if err := c.AddCount(counter.id, counter.help); err != nil {
			return err
		}
	}
	for _, id := range a.deps {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: id, Attribute: "all"}, a.changed); err != nil {
			return err
		}
	}
	c.Log("SolarEdge monitor initialized problem=%s power=%s", a.config.Entities.Problem, a.config.Entities.Power)
	now, _ := c.Now()
	a.lastProducing = read(c, a.config.Entities.Power)
	for _, issue := range a.history.Recent {
		if !issue.RecoveredAt.IsZero() && issue.StartSubmitted && !issue.StopConfirmed {
			a.sendStop(c, issue)
		}
	}
	a.evaluate(c, now)
	if active := a.history.Active[inverterFault]; active != nil {
		active.Continuous = false
	}
	return a.scheduleCheck(c)
}

func (a *monitor) scheduleCheck(c *appdgo.AppContext) error {
	_, err := c.RunIn(time.Minute, func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
		now, _ := c.Now()
		a.evaluate(c, now)
		if err := a.scheduleCheck(c); err != nil {
			c.LogError("Schedule SolarEdge observation check", err)
		}
	})
	return err
}

func (a *monitor) changed(c *appdgo.AppContext, event appdgo.StateChange) {
	now, _ := c.Now()
	e := a.config.Entities
	switch event.EntityID {
	case e.Power:
		if watts, ok := measurement(event.New, "W"); ok && watts >= a.config.Limits.LowPower {
			a.lastProducing = event.New
		}
	case e.Cloud:
		previous := a.cloudObservedAt
		if timestamp := weatherTimestamp(event.Old); !timestamp.IsZero() {
			previous = timestamp
		}
		if !recent(now, previous, minutes(a.config.Limits.WeatherMaxAge)) {
			cancel(c, &a.powerTimer)
		}
		a.cloudObservedAt = weatherObservation(event, a.cloudObservedAt, now)
	case e.Precipitation:
		a.precipitationObservedAt = weatherObservation(event, a.precipitationObservedAt, now)
	}
	if issue := a.history.Active[inverterFault]; issue != nil && !issue.OpenRecorded && a.faultState(c) == abnormal {
		issue.Summary = a.faultSummary(c, now, issue.StartedAt)
		a.faultEvidence = a.faultReadings(c, now)
	}
	a.evaluate(c, now)
	if event.EntityID == e.ForecastEnergy && a.sunState(c) == "above_horizon" {
		a.day.Forecast, a.day.HasForecast = measurement(event.New, "kWh")
	}
}

func (a *monitor) evaluate(c *appdgo.AppContext, now time.Time) {
	a.observeDay(c, now)
	if a.sunsetTimer == "" && a.sunState(c) != "" {
		timer, err := c.RunAtSunset(minutes(a.config.Limits.SunsetMinutes), a.checkYield)
		if err == nil {
			a.sunsetTimer = timer
		}
	}
	a.checkFault(c, now)
	limits := a.config.Limits
	a.track(c, now, gridIssue, &a.gridTimer, minutes(limits.GridMinutes), a.gridCondition)
	a.track(c, now, missingTelemetry, &a.telemetryTimer, minutes(limits.TelemetryMinutes), a.telemetryCondition)
	a.track(c, now, lowDaytimeOutput, &a.powerTimer, minutes(limits.LowMinutes), a.powerCondition)
}

func (a *monitor) faultState(c *appdgo.AppContext) condition {
	switch read(c, a.config.Entities.Problem).Value {
	case "on":
		return abnormal
	case "off":
		return normal
	default:
		return insufficient
	}
}

func (a *monitor) checkFault(c *appdgo.AppContext, now time.Time) {
	active := a.history.Active[inverterFault]
	switch a.faultState(c) {
	case insufficient:
		cancel(c, &a.faultTimer)
		a.faultSince = time.Time{}
		if active != nil {
			active.Continuous = false
			if !active.OpenRecorded {
				a.recordFault(c, active, now, false)
			}
		}
	case normal:
		cancel(c, &a.faultTimer)
		a.faultSince = time.Time{}
		if active != nil {
			if !active.OpenRecorded {
				a.recordFault(c, active, now, false)
			}
			a.recover(c, active, now, "SolarEdge inverter fault cleared")
		}
	case abnormal:
		if active == nil {
			active = a.open(c, inverterFault, now, a.faultSummary(c, now, now), "")
			active.Details = a.faultReadings(c, now)
		}
		if a.faultSince.IsZero() {
			a.faultSince = now
		}
		if a.faultTimer.Active() || !active.EscalatedAt.IsZero() {
			return
		}
		delay := diagnosticWindow
		if active.OpenRecorded {
			delay = max(0, minutes(a.config.Limits.FaultMinutes)-now.Sub(a.faultSince))
		}
		arm(c, &a.faultTimer, delay, a.faultDeadline)
	}
}

func (a *monitor) faultDeadline(c *appdgo.AppContext) {
	now, _ := c.Now()
	active := a.history.Active[inverterFault]
	if active == nil || a.faultState(c) != abnormal {
		a.checkFault(c, now)
		return
	}
	if !active.OpenRecorded {
		a.recordFault(c, active, now, true)
		a.checkFault(c, now)
		return
	}
	active.EscalatedAt = now
	active.Priority = "high"
	a.history.count(now, true)
	c.Inc("faults_escalated_total", 1)
	message := fmt.Sprintf("SolarEdge inverter fault still active after %d minutes", a.config.Limits.FaultMinutes)
	details := a.faultReadings(c, now)
	active.EscalationDetails = details
	c.Log("%s. %s", message, details)
	if active.SendNotifications && a.config.Notifications[inverterFault] {
		a.send(c, active, "info", "high", message, details, 0)
	}
}

func (a *monitor) recordFault(c *appdgo.AppContext, issue *issue, now time.Time, current bool) {
	latest := a.faultEvidence
	a.faultEvidence = ""
	if current {
		issue.Summary = a.faultSummary(c, now, issue.StartedAt)
		latest = a.faultReadings(c, now)
	}
	if latest != issue.Details && latest != "" {
		issue.Details = strings.TrimSpace(issue.Details + "\nAfter fault: " + latest)
	}
	if !issue.Continuous {
		issue.Details = strings.TrimSpace(issue.Details + "\nThe full fault duration is unknown.")
	}
	if issue.Summary == "SolarEdge inverter fault" {
		issue.Summary = "SolarEdge inverter fault, cause unavailable"
	}
	a.announce(c, issue)
}

func (a *monitor) track(c *appdgo.AppContext, now time.Time, kind issueKind, timer *appdgo.OneShotTimer, delay time.Duration,
	check func(*appdgo.AppContext, time.Time) (condition, string),
) {
	state, detail := check(c, now)
	if kind == lowDaytimeOutput {
		if state == insufficient && detail != a.powerReason {
			c.Log("SolarEdge daytime production check paused: %s", detail)
			a.powerReason = detail
		} else if state != insufficient {
			a.powerReason = ""
		}
	}
	active := a.history.Active[kind]
	if state != abnormal || active != nil {
		cancel(c, timer)
		if state == normal && active != nil {
			a.recover(c, active, now, recoveryText[kind])
		} else if state == insufficient && active != nil {
			active.Continuous = false
		}
		return
	}
	if !timer.Active() {
		since := now
		arm(c, timer, delay, func(c *appdgo.AppContext) {
			now, _ := c.Now()
			if state, details := check(c, now); state == abnormal {
				issue := a.open(c, kind, now, alertText[kind], details)
				issue.ConditionSince = since
				a.announce(c, issue)
			}
		})
	}
}

func (a *monitor) gridCondition(c *appdgo.AppContext, _ time.Time) (condition, string) {
	switch read(c, a.config.Entities.GridStatus).Value {
	case "on":
		return normal, ""
	case "off":
		if a.faultState(c) == normal && a.history.Active[inverterFault] == nil {
			return abnormal, fmt.Sprintf("Grid status stayed abnormal for %d minutes. %s",
				a.config.Limits.GridMinutes, a.gridReadings(c))
		}
	}
	return insufficient, ""
}

func (a *monitor) missingInputs(c *appdgo.AppContext) []string {
	var missing []string
	e := a.config.Entities
	if a.faultState(c) == insufficient {
		missing = append(missing, e.Problem)
	}
	if !read(c, e.Status).Usable {
		missing = append(missing, e.Status)
	}
	if _, ok := measurement(read(c, e.Power), "W"); !ok {
		missing = append(missing, e.Power)
	}
	return missing
}

func (a *monitor) telemetryCondition(c *appdgo.AppContext, _ time.Time) (condition, string) {
	missing := a.missingInputs(c)
	if len(missing) == 0 {
		return normal, ""
	}
	if a.sunState(c) == "above_horizon" {
		return abnormal, fmt.Sprintf("Unavailable for %d minutes in daylight: %s. Production checks paused.",
			a.config.Limits.TelemetryMinutes, strings.Join(missing, ", "))
	}
	return insufficient, ""
}

func (a *monitor) sunState(c *appdgo.AppContext) string {
	return read(c, sunEntity).Value
}

func read(c *appdgo.AppContext, id string) appdgo.StateSnapshot {
	if id == "" {
		return appdgo.StateSnapshot{}
	}
	state, err := c.GetState(id)
	if err != nil || !state.Usable {
		return appdgo.StateSnapshot{}
	}
	return state
}

func number(text string) (float64, bool) {
	n, err := strconv.ParseFloat(text, 64)
	return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

func measurement(state appdgo.StateSnapshot, unit string) (float64, bool) {
	n, ok := number(state.Value)
	if !ok {
		return 0, false
	}
	if actual, _ := state.Attributes["unit_of_measurement"].(string); actual != "" && actual != unit {
		switch {
		case unit == "W" && actual == "kW":
			n *= 1000
		case unit == "kWh" && actual == "Wh":
			n /= 1000
		default:
			return 0, false
		}
	}
	return n, !math.IsInf(n, 0)
}

func minutes(value int) time.Duration {
	return time.Duration(value) * time.Minute
}

func arm(c *appdgo.AppContext, timer *appdgo.OneShotTimer, delay time.Duration, callback func(*appdgo.AppContext)) {
	if err := timer.Start(c, delay, callback); err != nil {
		c.LogError("Arm SolarEdge check", err)
	}
}

func cancel(c *appdgo.AppContext, timer *appdgo.OneShotTimer) {
	if _, err := timer.Cancel(c); err != nil {
		c.LogError("Cancel SolarEdge check", err)
	}
}
