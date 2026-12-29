// Package boilerautomation controls the boiler using HA inputs and a solar threshold.
package boilerautomation

import (
	"appdgo"
	"fmt"
	"math"
	"strconv"
	"time"
)

const (
	checkInterval       = time.Minute
	watchdogDuration    = 4 * time.Hour
	watchdogMaxTemp     = 100.0
	defaultTemp         = 60.0
	defaultTempMin      = 30.0
	defaultTempMax      = 40.0
	highTempNoticeEvery = 30 * time.Minute
	startsCounter       = "boiler_starts_total"
	stopsCounter        = "boiler_stops_total"
)

type solarGate uint8

const (
	solarUnchecked solarGate = iota
	solarUnavailable
	solarAllowsStart
	solarBlocksStart
)

type app struct {
	config         Config
	requestedPower appdgo.Power
	temp           float64
	solarGate      solarGate
	history        dashboardHistory

	startTime             time.Time
	lastTemp              float64
	watchdogOnSince       time.Time
	watchdogCooldownUntil time.Time
	sabbathBlock          bool
	boostActive           bool
	lastHighTempNotice    time.Time
}

func (a *app) initialize(c *appdgo.AppContext) error {
	a.temp = a.readFloat(c, a.config.Temp, defaultTemp)
	if err := c.AddCount(startsCounter, "Observed boiler switch transitions from off to on."); err != nil {
		return err
	}
	if err := c.AddCount(stopsCounter, "Observed boiler switch transitions from on to off."); err != nil {
		return err
	}
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.Switch}, a.powerChanged); err != nil {
		return err
	}
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.InputAutomation}, a.automationChanged); err != nil {
		return err
	}
	if _, err := c.ListenEvent(appdgo.EventSpec{Type: "hebcal.event"}, a.hebcalEvent); err != nil {
		return err
	}
	a.checkSolarGate(c)
	a.observeWatchdogPower(c, a.switchPower(c))
	a.forceOff(c, "startup")
	a.recordDashboard(c)
	if _, err := c.RunIn(checkInterval, a.checkTemperature); err != nil {
		return err
	}
	if _, err := c.RunAtHebcalStart(-boostLeadTime, a.beginBoost); err != nil {
		c.LogError("cannot schedule Hebcal boiler boost", err)
	}
	if _, err := c.RunAtSunset(-2*time.Hour, a.notifyTemperature); err != nil {
		c.LogError("cannot schedule sunset temperature notice", err)
	}
	c.Log("Boiler automation initialized switch=%s temperature=%.1f°C", a.config.Switch, a.temp)
	return nil
}

func (a *app) checkTemperature(c *appdgo.AppContext, _ appdgo.TimerEvent) {
	defer func() {
		a.recordDashboard(c)
		if _, err := c.RunIn(checkInterval, a.checkTemperature); err != nil {
			c.LogError("cannot schedule next boiler check", err)
		}
	}()

	temperature := a.readFloat(c, a.config.Temp, math.NaN())
	a.temp = temperature
	if math.IsNaN(temperature) {
		a.temp = defaultTemp
	}
	gate := a.checkSolarGate(c)
	shabbat, err := c.IsSaturday()
	if err != nil {
		a.setBoostActive(c, false)
		c.LogError("cannot read Hebcal state; forcing boiler OFF", err)
		a.forceOff(c, "Hebcal state unavailable")
		return
	}
	heatingBlocked := a.sabbathBlock || shabbat
	if heatingBlocked {
		a.setBoostActive(c, false)
		a.ensureOff(c, "Shabbat")
	}
	if a.watchdog(c, a.temp) {
		return
	}
	if heatingBlocked {
		return
	}
	if a.boostActive {
		a.heatForBoost(c, temperature)
		return
	}
	if !a.enabled(c) {
		return
	}

	low := a.readFloat(c, a.config.InputTempMin, defaultTempMin)
	high := a.readFloat(c, a.config.InputTempMax, defaultTempMax)
	if a.temp < low {
		if !math.IsNaN(temperature) && gate != solarBlocksStart {
			a.start(c, "below minimum temperature")
		}
	} else if a.temp > high {
		a.stop(c)
	}
}

func (a *app) checkSolarGate(c *appdgo.AppContext) solarGate {
	if a.config.InputSensor == "" {
		return solarUnchecked
	}
	watts := a.readFloat(c, a.config.InputSensor, math.NaN())
	gate := solarAllowsStart
	switch {
	case math.IsNaN(watts):
		gate = solarUnavailable
	case watts > float64(a.config.InputMin):
		gate = solarBlocksStart
	}
	if gate != a.solarGate {
		switch gate {
		case solarUnavailable:
			c.Log("Boiler solar optimization bypassed: sensor=%s has no usable reading", a.config.InputSensor)
		case solarAllowsStart:
			c.Log("Boiler solar optimization allows automatic starts: sensor=%s power=%.1f W limit=%d W", a.config.InputSensor, watts, a.config.InputMin)
		case solarBlocksStart:
			c.Log("Boiler solar optimization blocks automatic starts: sensor=%s power=%.1f W limit=%d W", a.config.InputSensor, watts, a.config.InputMin)
		}
		a.solarGate = gate
	}
	return gate
}

func (a *app) watchdog(c *appdgo.AppContext, temperature float64) bool {
	if temperature > watchdogMaxTemp {
		a.ensureOff(c, "overtemperature")
		if a.lastHighTempNotice.IsZero() || time.Since(a.lastHighTempNotice) >= highTempNoticeEvery {
			a.lastHighTempNotice = time.Now()
			c.HANotify(fmt.Sprintf("Boiler ERROR: temperature is high (%.1f°C)", temperature))
		}
		return true
	}

	now, _ := c.Now()
	a.observeWatchdogPower(c, a.switchPower(c))
	if !a.watchdogCooldownUntil.IsZero() {
		a.ensureOff(c, "watchdog cooldown")
		if !now.Before(a.watchdogCooldownUntil) {
			a.watchdogCooldownUntil = time.Time{}
		}
		return true
	}

	if !a.watchdogOnSince.IsZero() && now.Sub(a.watchdogOnSince) >= watchdogDuration {
		message := fmt.Sprintf("Boiler watchdog: maximum run time of %d minutes reached", int(watchdogDuration/time.Minute))
		c.Log("%s", message)
		c.HANotify(message)
		a.watchdogCooldownUntil = now.Add(watchdogDuration)
		a.forceOff(c, "watchdog run limit")
		return true
	}
	return false
}

func (a *app) observeWatchdogPower(c *appdgo.AppContext, power appdgo.Power) {
	switch power {
	case appdgo.PowerOn:
		if a.watchdogOnSince.IsZero() {
			a.watchdogOnSince, _ = c.Now()
		}
	case appdgo.PowerOff:
		a.watchdogOnSince = time.Time{}
	}
}

func (a *app) powerChanged(c *appdgo.AppContext, change appdgo.StateChange) {
	a.recordDashboard(c)
	observed := appdgo.PowerState(change.New)
	a.observeWatchdogPower(c, observed)
	previous := appdgo.PowerState(change.Old)
	if observed == appdgo.PowerUnknown || previous == appdgo.PowerUnknown || observed == previous {
		return
	}
	source := "external"
	if a.requestedPower == observed {
		source = "app_request"
	}
	a.requestedPower = appdgo.PowerUnknown
	if observed == appdgo.PowerOn {
		a.startTime = time.Now()
		a.lastTemp = a.temp
		if err := c.Inc(startsCounter, 1); err != nil {
			c.LogError("cannot count observed boiler start", err)
		}
		c.Log("Boiler observed ON switch=%s source=%s temperature=%.1f°C", a.config.Switch, source, a.temp)
		return
	}
	if err := c.Inc(stopsCounter, 1); err != nil {
		c.LogError("cannot count observed boiler stop", err)
	}
	a.updateBoilerStop(c, source)
}

func (a *app) updateBoilerStop(c *appdgo.AppContext, source string) {
	seconds := 0.0
	if !a.startTime.IsZero() {
		seconds = time.Since(a.startTime).Seconds()
		if seconds < 0 {
			seconds = 0
		}
	}
	delta := 0.0
	if !a.startTime.IsZero() {
		delta = a.temp - a.lastTemp
	}
	efficiency := 0.0
	if seconds > 0 {
		efficiency = 3600 * delta / seconds
	}
	minutes := int(seconds / 60)
	c.Log("Boiler observed OFF switch=%s source=%s time=%dm temperature_change=%.1f°C efficiency=%.1f°C/h", a.config.Switch, source, minutes, delta, efficiency)
	if _, err := c.SetState(a.config.SensorEffPower, appdgo.StateWrite{State: fmt.Sprintf("%.1f", efficiency)}, nil); err != nil {
		c.LogError("cannot write boiler efficiency", err)
	}
	a.startTime = time.Time{}
}

func (a *app) automationChanged(c *appdgo.AppContext, change appdgo.StateChange) {
	if change.New.Usable && change.Old.Value != change.New.Value && change.New.Value == "on" {
		if power := a.switchPower(c); power != appdgo.PowerUnknown {
			a.watchdogOnSince = time.Time{}
			a.observeWatchdogPower(c, power)
		}
		a.watchdogCooldownUntil = time.Time{}
	}
}

func (a *app) hebcalEvent(c *appdgo.AppContext, event appdgo.Event) {
	state, _ := event.Data["state"].(string)
	switch state {
	case "pre", "on":
		if state == "on" && a.sabbathBlock {
			if a.requestedPower != appdgo.PowerOff {
				a.ensureOff(c, "Hebcal on")
			}
			return
		}
		a.blockForShabbat(c, "Hebcal "+state)
	case "off":
		a.sabbathBlock = false
	}
}

func (a *app) notifyTemperature(c *appdgo.AppContext, _ appdgo.TimerEvent) {
	temperature := a.readFloat(c, a.config.Temp, defaultTemp)
	c.HANotify(fmt.Sprintf("Boiler at %.1f°C", temperature))
}

func (a *app) enabled(c *appdgo.AppContext) bool {
	state, err := c.GetState(a.config.InputAutomation)
	return err == nil && state.Usable && state.Value == "on"
}

func (a *app) switchPower(c *appdgo.AppContext) appdgo.Power {
	state, _ := c.GetState(a.config.Switch)
	return appdgo.PowerState(state)
}

func (a *app) ensureOff(c *appdgo.AppContext, reason string) {
	if a.switchPower(c) == appdgo.PowerOff && a.requestedPower != appdgo.PowerOn {
		return
	}
	a.forceOff(c, reason)
}

func (a *app) readFloat(c *appdgo.AppContext, entity string, fallback float64) float64 {
	state, err := c.GetState(entity)
	if err != nil || !state.Usable {
		return fallback
	}
	value, err := strconv.ParseFloat(state.Value, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return fallback
	}
	return value
}

func (a *app) forceOff(c *appdgo.AppContext, reason string) {
	if _, err := c.TurnOff(a.config.Switch, nil); err != nil {
		c.LogError("cannot request boiler OFF", err)
		return
	}
	a.requestedPower = appdgo.PowerOff
	c.Log("Boiler OFF requested switch=%s reason=%s temperature=%.1f°C", a.config.Switch, reason, a.temp)
}

func (a *app) start(c *appdgo.AppContext, reason string) {
	if a.switchPower(c) == appdgo.PowerOn {
		return
	}
	if _, err := c.TurnOn(a.config.Switch, nil); err != nil {
		c.LogError("cannot request boiler ON", err)
		return
	}
	a.requestedPower = appdgo.PowerOn
	c.Log("Boiler ON requested switch=%s reason=%s temperature=%.1f°C", a.config.Switch, reason, a.temp)
}

func (a *app) stop(c *appdgo.AppContext) {
	if a.switchPower(c) != appdgo.PowerOn {
		return
	}
	a.forceOff(c, "above maximum temperature")
}
