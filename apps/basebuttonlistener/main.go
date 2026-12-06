// Package basebuttonlistener coordinates the basement controls and TV startup.
package basebuttonlistener

import (
	"appdgo"
	"fmt"
	"time"
)

const tvStartupDelay = 10 * time.Second

type app struct {
	config   config
	hdmiWait appdgo.OneShotTimer
}

func (a *app) initialize(c *appdgo.AppContext) error {
	for name, help := range map[string]string{
		"room_on_requests_total":      "Basement ON requests from the button or control input.",
		"room_off_requests_total":     "Basement OFF requests from the button or control input.",
		"room_service_failures_total": "Basement service calls rejected at submission or not acknowledged by Home Assistant.",
	} {
		if err := c.AddCount(name, help); err != nil {
			return err
		}
	}
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.Button}, a.onClick); err != nil {
		return err
	}
	if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.Control, UsableOnly: true}, a.onControl); err != nil {
		return err
	}
	c.Log("Basement controls initialized button=%s control=%s tv=%s; waiting for an input change", a.config.Button, a.config.Control, a.config.TV)
	return nil
}

func (a *app) onClick(c *appdgo.AppContext, change appdgo.StateChange) {
	if !change.New.Usable {
		return
	}
	switch change.New.Value {
	case "single":
		a.turnOn(c, change.EntityID)
	case "double":
		a.turnOff(c, change.EntityID)
	}
}

func (a *app) onControl(c *appdgo.AppContext, change appdgo.StateChange) {
	switch {
	case change.Old.Value == "off" && change.New.Value == "on":
		a.turnOn(c, change.EntityID)
	case change.Old.Value == "on" && change.New.Value == "off":
		a.turnOff(c, change.EntityID)
	}
}

func (a *app) turnOn(c *appdgo.AppContext, input string) {
	_ = c.Inc("room_on_requests_total", 1)
	c.Log("Basement ON requested by %s", input)
	a.setRoom(c, "turn_on")
	tv, err := c.GetState(a.config.TV)
	if err == nil && tv.Usable && tv.Value != "off" {
		a.cancelHDMI(c)
		a.selectHDMI(c)
		return
	}
	if a.hdmiWait.Active() {
		c.Log("Basement TV startup already pending tv=%s", a.config.TV)
		return
	}
	if !a.request(c, appdgo.ServiceCall{
		Domain: "wake_on_lan", Service: "send_magic_packet",
		Data: map[string]any{"mac": a.config.TVMAC, "broadcast_address": a.config.TVBroadcastAddress},
	}) {
		return
	}
	if err := a.hdmiWait.Start(c, tvStartupDelay, a.selectHDMI); err != nil {
		c.LogError("cannot schedule basement HDMI selection", err)
		return
	}
	c.Log("Basement TV startup: tv=%s state=%q usable=%t HDMI delay=%s", a.config.TV, tv.Value, tv.Usable, tvStartupDelay)
}

func (a *app) turnOff(c *appdgo.AppContext, input string) {
	_ = c.Inc("room_off_requests_total", 1)
	c.Log("Basement OFF requested by %s", input)
	a.cancelHDMI(c)
	a.setRoom(c, "turn_off")
	a.request(c, appdgo.ServiceCall{
		Domain: "media_player", Service: "turn_off",
		Target: map[string]any{"entity_id": a.config.TV},
	})
}

func (a *app) setRoom(c *appdgo.AppContext, service string) {
	a.request(c, appdgo.ServiceCall{
		Domain: "homeassistant", Service: service,
		Target: map[string]any{"entity_id": []string{a.config.Lights, a.config.AC}},
	})
}

func (a *app) selectHDMI(c *appdgo.AppContext) {
	c.Log("Basement TV input requested tv=%s source=%q", a.config.TV, a.config.HDMISource)
	a.request(c, appdgo.ServiceCall{
		Domain: "media_player", Service: "select_source",
		Target: map[string]any{"entity_id": a.config.TV},
		Data:   map[string]any{"source": a.config.HDMISource},
	})
}

func (a *app) cancelHDMI(c *appdgo.AppContext) {
	if cancelled, err := a.hdmiWait.Cancel(c); err != nil {
		c.LogError("cannot cancel basement HDMI selection", err)
	} else if cancelled {
		c.Log("Basement HDMI timer cancelled tv=%s", a.config.TV)
	}
}

func (a *app) request(c *appdgo.AppContext, call appdgo.ServiceCall) bool {
	service := call.Domain + "." + call.Service
	_, err := c.CallService(call, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "acknowledged" {
			_ = c.Inc("room_service_failures_total", 1)
			c.LogError("basement service "+service, fmt.Errorf("%s: %s", result.Status, result.Error))
		}
	})
	if err != nil {
		_ = c.Inc("room_service_failures_total", 1)
		c.LogError("cannot submit basement service "+service, err)
		return false
	}
	c.Log("Basement service submitted: %s target=%v", service, call.Target["entity_id"])
	return true
}
