// Package heatapp implements switch-based heating and cooling hysteresis.
package heatapp

import (
	"appdgo"
	"fmt"
	"math"
	"strconv"
	"time"
)

type phase string

const (
	idle       phase = "idle"
	monitoring phase = "monitoring"
	demanding  phase = "demanding"
	stopping   phase = "stopping"

	checkInterval = 5 * time.Second
	maxAttempts   = 3
)

func (p phase) target() appdgo.Power {
	switch p {
	case monitoring, stopping:
		return appdgo.PowerOff
	case demanding:
		return appdgo.PowerOn
	default:
		return appdgo.PowerUnknown
	}
}

type app struct {
	config Config
	phase  phase
	timer  appdgo.OneShotTimer

	scheduled        profile
	mode             mode
	awaitingSchedule bool
	held             bool
	inputOffRequest  appdgo.OperationHandle
	attempts         int
	confirmOnTimer   bool
}

func (a *app) initialize(c *appdgo.AppContext) error {
	for name, help := range map[string]string{
		"heat_output_starts_total":      "Observed HeatApp output transitions from OFF to ON.",
		"heat_output_stops_total":       "Observed HeatApp output transitions from ON to OFF.",
		"heat_command_exhaustion_total": "HeatApp output targets unconfirmed after exhausting retries.",
	} {
		if err := c.AddCount(name, help); err != nil {
			return err
		}
	}
	for _, source := range []struct {
		entity   string
		callback appdgo.StateCallback
	}{
		{a.config.Enable, a.enableChanged},
		{a.config.Input, a.inputChanged},
		{a.config.Switch, a.outputChanged},
		{a.config.SensorInside, func(c *appdgo.AppContext, _ appdgo.StateChange) { a.reconcile(c, false) }},
	} {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: source.entity}, source.callback); err != nil {
			return err
		}
	}
	output, _ := c.GetState(a.config.Switch)
	c.Log("HeatApp: initialized switch=%s observed=%s; reconciling active requests", a.config.Switch, output.Value)
	if a.config.Schedule != nil {
		a.awaitingSchedule = !a.config.Schedule.DisableStartup
		if _, err := c.RegisterSchedule(*a.config.Schedule, a.scheduleChanged); err != nil {
			return fmt.Errorf("register HeatApp schedule: %w", err)
		}
	}
	if !a.awaitingSchedule {
		a.reconcile(c, false)
	}
	return nil
}

func (a *app) scheduleChanged(c *appdgo.AppContext, event appdgo.ScheduleEvent) {
	startup := a.awaitingSchedule
	a.awaitingSchedule = false
	previous := a.scheduled
	a.scheduled = profile(event.Mode)
	if !startup {
		if event.State == "on" {
			a.resume()
		} else {
			a.held = true
			manualOn := power(c, a.config.Input) == appdgo.PowerOn
			if a.phase == idle && (previous != "" || manualOn) {
				a.phase = stopping
			}
			if manualOn && a.inputOffRequest == "" {
				a.clearInput(c)
			}
		}
	}
	c.Log("HeatApp: schedule state=%s profile=%s startup=%t", event.State, a.scheduled, startup)
	a.reconcile(c, false)
}

func (a *app) clearInput(c *appdgo.AppContext) {
	request, err := c.TurnOff(a.config.Input, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "completed" && appdgo.OperationHandle(result.ID) == a.inputOffRequest {
			a.inputOffRequest = ""
			c.LogError("HeatApp: clear manual request", fmt.Errorf("service %s: %s", result.Status, result.Error))
		}
	})
	if err != nil {
		c.LogError("HeatApp: clear manual request", err)
		return
	}
	a.inputOffRequest = request
}

func (a *app) enableChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	old, next := appdgo.PowerState(event.Old), appdgo.PowerState(event.New)
	if old == appdgo.PowerOff && next == appdgo.PowerOn {
		a.resume()
	}
	if old == appdgo.PowerOn && next == appdgo.PowerOff && a.phase == idle {
		a.phase = stopping
	}
	a.reconcile(c, false)
}

func (a *app) inputChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	old, next := appdgo.PowerState(event.Old), appdgo.PowerState(event.New)
	switch {
	case next == appdgo.PowerOff && a.inputOffRequest != "":
		a.inputOffRequest = ""
	case old == appdgo.PowerOn && next == appdgo.PowerOff:
		a.held = true
		c.Log("HeatApp: manual OFF ended the current run")
	case old == appdgo.PowerOff && next == appdgo.PowerOn:
		a.resume()
		c.Log("HeatApp: manual ON requested")
	}
	a.reconcile(c, false)
}

func (a *app) resume() {
	a.held = false
	if a.attempts > maxAttempts {
		a.attempts = 0
	}
}

func (a *app) outputChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	old, next := appdgo.PowerState(event.Old), appdgo.PowerState(event.New)
	switch {
	case old == appdgo.PowerOff && next == appdgo.PowerOn:
		_ = c.Inc("heat_output_starts_total", 1)
	case old == appdgo.PowerOn && next == appdgo.PowerOff:
		_ = c.Inc("heat_output_stops_total", 1)
		if a.phase == demanding && a.attempts == 0 {
			a.held = true
			c.Log("HeatApp: external OFF ended the current run switch=%s", a.config.Switch)
		}
	}
	a.reconcile(c, false)
}

func power(c *appdgo.AppContext, entity string) appdgo.Power {
	state, _ := c.GetState(entity)
	return appdgo.PowerState(state)
}

func (a *app) requestedProfile(c *appdgo.AppContext) profile {
	if a.held || power(c, a.config.Enable) != appdgo.PowerOn {
		return ""
	}
	if a.scheduled != "" {
		return a.scheduled
	}
	if a.inputOffRequest == "" && power(c, a.config.Input) == appdgo.PowerOn {
		return a.config.Default
	}
	return ""
}

func (a *app) tuningContext(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	if request.Path != "tuning-context" || request.Method != "GET" {
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
	selected := profile("")
	if !a.awaitingSchedule {
		selected = a.requestedProfile(c)
	}
	return appdgo.JSONResponse(200, map[string]string{"mode": string(a.config.Mode), "profile": string(selected)})
}

func (a *app) demand(c *appdgo.AppContext, p profile, output appdgo.Power) phase {
	if p == "" {
		if a.phase == idle {
			return idle
		}
		return stopping
	}
	state, _ := c.GetState(a.config.SensorInside)
	temperature, err := strconv.ParseFloat(state.Value, 64)
	if !state.Usable || err != nil || temperature <= 0 || math.IsNaN(temperature) || math.IsInf(temperature, 0) {
		if a.phase != monitoring {
			c.Log("HeatApp: indoor heat index unusable entity=%s value=%q; requesting OFF if needed", a.config.SensorInside, state.Value)
		}
		return monitoring
	}
	setpoint := a.config.setpoint(p)
	// Allow for binary rounding at the two exact decimal boundaries.
	const epsilon = 1e-9
	below := setpoint-a.config.HalfBand-temperature > epsilon
	above := temperature-(setpoint+a.config.HalfBand) > epsilon
	start, stop := above, below
	if a.config.Mode == heat {
		start, stop = below, above
	}
	keepOn := (a.phase == demanding && a.mode == a.config.Mode) || (a.phase == idle && output == appdgo.PowerOn)
	if start || (keepOn && !stop) {
		return demanding
	}
	return monitoring
}

func (a *app) reconcile(c *appdgo.AppContext, timerElapsed bool) {
	if a.awaitingSchedule {
		return
	}
	output := power(c, a.config.Switch)
	p := a.requestedProfile(c)
	previous := a.phase
	a.phase = a.demand(c, p, output)
	if previous != a.phase || a.mode != a.config.Mode {
		c.Log("HeatApp: %s -> %s mode=%s profile=%s switch=%s", previous, a.phase, a.config.Mode, p, a.config.Switch)
	}
	a.mode = a.config.Mode
	target := a.phase.target()
	force := false
	if previous.target() != target {
		force = a.attempts > 0
		a.attempts, a.confirmOnTimer = 0, false
	}
	if target != appdgo.PowerUnknown && output != appdgo.PowerUnknown {
		switch {
		case force:
			// Fence an opposite request that may still be in flight.
			a.request(c, target, output == target)
		case output == target:
			if !a.confirmOnTimer || timerElapsed {
				if a.attempts > 0 {
					c.Log("HeatApp: switch=%s target=%s confirmed", a.config.Switch, powerName(target))
				}
				a.attempts, a.confirmOnTimer = 0, false
				if a.phase == stopping {
					a.phase = idle
				}
			}
		case a.attempts == 0 || (timerElapsed && a.attempts < maxAttempts):
			a.request(c, target, false)
		case timerElapsed && a.attempts == maxAttempts:
			_ = c.Inc("heat_command_exhaustion_total", 1)
			c.LogError("HeatApp: switch="+a.config.Switch, fmt.Errorf("%s unconfirmed after %d attempts", powerName(target), maxAttempts))
			a.attempts++
		}
	}
	if a.phase == idle || (a.phase == stopping && (output == appdgo.PowerUnknown || a.attempts > maxAttempts)) {
		if _, err := a.timer.Cancel(c); err != nil {
			c.LogError("HeatApp: cancel reconciliation timer", err)
		}
	} else if !a.timer.Active() {
		a.arm(c)
	}
}

func (a *app) request(c *appdgo.AppContext, target appdgo.Power, confirmOnTimer bool) {
	a.attempts++
	a.confirmOnTimer = confirmOnTimer
	service := "turn_" + powerName(target)
	_, err := c.CallEntityService(a.config.Switch, service, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "completed" {
			c.LogError("HeatApp: switch="+a.config.Switch, fmt.Errorf("%s %s: %s", service, result.Status, result.Error))
		}
	})
	if err != nil {
		c.LogError("HeatApp: switch="+a.config.Switch+" "+service, err)
	} else {
		c.Log("HeatApp: requested %s switch=%s attempt=%d/%d", service, a.config.Switch, a.attempts, maxAttempts)
	}
	a.arm(c)
}

func (a *app) arm(c *appdgo.AppContext) {
	if err := a.timer.Start(c, checkInterval, func(c *appdgo.AppContext) { a.reconcile(c, true) }); err != nil {
		c.LogError("HeatApp: arm reconciliation timer", err)
	}
}

func powerName(target appdgo.Power) string {
	if target == appdgo.PowerOn {
		return "on"
	}
	return "off"
}
