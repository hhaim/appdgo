package appdgo

import (
	"appdgo/internal/simclock"
	"context"
	"errors"
	"time"
)

type manualClock struct {
	r              *Runtime
	start, current time.Time
	ticks          uint64
}

// NewWithSimulationClock creates a runtime with a manually advanced clock for
// in-repository simulation fixtures. Socket I/O and watchdogs retain real time.
func NewWithSimulationClock(path string, options simclock.Start) (*Runtime, simclock.Controller, error) {
	r, err := New(path)
	if err != nil {
		return nil, nil, err
	}
	start := options.Time()
	clock := &manualClock{r: r, start: start, current: start}
	r.now = func() time.Time { return clock.current }
	r.ticks = make(chan struct{}) // Manual advancement; no real ticker worker.
	return r, clock, nil
}

// SuspendKeepalive is only for long calendar simulations with a healthy local
// peer. Fault scenarios leave heartbeat timers enabled. It does not cancel
// command timeouts or change the WebSocket worker/protocol.
func (c *manualClock) SuspendKeepalive(ctx context.Context) error {
	_, err := c.r.call(ctx, func() (any, error) {
		c.r.cancelTimer(c.r.heartbeatTimer)
		return nil, nil
	})
	return err
}

// Advance visits every intermediate deadline, including timers created by
// callbacks. afterStep runs outside G1 so a fixture can wait for real socket
// acknowledgements before advancing virtual time again. Use nil to deliberately
// simulate missing acknowledgements. Backward civil time is exercised through
// real IANA DST transitions, never by moving elapsed time backwards.
func (c *manualClock) Advance(ctx context.Context, duration time.Duration, afterStep func()) error {
	if duration < 0 {
		return errors.New("cannot advance elapsed time backwards")
	}
	v, err := c.r.call(ctx, func() (any, error) { return c.current.Add(duration), nil })
	if err != nil {
		return err
	}
	target := v.(time.Time)
	for {
		v, err := c.r.call(ctx, func() (any, error) {
			if !c.current.Before(target) {
				return false, nil
			}
			next := target
			if due := c.r.historyDue; due.After(c.current) && due.Before(next) {
				next = due
			}
			for _, timer := range c.r.allTestTimers() {
				if timer.info.Waiting {
					continue
				}
				deadline := timer.info.Deadline
				// The wheel dispatches on its 100ms grid, including zero-delay
				// work and a due timer awaiting its wheel bucket's next tick.
				if !deadline.After(c.current) {
					deadline = c.start.Add(time.Duration(c.ticks+1) * timerTick)
				}
				if deadline.Before(next) {
					next = deadline
				}
			}
			if len(c.r.due) > 0 || len(c.r.supervisor.due) > 0 || len(c.r.deferred) > 0 {
				tick := c.start.Add(time.Duration(c.ticks+1) * timerTick)
				if tick.Before(next) {
					next = tick
				}
			}
			c.current = next
			ticks := uint64(next.Sub(c.start) / timerTick)
			step := ticks - c.ticks
			c.r.supervisor.wheel.Advance(step)
			c.r.dispatchSupervisorDue(64)
			c.r.wheel.Advance(step)
			c.ticks = ticks
			c.r.queueCalendarDue(next)
			c.r.dispatchDue(64)
			c.r.dispatchDeferred(64)
			c.r.initializeApps()
			c.r.reportRecovery()
			c.r.checkpointDashboardHistory(next)
			return true, nil
		})
		if err != nil {
			return err
		}
		if !v.(bool) {
			return nil
		}
		if afterStep != nil {
			afterStep()
		}
	}
}

// Resources includes app/system timers and all pending requests, unlike the UI
// snapshot which intentionally lists only UI timers and recent operations.
func (c *manualClock) Resources(ctx context.Context) (timers, pending int, err error) {
	v, err := c.r.call(ctx, func() (any, error) {
		return [2]int{len(c.r.timers) + len(c.r.supervisor.timers), len(c.r.pending)}, nil
	})
	if err != nil {
		return 0, 0, err
	}
	counts := v.([2]int)
	return counts[0], counts[1], nil
}

// CachedState includes app read dependencies that are absent from the UI watch list.
func (c *manualClock) CachedState(ctx context.Context, entity string) (StateSnapshot, error) {
	v, err := c.r.call(ctx, func() (any, error) {
		return c.r.cache[entity].Copy(), nil
	})
	if err != nil {
		return StateSnapshot{}, err
	}
	return v.(StateSnapshot), nil
}

func (r *Runtime) allTestTimers() []*timerRecord {
	timers := make([]*timerRecord, 0, len(r.timers)+len(r.supervisor.timers))
	for _, t := range r.timers {
		timers = append(timers, t)
	}
	for _, t := range r.supervisor.timers {
		timers = append(timers, t)
	}
	return timers
}
