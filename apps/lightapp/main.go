// Package lightapp controls an output from illuminance during scheduled windows.
package lightapp

import (
	"appdgo"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type phase string

const (
	waiting    phase = "waiting"
	monitoring phase = "monitoring"
)

const pollInterval = 30 * time.Minute

type app struct {
	config   config
	phase    phase
	schedule appdgo.ScheduleHandle
	timer    appdgo.OneShotTimer
}

func (a *app) initialize(c *appdgo.AppContext) error {
	for _, counter := range []struct{ name, help string }{
		{"lux_checks_total", "Scheduled illuminance checks performed."},
		{"unusable_input_checks_total", "Checks skipped because illuminance or output state was unusable."},
		{"light_requests_total", "Light ON and OFF requests queued with Home Assistant."},
	} {
		if err := c.AddCount(counter.name, counter.help); err != nil {
			return err
		}
	}
	schedule, err := c.RegisterSchedule(a.config.Schedule, a.scheduleChanged)
	if err != nil {
		return err
	}
	a.schedule = schedule
	c.Log("Light control initialized: output=%s sensor=%s skip_startup=%t", a.config.Output, a.config.LuxSensor, a.config.Schedule.DisableStartup)
	return nil
}

func (a *app) scheduleChanged(c *appdgo.AppContext, event appdgo.ScheduleEvent) {
	switch event.State {
	case "on":
		if a.phase == waiting {
			a.phase = monitoring
			c.Log("Light control window opened: output=%s phase=%s interval=%s", a.config.Output, a.phase, pollInterval)
		}
		if !a.timer.Active() {
			a.poll(c)
		}
	case "off":
		if a.phase == waiting {
			return
		}
		a.phase = waiting
		if _, err := a.timer.Cancel(c); err != nil {
			c.LogError("cannot cancel light check for "+a.config.Output, err)
		}
		c.Log("Light control window closed: output=%s phase=%s", a.config.Output, a.phase)
	}
}

func (a *app) poll(c *appdgo.AppContext) {
	schedule, err := c.InfoSchedule(a.schedule)
	if err != nil {
		c.LogError("cannot read light control schedule for "+a.config.Output, err)
		return
	}
	if schedule.State != "on" {
		return
	}
	now, err := c.Now()
	if err != nil {
		c.LogError("cannot read time for light check", err)
		return
	}
	next := pollInterval
	// A polling timer can run before a schedule boundary due in the same tick.
	for _, timer := range schedule.Timers {
		if !now.Before(timer.Deadline) {
			next = 0
			break
		}
	}
	if err := a.timer.Start(c, next, a.poll); err != nil {
		c.LogError("cannot schedule next light check for "+a.config.Output, err)
	}
	if next == pollInterval {
		a.checkLux(c)
	}
}

func (a *app) checkLux(c *appdgo.AppContext) {
	_ = c.Inc("lux_checks_total", 1)
	sample, _ := c.GetState(a.config.LuxSensor)
	output, _ := c.GetState(a.config.Output)
	lux, err := strconv.ParseFloat(strings.TrimSpace(sample.Value), 64)
	power := appdgo.PowerState(output)
	if !sample.Usable || err != nil || math.IsNaN(lux) || math.IsInf(lux, 0) || lux < 0 || power == appdgo.PowerUnknown {
		_ = c.Inc("unusable_input_checks_total", 1)
		return
	}

	var service string
	switch {
	case power == appdgo.PowerOff && lux < float64(a.config.TurnOnBelowLux):
		service = "turn_on"
	case power == appdgo.PowerOn && lux > float64(a.config.TurnOffAboveLux):
		service = "turn_off"
	default:
		return
	}
	a.request(c, service, lux, output.Value)
}

func (a *app) request(c *appdgo.AppContext, service string, lux float64, observed string) {
	output := a.config.Output
	_, err := c.CallService(appdgo.ServiceCall{
		Domain: "homeassistant", Service: service, Target: map[string]any{"entity_id": output},
	}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "acknowledged" {
			c.LogError("light control "+service+" for "+output, fmt.Errorf("%s: %s", result.Status, result.Error))
		}
	})
	if err != nil {
		c.LogError("cannot queue "+service+" for "+output, err)
		return
	}
	_ = c.Inc("light_requests_total", 1)
	c.Log("Light control requested %s: output=%s observed=%s lux=%g on_below=%d off_above=%d",
		service, output, observed, lux, a.config.TurnOnBelowLux, a.config.TurnOffAboveLux)
}
