// Package outdoorlampwithpir implements the OutdoorLampWithPir automation.
package outdoorlampwithpir

import (
	"appdgo"
	"appdgo/apps/internal/statefilter"
	"fmt"
	"strings"
	"time"
)

const minimumMotionDuration = 3 * time.Second

type app struct {
	config     Config
	timer      appdgo.OneShotTimer
	scheduleOn bool
}

func (a *app) initialize(c *appdgo.AppContext) error {
	for _, entity := range a.config.Sensors {
		if err := statefilter.ListenSustainedOn(c, entity, minimumMotionDuration, a.motionConfirmed); err != nil {
			return err
		}
	}

	if err := a.defineCounters(c); err != nil {
		return err
	}
	if _, err := c.RegisterSchedule(a.config.Schedule, a.scheduleChanged); err != nil {
		return fmt.Errorf("register schedule: %w", err)
	}

	// The schedule's startup callback runs after this legacy OFF request.
	shabbat, shabbatErr := c.IsSaturday()
	if shabbatErr != nil {
		c.LogError("Outdoor lamp PIR: initial Hebcal state unavailable; startup OFF policy remains active", shabbatErr)
	} else {
		c.Log("Outdoor lamp PIR: initialized Shabbat=%t; requesting startup OFF for %s", shabbat, a.config.Output)
	}
	if err := a.command(c, "turn_off", "startup policy"); err != nil {
		return fmt.Errorf("startup OFF: %w", err)
	}
	return nil
}

func (a *app) motionConfirmed(c *appdgo.AppContext, entity string) {
	if a.scheduleOn {
		c.Log("Outdoor lamp PIR: ignoring motion entity=%s; schedule is on", entity)
		return
	}
	shabbat, err := c.IsSaturday()
	if err != nil {
		c.LogError("Outdoor lamp PIR: cannot read Hebcal state; ignoring motion", err)
		return
	}
	if shabbat {
		c.Log("Outdoor lamp PIR: ignoring motion entity=%s; Shabbat is active", entity)
		return
	}
	down, err := c.SunDown()
	if err != nil {
		c.LogError("Outdoor lamp PIR: cannot read sun state; ignoring motion", err)
		return
	}
	if !down {
		return
	}
	c.Log("Outdoor lamp PIR: accepted motion entity=%s output=%s auto_turn_on=%t", entity, a.config.Output, a.config.AutoTurnOn)
	a.increment(c, "pir_edges_accepted_total")
	if err := a.startTimer(c); err != nil {
		c.LogError("Outdoor lamp PIR: cannot arm off timer for "+a.config.Output, err)
		return
	}
	if a.config.AutoTurnOn {
		if err := a.command(c, "turn_on", "PIR motion"); err != nil {
			c.LogError("Outdoor lamp PIR: cannot request ON", err)
		}
	}
}

func (a *app) scheduleChanged(c *appdgo.AppContext, event appdgo.ScheduleEvent) {
	a.stopTimer(c, "schedule transition")
	switch event.State {
	case "on":
		a.scheduleOn = true
		c.Log("Outdoor lamp PIR: schedule on mode=%s; requesting ON for %s and suppressing PIR", event.Mode, a.config.Output)
		if err := a.command(c, "turn_on", "schedule on"); err != nil {
			c.LogError("Outdoor lamp PIR: scheduled ON request failed", err)
		}
	case "off":
		a.scheduleOn = false
		c.Log("Outdoor lamp PIR: schedule off; requesting OFF for %s and enabling PIR override", a.config.Output)
		if err := a.command(c, "turn_off", "schedule off"); err != nil {
			c.LogError("Outdoor lamp PIR: scheduled OFF request failed", err)
		}
	default:
		c.Log("Outdoor lamp PIR: ignoring schedule state=%q", event.State)
		return
	}
	a.increment(c, "schedule_transitions_total")
}

func (a *app) startTimer(c *appdgo.AppContext) error {
	restarted := a.timer.Active()
	delay := time.Duration(a.config.DelayMinutes) * time.Minute
	if err := a.timer.Start(c, delay, a.timerExpired); err != nil {
		return err
	}
	a.increment(c, "timers_started_total")
	info, err := a.timer.Info(c)
	if err == nil {
		c.Log("Outdoor lamp PIR: timer armed output=%s delay=%dmin restarted=%t deadline=%s", a.config.Output, a.config.DelayMinutes, restarted, info.Deadline.Format(time.RFC3339))
	} else {
		c.Log("Outdoor lamp PIR: timer armed output=%s delay=%dmin restarted=%t", a.config.Output, a.config.DelayMinutes, restarted)
	}
	return nil
}

func (a *app) timerExpired(c *appdgo.AppContext) {
	a.increment(c, "timer_expirations_total")
	if a.scheduleOn {
		c.Log("Outdoor lamp PIR: timer expired after schedule became active; schedule remains in control")
		return
	}
	c.Log("Outdoor lamp PIR: timer expired; requesting OFF for %s", a.config.Output)
	if err := a.command(c, "turn_off", "PIR timer expired"); err != nil {
		c.LogError("Outdoor lamp PIR: timer OFF request failed", err)
	}
}

func (a *app) stopTimer(c *appdgo.AppContext, reason string) {
	removed, err := a.timer.Cancel(c)
	if err != nil {
		c.LogError("Outdoor lamp PIR: cancel timer", err)
		return
	}
	if removed {
		c.Log("Outdoor lamp PIR: timer cancelled output=%s reason=%s", a.config.Output, reason)
	}
}

func (a *app) command(c *appdgo.AppContext, service, reason string) error {
	label := fmt.Sprintf("Outdoor lamp PIR: %s output=%s reason=%s", service, a.config.Output, reason)
	done := func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status == "acknowledged" {
			return
		}
		a.increment(c, "output_command_failures_total")
		c.LogError(label, fmt.Errorf("operation %s %s: %s", result.ID, result.Status, result.Error))
	}
	var err error
	if strings.HasPrefix(a.config.Output, "group.") {
		_, err = c.CallService(appdgo.ServiceCall{
			Domain: "homeassistant", Service: service, Target: map[string]any{"entity_id": a.config.Output},
		}, done)
	} else {
		_, err = c.CallEntityService(a.config.Output, service, done)
	}
	if err != nil {
		a.increment(c, "output_command_failures_total")
		return err
	}
	a.increment(c, "output_commands_total")
	c.Log("%s; request queued", label)
	return nil
}

func (a *app) defineCounters(c *appdgo.AppContext) error {
	for name, help := range map[string]string{
		"pir_edges_accepted_total":      "Confirmed PIR rising edges accepted while dark, unscheduled and outside Shabbat.",
		"timers_started_total":          "PIR off timers started or restarted.",
		"timer_expirations_total":       "PIR off timers that reached their deadline.",
		"schedule_transitions_total":    "Schedule on/off transitions handled.",
		"output_commands_total":         "Output service requests queued by AppDGo.",
		"output_command_failures_total": "Output service requests that could not be queued or failed before acknowledgement.",
	} {
		if err := c.AddCount(name, help); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) increment(c *appdgo.AppContext, name string) {
	if err := c.Inc(name, 1); err != nil {
		c.LogError("Outdoor lamp PIR: increment counter "+name, err)
	}
}
