package appdgo

import (
	"context"
	"errors"
	"math"
	"time"
)

// SetSimulationTimerFactor scales subsequent app-relative timer starts/resets.
// A factor of 10 makes ten minutes one minute. It does not change saved values,
// existing deadlines, wall-clock schedules, UI timers or transport timeouts.
// Simulation hosts opt in explicitly; the normal factor is 1.
func (r *Runtime) SetSimulationTimerFactor(ctx context.Context, factor float64) error {
	if math.IsNaN(factor) || math.IsInf(factor, 0) || factor <= 0 {
		return errors.New("simulation timer factor must be a finite positive number")
	}
	_, err := r.call(ctx, func() (any, error) {
		r.timerFactor = factor
		return nil, nil
	})
	return err
}

func (r *Runtime) appTimerDelay(delay time.Duration) (time.Duration, error) {
	if delay < 0 || delay > maxTimerDelay {
		return 0, errors.New("relative timer delay out of range")
	}
	if r.timerFactor == 1 {
		return delay, nil
	}
	scaled := float64(delay) / r.timerFactor
	if scaled > float64(maxTimerDelay) {
		return 0, errors.New("scaled timer delay out of range")
	}
	return time.Duration(scaled), nil
}
