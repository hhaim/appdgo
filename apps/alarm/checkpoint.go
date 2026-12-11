package alarm

import (
	"appdgo"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type checkpoint struct {
	Mask     int64  `json:"mask,omitempty"`
	Incident string `json:"incident,omitempty"`
}

func (s checkpoint) maskUntil() time.Time { return time.UnixMilli(s.Mask) }

func parseCheckpoint(raw []byte) (checkpoint, error) {
	var saved checkpoint
	if len(raw) == 0 {
		return saved, nil
	}
	if raw[0] != '{' || appdgo.DecodeConfig(raw, &saved) != nil || saved.Mask < 0 ||
		(saved.Incident != "" && (!strings.HasPrefix(saved.Incident, "alarm-") || len(saved.Incident) > 64)) {
		return checkpoint{}, errors.New("invalid alarm checkpoint")
	}
	return saved, nil
}

func (a *alarmApp) loadCheckpoint(c *appdgo.AppContext) {
	a.stateAttempts++
	err := c.LoadAppState(func(c *appdgo.AppContext, raw json.RawMessage, err error) {
		if err != nil {
			a.retryCheckpoint(c, err, a.loadCheckpoint)
			return
		}
		committed := raw != nil
		if !committed && a.cfg.Policy.StateEntity != "" {
			legacy, _ := c.GetState(a.cfg.Policy.StateEntity)
			if !legacy.Usable {
				a.retryCheckpoint(c, errors.New("legacy checkpoint unavailable for migration"), a.loadCheckpoint)
				return
			}
			raw = json.RawMessage(legacy.Value)
		}
		saved, err := parseCheckpoint(raw)
		if err != nil {
			a.retryCheckpoint(c, err, a.loadCheckpoint)
			return
		}
		a.stateSaved, a.stateCommitted, a.stateLoaded = saved, committed, true
		a.stateAttempts = 0
		saved.Mask = max(saved.Mask, a.checkpoint.Mask)
		now, _ := c.Now()
		if saved.maskUntil().After(now) {
			a.masked = true
			a.recordSharedMode(c, now, masked, "Restored manual mask")
			c.Log("alarm restored mask until=%s", saved.maskUntil().Format(time.RFC3339))
		} else {
			saved.Mask = 0
			a.recordSharedMode(c, now, disarmed, "Startup")
		}
		a.checkpoint = saved
		if saved.Incident != "" {
			a.incidentClearDetails = "Alarm disarmed during startup reconciliation."
			c.Log("alarm recovered incident key=%s; awaiting confirmed siren OFF", saved.Incident)
		}
		a.checkpointReady(c)
	})
	if err != nil {
		a.retryCheckpoint(c, err, a.loadCheckpoint)
	}
}

func (a *alarmApp) checkpointMatches() bool {
	return a.stateCommitted && a.stateSaved == a.checkpoint
}

func (a *alarmApp) checkpointReady(c *appdgo.AppContext) {
	a.syncCheckpoint(c)
	a.sendPendingIncident(c)
	a.maybeStopIncident(c)
	a.evaluate(c)
}

func (a *alarmApp) syncCheckpoint(c *appdgo.AppContext) {
	if !a.stateLoaded || a.savingState || a.checkpointMatches() {
		return
	}
	desired := a.checkpoint
	if a.stateWrite != desired {
		a.stateWrite, a.stateAttempts = desired, 0
		_, _ = a.stateRetry.Cancel(c)
	}
	if a.stateRetry.Active() || a.stateAttempts >= 3 {
		return
	}
	a.stateAttempts++
	body, _ := json.Marshal(desired)
	a.savingState = true
	_, err := c.SaveAppState(body, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		a.savingState = false
		if result.Status != "completed" {
			a.retryCheckpoint(c, operationError(result), a.syncCheckpoint)
			return
		}
		a.stateSaved, a.stateCommitted, a.stateAttempts = desired, true, 0
		c.Log("alarm checkpoint committed mask_active=%t incident_active=%t", desired.Mask != 0, desired.Incident != "")
		a.checkpointReady(c)
	})
	if err != nil {
		a.savingState = false
		a.retryCheckpoint(c, err, a.syncCheckpoint)
	}
}

func (a *alarmApp) retryCheckpoint(c *appdgo.AppContext, err error, retry func(*appdgo.AppContext)) {
	_ = c.Inc("checkpoint_failures_total", 1)
	a.fail(c, "alarm SQLite checkpoint", err)
	if a.stateAttempts < 3 {
		if err := a.stateRetry.Start(c, 2*time.Second, retry); err != nil {
			a.fail(c, "retry alarm checkpoint", err)
		}
	}
}
