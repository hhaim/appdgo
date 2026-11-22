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
	watchdogTicks       = int(watchdogDuration / checkInterval)
	watchdogMaxTemp     = 100.0
	defaultTemp         = 60.0
	defaultTempMin      = 30.0
	defaultTempMax      = 40.0
	defaultSolar        = 0.0
	highTempNoticeEvery = 30 * time.Minute
)

type app struct {
	config         Config
	requestedPower appdgo.Power
	temp           float64

	startTime          time.Time
	lastTemp           float64
	onTicks            int
	watchdogDisabled   bool
	sabbathBlock       bool
	lastHighTempNotice time.Time
}

func (a *app) initialize(c *appdgo.AppContext) error {
	a.temp = a.readFloat(c, a.config.Temp, defaultTemp)
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.Switch, UsableOnly: true}, a.powerChanged); err != nil {
		return err
	}
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.InputAutomation}, a.automationChanged); err != nil {
		return err
	}
	if _, err := c.ListenEvent(appdgo.EventSpec{Type: "hebcal.event"}, a.hebcalEvent); err != nil {
		return err
	}

	if active, err := c.IsSaturday(); err == nil {
		a.sabbathBlock = active
	}
	if _, err := c.TurnOff(a.config.Switch, nil); err != nil {
		c.LogError("cannot turn boiler off at startup", err)
	}
	if _, err := c.RunIn(checkInterval, a.checkTemperature); err != nil {
		return err
	}
	if _, err := c.RunAtSunset(-2*time.Hour, a.notifyTemperature); err != nil {
		c.LogError("cannot schedule sunset temperature notice", err)
	}
	c.Log("Boiler automation started; requested boiler OFF")
	return nil
}

func (a *app) checkTemperature(c *appdgo.AppContext, _ appdgo.TimerEvent) {
	defer func() {
		if _, err := c.RunIn(checkInterval, a.checkTemperature); err != nil {
			c.LogError("cannot schedule next boiler check", err)
		}
	}()

	a.temp = a.readFloat(c, a.config.Temp, defaultTemp)
	shabbat, err := c.IsSaturday()
	if err != nil {
		c.LogError("cannot read Hebcal state; forcing boiler OFF", err)
		a.forceOff(c)
		return
	}
	if shabbat {
		a.sabbathBlock = true
	}
	if a.sabbathBlock {
		a.ensureOff(c)
	}
	if a.watchdog(c, a.temp) {
		return
	}
	if a.sabbathBlock || !a.enabled(c) {
		return
	}

	low := a.readFloat(c, a.config.InputTempMin, defaultTempMin)
	high := a.readFloat(c, a.config.InputTempMax, defaultTempMax)
	solar := defaultSolar
	if a.config.InputSensor != "" {
		solar = a.readFloat(c, a.config.InputSensor, defaultSolar)
	}
	if a.temp < low {
		if a.config.InputMin == 0 || solar < float64(a.config.InputMin) {
			a.start(c)
		}
	} else if a.temp > high {
		a.stop(c)
	}
}

func (a *app) watchdog(c *appdgo.AppContext, temperature float64) bool {
	if temperature > watchdogMaxTemp {
		a.ensureOff(c)
		if a.lastHighTempNotice.IsZero() || time.Since(a.lastHighTempNotice) >= highTempNoticeEvery {
			a.lastHighTempNotice = time.Now()
			a.notify(c, fmt.Sprintf("Boiler ERROR: temperature is high (%.1f°C)", temperature))
		}
		return true
	}

	if a.watchdogDisabled {
		a.ensureOff(c)
		if a.onTicks > 0 {
			a.onTicks--
		}
		if a.onTicks == 0 {
			a.watchdogDisabled = false
		}
		return true
	}

	if a.isOn(c) {
		a.onTicks++
	} else {
		a.onTicks = 0
	}
	if a.onTicks >= watchdogTicks {
		message := fmt.Sprintf("Boiler watchdog: boiler was on for %d minutes", int(watchdogDuration/time.Minute))
		c.Log("%s", message)
		a.notify(c, message)
		a.watchdogDisabled = true
		a.forceOff(c)
		return true
	}
	return false
}

func (a *app) powerChanged(c *appdgo.AppContext, change appdgo.StateChange) {
	if change.New.Value == "on" {
		a.startTime = time.Now()
		a.lastTemp = a.temp
		if a.requestedPower == appdgo.PowerOn {
			c.Log("Boiler is ON %.1f°C", a.temp)
		} else {
			c.Log("Boiler is ON by user %.1f°C", a.temp)
		}
		return
	}
	if change.New.Value == "off" {
		a.updateBoilerStop(c)
	}
}

func (a *app) updateBoilerStop(c *appdgo.AppContext) {
	device := "user"
	if a.requestedPower == appdgo.PowerOff {
		device = "auto"
	}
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
	c.Log("Boiler OFF by %s, time %dm, temperature change %.1f°C, efficiency %.1f°C/h", device, minutes, delta, efficiency)
	if _, err := c.SetState(a.config.SensorEffPower, appdgo.StateWrite{State: fmt.Sprintf("%.1f", efficiency)}, nil); err != nil {
		c.LogError("cannot write boiler efficiency", err)
	}
	a.startTime = time.Time{}
}

func (a *app) automationChanged(_ *appdgo.AppContext, change appdgo.StateChange) {
	if change.New.Usable && change.Old.Value != change.New.Value && change.New.Value == "on" {
		a.onTicks = 0
		a.watchdogDisabled = false
	}
}

func (a *app) hebcalEvent(c *appdgo.AppContext, event appdgo.Event) {
	state, _ := event.Data["state"].(string)
	switch state {
	case "pre", "on":
		a.sabbathBlock = true
		a.forceOff(c)
	case "off":
		a.sabbathBlock = false
	}
}

func (a *app) notifyTemperature(c *appdgo.AppContext, _ appdgo.TimerEvent) {
	temperature := a.readFloat(c, a.config.Temp, defaultTemp)
	a.notify(c, fmt.Sprintf("Boiler at %.1f°C", temperature))
}

func (a *app) notify(c *appdgo.AppContext, message string) {
	_, err := c.CallService(appdgo.ServiceCall{
		Domain: "notify", Service: "notify",
		Data: map[string]any{"message": message},
	}, nil)
	if err != nil {
		c.LogError("cannot send boiler notification", err)
	}
}

func (a *app) enabled(c *appdgo.AppContext) bool {
	state, err := c.GetState(a.config.InputAutomation)
	return err == nil && state.Usable && state.Value == "on"
}

func (a *app) isOn(c *appdgo.AppContext) bool {
	state, err := c.GetState(a.config.Switch)
	return err == nil && state.Usable && state.Value == "on"
}

func (a *app) ensureOff(c *appdgo.AppContext) {
	state, err := c.GetState(a.config.Switch)
	if err == nil && state.Usable && state.Value == "off" {
		return
	}
	a.forceOff(c)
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

func (a *app) forceOff(c *appdgo.AppContext) {
	if _, err := c.TurnOff(a.config.Switch, nil); err != nil {
		c.LogError("cannot request boiler OFF", err)
	}
}

func (a *app) start(c *appdgo.AppContext) {
	if a.isOn(c) {
		return
	}
	a.requestedPower = appdgo.PowerOn
	if _, err := c.TurnOn(a.config.Switch, nil); err != nil {
		c.LogError("cannot request boiler ON", err)
	}
}

func (a *app) stop(c *appdgo.AppContext) {
	if !a.isOn(c) {
		return
	}
	a.requestedPower = appdgo.PowerOff
	a.forceOff(c)
}
