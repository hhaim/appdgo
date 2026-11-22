// Package eventaction dispatches fixed Home Assistant actions from event data.
package eventaction

import (
	"appdgo"
	"fmt"
	"strings"
	"time"
)

type Config struct {
	EventType  string `json:"event_type"`
	EntityID   string `json:"entity_id"`
	MatchField string `json:"match_field,omitempty"`
	Rules      []Rule `json:"rules"`
}

type Rule struct {
	Value   string   `json:"value"`
	Actions []Action `json:"actions"`
}

type Action struct {
	Domain          string         `json:"domain"`
	Service         string         `json:"service"`
	TargetEntity    string         `json:"target_entity,omitempty"`
	Data            map[string]any `json:"data,omitempty"`
	DelaySeconds    int            `json:"delay_seconds,omitempty"`
	Repeat          int            `json:"repeat,omitempty"`
	IntervalSeconds int            `json:"interval_seconds,omitempty"`
}

type app struct {
	config        Config
	timer         appdgo.OneShotTimer
	activeActions []Action
	actionIndex   int
	repeated      int
	delayApplied  bool
}

func New(id string, config Config) (appdgo.AppSpec, error) {
	if err := validate(config); err != nil {
		return appdgo.AppSpec{}, err
	}
	config.Rules = append([]Rule(nil), config.Rules...)
	for i := range config.Rules {
		config.Rules[i].Actions = append([]Action(nil), config.Rules[i].Actions...)
	}
	a := &app{config: config}
	return appdgo.AppSpec{
		ID: id, Title: "Event action",
		Initialize: a.initialize,
		Recreate: func() (appdgo.AppSpec, error) {
			return New(id, config)
		},
	}, nil
}

func validate(config Config) error {
	if config.EventType == "" || config.EntityID == "" {
		return fmt.Errorf("event_type and entity_id are required")
	}
	if _, name, ok := strings.Cut(config.EntityID, "."); !ok || name == "" {
		return fmt.Errorf("entity_id must be a Home Assistant entity ID")
	}
	if len(config.Rules) == 0 || len(config.Rules) > 32 {
		return fmt.Errorf("rules must contain 1–32 entries")
	}
	if config.MatchField == "" && len(config.Rules) != 1 {
		return fmt.Errorf("match_field is required when configuring multiple rules")
	}
	if config.MatchField == "" && config.Rules[0].Value != "*" {
		return fmt.Errorf("the only rule without match_field must use wildcard value *")
	}
	seen := map[string]bool{}
	for _, rule := range config.Rules {
		if rule.Value == "" || seen[rule.Value] {
			return fmt.Errorf("rule values must be non-empty and unique")
		}
		seen[rule.Value] = true
		if len(rule.Actions) == 0 || len(rule.Actions) > 32 {
			return fmt.Errorf("each rule must contain 1–32 actions")
		}
		for _, action := range rule.Actions {
			if action.Domain == "" || action.Service == "" {
				return fmt.Errorf("action domain and service are required")
			}
			if action.TargetEntity != "" {
				if _, name, ok := strings.Cut(action.TargetEntity, "."); !ok || name == "" {
					return fmt.Errorf("action target_entity must be a Home Assistant entity ID")
				}
			}
			if action.Repeat < 0 || action.Repeat > 60 || action.DelaySeconds < 0 || action.DelaySeconds > 600 || action.IntervalSeconds < 0 || action.IntervalSeconds > 60 {
				return fmt.Errorf("action repeat, delay, or interval is outside its allowed range")
			}
		}
	}
	return nil
}

func (a *app) initialize(c *appdgo.AppContext) error {
	for name, help := range map[string]string{
		"events_matched_total":    "Configured events that matched this app instance.",
		"actions_requested_total": "Home Assistant service actions admitted for matching events.",
		"actions_failed_total":    "Home Assistant service actions that did not complete successfully.",
	} {
		if err := c.AddCount(name, help); err != nil {
			return err
		}
	}
	if _, err := c.ListenEvent(appdgo.EventSpec{Type: a.config.EventType}, a.onEvent); err != nil {
		return err
	}
	c.Log("Event action initialized event=%s entity_id=%s match_field=%s", a.config.EventType, a.config.EntityID, a.config.MatchField)
	return nil
}

func (a *app) onEvent(c *appdgo.AppContext, event appdgo.Event) {
	entityID, _ := event.Data["entity_id"].(string)
	if entityID != a.config.EntityID {
		return
	}
	matchValue := "*"
	if a.config.MatchField != "" {
		matchValue, _ = event.Data[a.config.MatchField].(string)
	}
	var selected *Rule
	for i := range a.config.Rules {
		rule := &a.config.Rules[i]
		if rule.Value == matchValue {
			selected = rule
			break
		}
	}
	if selected == nil {
		for i := range a.config.Rules {
			if a.config.Rules[i].Value == "*" {
				selected = &a.config.Rules[i]
				break
			}
		}
	}
	if selected == nil {
		c.Log("Event action ignored event=%s entity_id=%s %s=%q; no rule matched", a.config.EventType, entityID, a.config.MatchField, matchValue)
		return
	}
	if err := c.Inc("events_matched_total", 1); err != nil {
		c.LogError("cannot increment matched event counter", err)
	}
	if a.timer.Active() {
		if _, err := a.timer.Cancel(c); err != nil {
			c.LogError("cannot cancel previous event action sequence", err)
			return
		}
	}
	a.activeActions = selected.Actions
	a.actionIndex, a.repeated, a.delayApplied = 0, 0, false
	c.Log("Event action matched event=%s entity_id=%s rule=%s actions=%d", a.config.EventType, entityID, selected.Value, len(selected.Actions))
	a.runAction(c)
}

func (a *app) runAction(c *appdgo.AppContext) {
	if a.actionIndex >= len(a.activeActions) {
		a.activeActions = nil
		return
	}
	action := a.activeActions[a.actionIndex]
	if !a.delayApplied && action.DelaySeconds > 0 {
		a.delayApplied = true
		if err := a.timer.Start(c, time.Duration(action.DelaySeconds)*time.Second, a.runAction); err != nil {
			c.LogError("cannot schedule delayed event action", err)
			a.advanceAction(c)
		}
		return
	}

	target := map[string]any(nil)
	if action.TargetEntity != "" {
		target = map[string]any{"entity_id": action.TargetEntity}
	}
	_, err := c.CallService(appdgo.ServiceCall{
		Domain: action.Domain, Service: action.Service, Target: target, Data: action.Data,
	}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status == "completed" {
			return
		}
		if incErr := c.Inc("actions_failed_total", 1); incErr != nil {
			c.LogError("cannot increment failed action counter", incErr)
		}
		c.LogError(fmt.Sprintf("event action %s.%s result=%s", action.Domain, action.Service, result.Status), fmt.Errorf("%s", result.Error))
	})
	if err != nil {
		if incErr := c.Inc("actions_failed_total", 1); incErr != nil {
			c.LogError("cannot increment failed action counter", incErr)
		}
		c.LogError("event action service admission failed", err)
	} else {
		if incErr := c.Inc("actions_requested_total", 1); incErr != nil {
			c.LogError("cannot increment requested action counter", incErr)
		}
	}

	a.repeated++
	repeat := action.Repeat
	if repeat == 0 {
		repeat = 1
	}
	if a.repeated < repeat {
		if action.IntervalSeconds == 0 {
			a.runAction(c)
			return
		}
		if err := a.timer.Start(c, time.Duration(action.IntervalSeconds)*time.Second, a.runAction); err != nil {
			c.LogError("cannot schedule repeated event action", err)
			a.advanceAction(c)
		}
		return
	}
	a.advanceAction(c)
}

func (a *app) advanceAction(c *appdgo.AppContext) {
	a.actionIndex++
	a.repeated = 0
	a.delayApplied = false
	a.runAction(c)
}
