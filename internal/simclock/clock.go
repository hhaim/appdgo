// Package simclock defines the clock controls for in-repository test fixtures.
package simclock

import (
	"appdgo/internal/model"
	"context"
	"time"
)

// Start opts a runtime into manual time at the supplied instant.
type Start struct {
	at time.Time
}

func StartAt(at time.Time) Start { return Start{at: at} }

func (s Start) Time() time.Time { return s.at }

// Controller advances the test runtime clock and provides synchronized reads.
type Controller interface {
	Advance(context.Context, time.Duration, func()) error
	SuspendKeepalive(context.Context) error
	Resources(context.Context) (timers, pending int, err error)
	CachedState(context.Context, string) (model.State, error)
}
