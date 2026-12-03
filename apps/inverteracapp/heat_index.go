package inverteracapp

import (
	"appdgo"
	"strconv"
	"time"
)

type heatIndex struct {
	entity      string
	sources     []string
	liveUpdate  time.Time
	needsUpdate bool
}

func (h *heatIndex) listen(c *appdgo.AppContext, evaluate func(*appdgo.AppContext), history *heatHistory) error {
	h.needsUpdate = !h.sourcesUsable(c)
	if _, err := c.ListenState(appdgo.StateSpec{Entity: h.entity, Attribute: "all"}, func(c *appdgo.AppContext, event appdgo.StateChange) {
		_, valid := numericState(event.New)
		h.needsUpdate = !valid || !h.sourcesUsable(c)
		if h.needsUpdate {
			h.liveUpdate = time.Time{}
		} else {
			h.liveUpdate = event.New.ReceivedAt
		}
		history.observe(event.New.ReceivedAt, event.New)
		evaluate(c)
	}); err != nil {
		return err
	}
	for _, source := range h.sources {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: source}, func(c *appdgo.AppContext, event appdgo.StateChange) {
			if _, valid := numericState(event.New); !valid {
				h.needsUpdate = true
				h.liveUpdate = time.Time{}
			}
		}); err != nil {
			return err
		}
	}
	return nil
}

func (h *heatIndex) sourcesUsable(c *appdgo.AppContext) bool {
	for _, source := range h.sources {
		state, _ := c.GetState(source)
		if _, valid := numericState(state); !valid {
			return false
		}
	}
	return true
}

func (h *heatIndex) read(c *appdgo.AppContext, now time.Time, maxAge time.Duration) (float64, bool) {
	if h.needsUpdate || !h.sourcesUsable(c) {
		return 0, false
	}
	state, _ := c.GetState(h.entity)
	value, valid := numericState(state)
	if !valid {
		return 0, false
	}
	// Cache hydration stamps ReceivedAt with the current time, even for restored data.
	// Only a live event or a timestamp supplied by the producer can establish age.
	updated := h.liveUpdate
	if timestamp, exists := state.Attributes["sampled_at"]; exists {
		raw, _ := timestamp.(string)
		var err error
		updated, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return 0, false
		}
	}
	age := now.Sub(updated)
	return value, !updated.IsZero() && age >= 0 && age <= maxAge
}

func numericState(state appdgo.StateSnapshot) (float64, bool) {
	value, err := strconv.ParseFloat(state.Value, 64)
	return value, state.Usable && err == nil && finite(value)
}
