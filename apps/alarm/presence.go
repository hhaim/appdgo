package alarm

import (
	"appdgo"
	"strings"
	"time"
)

// Accept attribution only when the individual edge and the household edge
// describe the same change. Aggregate trackers may update a few seconds later.
const presenceCorrelation = 5 * time.Second

type residentEdge struct {
	at              time.Time
	name, direction string
}

type arrivalNotice struct {
	at     time.Time
	mode   alarmMode
	reason string
}

func (a *alarmApp) residentChanged(c *appdgo.AppContext, change appdgo.StateChange) {
	if !change.Old.Usable || !change.New.Usable {
		a.presenceEdge = residentEdge{}
		a.lastDeparture = ""
		a.flushArrivalNotice(c, "")
		return
	}
	old, next := change.Old.Value, change.New.Value
	if next == "home" {
		a.lastDeparture = ""
	}
	if (old != "home" || next != "not_home") && (old != "not_home" || next != "home") {
		a.presenceEdge = residentEdge{}
		return
	}
	for _, entity := range a.cfg.Policy.People {
		if entity != change.EntityID && value(c, entity) != "not_home" {
			return
		}
	}
	name, _ := change.New.Attributes["friendly_name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		a.presenceEdge = residentEdge{}
		return
	}
	now, _ := c.Now()
	a.presenceEdge = residentEdge{at: now, name: name, direction: next}
	if next == "home" && a.arrivalNotice != nil && value(c, a.cfg.Policy.Household) == "home" {
		if elapsed := now.Sub(a.arrivalNotice.at); elapsed >= 0 && elapsed <= presenceCorrelation {
			a.flushArrivalNotice(c, name)
		}
	}
	if next == "not_home" && !a.awayBegan.IsZero() &&
		now.Sub(a.awayBegan) <= presenceCorrelation && value(c, a.cfg.Policy.Household) == "not_home" {
		a.lastDeparture = name
	}
}

func (a *alarmApp) householdChanged(c *appdgo.AppContext, change appdgo.StateChange) {
	now, _ := c.Now()
	var person string
	if change.New.Usable && change.New.Value == a.presenceEdge.direction &&
		!a.presenceEdge.at.IsZero() && now.Sub(a.presenceEdge.at) <= presenceCorrelation {
		person = a.presenceEdge.name
	}
	a.presenceEdge = residentEdge{}
	if !change.New.Usable || change.New.Value != "not_home" {
		a.awayBegan = time.Time{}
		a.lastDeparture = ""
	}
	if !change.New.Usable || change.New.Value != "home" {
		a.deferredArrival = nil
		a.flushArrivalNotice(c, "")
	}
	if change.Old.Usable && change.New.Usable {
		switch {
		case change.Old.Value == "home" && change.New.Value == "not_home":
			a.awayBegan = now
			a.lastDeparture = person
		case change.Old.Value == "not_home" && change.New.Value == "home":
			if a.isArmed() && !a.automaticAllowed(c) {
				a.deferredArrival = &person
			} else {
				a.disarmForEvent(c, householdArrived, person)
			}
		}
	}
	a.evaluate(c)
}

func (a *alarmApp) waitForArrivalNotice(c *appdgo.AppContext, now time.Time, mode alarmMode, reason string) bool {
	if !a.cfg.Policy.PageFireOnStateChange || len(a.cfg.Policy.People) == 0 {
		return false
	}
	for _, entity := range a.cfg.Policy.People {
		if value(c, entity) != "not_home" {
			return false
		}
	}
	if err := a.arrivalTimer.Start(c, presenceCorrelation, func(c *appdgo.AppContext) {
		a.flushArrivalNotice(c, "")
	}); err != nil {
		a.fail(c, "wait for alarm arrival notification attribution", err)
		return false
	}
	a.arrivalNotice = &arrivalNotice{at: now, mode: mode, reason: reason}
	return true
}

func (a *alarmApp) flushArrivalNotice(c *appdgo.AppContext, name string) {
	if pending := a.arrivalNotice; pending != nil {
		a.arrivalNotice = nil
		_, _ = a.arrivalTimer.Cancel(c)
		a.modeNotice(c, pending.at, pending.mode, false, pending.reason, name)
	}
}
