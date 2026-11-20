// Package pirtimeroff provides a single-output, motion-extended off timer.
package pirtimeroff

import (
	"appdgo"
	"fmt"
	"strings"
	"time"
)

type app struct {
	config            Config
	timer             appdgo.TimerHandle
	activity          bool
	phase, lastError  string
	retries, attempts int
}

func (a *app) initialize(c *appdgo.AppContext) error {
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.Entity}, a.outputChanged); err != nil {
		return err
	}
	for _, entity := range a.config.PIREntities {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: entity, Old: "off", New: "on"}, a.motion); err != nil {
			return err
		}
	}
	state, err := c.GetState(a.config.Entity)
	if err == nil && a.isActive(state) {
		a.startInterval(c)
	}
	return err
}

func (a *app) isActive(state appdgo.StateSnapshot) bool {
	if !state.Usable {
		return false
	}
	if !strings.HasPrefix(a.config.Entity, "climate.") {
		return state.Value == "on"
	}
	switch state.Value {
	case "heat", "cool", "heat_cool", "auto", "dry", "fan_only":
		return true
	}
	return false
}

func (a *app) outputChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	if !event.Old.Usable || !event.New.Usable {
		return
	}
	if a.isActive(event.Old) && event.New.Value == "off" {
		a.stop(c)
		a.phase, a.lastError = "idle", ""
	} else if event.Old.Value == "off" && a.isActive(event.New) && a.phase != "failed" && a.phase != "verifying_off" {
		a.startInterval(c)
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
	if event.Old.Usable && event.New.Usable && a.phase == "countdown" && a.pirPermitted(c) {
		a.activity = true
	}
}

func (a *app) startInterval(c *appdgo.AppContext) {
	a.stop(c)
	a.phase = "countdown"
	a.arm(c, time.Duration(a.config.DurationMinutes)*time.Minute)
}

// One callback handles interval expiry and all OFF retries. Shabbat is checked
// only here: skip OFF and do not rearm a timer while it is active.
func (a *app) turnOff(c *appdgo.AppContext, event appdgo.TimerEvent) {
	if event.Handle != a.timer {
		return
	}
	a.timer = ""
	shabbat, err := c.IsSaturday()
	if err != nil {
		a.fail(c, "cannot check Shabbat: "+err.Error())
		return
	}
	if shabbat {
		a.activity, a.phase = false, "idle"
		return
	}
	state, err := c.GetState(a.config.Entity)
	if err == nil && state.Usable && state.Value == "off" {
		a.activity, a.phase, a.lastError = false, "idle", ""
		return
	}
	if a.phase == "countdown" {
		if a.activity && err == nil && a.isActive(state) {
			a.startInterval(c)
			return
		}
		a.retries, a.attempts = 0, 0
	} else {
		if a.retries == 3 {
			a.fail(c, fmt.Sprintf("OFF not confirmed after %d attempts (3 retries); last state=%q usable=%t", a.attempts, state.Value, err == nil && state.Usable))
			return
		}
		a.retries++
	}
	a.activity, a.phase = false, "verifying_off"
	a.attempts++
	if _, err := c.CallService(appdgo.ServiceCall{
		Domain: strings.SplitN(a.config.Entity, ".", 2)[0], Service: "turn_off",
		Target: map[string]any{"entity_id": a.config.Entity},
	}, nil); err != nil {
		c.LogError("PIR timer off: "+a.config.Entity, err)
	}
	a.arm(c, 5*time.Second)
}

func (a *app) arm(c *appdgo.AppContext, delay time.Duration) {
	var err error
	a.timer, err = c.RunIn(delay, a.turnOff)
	if err != nil {
		a.fail(c, err.Error())
	}
}

func (a *app) stop(c *appdgo.AppContext) {
	if a.timer != "" {
		if _, err := c.CancelTimer(a.timer); err != nil {
			c.LogError("PIR timer off: cancel", err)
		}
	}
	a.timer, a.activity = "", false
}

func (a *app) fail(c *appdgo.AppContext, message string) {
	a.stop(c)
	a.phase, a.lastError = "failed", message
	c.LogError("PIR timer off "+a.config.Entity, fmt.Errorf("%s", message))
}
