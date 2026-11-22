package appdgo

import (
	"errors"
	"time"
)

// OneShotTimer owns one relative timer. Its zero value is ready to use. Use it
// in the app's callbacks and keep it at a stable address while armed.
type OneShotTimer struct {
	handle TimerHandle
}

func (t *OneShotTimer) Active() bool { return t.handle != "" }

// Start cancels a previous deadline and installs a new one. Expiry clears the
// handle before invoking callback, so the callback can immediately rearm it.
func (t *OneShotTimer) Start(c *AppContext, delay time.Duration, callback func(*AppContext)) error {
	if callback == nil {
		return errors.New("timer callback required")
	}
	if _, err := t.Cancel(c); err != nil {
		return err
	}
	h, err := c.RunIn(delay, func(c *AppContext, event TimerEvent) {
		if event.Handle == t.handle {
			t.handle = ""
			callback(c)
		}
	})
	if err == nil {
		t.handle = h
	}
	return err
}

// Reset moves an armed timer's deadline while keeping its callback.
func (t *OneShotTimer) Reset(c *AppContext, delay time.Duration) error {
	return c.ResetTimer(t.handle, delay)
}

func (t *OneShotTimer) Cancel(c *AppContext) (bool, error) {
	if !t.Active() {
		return false, nil
	}
	removed, err := c.CancelTimer(t.handle)
	if err == nil {
		t.handle = ""
	}
	return removed, err
}

func (t *OneShotTimer) Info(c *AppContext) (TimerInfo, error) {
	return c.InfoTimer(t.handle)
}
