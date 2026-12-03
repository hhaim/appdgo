// Package cwbirrigation runs Home Assistant taps on manual or weather-based timers.
package cwbirrigation

import (
	"appdgo"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"
)

type phase string

const (
	idle     phase = ""
	starting phase = "starting"
	running  phase = "running"
	stopping phase = "stopping"
	failed   phase = "failed"

	verificationDelay = 5 * time.Second
	maxOffAttempts    = 4
)

type app struct {
	config      config
	taps        []tapState
	verifiers   []*appdgo.OffVerification
	totalWrites map[string]totalWrite
	history     []tapHistory
	rain        rainHistory
}

type tapState struct {
	phase        phase
	timer        appdgo.OneShotTimer
	waterStart   *float64
	openedAt     time.Time
	duration     time.Duration
	scheduled    bool
	clearQueue   bool
	queueAtStart float64
}

func (a *app) initialize(c *appdgo.AppContext) error {
	if err := a.initializeHistory(c); err != nil {
		return err
	}
	for _, counter := range []struct{ name, help string }{
		{"tap_runs_started_total", "Observed tap openings accepted as irrigation runs."},
		{"tap_stops_confirmed_total", "Observed tap closures following watering or an OFF request."},
		{"tap_off_retries_total", "Additional OFF attempts after the first request."},
		{"tap_failures_total", "Tap start, stop, or timer failures."},
	} {
		if err := c.AddCount(counter.name, counter.help); err != nil {
			return err
		}
	}
	a.verifiers = make([]*appdgo.OffVerification, len(a.config.Taps))
	for i, cfg := range a.config.Taps {
		verification, err := appdgo.NewOffVerification(cfg.Switch, appdgo.EnsureOffOptions{
			RetryDelay: verificationDelay, MaxAttempts: maxOffAttempts, ConfirmOnRecovery: true,
			Request: func(c *appdgo.AppContext, check appdgo.OffCheck) {
				a.requestOff(c, i, check)
			},
		}, func(c *appdgo.AppContext, result appdgo.EnsureOffResult) {
			a.verificationFinished(c, i, result)
		})
		if err != nil {
			return err
		}
		a.verifiers[i] = verification
		if _, err := c.ListenState(appdgo.StateSpec{Entity: cfg.Switch}, func(c *appdgo.AppContext, event appdgo.StateChange) {
			a.switchChanged(c, i, event)
		}); err != nil {
			return err
		}
		if _, err := c.RunDaily(cfg.Start, cfg.weekdays(), func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
			a.scheduledStart(c, i)
		}); err != nil {
			return err
		}
		for _, entity := range []string{cfg.TimeTotal, cfg.WaterTotal} {
			if entity == "" {
				continue
			}
			if _, err := c.ListenState(appdgo.StateSpec{Entity: entity}, a.totalChanged); err != nil {
				return err
			}
		}
	}
	for i, cfg := range a.config.Taps {
		state := switchState(c, cfg.Switch)
		c.Log("irrigation tap=%s startup switch=%s state=%q schedule=%s days=%v", cfg.Name, cfg.Switch, state, cfg.Start, cfg.Days)
		if state == "on" {
			a.stop(c, i, "startup reconciliation", false)
		}
	}
	return nil
}

func (a *app) scheduledStart(c *appdgo.AppContext, i int) {
	cfg, tap := a.config.Taps[i], &a.taps[i]
	now, _ := c.Now()
	decision := &a.history[i].decision
	*decision = scheduledDecision{at: now, state: "unavailable"}
	if gate := switchState(c, a.config.Enabled); gate != "on" {
		if gate == "off" {
			decision.state = "disabled"
		}
		c.Log("irrigation tap=%s scheduled start skipped: enable gate is closed or unavailable", cfg.Name)
		return
	}
	state := switchState(c, cfg.Switch)
	if tap.phase != idle || state != "off" {
		if tap.phase != idle || state == "on" {
			decision.state = "busy"
		}
		c.Log("irrigation tap=%s scheduled start skipped: phase=%q switch_state=%q", cfg.Name, tap.phase, state)
		return
	}
	queue, err := readNumber(c, cfg.Queue)
	if err != nil {
		c.LogError("irrigation tap="+cfg.Name+" weather queue", err)
		return
	}
	if queue >= 0 {
		decision.state = "surplus"
		if queue == 0 {
			decision.state = "balanced"
		}
		c.Log("irrigation tap=%s scheduled start skipped: queue=%.2f", cfg.Name, queue)
		return
	}
	weekly, err := a.durationMinutes(c, cfg, true)
	if err != nil {
		c.LogError("irrigation tap="+cfg.Name+" weekly duration", err)
		return
	}
	reference := a.referenceEV()
	minutes := weatherMinutes(queue, weekly, reference)
	if minutes < a.config.MinRunMinutes {
		decision.state, decision.minutes = "below_minimum", minutes
		if weekly == 0 {
			decision.state = "tap_disabled"
		}
		c.Log("irrigation tap=%s scheduled start skipped: queue=%.2f duration=%.2fmin minimum=%.2fmin", cfg.Name, queue, minutes, a.config.MinRunMinutes)
		return
	}
	if -queue > reference {
		message := fmt.Sprintf("irrigation tap=%s weather duration capped at %.2fmin queue=%.2f reference=%.2f", cfg.Name, weekly, queue, reference)
		c.Log("%s", message)
		notify(c, message)
	}
	decision.state = "start_failed"
	// Own a timeout before admitting ON. ON is confirmed separately by HA state.
	*tap = tapState{phase: starting, duration: runDuration(minutes), scheduled: true, queueAtStart: queue}
	if !a.arm(c, i, verificationDelay) {
		*tap = tapState{}
		return
	}
	c.Log("irrigation tap=%s requesting ON switch=%s queue=%.2f duration=%s", cfg.Name, cfg.Switch, queue, tap.duration)
	if _, err := c.TurnOn(cfg.Switch, logCompletion("irrigation tap="+cfg.Name+" ON request")); err != nil {
		a.cancel(c, i)
		*tap = tapState{}
		a.reportFailure(c, i, err)
		return
	}
	decision.state = "starting"
	if a.config.NotifyOnOpen {
		label := "irrigation tap=" + cfg.Name + " scheduled start notification"
		if _, err := c.NotifyPageFire(appdgo.PageFireEvent{
			IncidentKey: "scheduled-irrigation",
			Event:       "info",
			Summary:     fmt.Sprintf("Irrigation %s scheduled at %s local time for %s", cfg.Name, cfg.Start, tap.duration.Round(time.Second)),
			Details:     fmt.Sprintf("Queued Home Assistant ON request for %s.", cfg.Switch),
		}, logCompletion(label)); err != nil {
			c.LogError(label, err)
		}
	}
}

func (a *app) switchChanged(c *appdgo.AppContext, i int, event appdgo.StateChange) {
	cfg, tap := a.config.Taps[i], &a.taps[i]
	now, _ := c.Now()
	a.history[i].watering.observe(now, event.New.Usable && (event.New.Value == "on" || event.New.Value == "off"))
	if !event.New.Usable || event.New.Value == "on" {
		// An opening or loss of observation may overlap a run measured by the same meter.
		for peer := range a.taps {
			if peer != i && a.taps[peer].waterStart != nil {
				a.taps[peer].waterStart = nil
				c.Log("irrigation tap=%s water attribution discarded: peer switch=%s state=%q", a.config.Taps[peer].Name, cfg.Switch, event.New.Value)
			}
		}
	}
	if !event.New.Usable {
		return
	}
	switch event.New.Value {
	case "off":
		if tap.phase == running || tap.phase == failed {
			c.Log("irrigation tap=%s OFF observed switch=%s previous_phase=%s", cfg.Name, cfg.Switch, tap.phase)
			a.confirmOff(c, i)
		}
	case "on":
		switch tap.phase {
		case starting:
			a.beginRun(c, i)
		case idle:
			if !event.Old.Usable || event.Old.Value != "off" {
				a.stop(c, i, "ON observed without a tracked run after state recovery", false)
				return
			}
			minutes, err := a.durationMinutes(c, cfg, false)
			if err != nil {
				a.reportFailure(c, i, fmt.Errorf("manual duration: %w", err))
				a.stop(c, i, "invalid manual duration", false)
				return
			}
			tap.duration = runDuration(minutes)
			a.beginRun(c, i)
		}
	}
}

func (a *app) beginRun(c *appdgo.AppContext, i int) {
	cfg, tap := a.config.Taps[i], &a.taps[i]
	a.cancel(c, i)
	tap.phase = running
	now, err := c.Now()
	if err != nil {
		a.reportFailure(c, i, err)
		a.stop(c, i, "cannot read clock", false)
		return
	}
	tap.openedAt = now
	if !a.arm(c, i, tap.duration) {
		a.stop(c, i, "cannot arm run deadline", false)
		return
	}
	tap.waterStart = a.waterBaseline(c, i)
	_ = c.Inc("tap_runs_started_total", 1)
	mode := "manual"
	if tap.scheduled {
		mode = "scheduled"
	}
	info, _ := tap.timer.Info(c)
	message := fmt.Sprintf("irrigation tap=%s %s ON observed switch=%s duration=%s deadline=%s", cfg.Name, mode, cfg.Switch, tap.duration, info.Deadline.Format(time.RFC3339))
	c.Log("%s", message)
	if a.config.NotifyOnOpen && !tap.scheduled {
		notify(c, message)
	}
}

func (a *app) timerFired(c *appdgo.AppContext, i int) {
	cfg, tap := a.config.Taps[i], &a.taps[i]
	switch tap.phase {
	case starting:
		a.history[i].decision.state = "start_failed"
		a.reportFailure(c, i, fmt.Errorf("ON not observed within %s", verificationDelay))
		a.stop(c, i, "unconfirmed ON request", true)
	case running:
		tap.clearQueue = tap.scheduled && switchState(c, cfg.Switch) == "on"
		a.stop(c, i, "run deadline reached", false)
	}
}

func (a *app) stop(c *appdgo.AppContext, i int, reason string, pendingOn bool) {
	cfg, tap := a.config.Taps[i], &a.taps[i]
	a.cancel(c, i)
	tap.phase = stopping
	c.Log("irrigation tap=%s stopping switch=%s reason=%s", cfg.Name, cfg.Switch, reason)
	var err error
	// A timed-out ON may still be in flight even while the cache shows OFF.
	if pendingOn {
		err = a.verifiers[i].ForceTurnOff(c)
	} else {
		err = a.verifiers[i].TurnOff(c)
	}
	if err != nil {
		c.LogError("irrigation tap="+cfg.Name+" start OFF verification", err)
		a.verificationFinished(c, i, appdgo.EnsureOffResult{Err: err})
	}
}

func (a *app) requestOff(c *appdgo.AppContext, i int, check appdgo.OffCheck) {
	cfg := a.config.Taps[i]
	if check.Attempts > 1 {
		_ = c.Inc("tap_off_retries_total", 1)
	}
	c.Log("irrigation tap=%s requesting OFF switch=%s state=%q attempt=%d/%d", cfg.Name, cfg.Switch, switchValue(check.State, check.ReadError), check.Attempts, maxOffAttempts)
	if _, err := c.TurnOff(cfg.Switch, logCompletion("irrigation tap="+cfg.Name+" OFF request")); err != nil {
		c.LogError("irrigation tap="+cfg.Name+" OFF request admission", err)
	}
}

func (a *app) verificationFinished(c *appdgo.AppContext, i int, result appdgo.EnsureOffResult) {
	if result.Confirmed {
		a.confirmOff(c, i)
		return
	}
	_ = c.Inc("tap_failures_total", 1)
	a.taps[i].phase, a.taps[i].clearQueue = failed, false
	label := "Irrigation tap " + a.config.Taps[i].Name
	if errors.Is(result.Err, appdgo.ErrOffUnconfirmed) {
		notify(c, label+": "+result.Err.Error())
	} else {
		notify(c, label+" cannot verify OFF")
	}
}

func (a *app) confirmOff(c *appdgo.AppContext, i int) {
	tap := &a.taps[i]
	a.cancel(c, i)
	_ = c.Inc("tap_stops_confirmed_total", 1)
	a.recordRun(c, i)
	if tap.clearQueue {
		a.resetQueue(c, i)
	}
	*tap = tapState{}
}

func (a *app) arm(c *appdgo.AppContext, i int, delay time.Duration) bool {
	if err := a.taps[i].timer.Start(c, delay, func(c *appdgo.AppContext) {
		a.timerFired(c, i)
	}); err != nil {
		a.reportFailure(c, i, fmt.Errorf("arm timer for %s: %w", delay, err))
		return false
	}
	return true
}

func (a *app) cancel(c *appdgo.AppContext, i int) {
	if _, err := a.taps[i].timer.Cancel(c); err != nil {
		c.LogError("irrigation tap="+a.config.Taps[i].Name+" cancel timer", err)
	}
}

func (a *app) reportFailure(c *appdgo.AppContext, i int, err error) {
	_ = c.Inc("tap_failures_total", 1)
	c.LogError(fmt.Sprintf("irrigation tap=%s switch=%s phase=%s", a.config.Taps[i].Name, a.config.Taps[i].Switch, a.taps[i].phase), err)
}

func (a *app) durationMinutes(c *appdgo.AppContext, cfg tapConfig, scheduled bool) (float64, error) {
	override := a.config.durationOverride(cfg.Name)
	value, helper, minimum := override.Manual, cfg.ManualHelper, 1.0/60
	if scheduled {
		value, helper, minimum = override.Weekly, cfg.WeeklyHelper, 0
	}
	if value != nil {
		return *value, nil
	}
	minutes, err := readNumber(c, helper)
	if err != nil {
		return 0, err
	}
	if minutes < minimum || minutes > maxDurationMinutes {
		return 0, fmt.Errorf("%s duration %.2fmin is outside %.3f–%dmin", helper, minutes, minimum, maxDurationMinutes)
	}
	return minutes, nil
}

func (a *app) referenceEV() float64 {
	return 7 * a.config.DaylightHours * (0.46*a.config.Temperature + 8.13)
}

func weatherMinutes(queue, weekly, reference float64) float64 {
	return math.Min(-queue/reference, 1) * weekly
}

func runDuration(minutes float64) time.Duration {
	return time.Duration(math.Round(minutes * float64(time.Minute)))
}

func switchState(c *appdgo.AppContext, entity string) string {
	state, err := c.GetState(entity)
	return switchValue(state, err)
}

func switchValue(state appdgo.StateSnapshot, err error) string {
	if err != nil {
		return "missing"
	}
	if !state.Usable && state.Value != "unknown" {
		return "unavailable"
	}
	return state.Value
}

func readNumber(c *appdgo.AppContext, entity string) (float64, error) {
	state, err := c.GetState(entity)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", entity, err)
	}
	value, err := strconv.ParseFloat(state.Value, 64)
	if !state.Usable || err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, fmt.Errorf("%s has no usable numeric state (%q)", entity, state.Value)
	}
	return value, nil
}
