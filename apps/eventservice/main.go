// Package eventservice shows a separate app with private fields, HA event and
// daily timer callbacks, and asynchronous HA service completions in shared G1.
package eventservice

import (
	"appdgo"
	"appdgo/ada"
	"embed"
	"encoding/json"
	"io/fs"
)

//go:embed ux/*
var assets embed.FS

type Config struct {
	Schedule  *ada.ScheduleConfig `json:"schedule,omitempty"`
	EventType string              `json:"event_type"`
	At        string              `json:"at,omitempty"` // Optional daily HH:MM[:SS] in the runtime timezone.
	EntityID  string              `json:"entity_id"`
	Domain    string              `json:"domain"`
	Service   string              `json:"service"`
}

type app struct {
	config        Config
	invocations   uint64
	lastOperation appdgo.OperationHandle
	lastStatus    string
}

// New creates an independent app object. Calling New twice produces two sets
// of private fields; neither object retains the callback-scoped AppContext.
func New(id string, config Config) appdgo.AppSpec {
	a := &app{config: config}
	ux, _ := fs.Sub(assets, "ux")
	return appdgo.AppSpec{Recreate: func() (appdgo.AppSpec, error) { return New(id, config), nil }, ID: id, Title: "Event service", Initialize: a.initialize, HTTP: a.handleHTTP, PrepareConfig: a.prepareConfig, UX: ux}
}

func (a *app) initialize(c *appdgo.AppContext) error {
	if err := c.AddCount("invocations_total", "Service invocations attempted by this app."); err != nil {
		return err
	}
	if err := c.AddCount("service_invocation_failures_total", "Service invocations rejected at submission or not acknowledged by Home Assistant."); err != nil {
		return err
	}
	if a.config.Schedule != nil {
		if _, err := c.RegisterSchedule(*a.config.Schedule, func(c *appdgo.AppContext, event appdgo.ScheduleEvent) {
			if event.State == "on" {
				a.call(c)
			}
		}); err != nil {
			return err
		}
	}

	if _, err := c.ListenEvent(appdgo.EventSpec{Type: a.config.EventType}, a.onEvent); err != nil {
		return err
	}
	if a.config.At != "" {
		_, err := c.RunIt(a.config.At, a.onTimer)
		return err
	}
	return nil
}

func (a *app) onEvent(c *appdgo.AppContext, _ appdgo.Event)      { a.call(c) }
func (a *app) onTimer(c *appdgo.AppContext, _ appdgo.TimerEvent) { a.call(c) }

func (a *app) call(c *appdgo.AppContext) (appdgo.OperationHandle, error) {
	if err := c.Inc("invocations_total", 1); err != nil {
		return "", err
	}
	a.invocations++
	handle, err := c.CallService(appdgo.ServiceCall{
		Domain: a.config.Domain, Service: a.config.Service,
		Target: map[string]any{"entity_id": a.config.EntityID},
	}, a.completed)
	if err != nil {
		_ = c.Inc("service_invocation_failures_total", 1)
		c.LogError("service admission failed", err)
		return "", err
	}
	a.lastOperation = handle
	a.lastStatus = "queued"
	return handle, nil
}

func (a *app) completed(c *appdgo.AppContext, result appdgo.OperationResult) {
	if result.Status != "acknowledged" {
		_ = c.Inc("service_invocation_failures_total", 1)
	}
	if appdgo.OperationHandle(result.ID) == a.lastOperation {
		a.lastStatus = result.Status
	}
	c.Log("service result %s: %s (app invocations: %d)", result.ID, result.Status, a.invocations)
}

// prepareConfig decodes an independent candidate. The installer only assigns it.
func (a *app) prepareConfig(raw json.RawMessage) (func(), error) {
	var next Config
	if err := appdgo.DecodeConfig(raw, &next); err != nil {
		return nil, err
	}
	return func() { a.config = next }, nil
}
