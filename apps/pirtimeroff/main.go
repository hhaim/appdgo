// Package pirtimeroff provides a motion-extended off timer with ordered outputs.
package pirtimeroff

import (
	"appdgo"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

type phase string

const (
	idle         phase = "idle"
	countdown    phase = "countdown"
	verifyingOff phase = "verifying_off"
	paused       phase = "paused"
	failed       phase = "failed"

	offRetryDelay  = 5 * time.Second
	maxOffAttempts = 4
	appOffCounter  = "timer_off_attributed_total"
)

type app struct {
	config        Config
	timer         appdgo.OneShotTimer
	outputs       []output
	shutdownIndex int
	offCycle      *offAttribution
	activity      bool
	phase         phase
	lastError     string
}

type output struct {
	entity       string
	verification *appdgo.OffVerification
}

// A service reply and its state observation can arrive in either order. Keep
// their contexts within this verification cycle, even if a reply arrives late.
type offAttribution struct {
	observed string
	commands [maxOffAttempts]string
}

func (a *offAttribution) countMatch(c *appdgo.AppContext) {
	if a.observed != "" && slices.Contains(a.commands[:], a.observed) {
		_ = c.Inc(appOffCounter, 1)
		a.observed = ""
	}
}

func (a *app) initialize(c *appdgo.AppContext) error {
	if err := c.AddCount(appOffCounter, "PIR timer OFF transitions attributed to the app's command by Home Assistant context."); err != nil {
		return err
	}
	if err := c.AddCount("off_confirmed_total", "PIR timer output shutoffs confirmed after an OFF request attempt."); err != nil {
		return err
	}
	if err := c.AddCount("off_verification_failures_total", "PIR timer outputs whose OFF verification ended with an error."); err != nil {
		return err
	}
	for i := range a.outputs {
		target := &a.outputs[i]
		verification, err := appdgo.NewOffVerification(target.entity, appdgo.EnsureOffOptions{
			RetryDelay:  offRetryDelay,
			MaxAttempts: maxOffAttempts,
			BeforeRetry: func(c *appdgo.AppContext) (bool, error) { return a.mayTurnOff(c), nil },
			Request:     func(c *appdgo.AppContext, check appdgo.OffCheck) { a.requestOff(c, target.entity, check) },
		}, a.verificationFinished)
		if err != nil {
			return err
		}
		target.verification = verification
		if _, err := c.ListenState(appdgo.StateSpec{Entity: target.entity}, a.outputChanged); err != nil {
			return err
		}
		state, err := c.GetState(target.entity)
		if err != nil {
			return err
		}
		c.Log("PIR timer off: initialized entity=%s state=%s interval=%dmin PIRs=%v", target.entity, state.Value, a.config.DurationMinutes, a.config.PIREntities)
	}
	if _, err := c.ListenState(appdgo.StateSpec{Entity: appdgo.HebcalEntity}, a.calendarChanged); err != nil {
		return err
	}
	if a.config.PIRSchedule != nil {
		schedule := *a.config.PIRSchedule
		schedule.DisableStartup = true // Startup is reconciled below with the actual output state.
		if _, err := c.RegisterSchedule(schedule, a.scheduleChanged); err != nil {
			return fmt.Errorf("register PIR timer schedule: %w", err)
		}
	}
	for _, entity := range a.config.PIREntities {
		if _, err := c.ListenPower(entity, appdgo.PowerBothEdges, a.motion); err != nil {
			return err
		}
	}
	if power := a.outputPower(c, ""); power == appdgo.PowerOn {
		a.reconcile(c, power, "startup")
	}
	return nil
}

func (a *app) outputChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	if a.phase == paused {
		a.reconcile(c, a.outputPower(c, ""), "output state changed")
		return
	}
	old, next := appdgo.PowerState(event.Old), appdgo.PowerState(event.New)
	switch {
	case old == appdgo.PowerOff && next == appdgo.PowerOn && a.phase != failed && a.phase != verifyingOff &&
		(a.phase == idle || a.outputPower(c, event.EntityID) != appdgo.PowerOn):
		c.Log("PIR timer off: triggered entity=%s %s->%s", event.EntityID, event.Old.Value, event.New.Value)
		if a.mayTurnOff(c) {
			a.startInterval(c)
		}
	case old == appdgo.PowerOn && next == appdgo.PowerOff && (a.phase == countdown || a.phase == failed) &&
		a.outputPower(c, event.EntityID) == appdgo.PowerOff:
		c.Log("PIR timer off: OFF observed entity=%s phase=%s; stopping timer", event.EntityID, a.phase)
		if _, err := a.timer.Cancel(c); err != nil {
			c.LogError("PIR timer off: cancel", err)
		}
		a.activity, a.phase, a.lastError = false, idle, ""
	}
}

// outputPower reports ON if any output is active and OFF only when all are
// observed OFF. Skip the changed output when checking an individual edge.
func (a *app) outputPower(c *appdgo.AppContext, skip string) appdgo.Power {
	power := appdgo.PowerOff
	for _, target := range a.outputs {
		if target.entity == skip {
			continue
		}
		state, _ := c.GetState(target.entity)
		switch appdgo.PowerState(state) {
		case appdgo.PowerOn:
			return appdgo.PowerOn
		case appdgo.PowerUnknown:
			power = appdgo.PowerUnknown
		}
	}
	return power
}

func (a *app) calendarChanged(c *appdgo.AppContext, _ appdgo.StateChange) {
	if a.phase != idle {
		a.reconcile(c, a.outputPower(c, ""), "Hebcal changed")
	}
}

func (a *app) scheduleChanged(c *appdgo.AppContext, _ appdgo.ScheduleEvent) {
	a.reconcile(c, a.outputPower(c, ""), "timer window changed")
}

func (a *app) reconcile(c *appdgo.AppContext, power appdgo.Power, trigger string) {
	if a.phase == failed {
		return
	}
	if a.phase == paused && power == appdgo.PowerOff {
		a.phase = idle
		c.Log("PIR timer off: all outputs OFF while paused; clearing pause entities=%v", a.config.outputEntities())
		return
	}
	if reason := a.blockReason(c); reason != "" {
		if a.phase != idle || power == appdgo.PowerOn {
			a.pause(c, reason)
		}
		return
	}
	if a.phase == countdown || a.phase == verifyingOff {
		return
	}
	switch power {
	case appdgo.PowerOn:
		c.Log("PIR timer off: %s with active output; starting fresh timer entities=%v", trigger, a.config.outputEntities())
		a.startInterval(c)
	case appdgo.PowerUnknown:
		a.pause(c, "output state unavailable")
	}
}

func (a *app) pirPermitted(c *appdgo.AppContext) bool {
	if a.config.PIRSchedule == nil {
		return true
	}
	now, err := c.Now()
	_, matches := a.config.PIRSchedule.Match(now)
	return err == nil && matches
}

func (a *app) motion(c *appdgo.AppContext, event appdgo.StateChange) {
	if a.phase == countdown && a.pirPermitted(c) {
		a.activity = true
		c.Log("PIR timer off: PIR activity PIR=%s %s->%s; restart requested at interval expiry entities=%v", event.EntityID, event.Old.Value, event.New.Value, a.config.outputEntities())
	}
}

func (a *app) shouldExtend(c *appdgo.AppContext) bool {
	if a.outputPower(c, "") != appdgo.PowerOn {
		return false
	}
	if a.activity {
		c.Log("PIR timer off: timer expired; restarting timer due to PIR activity entities=%v", a.config.outputEntities())
		return true
	}
	for _, entity := range a.config.PIREntities {
		state, err := c.GetState(entity)
		if err == nil && appdgo.PowerState(state) == appdgo.PowerOn {
			c.Log("PIR timer off: timer expired PIR=%s state=%s; restarting timer entities=%v", entity, state.Value, a.config.outputEntities())
			return true
		}
	}
	return false
}

func (a *app) startInterval(c *appdgo.AppContext) {
	a.activity, a.phase = false, countdown
	if err := a.timer.Start(c, time.Duration(a.config.DurationMinutes)*time.Minute, a.intervalElapsed); err != nil {
		a.fail(c, err)
		return
	}
	info, _ := a.timer.Info(c)
	c.Log("PIR timer off: timer armed entities=%v interval=%dmin deadline=%s", a.config.outputEntities(), a.config.DurationMinutes, info.Deadline.Format(time.RFC3339))
}

func (a *app) intervalElapsed(c *appdgo.AppContext) {
	if !a.mayTurnOff(c) {
		return
	}
	if a.shouldExtend(c) {
		a.startInterval(c)
		return
	}
	a.activity, a.phase = false, verifyingOff
	a.shutdownIndex = 0
	a.verifyOutput(c)
}

func (a *app) verifyOutput(c *appdgo.AppContext) {
	a.offCycle = &offAttribution{}
	if err := a.outputs[a.shutdownIndex].verification.TurnOff(c); err != nil {
		a.offCycle = nil
		a.fail(c, err)
	}
}

func (a *app) blockReason(c *appdgo.AppContext) string {
	shabbat, err := c.IsSaturday()
	if err != nil {
		return "Hebcal state unavailable"
	}
	if shabbat {
		return "Shabbat"
	}
	if !a.pirPermitted(c) {
		return "timer window closed"
	}
	return ""
}

func (a *app) mayTurnOff(c *appdgo.AppContext) bool {
	if reason := a.blockReason(c); reason != "" {
		a.pause(c, reason)
		return false
	}
	return true
}

func (a *app) pause(c *appdgo.AppContext, reason string) {
	if a.phase == paused {
		return
	}
	if _, err := a.timer.Cancel(c); err != nil {
		a.fail(c, err)
		return
	}
	if err := a.outputs[a.shutdownIndex].verification.Cancel(c); err != nil {
		a.fail(c, err)
		return
	}
	c.Log("PIR timer off: pausing entities=%v phase=%s reason=%s", a.config.outputEntities(), a.phase, reason)
	a.offCycle = nil
	a.activity, a.phase, a.lastError = false, paused, ""
}

func (a *app) requestOff(c *appdgo.AppContext, entity string, check appdgo.OffCheck) {
	c.Log("PIR timer off: requesting OFF entity=%s attempt=%d retry=%d/%d", entity, check.Attempts, check.Attempts-1, maxOffAttempts-1)
	cycle := a.offCycle
	attempt := check.Attempts - 1
	done := func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "acknowledged" {
			return
		}
		var reply struct {
			Context struct {
				ID string `json:"id"`
			} `json:"context"`
		}
		if json.Unmarshal(result.Result, &reply) == nil && reply.Context.ID != "" {
			cycle.commands[attempt] = reply.Context.ID
			cycle.countMatch(c)
		}
	}
	var err error
	if strings.HasPrefix(entity, "group.") {
		_, err = c.CallService(appdgo.ServiceCall{
			Domain: "homeassistant", Service: "turn_off", Target: map[string]any{"entity_id": entity},
		}, done)
	} else {
		_, err = c.CallEntityService(entity, "turn_off", done)
	}
	if err != nil {
		c.LogError("PIR timer off: "+entity, err)
	}
}

func (a *app) verificationFinished(c *appdgo.AppContext, result appdgo.EnsureOffResult) {
	cycle := a.offCycle
	a.offCycle = nil
	if result.Err != nil {
		message := result.Err.Error()
		if len(a.outputs) > 1 {
			message = a.outputs[a.shutdownIndex].entity + ": " + message
		}
		if a.lastError != "" {
			a.lastError += "\n"
		}
		a.lastError += message
		_ = c.Inc("off_verification_failures_total", 1)
	} else if result.Confirmed && result.Attempts > 0 {
		_ = c.Inc("off_confirmed_total", 1)
		cycle.observed = result.State.HAContextID
		cycle.countMatch(c)
	}
	if a.shutdownIndex+1 < len(a.outputs) {
		if a.mayTurnOff(c) {
			a.shutdownIndex++
			a.verifyOutput(c)
		}
		return
	}
	power := appdgo.PowerOff
	if len(a.outputs) > 1 {
		power = a.outputPower(c, "")
		if power == appdgo.PowerOff {
			// An output that ran out of retries may have switched off while waiting for a later one.
			a.lastError = ""
		}
	}
	a.phase = idle
	if a.lastError != "" {
		a.phase = failed
	} else if power != appdgo.PowerOff {
		// An earlier output may have been turned back on during verification.
		a.reconcile(c, power, "shutdown completed")
	}
}

func (a *app) fail(c *appdgo.AppContext, err error) {
	a.activity, a.phase, a.lastError = false, failed, err.Error()
	c.LogError(fmt.Sprintf("PIR timer off entities=%v", a.config.outputEntities()), err)
}
