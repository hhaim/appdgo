// Package humidityswitch controls a ventilation switch from relative humidity.
package humidityswitch

import (
	"appdgo"
	"appdgo/ada"
	"fmt"
	"math"
	"strconv"
	"time"
)

type phase string

const (
	disabled   phase = "disabled"
	monitoring phase = "monitoring"
	running    phase = "running"
	cooldown   phase = "cooldown"
)

type app struct {
	config          Config
	phase           phase
	timer           appdgo.OneShotTimer
	quiet           bool
	quietReady      bool
	runLimitMinutes int
	history         dashboardHistory
}

func (a *app) initialize(c *appdgo.AppContext) error {
	for _, item := range []struct {
		entity   string
		callback appdgo.StateCallback
	}{
		{a.config.Enable, a.inputChanged},
		{a.config.Sensor, a.sensorChanged},
		{a.config.BaseSensor, a.sensorChanged},
		{a.config.Switch, a.switchChanged},
		{appdgo.HebcalEntity, a.hebcalChanged},
	} {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: item.entity}, item.callback); err != nil {
			return err
		}
	}
	rules := make([]ada.Rule, 0, 7)
	for day := 1; day <= 7; day++ {
		rules = append(rules, ada.Rule{
			Start: ada.Point{Day: day, Time: a.config.QuietStart},
			End:   ada.Point{Day: day, Time: a.config.QuietEnd},
			Mode:  "quiet",
		})
	}
	if _, err := c.RegisterSchedule(ada.ScheduleConfig{Rules: rules}, a.scheduleChanged); err != nil {
		return fmt.Errorf("register quiet-hours schedule: %w", err)
	}
	for _, counter := range []struct{ name, help string }{
		{"runs_started_total", "Humidity-triggered ventilation runs requested."},
		{"runs_stopped_total", "Ventilation OFF requests after the humidity stop condition."},
		{"max_runtime_stops_total", "Runs stopped at the maximum runtime."},
		{"cooldowns_completed_total", "Maximum-runtime cooldown periods completed."},
		{"gate_stops_total", "Ventilation runs stopped by disable, quiet-hours, or Shabbat gates."},
	} {
		if err := c.AddCount(counter.name, counter.help); err != nil {
			return err
		}
	}
	state, _ := c.GetState(a.config.Switch)
	now, err := c.Now()
	if err != nil {
		return err
	}
	humidity, _ := c.GetState(a.config.Sensor)
	baseline, _ := c.GetState(a.config.BaseSensor)
	a.history.humidity.observe(now, humidityValue(humidity), stopUnknown, humidityHistoryLimit)
	a.history.baseline.observe(now, humidityValue(baseline), stopUnknown, humidityHistoryLimit)
	a.history.observeFan(now, state)
	c.Log("Humidity switch initialized switch=%s observed=%s; waiting for quiet-hours startup state and reconciling retained Shabbat state", a.config.Switch, state.Value)
	return nil
}

func (a *app) scheduleChanged(c *appdgo.AppContext, event appdgo.ScheduleEvent) {
	a.quietReady = true
	a.quiet = event.State == "on"
	c.Log("Humidity switch quiet-hours transition state=%s switch=%s", event.State, a.config.Switch)
	a.reconcile(c, "quiet-hours")
}

func (a *app) inputChanged(c *appdgo.AppContext, _ appdgo.StateChange) {
	a.reconcile(c, "enable input")
}

func (a *app) hebcalChanged(c *appdgo.AppContext, _ appdgo.StateChange) {
	a.reconcile(c, "Hebcal state")
}

func (a *app) sensorChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	history := &a.history.humidity
	if event.EntityID == a.config.BaseSensor {
		history = &a.history.baseline
	}
	history.observe(event.New.ReceivedAt, humidityValue(event.New), stopUnknown, humidityHistoryLimit)
	if a.phase == monitoring || a.phase == running {
		a.reconcile(c, "humidity input")
	}
}

func (a *app) switchChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	a.history.observeFan(event.New.ReceivedAt, event.New)
	if event.New.Usable {
		if event.Old.Usable && event.New.Value == "off" {
			c.Log("Humidity switch OFF observed switch=%s phase=%s", a.config.Switch, a.phase)
		}
		a.reconcile(c, "switch state")
	}
}

func (a *app) reconcile(c *appdgo.AppContext, reason string) {
	if !a.quietReady {
		return
	}
	shabbat, err := c.IsSaturday()
	if err != nil {
		a.enterDisabled(c, "Hebcal state unavailable", true)
		c.LogError("Humidity switch cannot read Shabbat state; holding switch OFF", err)
		return
	}
	enable, stateErr := c.GetState(a.config.Enable)
	if stateErr != nil || !enable.Usable {
		a.enterDisabled(c, "enable input unusable", true)
		c.Log("Humidity switch gated switch=%s reason=enable input unusable", a.config.Switch)
		return
	}
	if shabbat || a.quiet || enable.Value != "on" {
		why := "disabled"
		switch {
		case shabbat:
			why = "Shabbat"
		case a.quiet:
			why = "quiet hours"
		case enable.Value != "on":
			why = "enable input OFF"
		}
		a.enterDisabled(c, why, true)
		return
	}
	if a.phase == cooldown {
		return
	}
	if a.phase == disabled {
		a.phase = monitoring
		c.Log("Humidity switch disabled -> monitoring switch=%s reason=%s", a.config.Switch, reason)
	}
	a.evaluate(c)
}

func (a *app) evaluate(c *appdgo.AppContext) {
	humidity, sensorOK := readHumidity(c, a.config.Sensor)
	baseline, baselineOK := readHumidity(c, a.config.BaseSensor)
	if !sensorOK || !baselineOK {
		if a.phase == monitoring {
			a.requestOff(c, stopHumidityUnavailable)
		}
		c.Log("Humidity switch waiting for usable humidity readings switch=%s sensor_ok=%t base_ok=%t phase=%s", a.config.Switch, sensorOK, baselineOK, a.phase)
		return
	}
	start := humidity > a.config.InputStart && humidity > baseline*a.config.BaselineStartRatio
	stop := humidity <= a.config.InputStop || humidity <= baseline*a.config.BaselineStopRatio
	switch a.phase {
	case monitoring:
		if start {
			a.phase = running
			c.Log("Humidity switch monitoring -> running switch=%s humidity=%.1f baseline=%.1f start=%.1f baseline_ratio=%.2f max_minutes=%d", a.config.Switch, humidity, baseline, a.config.InputStart, a.config.BaselineStartRatio, a.config.MaxTimeMinutes)
			if err := c.Inc("runs_started_total", 1); err != nil {
				c.LogError("Humidity switch increment run counter", err)
			}
			a.requestSwitch(c, "turn_on")
			a.runLimitMinutes = a.config.MaxTimeMinutes
			if err := a.timer.Start(c, time.Duration(a.runLimitMinutes)*time.Minute, a.maxRuntimeElapsed); err != nil {
				a.phase = disabled
				a.requestOff(c, stopTimerError)
				c.LogError("Humidity switch arm maximum-runtime timer", err)
			}
		} else {
			a.requestOff(c, stopBelowStart)
		}
	case running:
		if stop {
			a.phase = monitoring
			if _, err := a.timer.Cancel(c); err != nil {
				c.LogError("Humidity switch cancel maximum-runtime timer", err)
			}
			c.Log("Humidity switch running -> monitoring switch=%s humidity=%.1f baseline=%.1f stop=%.1f baseline_ratio=%.2f", a.config.Switch, humidity, baseline, a.config.InputStop, a.config.BaselineStopRatio)
			if err := c.Inc("runs_stopped_total", 1); err != nil {
				c.LogError("Humidity switch increment stop counter", err)
			}
			a.requestOff(c, stopHumidity)
		} else {
			state, err := c.GetState(a.config.Switch)
			if err == nil && state.Usable && state.Value != "on" {
				a.requestSwitch(c, "turn_on")
			}
		}
	}
}

func (a *app) maxRuntimeElapsed(c *appdgo.AppContext) {
	if a.phase != running {
		return
	}
	a.phase = cooldown
	c.Log("Humidity switch maximum runtime reached switch=%s duration_minutes=%d; entering cooldown_minutes=%d", a.config.Switch, a.runLimitMinutes, a.config.CooldownMinutes)
	if err := c.Inc("max_runtime_stops_total", 1); err != nil {
		c.LogError("Humidity switch increment max-runtime counter", err)
	}
	a.requestOff(c, stopMaxRuntime)
	if a.config.NotifyService != "" {
		a.sendMaxRuntimeNotice(c)
	}
	if err := a.timer.Start(c, time.Duration(a.config.CooldownMinutes)*time.Minute, a.cooldownElapsed); err != nil {
		a.phase = disabled
		c.LogError("Humidity switch arm cooldown timer", err)
	}
}

func (a *app) cooldownElapsed(c *appdgo.AppContext) {
	if a.phase != cooldown {
		return
	}
	a.phase = disabled
	if err := c.Inc("cooldowns_completed_total", 1); err != nil {
		c.LogError("Humidity switch increment cooldown counter", err)
	}
	c.Log("Humidity switch cooldown complete switch=%s", a.config.Switch)
	a.reconcile(c, "cooldown complete")
}

func (a *app) enterDisabled(c *appdgo.AppContext, reason string, count bool) {
	wasActive := a.phase == running
	if _, err := a.timer.Cancel(c); err != nil {
		c.LogError("Humidity switch cancel timer", err)
	}
	if a.phase != disabled {
		c.Log("Humidity switch %s -> disabled switch=%s reason=%s", a.phase, a.config.Switch, reason)
	}
	a.phase = disabled
	if count && wasActive {
		if err := c.Inc("gate_stops_total", 1); err != nil {
			c.LogError("Humidity switch increment gate-stop counter", err)
		}
	}
	a.requestOff(c, stopGated)
}

func (a *app) requestOff(c *appdgo.AppContext, reason stopReason) {
	if a.requestSwitch(c, "turn_off") {
		a.history.stopRequestedAt, _ = c.Now()
		a.history.stopRequested = reason
	}
}

func (a *app) requestSwitch(c *appdgo.AppContext, service string) bool {
	state, err := c.GetState(a.config.Switch)
	if err != nil || !state.Usable {
		c.Log("Humidity switch cannot request %s; output state unusable switch=%s", service, a.config.Switch)
		return false
	}
	want := "on"
	if service == "turn_off" {
		want = "off"
	}
	if state.Value == want {
		return false
	}
	if _, err := c.CallEntityService(a.config.Switch, service, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "completed" {
			c.LogError("Humidity switch service "+service, fmt.Errorf("operation %s: %s", result.Status, result.Error))
			return
		}
		c.Log("Humidity switch service accepted service=%s switch=%s; awaiting observed state", service, a.config.Switch)
	}); err != nil {
		c.LogError("Humidity switch request "+service, err)
		return false
	}
	c.Log("Humidity switch requested service=%s switch=%s", service, a.config.Switch)
	return true
}

func (a *app) sendMaxRuntimeNotice(c *appdgo.AppContext) {
	domain, service, ok := splitService(a.config.NotifyService)
	if !ok {
		c.Log("Humidity switch notification service must be domain/service; skipping configured value")
		return
	}
	message := fmt.Sprintf("Humidity control stopped %s after reaching its %d minute maximum runtime.", a.config.Switch, a.runLimitMinutes)
	if domain == "notify" && service == "notify" {
		c.HANotify(message)
		return
	}
	if _, err := c.CallService(appdgo.ServiceCall{
		Domain: domain, Service: service, Data: map[string]any{"message": message},
	}, nil); err != nil {
		c.LogError("Humidity switch send max-runtime notification", err)
	}
}

func splitService(value string) (string, string, bool) {
	for i := 0; i < len(value); i++ {
		if value[i] == '/' && i > 0 && i < len(value)-1 {
			return value[:i], value[i+1:], true
		}
	}
	return "", "", false
}

func readHumidity(c *appdgo.AppContext, entity string) (float64, bool) {
	state, err := c.GetState(entity)
	if err != nil {
		return 0, false
	}
	value := humidityValue(state)
	return value, value != unobserved
}

func humidityValue(state appdgo.StateSnapshot) float64 {
	if !state.Usable {
		return unobserved
	}
	value, err := strconv.ParseFloat(state.Value, 64)
	if err != nil || math.IsNaN(value) || value < 0 || value > 100 {
		return unobserved
	}
	return value
}
