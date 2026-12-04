// Package inverteracapp controls an inverter climate entity in timed cycles.
package inverteracapp

import (
	"appdgo"
	"fmt"
	"time"
)

type phase string

const (
	idle     phase = "idle"
	starting phase = "starting"
	running  phase = "running"
	stopping phase = "stopping"
	paused   phase = "paused"
	failed   phase = "failed"

	startTimeout   = 15 * time.Second
	offRetryDelay  = 5 * time.Second
	maxOffAttempts = 4
)

type app struct {
	config       config
	phase        phase
	timer        appdgo.OneShotTimer
	verification *appdgo.OffVerification
	startMode    string

	inside, outside  heatIndex
	awaitingSchedule bool
	scheduleRule     int
	manualOn         bool
	held             bool
	history          dashboardHistory
}

func (a *app) initialize(c *appdgo.AppContext) error {
	var err error
	a.verification, err = appdgo.NewOffVerification(a.config.ClimateEntity, appdgo.EnsureOffOptions{
		RetryDelay: offRetryDelay, MaxAttempts: maxOffAttempts, ConfirmOnRecovery: true, Request: a.requestOff,
	}, a.offFinished)
	if err != nil {
		return err
	}
	for _, counter := range []struct{ name, help string }{
		{"runs_confirmed_total", "New heat or cool cycles confirmed by Home Assistant."},
		{"run_limit_stops_total", "Cycles sent to OFF verification when the run timer expired."},
		{"off_confirmed_total", "Requested shutdowns confirmed OFF by Home Assistant."},
		{"command_failures_total", "Starts or shutdowns that could not be verified."},
	} {
		if err := c.AddCount(counter.name, counter.help); err != nil {
			return err
		}
	}
	for _, input := range []struct {
		entity   string
		callback appdgo.StateCallback
	}{
		{a.config.Enable, a.enableChanged},
		{a.config.Input, a.manualChanged},
		{a.config.ClimateEntity, a.climateChanged},
	} {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: input.entity}, input.callback); err != nil {
			return err
		}
	}
	a.inside = heatIndex{entity: a.config.SensorInside, sources: a.config.SensorInsideSources}
	a.outside = heatIndex{entity: a.config.SensorOutside, sources: a.config.SensorOutsideSources}
	now, err := c.Now()
	if err != nil {
		return err
	}
	for _, sensor := range []struct {
		index   *heatIndex
		history *heatHistory
	}{
		{&a.inside, &a.history.inside},
		{&a.outside, &a.history.outside},
	} {
		if err := sensor.index.listen(c, a.evaluate, sensor.history); err != nil {
			return err
		}
		state, _ := c.GetState(sensor.index.entity)
		sensor.history.observe(now, sensor.index.reported(c, state))
	}
	manual, _ := c.GetState(a.config.Input)
	a.manualOn = appdgo.PowerState(manual) == appdgo.PowerOn
	if a.config.Schedule != nil {
		a.awaitingSchedule = !a.config.Schedule.DisableStartup
		if _, err := c.RegisterSchedule(*a.config.Schedule, a.scheduleChanged); err != nil {
			return fmt.Errorf("register Inverter AC schedule: %w", err)
		}
	}
	climate, _ := c.GetState(a.config.ClimateEntity)
	a.history.observeClimate(now, climate, a.phase)
	c.Log("Inverter AC initialized entity=%s observed=%s manual_on=%t", a.config.ClimateEntity, climate.Value, a.manualOn)
	if appdgo.PowerState(climate) == appdgo.PowerOn {
		a.beginRun(c, climate.Value, true)
	} else {
		a.evaluate(c)
	}
	return nil
}

func (a *app) scheduleChanged(c *appdgo.AppContext, event appdgo.ScheduleEvent) {
	a.awaitingSchedule = false
	previous := a.scheduleRule
	a.scheduleRule = -1
	if event.State == "on" {
		a.scheduleRule = event.RuleIndex
		a.held = false
	} else if previous >= 0 {
		a.held = true
		a.stop(c, "schedule ended")
	}
	c.Log("Inverter AC schedule entity=%s state=%s profile=%s", a.config.ClimateEntity, event.State, event.Mode)
	a.evaluate(c)
}

func (a *app) enableChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	if appdgo.PowerState(event.New) != appdgo.PowerOn {
		a.stop(c, "master enable is off or unavailable")
		return
	}
	a.evaluate(c)
}

func (a *app) manualChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	power := appdgo.PowerState(event.New)
	if power == appdgo.PowerUnknown || a.manualOn == (power == appdgo.PowerOn) {
		return
	}
	a.manualOn = power == appdgo.PowerOn
	a.held = !a.manualOn
	if a.manualOn {
		a.evaluate(c)
	} else {
		a.stop(c, "manual request turned off")
	}
}

func (a *app) requestedProfile(c *appdgo.AppContext, now time.Time) string {
	if a.held || a.awaitingSchedule {
		return ""
	}
	enable, _ := c.GetState(a.config.Enable)
	if appdgo.PowerState(enable) != appdgo.PowerOn {
		return ""
	}
	if a.scheduleRule >= 0 {
		rule := a.config.Schedule.Rules[a.scheduleRule]
		// A sensor or pause callback can arrive just before the scheduler's OFF callback.
		if rule.Start.Day != 0 && !rule.Matches(now) {
			return ""
		}
		return rule.Mode
	}
	manual, _ := c.GetState(a.config.Input)
	if appdgo.PowerState(manual) == appdgo.PowerOn {
		return a.config.Default
	}
	return ""
}

func (a *app) tuningContext(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	if request.Path != "tuning-context" || request.Method != "GET" {
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
	now, err := c.Now()
	if err != nil {
		return appdgo.AppResponse{}, err
	}
	state, _ := c.GetState(a.config.ClimateEntity)
	mode := ""
	if state.Usable && (state.Value == "cool" || state.Value == "heat") {
		mode = state.Value
	}
	return appdgo.JSONResponse(200, map[string]string{"mode": mode, "profile": a.requestedProfile(c, now)})
}

func (a *app) evaluate(c *appdgo.AppContext) {
	if a.phase == idle {
		a.checkDemand(c)
	}
}

func (a *app) checkDemand(c *appdgo.AppContext) demandCheck {
	now, err := c.Now()
	if err != nil {
		c.LogError("Inverter AC read current time", err)
		return demandCheck{Outcome: "clock_error"}
	}
	check := demandCheck{At: now, Outcome: "no_request"}
	name := a.requestedProfile(c, now)
	if name == "" {
		return check
	}
	p := a.profile(name)
	limits := p.limits()
	check.Limits = &limits
	climate, _ := c.GetState(a.config.ClimateEntity)
	if appdgo.PowerState(climate) != appdgo.PowerOff {
		check.Outcome = "not_off"
		return check
	}
	maxAge := minutes(a.config.SensorMaxAgeMinutes)
	inside, insideOK := a.inside.read(c, now, maxAge)
	outside, outsideOK := a.outside.read(c, now, maxAge)
	if insideOK {
		check.Indoor = &inside
	}
	if outsideOK {
		check.Outdoor = &outside
	}
	if !insideOK || !outsideOK {
		check.Outcome = "readings_unavailable"
		return check
	}
	if p.Name == "" {
		check.Outcome = "profile_unavailable"
		return check
	}
	const epsilon = 1e-9
	var setpoint float64
	switch {
	case inside-limits.CoolAbove > epsilon && outside-limits.CoolAbove > epsilon:
		check.Outcome, setpoint = "cool", p.Cool.Setpoint
	case limits.HeatBelow-inside > epsilon && limits.HeatBelow-outside > epsilon:
		check.Outcome, setpoint = "heat", p.Heat.Setpoint
	default:
		check.Outcome = "thresholds_unmet"
		return check
	}
	if !a.requestStart(c, check.Outcome, setpoint, name, inside, outside) {
		check.Outcome = "command_error"
		return check
	}
	a.history.startRequested = &check
	return check
}

func (a *app) requestStart(c *appdgo.AppContext, mode string, setpoint float64, profile string, inside, outside float64) bool {
	if err := a.timer.Start(c, startTimeout, a.startUnconfirmed); err != nil {
		c.LogError("Inverter AC arm start verification", err)
		return false
	}
	a.phase, a.startMode = starting, mode
	_, err := c.CallService(appdgo.ServiceCall{
		Domain: "climate", Service: "set_temperature",
		Target: map[string]any{"entity_id": a.config.ClimateEntity},
		Data:   map[string]any{"hvac_mode": mode, "temperature": setpoint},
	}, a.logCommandFailure("set_temperature"))
	if err != nil {
		a.cancelTimer(c)
		a.phase = idle
		c.LogError("Inverter AC request start", err)
		return false
	}
	c.Log("Inverter AC requested %s entity=%s profile=%s setpoint=%.1f inside=%.1f outside=%.1f", mode, a.config.ClimateEntity, profile, setpoint, inside, outside)
	return true
}

func (a *app) startUnconfirmed(c *appdgo.AppContext) {
	_ = c.Inc("command_failures_total", 1)
	c.LogError("Inverter AC verify start", fmt.Errorf("entity=%s requested mode=%s unconfirmed after %s", a.config.ClimateEntity, a.startMode, startTimeout))
	a.held = true
	a.stop(c, "start unconfirmed")
}

func (a *app) climateChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	a.history.observeClimate(event.New.ReceivedAt, event.New, a.phase)
	observed := appdgo.PowerState(event.New)
	switch a.phase {
	case idle:
		if observed == appdgo.PowerOff {
			a.evaluate(c)
		}
	case starting:
		if observed == appdgo.PowerOn && event.New.Value == a.startMode {
			now, err := c.Now()
			if err != nil || a.requestedProfile(c, now) == "" {
				a.stop(c, "request ended before start confirmation")
				return
			}
			a.beginRun(c, event.New.Value, false)
		}
	case running:
		if observed == appdgo.PowerOff {
			a.held = true
			c.Log("Inverter AC observed external OFF entity=%s; holding until a new request", a.config.ClimateEntity)
			a.beginPause(c)
		}
	case paused:
		if observed == appdgo.PowerOn {
			a.stop(c, "AC became active during the OFF pause")
		}
	case failed:
		if observed == appdgo.PowerOff {
			a.beginPause(c)
		}
	}
}

func (a *app) beginRun(c *appdgo.AppContext, mode string, startup bool) {
	a.phase = running
	delay := minutes(a.config.RecheckMinutes)
	if err := a.timer.Start(c, delay, func(c *appdgo.AppContext) {
		_ = c.Inc("run_limit_stops_total", 1)
		a.stop(c, "run limit reached")
	}); err != nil {
		c.LogError("Inverter AC arm run timer", err)
		a.stop(c, "cannot arm run limit")
		return
	}
	if !startup {
		_ = c.Inc("runs_confirmed_total", 1)
	}
	info, _ := a.timer.Info(c)
	c.Log("Inverter AC running entity=%s mode=%s adopted_at_startup=%t deadline=%s", a.config.ClimateEntity, mode, startup, info.Deadline.Format(time.RFC3339))
}

func (a *app) stop(c *appdgo.AppContext, reason string) {
	switch a.phase {
	case starting, running:
	case paused:
		climate, _ := c.GetState(a.config.ClimateEntity)
		if appdgo.PowerState(climate) != appdgo.PowerOn {
			return
		}
	default:
		return
	}
	force := a.phase == starting
	a.cancelTimer(c)
	a.history.stop(reason)
	c.Log("Inverter AC %s -> stopping entity=%s reason=%s", a.phase, a.config.ClimateEntity, reason)
	a.phase = stopping
	turnOff := a.verification.TurnOff
	if force {
		turnOff = a.verification.ForceTurnOff
	}
	if err := turnOff(c); err != nil {
		a.offFinished(c, appdgo.EnsureOffResult{Err: err})
	}
}

func (a *app) requestOff(c *appdgo.AppContext, check appdgo.OffCheck) {
	c.Log("Inverter AC requesting OFF entity=%s observed=%s usable=%t attempt=%d/%d", a.config.ClimateEntity, check.State.Value, check.State.Usable, check.Attempts, maxOffAttempts)
	if _, err := c.CallEntityService(a.config.ClimateEntity, "turn_off", a.logCommandFailure("turn_off")); err != nil {
		c.LogError("Inverter AC request OFF", err)
	}
}

func (a *app) logCommandFailure(service string) appdgo.Completion {
	return func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "acknowledged" {
			c.LogError("Inverter AC "+service, fmt.Errorf("entity=%s operation %s: %s", a.config.ClimateEntity, result.Status, result.Error))
		}
	}
}

func (a *app) offFinished(c *appdgo.AppContext, result appdgo.EnsureOffResult) {
	if !result.Confirmed {
		a.phase = failed
		_ = c.Inc("command_failures_total", 1)
		c.LogError("Inverter AC holding until observed OFF", result.Err)
		return
	}
	_ = c.Inc("off_confirmed_total", 1)
	a.beginPause(c)
}

func (a *app) beginPause(c *appdgo.AppContext) {
	// OFF verification and the climate listener can receive the same observation.
	climate, _ := c.GetState(a.config.ClimateEntity)
	a.history.observeClimate(climate.ReceivedAt, climate, a.phase)
	cycle := a.history.awaitingRecheck
	a.history.awaitingRecheck = nil
	a.phase = paused
	if err := a.timer.Start(c, minutes(a.config.OffPauseMinutes), func(c *appdgo.AppContext) {
		a.phase = idle
		c.Log("Inverter AC OFF pause ended entity=%s; checking demand", a.config.ClimateEntity)
		check := a.checkDemand(c)
		if cycle != nil {
			cycle.Recheck = &check
		}
	}); err != nil {
		a.phase = failed
		c.LogError("Inverter AC arm OFF pause", err)
		return
	}
	info, _ := a.timer.Info(c)
	c.Log("Inverter AC OFF pause started entity=%s deadline=%s", a.config.ClimateEntity, info.Deadline.Format(time.RFC3339))
}

func (a *app) cancelTimer(c *appdgo.AppContext) {
	if _, err := a.timer.Cancel(c); err != nil {
		c.LogError("Inverter AC cancel timer", err)
	}
}
