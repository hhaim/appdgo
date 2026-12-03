// Package watermonitor measures bursts from a cumulative water meter.
package watermonitor

import (
	"appdgo"
	"crypto/rand"
	"fmt"
	"strconv"
	"time"
)

type burst struct {
	id        string
	startedAt time.Time
	firstAt   time.Time
	elapsed   time.Duration
	liters    int64
	normal    int64
	away      int64
}

type app struct {
	config        config
	reading       int64
	observing     bool
	quiet         appdgo.OneShotTimer
	awaitingQuiet bool
	lastTapClosed time.Time
	flow          burst
	volumeAlert   incident
	durationAlert incident
	dailyLiters   int64
	leakBursts    int
	lastMeterAt   time.Time
	history       dashboardHistory
}

func (a *app) initialize(c *appdgo.AppContext) error {
	if a.history.since.IsZero() {
		a.history.since, _ = c.Now()
	}
	// PageFire may still have an incident from before this app instance started.
	a.volumeAlert = newIncident("water")
	a.durationAlert = newIncident("water-total")
	for _, counter := range []struct{ name, help string }{
		{"water_liters_total", "Liters measured from increases in the cumulative meter."},
		{"water_bursts_completed_total", "Bursts completed after a quiet meter interval."},
		{"water_meter_discontinuities_total", "Meter outages and decreases that broke continuous observation."},
	} {
		if err := c.AddCount(counter.name, counter.help); err != nil {
			return err
		}
	}
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.Meter, Attribute: "all"}, a.meterChanged); err != nil {
		return err
	}
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.Presence}, a.presenceChanged); err != nil {
		return err
	}
	for _, tap := range a.config.Taps {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: tap, Old: "on", New: "off", UsableOnly: true}, a.tapClosed); err != nil {
			return err
		}
	}
	if err := a.scheduleSunset(c); err != nil {
		return err
	}
	state, err := c.GetState(a.config.Meter)
	if err != nil {
		return err
	}
	c.Log("water monitor initialized meter=%s state=%q presence=%s away=%t taps=%v", a.config.Meter, state.Value, a.config.Presence, a.isAway(c), a.config.Taps)
	a.observeMeter(c, state)
	return nil
}

func (a *app) meterChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	a.observeMeter(c, event.New)
}

func (a *app) observeMeter(c *appdgo.AppContext, state appdgo.StateSnapshot) {
	reading, valid := meterReading(state)
	if !valid {
		if a.observing {
			a.observing = false
			a.flow.startedAt = time.Time{}
			a.cancelQuiet(c)
			_ = c.Inc("water_meter_discontinuities_total", 1)
			c.Log("water meter=%s paused state=%q; waiting for a usable reading before clearing flow", a.config.Meter, state.Value)
		}
		return
	}
	previous, continuous := a.reading, a.observing
	a.reading, a.observing = reading, true
	a.lastMeterAt = state.ReceivedAt
	quietElapsed := a.awaitingQuiet
	if timer, err := a.quiet.Info(c); err == nil {
		quietElapsed = !state.ReceivedAt.Before(timer.Deadline)
	}
	if previous >= 0 && reading < previous {
		a.flow.startedAt = time.Time{}
		_ = c.Inc("water_meter_discontinuities_total", 1)
		a.reportNotice(c, meterIssue, fmt.Sprintf("Water meter %s decreased from %d L to %d L. The baseline was reset.", a.config.Meter, previous, reading))
		a.armQuiet(c)
		return
	}
	if previous >= 0 && reading > previous {
		delta := reading - previous
		a.dailyLiters += delta
		_ = c.Inc("water_liters_total", delta)
		if continuous {
			if quietElapsed {
				// A late increase shows volume but cannot prove continuous flow across the gap.
				a.flow.startedAt = time.Time{}
			}
			a.observeFlow(c, delta)
		}
	}
	if !continuous || reading > previous {
		if !continuous {
			c.Log("water meter=%s baseline=%d L; observing a fresh quiet interval", a.config.Meter, reading)
		}
		a.armQuiet(c)
	} else if quietElapsed {
		a.finishBurst(c)
	}
}

func meterReading(state appdgo.StateSnapshot) (int64, bool) {
	reading, err := strconv.ParseInt(state.Value, 10, 64)
	return reading, state.Usable && err == nil && reading >= 0
}

func (a *app) observeFlow(c *appdgo.AppContext, delta int64) {
	now, err := c.Now()
	if err != nil {
		c.LogError("water monitor clock", err)
		return
	}
	if a.flow.id == "" {
		a.flow.id = rand.Text()
		a.flow.firstAt = now
		c.Log("water burst started meter=%s first_increase=%d L", a.config.Meter, delta)
	}
	if a.flow.startedAt.IsZero() {
		a.flow.startedAt = now
	}
	a.flow.liters += delta
	irrigating, tapsKnown := a.irrigation(c, now)
	if !irrigating {
		a.flow.normal += delta
		if tapsKnown && a.isAway(c) {
			a.flow.away += delta
		}
	}
	var rule, summary string
	switch {
	case a.flow.away > a.config.AwayLimit:
		rule = awayRule
		summary = fmt.Sprintf("Water use reached %d L while the home was marked as away, exceeding the %d L limit.", a.flow.away, a.config.AwayLimit)
	case a.flow.normal > a.config.BurstLimit:
		rule = normalRule
		summary = fmt.Sprintf("Water use outside expected irrigation reached %d L, exceeding the %d L limit.", a.flow.normal, a.config.BurstLimit)
	case a.flow.liters > a.flow.normal && a.flow.liters > a.config.IrrigationLimit:
		rule = irrigationRule
		summary = fmt.Sprintf("A burst that included irrigation used %d L, exceeding the %d L limit.", a.flow.liters, a.config.IrrigationLimit)
	}
	if summary != "" {
		a.startIncident(c, &a.volumeAlert, volumeIssue, rule, summary)
	}
	flowLimit := time.Duration(a.config.DurationMinutes) * time.Minute
	a.flow.elapsed = now.Sub(a.flow.startedAt)
	if a.flow.elapsed >= flowLimit {
		a.startIncident(c, &a.durationAlert, durationIssue, durationRule, fmt.Sprintf("The water meter reported increasing use over %s, reaching the configured flow limit of %s.", a.flow.elapsed.Round(time.Second), flowLimit))
	}
}

func (a *app) armQuiet(c *appdgo.AppContext) {
	a.awaitingQuiet = false
	delay := time.Duration(a.config.QuietSeconds) * time.Second
	if a.quiet.Active() {
		if err := a.quiet.Reset(c, delay); err == nil {
			return
		} else {
			c.LogError("water monitor resetting quiet timer", err)
		}
		a.cancelQuiet(c)
	}
	if err := a.quiet.Start(c, delay, a.quietElapsed); err != nil {
		c.LogError("water monitor arming quiet timer", err)
	}
}

func (a *app) cancelQuiet(c *appdgo.AppContext) {
	a.awaitingQuiet = false
	if _, err := a.quiet.Cancel(c); err != nil {
		c.LogError("water monitor cancelling quiet timer", err)
	}
}

func (a *app) quietElapsed(c *appdgo.AppContext) {
	a.awaitingQuiet = true
	if a.flow.liters > 0 {
		c.Log("water meter=%s quiet interval elapsed; waiting for a fresh unchanged reading", a.config.Meter)
	}
}

func (a *app) finishBurst(c *appdgo.AppContext) {
	a.cancelQuiet(c)
	finished := a.flow
	clear := a.finishIncidents(c, finished)
	a.flow = burst{}
	if finished.liters == 0 {
		return
	}
	c.Log("water burst completed meter=%s volume=%d L away_unexplained=%d L", a.config.Meter, finished.liters, finished.away)
	_ = c.Inc("water_bursts_completed_total", 1)
	pulse(c, a.config.BurstOutput, finished.liters)
	if clear != nil && a.config.XiaomiGatewayMAC != "" {
		playAllClearRingtone(c, a.config.XiaomiGatewayMAC, clear)
	}
	if !a.isAway(c) || finished.away != finished.liters {
		return
	}
	if finished.liters > 1 {
		a.reportNotice(c, awayIssue, fmt.Sprintf("Water meter %s recorded a %d L burst while away with the irrigation taps off.", a.config.Meter, finished.liters))
		return
	}
	pulse(c, a.config.LeakOutput, 1)
	a.leakBursts++
	if a.leakBursts > a.config.LeakageBursts {
		a.reportNotice(c, leakIssue, fmt.Sprintf("Possible water leak at %s. The meter recorded %d one-liter bursts while away, exceeding the tolerance of %d.", a.config.Meter, a.leakBursts, a.config.LeakageBursts))
		a.leakBursts = 0
	}
}

func (a *app) isAway(c *appdgo.AppContext) bool {
	state, err := c.GetState(a.config.Presence)
	return err == nil && state.Usable && state.Value == "not_home"
}

func (a *app) presenceChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	if !event.New.Usable || event.New.Value != "not_home" {
		a.leakBursts = 0
	}
}

func (a *app) tapClosed(c *appdgo.AppContext, _ appdgo.StateChange) {
	now, err := c.Now()
	if err != nil {
		c.LogError("water monitor tap shutoff clock", err)
		return
	}
	a.lastTapClosed = now
}

func (a *app) irrigation(c *appdgo.AppContext, now time.Time) (active, known bool) {
	if !a.lastTapClosed.IsZero() && now.Sub(a.lastTapClosed) < time.Duration(a.config.TapGraceSeconds)*time.Second {
		return true, true
	}
	known = true
	for _, tap := range a.config.Taps {
		state, err := c.GetState(tap)
		switch {
		case err == nil && state.Usable && state.Value == "on":
			return true, true
		case err != nil || !state.Usable || state.Value != "off":
			known = false
		}
	}
	return false, known
}
