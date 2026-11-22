// Package simpletimeroffv2 turns off a single switch after an ON countdown.
package simpletimeroffv2

import (
	"appdgo"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	verificationDelay = 5 * time.Second
	maxOffChecks      = 4 // Initial request opportunity and up to three retries.
)

type phase uint8

const (
	idle phase = iota
	countdown
	verifyingOff
	failed
)

type app struct {
	config       config
	phase        phase
	timer        appdgo.OneShotTimer
	verification *appdgo.OffVerification
}

func (a *app) initialize(c *appdgo.AppContext) error {
	verification, err := appdgo.NewOffVerification(a.config.Switch, appdgo.EnsureOffOptions{
		RetryDelay: verificationDelay, MaxAttempts: maxOffChecks,
		ConfirmOnRecovery: true, Request: a.requestOff,
	}, a.verificationFinished)
	if err != nil {
		return err
	}
	a.verification = verification
	for name, help := range map[string]string{
		"countdowns_started_total":   "Countdowns armed for an observed ON switch.",
		"countdowns_cancelled_total": "Countdowns cancelled after Home Assistant reported OFF.",
		"off_requests_total":         "OFF requests submitted to the runtime, including retries.",
		"off_confirmed_total":        "Expired countdowns resolved by an observed OFF state.",
		"off_failures_total":         "Shutdown cycles that ended without confirmation of OFF.",
	} {
		if err := c.AddCount(name, help); err != nil {
			return err
		}
	}
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.Switch}, a.switchChanged); err != nil {
		return err
	}
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.InputTime}, a.durationChanged); err != nil {
		return err
	}
	state, err := c.GetState(a.config.Switch)
	if err != nil {
		return err
	}
	c.Log("Simple timer off v2: startup switch=%s state=%q usable=%t policy=fresh_countdown_if_on", a.config.Switch, state.Value, state.Usable)
	if appdgo.PowerState(state) == appdgo.PowerOn {
		a.startCountdown(c, "startup")
	}
	return nil
}

func (a *app) switchChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	switch appdgo.PowerState(event.New) {
	case appdgo.PowerOn:
		if a.phase == idle {
			a.startCountdown(c, "observed ON")
		}
	case appdgo.PowerOff:
		if a.phase != verifyingOff {
			a.observedOff(c)
		}
	}
}

func (a *app) durationChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	if a.phase != idle || !event.New.Usable {
		return
	}
	state, err := c.GetState(a.config.Switch)
	if err == nil && appdgo.PowerState(state) == appdgo.PowerOn {
		a.startCountdown(c, "duration helper changed while ON")
	}
}

func (a *app) startCountdown(c *appdgo.AppContext, reason string) {
	state, err := c.GetState(a.config.InputTime)
	if err != nil {
		c.LogError("Simple timer off v2: read duration helper "+a.config.InputTime, err)
		return
	}
	minutes, err := strconv.ParseFloat(strings.TrimSpace(state.Value), 64)
	minutes = math.Trunc(minutes)
	const maxMinutes = float64(math.MaxInt64 / int64(time.Minute))
	if !state.Usable || err != nil || math.IsNaN(minutes) || minutes < 1 || minutes > maxMinutes {
		c.LogError("Simple timer off v2: countdown waiting for a valid duration",
			fmt.Errorf("switch=%s helper=%s value=%q usable=%t, expected a usable duration of at least one whole minute", a.config.Switch, a.config.InputTime, state.Value, state.Usable))
		return
	}
	if err := a.timer.Start(c, time.Duration(minutes)*time.Minute, a.countdownElapsed); err != nil {
		c.LogError("Simple timer off v2: arm countdown for "+a.config.Switch, err)
		return
	}
	a.phase = countdown
	_ = c.Inc("countdowns_started_total", 1)
	c.Log("Simple timer off v2: countdown started switch=%s minutes=%.0f reason=%s", a.config.Switch, minutes, reason)
}

func (a *app) countdownElapsed(c *appdgo.AppContext) {
	c.Log("Simple timer off v2: countdown expired switch=%s", a.config.Switch)
	a.phase = verifyingOff
	if err := a.verification.TurnOff(c); err != nil {
		c.LogError("Simple timer off v2: start OFF verification for "+a.config.Switch, err)
		a.verificationFinished(c, appdgo.EnsureOffResult{Err: err})
	}
}

func (a *app) requestOff(c *appdgo.AppContext, check appdgo.OffCheck) {
	if check.ReadError == nil && appdgo.PowerState(check.State) == appdgo.PowerOn {
		if _, err := c.TurnOff(a.config.Switch, nil); err != nil {
			c.LogError("Simple timer off v2: submit OFF for "+a.config.Switch, fmt.Errorf("attempt %d/%d: %w", check.Attempts, maxOffChecks, err))
		} else {
			_ = c.Inc("off_requests_total", 1)
			c.Log("Simple timer off v2: OFF requested switch=%s attempt=%d/%d", a.config.Switch, check.Attempts, maxOffChecks)
		}
	} else {
		c.Log("Simple timer off v2: waiting for switch state switch=%s state=%q usable=%t check=%d/%d read_error=%v", a.config.Switch, check.State.Value, check.State.Usable, check.Attempts, maxOffChecks, check.ReadError)
	}
}

func (a *app) verificationFinished(c *appdgo.AppContext, result appdgo.EnsureOffResult) {
	if result.Err != nil {
		a.phase = failed
		_ = c.Inc("off_failures_total", 1)
		return
	}
	a.phase = idle
	if result.Confirmed {
		_ = c.Inc("off_confirmed_total", 1)
	}
}

func (a *app) observedOff(c *appdgo.AppContext) {
	if _, err := a.timer.Cancel(c); err != nil {
		c.LogError("Simple timer off v2: cancel timer for "+a.config.Switch, err)
	}
	switch a.phase {
	case countdown:
		_ = c.Inc("countdowns_cancelled_total", 1)
		c.Log("Simple timer off v2: countdown cancelled after observed OFF switch=%s", a.config.Switch)
	case failed:
		c.Log("Simple timer off v2: observed OFF after shutdown failure switch=%s, ready for next ON", a.config.Switch)
	}
	a.phase = idle
}
