// Package gatewayringtone plays a Xiaomi gateway ringtone from a helper or a schedule.
package gatewayringtone

import (
	"appdgo"
	"fmt"
	"math"
	"strconv"
	"time"
)

type app struct {
	config   config
	wakeDays []time.Weekday
}

func (a *app) initializeManual(c *appdgo.AppContext) error {
	_, err := c.ListenState(appdgo.StateSpec{
		Entity: a.config.ManualTrigger, Old: "off", New: "on", UsableOnly: true,
	}, a.manualRing)
	return err
}

func (a *app) manualRing(c *appdgo.AppContext, _ appdgo.StateChange) {
	state, err := c.GetState(a.config.ManualRingtone)
	if err != nil {
		c.LogError("reading gateway ringtone selection", err)
		return
	}
	id, err := strconv.ParseFloat(state.Value, 64)
	if !state.Usable || err != nil || math.IsNaN(id) || id < 0 || id >= float64(math.MaxInt) {
		c.Log("gateway ringtone skipped for invalid selection on %s", a.config.ManualRingtone)
		return
	}
	a.play(c, int(id))
}

func (a *app) initializeWakeup(c *appdgo.AppContext) error {
	_, err := c.RunDaily(a.config.WakeTime, a.wakeDays, a.wakeupRing)
	return err
}

func (a *app) wakeupRing(c *appdgo.AppContext, _ appdgo.TimerEvent) {
	a.play(c, a.config.WakeRingtoneID)
}

func (a *app) play(c *appdgo.AppContext, id int) {
	label := fmt.Sprintf("Xiaomi gateway ringtone %d", id)
	if _, err := c.CallService(appdgo.ServiceCall{
		Domain: "xiaomi_aqara", Service: "play_ringtone",
		Data: map[string]any{"gw_mac": a.config.GatewayMAC, "ringtone_id": id},
	}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "acknowledged" {
			c.LogError(label, fmt.Errorf("%s: %s", result.Status, result.Error))
		}
	}); err != nil {
		c.LogError(label, err)
		return
	}
	c.Log("%s requested", label)
}
