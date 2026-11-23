// Package shutterautooff opens a shutter group during scheduled windows and
// closes it only when this app opened it.
package shutterautooff

import "appdgo"

type phase string

const (
	waiting       phase = "waiting"
	activeUnowned phase = "active_unowned"
	activeOwned   phase = "active_owned"
)

type app struct {
	config config
	phase  phase
}

func (a *app) initialize(c *appdgo.AppContext) error {
	for _, counter := range []struct{ name, help string }{
		{"open_requests_total", "Shutter group ON requests queued with Home Assistant."},
		{"close_requests_total", "Shutter group OFF requests queued with Home Assistant."},
		{"actions_skipped_total", "Schedule actions skipped because the app was disabled or an input state was unusable."},
	} {
		if err := c.AddCount(counter.name, counter.help); err != nil {
			return err
		}
	}
	// This schedule is intentionally never reconciled at initialization. The
	// app starts neutral after startup and HA reconnect, as the legacy app did.
	cfg := a.config.Schedule
	cfg.DisableStartup = true
	_, err := c.RegisterSchedule(cfg, a.scheduleChanged)
	if err != nil {
		return err
	}
	c.Log("Shutter auto off initialized: output=%s enable=%s phase=%s startup=preserve", a.config.Output, a.config.EnableEntity, a.phase)
	return nil
}

func (a *app) scheduleChanged(c *appdgo.AppContext, event appdgo.ScheduleEvent) {
	switch event.State {
	case "on":
		a.openAtStart(c, event)
	case "off":
		a.closeAtEnd(c, event)
	}
}

func (a *app) openAtStart(c *appdgo.AppContext, event appdgo.ScheduleEvent) {
	// An unexpected repeated ON means a new active interval. Do not carry
	// ownership across schedule intervals.
	a.phase = activeUnowned
	enabled, err := c.GetState(a.config.EnableEntity)
	if err != nil || !enabled.Usable {
		a.skip(c, "enable state unusable", enabled.Value)
		return
	}
	if enabled.Value == "off" {
		a.skip(c, "enable helper is off", enabled.Value)
		return
	}
	if enabled.Value != "on" {
		a.skip(c, "enable helper state is not on/off", enabled.Value)
		return
	}
	output, err := c.GetState(a.config.Output)
	if err != nil || !output.Usable {
		a.skip(c, "output state unusable", output.Value)
		return
	}
	if output.Value == "on" {
		a.phase = activeUnowned
		c.Log("Shutter window started: output=%s already on; leaving it unowned", a.config.Output)
		return
	}
	if output.Value != "off" {
		a.skip(c, "output state is not on/off", output.Value)
		return
	}
	if _, err := c.CallService(appdgo.ServiceCall{
		Domain: "homeassistant", Service: "turn_on",
		Target: map[string]any{"entity_id": a.config.Output},
	}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "completed" {
			c.Log("Shutter ON request outcome: output=%s status=%s error=%s", a.config.Output, result.Status, result.Error)
			return
		}
		c.Log("Shutter ON service completed: output=%s; awaiting observed state", a.config.Output)
	}); err != nil {
		a.phase = activeUnowned
		c.LogError("cannot request shutter group ON for "+a.config.Output, err)
		return
	}
	a.phase = activeOwned
	if err := c.Inc("open_requests_total", 1); err != nil {
		c.LogError("cannot increment shutter open counter", err)
	}
	c.Log("Shutter window started: output=%s state=off->on-requested phase=%s rule=%d", a.config.Output, a.phase, event.RuleIndex)
}

func (a *app) closeAtEnd(c *appdgo.AppContext, event appdgo.ScheduleEvent) {
	if a.phase != activeOwned {
		c.Log("Shutter window ended: output=%s phase=%s; no app-owned opening to close", a.config.Output, a.phase)
		a.phase = waiting
		return
	}
	enabled, err := c.GetState(a.config.EnableEntity)
	if err != nil || !enabled.Usable {
		a.phase = waiting
		a.skip(c, "enable state unusable at window end", enabled.Value)
		return
	}
	if enabled.Value == "off" {
		a.phase = waiting
		a.skip(c, "enable helper is off at window end", enabled.Value)
		return
	}
	if enabled.Value != "on" {
		a.phase = waiting
		a.skip(c, "enable helper state is not on/off at window end", enabled.Value)
		return
	}
	output, err := c.GetState(a.config.Output)
	if err != nil || !output.Usable {
		a.phase = waiting
		a.skip(c, "output state unusable at window end", output.Value)
		return
	}
	if output.Value == "off" {
		a.phase = waiting
		c.Log("Shutter window ended: output=%s already observed off; no service request", a.config.Output)
		return
	}
	if output.Value != "on" {
		a.phase = waiting
		a.skip(c, "output state is not on/off at window end", output.Value)
		return
	}
	if _, err := c.CallService(appdgo.ServiceCall{
		Domain: "homeassistant", Service: "turn_off",
		Target: map[string]any{"entity_id": a.config.Output},
	}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "completed" {
			c.Log("Shutter OFF request outcome: output=%s status=%s error=%s", a.config.Output, result.Status, result.Error)
			return
		}
		c.Log("Shutter OFF service completed: output=%s; awaiting observed state", a.config.Output)
	}); err != nil {
		a.phase = waiting
		c.LogError("cannot request shutter group OFF for "+a.config.Output, err)
		return
	}
	a.phase = waiting
	if err := c.Inc("close_requests_total", 1); err != nil {
		c.LogError("cannot increment shutter close counter", err)
	}
	c.Log("Shutter window ended: output=%s observed=on off-requested rule=%d", a.config.Output, event.RuleIndex)
}

func (a *app) skip(c *appdgo.AppContext, reason, observed string) {
	if err := c.Inc("actions_skipped_total", 1); err != nil {
		c.LogError("cannot increment shutter skipped-action counter", err)
	}
	c.Log("Shutter action skipped: output=%s phase=%s reason=%s observed=%s", a.config.Output, a.phase, reason, observed)
}
