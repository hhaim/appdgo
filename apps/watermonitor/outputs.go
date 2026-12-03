package watermonitor

import (
	"appdgo"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func (a *app) scheduleSunset(c *appdgo.AppContext) error {
	if _, err := c.RunAtSunset(0, a.reportUsage); err == nil {
		return nil
	} else {
		c.LogError("water usage report waiting for a usable sunset prediction", err)
	}
	var listener appdgo.ListenerHandle
	var err error
	listener, err = c.ListenState(appdgo.StateSpec{Entity: sunEntity, Attribute: "all"}, func(c *appdgo.AppContext, _ appdgo.StateChange) {
		if _, err := c.RunAtSunset(0, a.reportUsage); err == nil {
			if _, err := c.CancelListener(listener); err != nil {
				c.LogError("water usage report removing sunset listener", err)
			}
		}
	})
	return err
}

func (a *app) reportUsage(c *appdgo.AppContext, _ appdgo.TimerEvent) {
	liters := a.dailyLiters
	a.dailyLiters = 0
	if liters > a.config.DailyLimit {
		a.reportNotice(c, dailyIssue, fmt.Sprintf("Water meter %s recorded %d L before sunset, exceeding the daily limit of %d L.", a.config.Meter, liters, a.config.DailyLimit))
		return
	}
	a.reportNotice(c, "", fmt.Sprintf("Water meter %s recorded %d L before sunset.", a.config.Meter, liters))
}

func (a *app) reportNotice(c *appdgo.AppContext, kind, message string) {
	c.Log("%s", message)
	notifyHA(c, a.history.record(c, kind, "", message), message)
}

func notifyHA(c *appdgo.AppContext, activity *dashboardActivity, message string) bool {
	const channel = "home_assistant"
	_, err := c.HANotify(message, func(_ *appdgo.AppContext, result appdgo.OperationResult) {
		activity.delivery(channel, result.Status)
	})
	if err != nil {
		activity.delivery(channel, "not_queued")
		return false
	}
	activity.delivery(channel, "queued")
	return true
}

type incident struct {
	key           string
	startID       string
	stopID        string // A pending close, including reconciliation after startup.
	stopping      bool
	haStartQueued bool
	open          *dashboardActivity
	clear         *dashboardActivity
}

func newIncident(key string) incident {
	return incident{key: key, stopID: rand.Text() + "-reconcile-" + key}
}

func (a *app) startIncident(c *appdgo.AppContext, alert *incident, kind, rule, summary string) {
	if alert.open == nil {
		alert.open = a.history.record(c, kind, rule, summary)
	}
	if !alert.haStartQueued {
		alert.haStartQueued = notifyHA(c, alert.open, summary)
	}
	id := a.flow.id + "-start-" + alert.key
	if alert.startID == id {
		return
	}
	previousStop := alert.stopID
	stopID := a.flow.id + "-stop-" + alert.key
	event := appdgo.PageFireEvent{
		EventID: id, IncidentKey: alert.key, Event: "start", Severity: "high", Summary: summary,
		Details: fmt.Sprintf("Water meter %s recorded %d L in this burst, including %d L outside expected irrigation and %d L while away with the irrigation taps off.",
			a.config.Meter, a.flow.liters, a.flow.normal, a.flow.away),
	}
	if sendIncident(c, event, alert.open, "pagefire", func(_ *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status == "acknowledged" || alert.startID != id {
			return
		}
		alert.startID = ""
		if result.Status == "failed" && previousStop == "" && alert.stopID == stopID && !alert.stopping {
			alert.stopID = ""
		}
	}) {
		// A request already handed to the worker may have opened the incident.
		// Keep a close pending even if its reply is lost.
		alert.startID = id
		alert.stopID = stopID
		alert.stopping = false
		alert.clear = nil
	}
}

func (a *app) finishIncidents(c *appdgo.AppContext, finished burst) *dashboardActivity {
	var clear *dashboardActivity
	if a.volumeAlert.open != nil || a.durationAlert.open != nil {
		clear = a.history.record(c, "", "", fmt.Sprintf("Water flow ended at %s. Total burst volume was %d L.", a.config.Meter, finished.liters))
	}
	for _, alert := range []*incident{&a.volumeAlert, &a.durationAlert} {
		if clear != nil && alert.stopID == finished.id+"-stop-"+alert.key {
			alert.clear = clear
		}
		alert.open = nil
		a.stopIncident(c, alert)
	}
	if clear != nil && (a.volumeAlert.haStartQueued || a.durationAlert.haStartQueued) {
		notifyHA(c, clear, clear.Message)
		a.volumeAlert.haStartQueued, a.durationAlert.haStartQueued = false, false
	}
	return clear
}

func (a *app) stopIncident(c *appdgo.AppContext, alert *incident) {
	if alert.stopID == "" || alert.stopping {
		return
	}
	id := alert.stopID
	event := appdgo.PageFireEvent{EventID: id, IncidentKey: alert.key, Event: "stop"}
	alert.stopping = sendIncident(c, event, alert.clear, "pagefire_"+alert.key, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if alert.stopID != id {
			return
		}
		alert.stopping = false
		if result.Status == "acknowledged" {
			alert.stopID = ""
			alert.clear = nil
		} else if a.observing && !a.quiet.Active() && !a.awaitingQuiet {
			a.armQuiet(c)
		}
	})
	if !alert.stopping && !a.quiet.Active() {
		a.armQuiet(c)
	}
}

func sendIncident(c *appdgo.AppContext, event appdgo.PageFireEvent, activity *dashboardActivity, channel string, done appdgo.Completion) bool {
	label := fmt.Sprintf("water monitor PageFire %s %s", event.Event, event.IncidentKey)
	if _, err := c.NotifyPageFire(event, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		status := result.Status
		if result.Status != "acknowledged" {
			c.LogError(label, fmt.Errorf("%s: %s", result.Status, result.Error))
		} else {
			var receipt struct{ Status string }
			if json.Unmarshal(result.Result, &receipt) == nil && receipt.Status != "" {
				status = receipt.Status
				if status == "applied" {
					c.Log("%s accepted by PageFire", label)
				}
			}
		}
		activity.delivery(channel, status)
		done(c, result)
	}); err != nil {
		activity.delivery(channel, "not_queued")
		c.LogError(label, err)
		return false
	}
	activity.delivery(channel, "queued")
	return true
}

func playAllClearRingtone(c *appdgo.AppContext, gatewayMAC string, activity *dashboardActivity) {
	const label = "water monitor Xiaomi all-clear ringtone"
	const channel = "xiaomi_gateway"
	if _, err := c.CallService(appdgo.ServiceCall{
		Domain: "xiaomi_aqara", Service: "play_ringtone",
		Data: map[string]any{"gw_mac": gatewayMAC, "ringtone_id": 23},
	}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		activity.delivery(channel, result.Status)
		if result.Status != "acknowledged" {
			c.LogError(label, fmt.Errorf("%s: %s", result.Status, result.Error))
		}
	}); err != nil {
		activity.delivery(channel, "not_queued")
		c.LogError(label, err)
	} else {
		activity.delivery(channel, "queued")
	}
}

func pulse(c *appdgo.AppContext, entity string, liters int64) {
	writeVariable(c, entity, liters, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "acknowledged" {
			c.LogError("water monitor pulse "+entity, fmt.Errorf("%s: %s", result.Status, result.Error))
		}
		clear := func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
			writeVariable(c, entity, 0, func(c *appdgo.AppContext, result appdgo.OperationResult) {
				if result.Status != "acknowledged" {
					c.LogError("water monitor clearing pulse "+entity, fmt.Errorf("%s: %s", result.Status, result.Error))
				}
			})
		}
		if _, err := c.RunIn(time.Second, clear); err != nil {
			c.LogError("water monitor scheduling pulse reset "+entity, err)
			clear(c, appdgo.TimerEvent{})
		}
	})
}

func writeVariable(c *appdgo.AppContext, entity string, liters int64, done appdgo.Completion) {
	if _, err := c.CallService(appdgo.ServiceCall{
		Domain: "variable", Service: "set_variable",
		Data: map[string]any{"variable": strings.TrimPrefix(entity, "variable."), "value": liters},
	}, done); err != nil {
		c.LogError("water monitor writing "+entity, err)
	}
}
