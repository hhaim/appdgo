package appdgo

import (
	"errors"
	"fmt"
	"time"

	"appdgo/internal/model"
)

var ErrOffUnconfirmed = errors.New("OFF not confirmed")

// OffCheck describes the observed state and the number of request opportunities
// used so far. In Request, Attempts includes the opportunity being offered.
type OffCheck struct {
	State     StateSnapshot
	ReadError error
	Attempts  int
}

type EnsureOffOptions struct {
	RetryDelay  time.Duration
	MaxAttempts int // Includes the initial request opportunity.
	// ConfirmOnRecovery also accepts a change from an unknown state to usable OFF.
	ConfirmOnRecovery bool
	// ForceInitialRequest makes TurnOff request OFF even when the cache shows OFF.
	ForceInitialRequest bool
	// BeforeRetry runs before each timed check, including the last one. Returning
	// false ends verification without a command. The caller guards initial entry.
	BeforeRetry func(*AppContext) (bool, error)
	// Request chooses whether to submit an OFF command for this observation.
	// A skipped or rejected request still consumes the opportunity.
	Request func(*AppContext, OffCheck)
}

type EnsureOffResult struct {
	OffCheck
	Confirmed bool
	Err       error // Nil when confirmed or stopped by BeforeRetry.
}

// OffVerification owns the listener and timer for an app's reusable OFF cycle.
// Use it from that app's callbacks and keep one instance per output.
type OffVerification struct {
	entity   string
	options  EnsureOffOptions
	done     func(*AppContext, EnsureOffResult)
	listener ListenerHandle
	timer    OneShotTimer
	attempts int
}

// NewOffVerification configures a verifier without registering a listener or timer.
func NewOffVerification(entity string, options EnsureOffOptions, done func(*AppContext, EnsureOffResult)) (*OffVerification, error) {
	if !model.ValidEntity(entity) {
		return nil, errors.New("OFF verification requires a valid entity")
	}
	if options.MaxAttempts < 1 || options.RetryDelay <= 0 || options.Request == nil || done == nil {
		return nil, errors.New("OFF verification requires attempts, a positive delay, a request and a completion callback")
	}
	return &OffVerification{entity: entity, options: options, done: done}, nil
}

// EnsureOff configures and starts a one-off verification. A nil handle means
// no verification remains. Use NewOffVerification for repeated shutdowns.
func (c *AppContext) EnsureOff(entity string, options EnsureOffOptions, done func(*AppContext, EnsureOffResult)) (*OffVerification, error) {
	v, err := NewOffVerification(entity, options, done)
	if err != nil {
		return nil, err
	}
	if err := v.TurnOff(c); err != nil || !v.Active() {
		return nil, err
	}
	return v, nil
}

// TurnOff starts an OFF cycle in G1. An active cycle keeps its listener, timer,
// and retry budget. The callback may run before TurnOff returns. Setup errors
// return directly without invoking the callback.
func (v *OffVerification) TurnOff(c *AppContext) error {
	return v.start(c, v.options.ForceInitialRequest)
}

// ForceTurnOff requests OFF even if the cache currently shows OFF. Use it when
// an earlier ON may still be in flight. Later checks use normal confirmation.
func (v *OffVerification) ForceTurnOff(c *AppContext) error {
	return v.start(c, true)
}

func (v *OffVerification) start(c *AppContext, force bool) error {
	if err := c.check(); err != nil {
		return err
	}
	if v.Active() {
		return nil
	}
	check := v.read(c)
	check.Attempts = 0
	if !force && PowerState(check.State) == PowerOff {
		v.finish(c, EnsureOffResult{OffCheck: check, Confirmed: true})
		return nil
	}
	v.attempts = 0
	var err error
	if v.options.ConfirmOnRecovery {
		v.listener, err = c.ListenState(StateSpec{Entity: v.entity, New: "off"}, v.observed)
	} else {
		v.listener, err = c.ListenPower(v.entity, PowerOffEdge, v.observed)
	}
	if err != nil {
		return err
	}
	v.request(c, check)
	return nil
}

func (v *OffVerification) Active() bool { return v.listener != "" }

// Attempts reports the current or last request cycle's count. An immediate
// confirmation of already-observed OFF leaves the previous count intact.
func (v *OffVerification) Attempts() int { return v.attempts }

func (v *OffVerification) Info(c *AppContext) (TimerInfo, error) { return v.timer.Info(c) }

// Cancel removes the observation and timer without invoking completion.
func (v *OffVerification) Cancel(c *AppContext) error {
	if !v.Active() {
		return nil
	}
	if _, err := c.CancelListener(v.listener); err != nil {
		return err
	}
	v.listener = ""
	_, err := v.timer.Cancel(c)
	return err
}

func (v *OffVerification) read(c *AppContext) OffCheck {
	state, err := c.GetState(v.entity)
	return OffCheck{State: state, ReadError: err, Attempts: v.attempts}
}

func (v *OffVerification) observed(c *AppContext, event StateChange) {
	if PowerState(event.New) == PowerOff {
		v.finish(c, EnsureOffResult{OffCheck: OffCheck{State: event.New, Attempts: v.attempts}, Confirmed: true})
	}
}

func (v *OffVerification) verify(c *AppContext) {
	if v.options.BeforeRetry != nil {
		listener := v.listener
		allowed, err := v.options.BeforeRetry(c)
		if v.listener != listener {
			return
		}
		if !allowed || err != nil {
			v.finish(c, EnsureOffResult{OffCheck: OffCheck{Attempts: v.attempts}, Err: err})
			return
		}
	}
	check := v.read(c)
	switch {
	case PowerState(check.State) == PowerOff:
		v.finish(c, EnsureOffResult{OffCheck: check, Confirmed: true})
	case v.attempts == v.options.MaxAttempts:
		budget := fmt.Sprintf("%d attempts (%d retries)", check.Attempts, check.Attempts-1)
		switch check.Attempts {
		case 1:
			budget = "1 attempt (0 retries)"
		case 2:
			budget = "2 attempts (1 retry)"
		}
		err := fmt.Errorf("%w after %s; last state=%q usable=%t",
			ErrOffUnconfirmed, budget, check.State.Value, check.ReadError == nil && check.State.Usable)
		v.finish(c, EnsureOffResult{OffCheck: check, Err: err})
	default:
		v.request(c, check)
	}
}

func (v *OffVerification) request(c *AppContext, check OffCheck) {
	v.attempts++
	check.Attempts = v.attempts
	listener := v.listener
	v.options.Request(c, check)
	if v.listener != listener {
		return
	}
	if err := v.timer.Start(c, v.options.RetryDelay, v.verify); err != nil {
		v.finish(c, EnsureOffResult{OffCheck: check, Err: fmt.Errorf("arm OFF verification: %w", err)})
	}
}

func (v *OffVerification) finish(c *AppContext, result EnsureOffResult) {
	_ = v.Cancel(c)
	switch {
	case result.Confirmed:
		c.Log("OFF confirmed entity=%s attempts=%d", v.entity, result.Attempts)
	case result.Err != nil:
		c.LogError("OFF verification entity="+v.entity, result.Err)
	}
	v.done(c, result)
}
