// Package pirtimeroff provides a single-output, motion-extended off timer.
package pirtimeroff

import (
	"appdgo"
	"fmt"
	"strings"
	"time"
)

type phase string

const (
	idle         phase = "idle"
	countdown    phase = "countdown"
	verifyingOff phase = "verifying_off"
	failed       phase = "failed"

	offRetryDelay  = 5 * time.Second
	maxOffAttempts = 4
)

type app struct {
	config       Config
	timer        appdgo.OneShotTimer
	verification *appdgo.OffVerification
	activity     bool
	phase        phase
	lastError    string
}

func (a *app) initialize(c *appdgo.AppContext) error {
	if err := c.AddCount("off_confirmed_total", "PIR timer shutoffs confirmed after an OFF request attempt."); err != nil {
		return err
	}
	if err := c.AddCount("off_verification_failures_total", "PIR timer OFF verification cycles that ended with an error."); err != nil {
		return err
	}
	verification, err := appdgo.NewOffVerification(a.config.Entity, appdgo.EnsureOffOptions{
		RetryDelay: offRetryDelay, MaxAttempts: maxOffAttempts,
		BeforeRetry: a.mayTurnOff, Request: a.requestOff,
	}, a.verificationFinished)
	if err != nil {
		return err
	}
	a.verification = verification
	if _, err := c.ListenPower(a.config.Entity, appdgo.PowerOnEdge, a.outputOn); err != nil {
		return err
	}
	if _, err := c.ListenPower(a.config.Entity, appdgo.PowerOffEdge, a.outputOff); err != nil {
		return err
	}
	for _, entity := range a.config.PIREntities {
		if _, err := c.ListenPower(entity, appdgo.PowerBothEdges, a.motion); err != nil {
			return err
		}
	}
	state, err := c.GetState(a.config.Entity)
	c.Log("PIR timer off: initialized entity=%s state=%s interval=%dmin PIRs=%v", a.config.Entity, state.Value, a.config.DurationMinutes, a.config.PIREntities)
	if err == nil && appdgo.PowerState(state) == appdgo.PowerOn {
		c.Log("PIR timer off: startup output active entity=%s; starting timer", a.config.Entity)
		a.startInterval(c)
	}
	return err
}

func (a *app) outputOn(c *appdgo.AppContext, event appdgo.StateChange) {
	if a.phase == failed || a.phase == verifyingOff {
		return
	}
	c.Log("PIR timer off: triggered entity=%s %s->%s", a.config.Entity, event.Old.Value, event.New.Value)
	a.startInterval(c)
}

func (a *app) outputOff(c *appdgo.AppContext, _ appdgo.StateChange) {
	if a.phase == countdown || a.phase == failed {
		c.Log("PIR timer off: OFF observed entity=%s phase=%s; stopping timer", a.config.Entity, a.phase)
		if _, err := a.timer.Cancel(c); err != nil {
			c.LogError("PIR timer off: cancel", err)
		}
		a.activity, a.phase, a.lastError = false, idle, ""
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
		c.Log("PIR timer off: PIR activity entity=%s PIR=%s %s->%s; restart requested at interval expiry", a.config.Entity, event.EntityID, event.Old.Value, event.New.Value)
	}
}

func (a *app) shouldExtend(c *appdgo.AppContext) bool {
	output, _ := c.GetState(a.config.Entity)
	if appdgo.PowerState(output) != appdgo.PowerOn {
		return false
	}
	if a.activity {
		c.Log("PIR timer off: timer expired entity=%s; restarting timer due to PIR activity", a.config.Entity)
		return true
	}
	if a.pirPermitted(c) {
		for _, entity := range a.config.PIREntities {
			state, err := c.GetState(entity)
			if err == nil && appdgo.PowerState(state) == appdgo.PowerOn {
				c.Log("PIR timer off: timer expired entity=%s PIR=%s state=%s; restarting timer", a.config.Entity, entity, state.Value)
				return true
			}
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
	c.Log("PIR timer off: timer armed entity=%s interval=%dmin deadline=%s", a.config.Entity, a.config.DurationMinutes, info.Deadline.Format(time.RFC3339))
}

func (a *app) intervalElapsed(c *appdgo.AppContext) {
	allowed, err := a.mayTurnOff(c)
	if err != nil {
		a.fail(c, err)
		return
	}
	if !allowed {
		a.activity, a.phase = false, idle
		return
	}
	if a.shouldExtend(c) {
		a.startInterval(c)
		return
	}
	a.activity, a.phase = false, verifyingOff
	if err := a.verification.TurnOff(c); err != nil {
		a.fail(c, err)
	}
}

func (a *app) mayTurnOff(c *appdgo.AppContext) (bool, error) {
	shabbat, err := c.IsSaturday()
	if err != nil {
		return false, fmt.Errorf("cannot check Shabbat: %w", err)
	}
	if shabbat {
		c.Log("PIR timer off: Shabbat; skipping OFF entity=%s and stopping timer", a.config.Entity)
	}
	return !shabbat, nil
}

func (a *app) requestOff(c *appdgo.AppContext, check appdgo.OffCheck) {
	c.Log("PIR timer off: requesting OFF entity=%s attempt=%d retry=%d/%d", a.config.Entity, check.Attempts, check.Attempts-1, maxOffAttempts-1)
	var err error
	if strings.HasPrefix(a.config.Entity, "group.") {
		_, err = c.CallService(appdgo.ServiceCall{
			Domain: "homeassistant", Service: "turn_off", Target: map[string]any{"entity_id": a.config.Entity},
		}, nil)
	} else {
		_, err = c.CallEntityService(a.config.Entity, "turn_off", nil)
	}
	if err != nil {
		c.LogError("PIR timer off: "+a.config.Entity, err)
	}
}

func (a *app) verificationFinished(c *appdgo.AppContext, result appdgo.EnsureOffResult) {
	a.activity, a.phase, a.lastError = false, idle, ""
	if result.Err != nil {
		a.phase, a.lastError = failed, result.Err.Error()
		_ = c.Inc("off_verification_failures_total", 1)
	} else if result.Confirmed && result.Attempts > 0 {
		_ = c.Inc("off_confirmed_total", 1)
	}
}

func (a *app) fail(c *appdgo.AppContext, err error) {
	a.activity, a.phase, a.lastError = false, failed, err.Error()
	c.LogError("PIR timer off "+a.config.Entity, err)
}
