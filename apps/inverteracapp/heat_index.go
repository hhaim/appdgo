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
		history.observe(event.New.ReceivedAt, h.reported(c, event.New))
		evaluate(c)
	}); err != nil {
		return err
	}
	for _, source := range h.sources {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: source}, func(c *appdgo.AppContext, event appdgo.StateChange) {
			if _, valid := numericState(event.New); !valid {
				h.needsUpdate = true
				h.liveUpdate = time.Time{}
				history.observe(event.New.ReceivedAt, nil)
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

func (h *heatIndex) reported(c *appdgo.AppContext, state appdgo.StateSnapshot) *float64 {
	if h.needsUpdate || !h.sourcesUsable(c) || state.Attributes["sampled_at"] == "" {
		return nil
	}
	if value, valid := numericState(state); valid {
		return &value
	}
	return nil
}

func (h *heatIndex) read(c *appdgo.AppContext, now time.Time, maxAge time.Duration) (float64, bool) {
	state, _ := c.GetState(h.entity)
	value := h.reported(c, state)
	if value == nil {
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
	return *value, !updated.IsZero() && age >= 0 && age <= maxAge
}

func numericState(state appdgo.StateSnapshot) (float64, bool) {
	value, err := strconv.ParseFloat(state.Value, 64)
	return value, state.Usable && err == nil && finite(value)
}
