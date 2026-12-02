// Package statefilter qualifies state transitions for AppDGo apps.
package statefilter

import (
	"appdgo"
	"time"
)

type sustainedOn struct {
	timer     appdgo.OneShotTimer
	startedAt time.Time
	minimum   time.Duration
	confirmed func(*appdgo.AppContext, string)
}

// ListenSustainedOn calls confirmed once per usable off-to-on transition
// that stays on for at least minimum. Each listener owns its own timer.
func ListenSustainedOn(c *appdgo.AppContext, entity string, minimum time.Duration, confirmed func(*appdgo.AppContext, string)) error {
	filter := &sustainedOn{minimum: minimum, confirmed: confirmed}
	_, err := c.ListenState(appdgo.StateSpec{Entity: entity}, filter.changed)
	return err
}

func (f *sustainedOn) changed(c *appdgo.AppContext, event appdgo.StateChange) {
	entity := event.EntityID
	if !event.New.Usable || event.New.Value != "on" {
		cancelled, err := f.timer.Cancel(c)
		if err != nil {
			c.LogError("cancel state confirmation for "+entity, err)
		} else if cancelled {
			// A qualifying pulse can end before the runtime dispatches its due timer.
			if event.New.Usable && event.New.Value == "off" && event.New.ReceivedAt.Sub(f.startedAt) >= f.minimum {
				f.confirmed(c, entity)
			} else {
				c.Log("state confirmation cancelled entity=%s state=%s minimum=%s", entity, event.New.Value, f.minimum)
			}
		}
		return
	}
	if !event.Old.Usable || event.Old.Value != "off" {
		return
	}
	f.startedAt = event.New.ReceivedAt
	if err := f.timer.Start(c, f.minimum, func(c *appdgo.AppContext) {
		state, err := c.GetState(entity)
		if err == nil && state.Usable && state.Value == "on" {
			f.confirmed(c, entity)
		}
	}); err != nil {
		c.LogError("start state confirmation for "+entity, err)
	}
}
