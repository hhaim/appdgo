package boilerautomation

import (
	"appdgo"
	"fmt"
	"math"
	"time"
)

const (
	boostLeadTime = 2 * time.Hour
	boostIncrease = 15.0
)

func (a *app) beginBoost(c *appdgo.AppContext, _ appdgo.TimerEvent) {
	a.setBoostActive(c, true)
}

func (a *app) blockForShabbat(c *appdgo.AppContext, reason string) {
	a.sabbathBlock = true
	a.setBoostActive(c, false)
	a.forceOff(c, reason)
}

func (a *app) setBoostActive(c *appdgo.AppContext, active bool) {
	if active == a.boostActive {
		return
	}
	a.boostActive = active
	a.recordDashboard(c)
	c.Log("Boiler Shabbat boost switch=%s active=%t", a.config.Switch, active)
}

func (a *app) heatForBoost(c *appdgo.AppContext, temperature float64) {
	high := a.readFloat(c, a.config.InputTempMax, math.NaN())
	if !a.enabled(c) || math.IsNaN(temperature) || math.IsNaN(high) {
		a.ensureOff(c, "Shabbat boost requires automatic control and valid temperatures")
		return
	}
	target := high + boostIncrease
	if target >= watchdogMaxTemp {
		a.ensureOff(c, "Shabbat boost target reaches the watchdog limit")
		return
	}
	if temperature < target {
		a.start(c, fmt.Sprintf("Shabbat boost below %.1f°C target", target))
		return
	}
	a.ensureOff(c, fmt.Sprintf("Shabbat boost reached %.1f°C target", target))
}
