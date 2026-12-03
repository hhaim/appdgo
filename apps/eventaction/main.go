// Package eventaction dispatches fixed Home Assistant actions from event data.
package eventaction

import (
	"appdgo"
	"fmt"
	"strings"
	"time"
)

type Config struct {
	Trigger    string `json:"trigger,omitempty"`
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
	if config.Trigger == "" {
		config.Trigger = "event"
	}
	if err := validate(config); err != nil {
		return appdgo.AppSpec{}, err
	}
	config.Rules = append([]Rule(nil), config.Rules...)
	for i := range config.Rules {
		config.Rules[i].Actions = append([]Action(nil), config.Rules[i].Actions...)
	}
	a := &app{config: config}
	spec := appdgo.AppSpec{
		ID: id, Title: "Event action",
		Initialize: a.initialize,
		Recreate: func() (appdgo.AppSpec, error) {
			return New(id, config)
		},
	}
	if config.Trigger == "state" {
		spec.ReadDependencies = []string{config.EntityID}
		spec.AllowUnavailableInputs = true
	}
	return spec, nil
}

func validate(config Config) error {
	switch config.Trigger {
	case "event":
		if strings.TrimSpace(config.EventType) == "" {
			return fmt.Errorf("event_type is required for an event trigger")
		}
	case "state":
		if config.EventType != "" || config.MatchField != "" {
			return fmt.Errorf("state triggers match the new state directly; omit event_type and match_field")
		}
	default:
		return fmt.Errorf("trigger must be event or state")
	}
	if _, name, ok := strings.Cut(config.EntityID, "."); !ok || name == "" {
		return fmt.Errorf("entity_id must be a Home Assistant entity ID")
	}
	if len(config.Rules) == 0 || len(config.Rules) > 32 {
		return fmt.Errorf("rules must contain 1–32 entries")
	}
	if config.Trigger == "event" && config.MatchField == "" && (len(config.Rules) != 1 || config.Rules[0].Value != "*") {
		return fmt.Errorf("an event trigger without match_field requires a single wildcard rule")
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
		"events_matched_total":    "Configured triggers that matched this app instance.",
		"actions_requested_total": "Home Assistant service actions admitted for matching events.",
		"actions_failed_total":    "Home Assistant service actions that did not complete successfully.",
	} {
		if err := c.AddCount(name, help); err != nil {
			return err
		}
	}
	if a.config.Trigger == "state" {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: a.config.EntityID}, a.onState); err != nil {
			return err
		}
	} else {
		if _, err := c.ListenEvent(appdgo.EventSpec{Type: a.config.EventType}, a.onEvent); err != nil {
			return err
		}
	}
	c.Log("Event action initialized trigger=%s entity_id=%s event=%s match_field=%s", a.config.Trigger, a.config.EntityID, a.config.EventType, a.config.MatchField)
	return nil
}

func (a *app) onState(c *appdgo.AppContext, change appdgo.StateChange) {
	if change.New.Usable && change.New.Value != "" {
		a.runRule(c, change.New.Value)
	}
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
	a.runRule(c, matchValue)
}

func (a *app) runRule(c *appdgo.AppContext, matchValue string) {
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
		c.Log("Event action ignored trigger=%s entity_id=%s value=%q; no rule matched", a.config.Trigger, a.config.EntityID, matchValue)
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
	c.Log("Event action matched trigger=%s entity_id=%s rule=%s actions=%d", a.config.Trigger, a.config.EntityID, selected.Value, len(selected.Actions))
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

	requestAction(c, action)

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

func requestAction(c *appdgo.AppContext, action Action) {
	message, hasMessage := action.Data["message"].(string)
	useHANotify := action.Domain == "notify" && action.Service == "notify" &&
		action.TargetEntity == "" && len(action.Data) == 1 && hasMessage
	done := func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status == "acknowledged" {
			return
		}
		if err := c.Inc("actions_failed_total", 1); err != nil {
			c.LogError("cannot increment failed action counter", err)
		}
		if !useHANotify {
			c.LogError(fmt.Sprintf("event action %s.%s result=%s", action.Domain, action.Service, result.Status), fmt.Errorf("%s", result.Error))
		}
	}
	var err error
	if useHANotify {
		_, err = c.HANotify(message, done)
	} else {
		call := appdgo.ServiceCall{Domain: action.Domain, Service: action.Service, Data: action.Data}
		if action.TargetEntity != "" {
			call.Target = map[string]any{"entity_id": action.TargetEntity}
		}
		_, err = c.CallService(call, done)
	}
	if err != nil {
		if incErr := c.Inc("actions_failed_total", 1); incErr != nil {
			c.LogError("cannot increment failed action counter", incErr)
		}
		if !useHANotify {
			c.LogError("event action service admission failed", err)
		}
		return
	}
	if err := c.Inc("actions_requested_total", 1); err != nil {
		c.LogError("cannot increment requested action counter", err)
	}
}
