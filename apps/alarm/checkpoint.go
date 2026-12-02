package alarm

import (
	"appdgo"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type checkpoint struct {
	Mask     int64  `json:"mask,omitempty"`
	Incident string `json:"incident,omitempty"`
}

func (s checkpoint) maskUntil() time.Time {
	return time.UnixMilli(s.Mask)
}

func parseCheckpoint(state appdgo.StateSnapshot) (checkpoint, error) {
	var saved checkpoint
	if !state.Usable {
		return saved, appdgo.ErrNotReady
	}
	if state.Value == "" {
		return saved, nil
	}
	if !strings.HasPrefix(state.Value, "{") || appdgo.DecodeConfig([]byte(state.Value), &saved) != nil ||
		saved.Mask < 0 || (saved.Incident != "" && (!strings.HasPrefix(saved.Incident, "alarm-") || len(saved.Incident) > 64)) {
		return checkpoint{}, fmt.Errorf("expected an empty helper or an alarm checkpoint object")
	}
	return saved, nil
}

func (a *alarmApp) loadCheckpoint(c *appdgo.AppContext) {
	if a.stateLoaded {
		return
	}
	state, _ := c.GetState(a.cfg.Policy.StateEntity)
	saved, err := parseCheckpoint(state)
	if err != nil {
		_ = c.Inc("checkpoint_failures_total", 1)
		a.fail(c, "load alarm checkpoint", err)
		return
	}
	now, _ := c.Now()
	saved.Mask = max(saved.Mask, a.checkpoint.Mask)
	if !saved.maskUntil().After(now) {
		saved.Mask = 0
	} else {
		a.mode = masked
		c.Log("alarm restored mask until=%s", saved.maskUntil().Format(time.RFC3339))
	}
	a.checkpoint, a.stateLoaded = saved, true
	if saved.Incident != "" {
		a.incidentClearDetails = "Alarm disarmed during startup reconciliation."
		c.Log("alarm recovered incident key=%s; awaiting confirmed siren OFF", saved.Incident)
	}
	a.syncCheckpoint(c)
}

func (a *alarmApp) checkpointChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	a.loadCheckpoint(c)
	if !event.Old.Usable && event.New.Usable {
		a.stateAttempts = 0
	}
	if event.New.Usable {
		if a.stateWrite != "" && event.New.Value == a.stateWrite && a.checkpointMatches(c) {
			c.Log("alarm checkpoint confirmed mask_active=%t incident_active=%t", a.checkpoint.Mask != 0, a.checkpoint.Incident != "")
		}
		a.syncCheckpoint(c)
	}
	a.maybeStopIncident(c)
	a.evaluate(c)
}

func (a *alarmApp) checkpointMatches(c *appdgo.AppContext) bool {
	state, _ := c.GetState(a.cfg.Policy.StateEntity)
	saved, err := parseCheckpoint(state)
	return err == nil && saved == a.checkpoint
}

func (a *alarmApp) syncCheckpoint(c *appdgo.AppContext) {
	if !a.stateLoaded || a.savingState {
		return
	}
	if a.checkpointMatches(c) {
		_, _ = a.stateRetry.Cancel(c)
		a.stateAttempts = 0
		return
	}
	entity := a.cfg.Policy.StateEntity
	state, _ := c.GetState(entity)
	if !state.Usable {
		return
	}
	body, _ := json.Marshal(a.checkpoint)
	if string(body) != a.stateWrite {
		a.stateWrite = string(body)
		a.stateAttempts = 0
	}
	if a.stateRetry.Active() || a.stateAttempts >= 3 {
		return
	}
	a.stateAttempts++
	a.savingState = true
	value := a.stateWrite
	_, err := c.CallService(appdgo.ServiceCall{
		Domain: "input_text", Service: "set_value",
		Target: map[string]any{"entity_id": entity}, Data: map[string]any{"value": value},
	}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		a.savingState = false
		if result.Status != "acknowledged" {
			a.checkpointFailure(c, operationError(result))
		}
		a.verifyCheckpointWrite(c, value)
	})
	if err != nil {
		a.savingState = false
		a.checkpointFailure(c, err)
		a.verifyCheckpointWrite(c, value)
	}
}

func (a *alarmApp) verifyCheckpointWrite(c *appdgo.AppContext, submitted string) {
	desired, _ := json.Marshal(a.checkpoint)
	if string(desired) != submitted || a.checkpointMatches(c) {
		a.syncCheckpoint(c)
		a.evaluate(c)
		return
	}
	err := a.stateRetry.Start(c, 2*time.Second, func(c *appdgo.AppContext) {
		if !a.checkpointMatches(c) && a.stateAttempts >= 3 {
			a.checkpointFailure(c, fmt.Errorf("state change was not confirmed after %d writes", a.stateAttempts))
			return
		}
		a.syncCheckpoint(c)
	})
	if err != nil {
		a.checkpointFailure(c, err)
	}
}

func (a *alarmApp) checkpointFailure(c *appdgo.AppContext, err error) {
	_ = c.Inc("checkpoint_failures_total", 1)
	a.fail(c, "persist alarm checkpoint", err)
}
