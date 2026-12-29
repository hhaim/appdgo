// Package binarystateactions runs configured actions on binary state transitions.
package binarystateactions

import (
	"appdgo"
	"fmt"
	"strings"
)

type app struct {
	config config
}

func (a *app) initialize(c *appdgo.AppContext) error {
	if _, err := c.ListenState(appdgo.StateSpec{
		Entity: a.config.TriggerEntity, UsableOnly: true,
	}, a.onState); err != nil {
		return err
	}
	c.Log("Binary state actions initialized input=%s transition=%s pause_for_hebcal=%t; waiting for a fresh transition",
		a.config.TriggerEntity, a.config.Transition, a.config.PauseForHebcal)
	if a.config.PauseForHebcal {
		active, err := c.IsSaturday()
		if err != nil {
			c.LogError("Hebcal state unavailable at startup; actions paused until it is usable and inactive", err)
		} else if active {
			c.Log("Hebcal period active at startup; actions paused")
		}
	}
	return nil
}

func (a *app) onState(c *appdgo.AppContext, change appdgo.StateChange) {
	var edge transition
	switch {
	case change.Old.Value == "off" && change.New.Value == "on":
		edge = offToOn
	case change.Old.Value == "on" && change.New.Value == "off":
		edge = onToOff
	default:
		return
	}
	if a.config.Transition != anyEdge && a.config.Transition != edge {
		return
	}
	if a.config.PauseForHebcal {
		active, err := c.IsSaturday()
		if err != nil {
			c.LogError(fmt.Sprintf("Skipped %s %s; Hebcal state unavailable", change.EntityID, edge), err)
			return
		}
		if active {
			c.Log("Skipped %s %s during an active Hebcal period", change.EntityID, edge)
			return
		}
	}
	c.Log("Accepted %s %s; requesting OFF for %d targets and ON for %d targets",
		change.EntityID, edge, len(a.config.TurnOffEntities), len(a.config.TurnOnEntities))
	notice := a.matchingNotification(c)
	for _, entity := range a.config.TurnOffEntities {
		request(c, entity, "turn_off")
	}
	for _, entity := range a.config.TurnOnEntities {
		request(c, entity, "turn_on")
	}
	if notice != nil {
		if _, err := c.HANotify(notice.Message); err == nil {
			c.Log("Notification requested from pre-command state %s=%s", notice.EntityID, notice.State)
		}
	}
}

func (a *app) matchingNotification(c *appdgo.AppContext) *notification {
	rule := a.config.NotifyIf
	if rule == nil {
		return nil
	}
	state, err := c.GetState(rule.EntityID)
	if err != nil || !state.Usable {
		c.Log("Notification skipped; pre-command state for %s unavailable", rule.EntityID)
		return nil
	}
	if state.Value == rule.State {
		return rule
	}
	return nil
}

func request(c *appdgo.AppContext, entity, service string) {
	domain, _, _ := strings.Cut(entity, ".")
	if domain == "group" {
		domain = "homeassistant"
	}
	call := appdgo.ServiceCall{Domain: domain, Service: service, Target: map[string]any{"entity_id": entity}}
	if _, err := c.CallService(call, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "acknowledged" {
			c.LogError(fmt.Sprintf("%s %s result=%s", service, entity, result.Status), fmt.Errorf("%s", result.Error))
		}
	}); err != nil {
		c.LogError(fmt.Sprintf("Cannot request %s for %s", service, entity), err)
		return
	}
	c.Log("Requested %s for %s", service, entity)
}
