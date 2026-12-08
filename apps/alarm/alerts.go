package alarm

import (
	"appdgo"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"time"
)

type alertPhase string

const (
	alertIdle     alertPhase = ""
	alertDelay    alertPhase = "delay"
	alertBell     alertPhase = "bell"
	alertIncident alertPhase = "incident"
)

type zoneMotion struct {
	Zone string `json:"zone"`
	Time string `json:"time"`
}
type pathPosition struct {
	path int
	step int
}

type alarmDecision struct {
	Level  int    `json:"level"`
	Reason string `json:"reason"`
	Time   string `json:"time"`
}

func (a *alarmApp) pirChanged(c *appdgo.AppContext, zone string, event appdgo.StateChange) {
	now, _ := c.Now()
	a.recordZone(c, zone, now)
	a.evaluate(c)
	if !a.isArmed() || !a.automaticAllowed(c) || a.alert != alertIdle ||
		!event.Old.Usable || event.Old.Value != "off" || !event.New.Usable || event.New.Value != "on" {
		return
	}
	level, reason, wasMasked := a.pathLevel(zone)
	if !wasMasked {
		if len(a.path) == 65 {
			a.path = a.path[1:]
		}
		a.path = append(a.path, zoneMotion{Zone: zone, Time: now.Format(time.TimeOnly)})
		_ = c.Inc("motion_steps_total", 1)
	}
	a.decision = &alarmDecision{Level: int(level[1] - '0'), Reason: reason, Time: now.Format(time.TimeOnly)}
	c.Log("alarm PIR motion mode=%s entity=%s zone=%s level=%s active_paths=%d reason=%s", a.mode, event.EntityID, zone, level, len(a.pathPositions), reason)
	switch level {
	case "L1", "L2":
		a.addHistoryEvent(historyEvent{At: now, Level: a.decision.Level, Zone: zone, Entity: event.EntityID, Reason: reason})
		prefs := a.notifySettings()
		if (level == "L1" && !prefs.L1) || (level == "L2" && !prefs.L2) {
			return
		}
		info := a.cfg.Levels[level].PageFire
		a.routeInfo(c, appdgo.PageFireEvent{
			EventID: rand.Text(), IncidentKey: "alarm-zone", Event: "info", Severity: info.Severity,
			Summary: fmt.Sprintf("Alarm %s %s", a.mode, level), Details: a.alertDetails(c, reason),
		})
	case "L3":
		a.startWarning(c)
		if a.alert == alertDelay {
			reason += " · Silent delay started"
		}
		a.addHistoryEvent(historyEvent{At: now, Level: a.decision.Level, Zone: zone, Entity: event.EntityID, Reason: reason})
	}
}

func (a *alarmApp) pathLevel(zone string) (level, reason string, wasMasked bool) {
	policy := a.modePolicy()
	wasMasked = a.maskedZones[zone]
	next := make(map[pathPosition]struct{})
	var expected []string
	consider := func(position pathPosition) {
		path := policy.Paths[position.path]
		step := path[position.step]
		if slices.Contains(step.Zones, zone) {
			level = max(level, step.Level)
			for _, member := range step.Zones {
				a.maskedZones[member] = true
			}
			if position.step+1 < len(path) {
				next[pathPosition{path: position.path, step: position.step + 1}] = struct{}{}
			}
			return
		}
		if position.step != 0 {
			next[position] = struct{}{}
		}
		for _, option := range step.Zones {
			if !slices.Contains(expected, option) {
				expected = append(expected, option)
			}
		}
	}
	for index := range policy.Paths {
		consider(pathPosition{path: index})
	}
	for position := range a.pathPositions {
		consider(position)
	}
	a.pathPositions = next
	if wasMasked {
		return "L0", "Masked zone " + zone, true
	}
	if level != "" {
		return level, "Matched zone " + zone, false
	}
	if len(expected) != 0 {
		slices.Sort(expected)
		return policy.Default, fmt.Sprintf("Expected %s, observed %s", strings.Join(expected, " or "), zone), false
	}
	return policy.Default, "Unexpected zone " + zone, false
}

func (a *alarmApp) startWarning(c *appdgo.AppContext) {
	if err := a.alertTimer.Start(c, a.cfg.delay, a.startBell); err != nil {
		a.fail(c, "start alarm silent delay", err)
		return
	}
	a.alert = alertDelay
	c.Log("alarm L3 silent delay started duration=%s", a.cfg.delay)
}

func (a *alarmApp) startBell(c *appdgo.AppContext) {
	if a.alert != alertDelay || !a.isArmed() || !a.automaticAllowed(c) {
		a.cancelWarning(c, "Bell guard no longer satisfied")
		return
	}
	if err := a.alertTimer.Start(c, a.cfg.bell, a.startSiren); err != nil {
		a.fail(c, "start alarm bell timer", err)
		a.cancelWarning(c, "Bell timer unavailable")
		return
	}
	a.alert = alertBell
	c.Log("alarm L3 bell phase duration=%s", a.cfg.bell)
	a.requestOutput(c, a.cfg.Policy.Outputs.Bell, "turn_on")
}

func (a *alarmApp) startSiren(c *appdgo.AppContext) {
	if a.alert != alertBell || !a.isArmed() || !a.automaticAllowed(c) {
		a.cancelWarning(c, "Siren guard no longer satisfied")
		return
	}
	p := a.cfg.Policy.Outputs
	a.alert = alertIncident
	a.verifyOff(c, a.bellOff, p.Bell, true)
	_ = c.Inc("escalations_total", 1)
	c.Log("alarm L3 siren phase limit=%s", a.cfg.siren)
	if err := a.alertTimer.Start(c, a.cfg.siren, func(c *appdgo.AppContext) {
		c.Log("alarm siren limit reached; incident remains open")
		a.verifyOff(c, a.sirenOff, p.Siren, true)
	}); err != nil {
		a.fail(c, "start siren cutoff timer", err)
	} else {
		a.requestOutput(c, p.Siren, "turn_on")
	}
	a.openIncident(c)
}

func (a *alarmApp) cancelWarning(c *appdgo.AppContext, reason string) {
	previous := a.alert
	if previous != alertDelay && previous != alertBell {
		return
	}
	a.alert = alertIdle
	_, _ = a.alertTimer.Cancel(c)
	_ = c.Inc("escalations_cancelled_total", 1)
	c.Log("alarm L3 cancelled during %s reason=%s", previous, reason)
	if previous == alertBell {
		a.verifyOff(c, a.bellOff, a.cfg.Policy.Outputs.Bell, true)
	}
}

func (a *alarmApp) clearAlert(c *appdgo.AppContext, reason string) {
	a.cancelWarning(c, reason)
	if a.alert != alertIncident {
		return
	}
	a.alert = alertIdle
	wasRunning, _ := a.alertTimer.Cancel(c)
	a.incidentClearDetails = a.alertDetails(c, reason)
	a.verifyOff(c, a.sirenOff, a.cfg.Policy.Outputs.Siren, wasRunning)
}

func (a *alarmApp) newOutputVerifier(entity string) (*appdgo.OffVerification, error) {
	return appdgo.NewOffVerification(entity, appdgo.EnsureOffOptions{
		RetryDelay: 2 * time.Second, MaxAttempts: 4, ConfirmOnRecovery: true,
		Request: func(c *appdgo.AppContext, check appdgo.OffCheck) {
			_ = c.Inc("output_off_requests_total", 1)
			c.Log("alarm requesting OFF entity=%s attempt=%d/4", entity, check.Attempts)
			a.requestOutput(c, entity, "turn_off")
		},
	}, func(c *appdgo.AppContext, result appdgo.EnsureOffResult) {
		if result.Err != nil {
			_ = c.Inc("output_off_failures_total", 1)
			a.fail(c, "alarm output verification "+entity, result.Err)
		}
		if entity == a.cfg.Policy.Outputs.Siren && result.Confirmed {
			a.maybeStopIncident(c)
		}
		if result.Confirmed {
			a.evaluate(c)
		}
	})
}

func (a *alarmApp) verifyOff(c *appdgo.AppContext, verifier *appdgo.OffVerification, entity string, force bool) {
	var err error
	if force {
		err = verifier.ForceTurnOff(c)
	} else {
		err = verifier.TurnOff(c)
	}
	if err != nil {
		_ = c.Inc("output_off_failures_total", 1)
		a.fail(c, "start alarm OFF verification "+entity, err)
	}
}

func (a *alarmApp) outputChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	if event.New.Usable && event.New.Value == "on" {
		p := a.cfg.Policy.Outputs
		c.Log("alarm output ON observed entity=%s phase=%s", event.EntityID, a.alert)
		if event.EntityID == p.Bell && a.alert != alertBell {
			a.verifyOff(c, a.bellOff, p.Bell, false)
		}
		if event.EntityID == p.Siren && (a.alert != alertIncident || !a.alertTimer.Active()) {
			a.verifyOff(c, a.sirenOff, p.Siren, false)
		}
	}
	if event.EntityID == a.cfg.Policy.Outputs.Siren && event.New.Usable && event.New.Value == "off" {
		a.maybeStopIncident(c)
	}
	a.evaluate(c)
}

func (a *alarmApp) requestOutput(c *appdgo.AppContext, entity, action string) {
	_, err := c.CallEntityService(entity, action, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "acknowledged" {
			a.fail(c, "alarm "+action+" "+entity, operationError(result))
		} else {
			c.Log("alarm HA acknowledged %s entity=%s", action, entity)
		}
	})
	if err != nil {
		a.fail(c, "alarm "+action+" "+entity, err)
	}
}

func operationError(result appdgo.OperationResult) error {
	return fmt.Errorf("%s: %s", result.Status, result.Error)
}

func (a *alarmApp) alertDetails(c *appdgo.AppContext, reason string) string {
	now, _ := c.Now()
	path := make([]string, 0, len(a.path))
	for _, step := range a.path {
		path = append(path, fmt.Sprintf("%s %s", step.Time, step.Zone))
	}
	return fmt.Sprintf("%s. %s. Path: %s", now.Format(time.RFC3339), reason, strings.Join(path, " → "))
}

func (a *alarmApp) modeNotice(c *appdgo.AppContext, at time.Time, mode alarmMode, armed bool, reason, person string) {
	if a.cfg.Notifications == nil && !a.cfg.Policy.PageFireOnStateChange {
		return
	}
	action, reference := "disarmed", "First resident to return"
	if armed {
		action, reference = "armed", "Last resident to leave"
	}
	details := fmt.Sprintf("%s. %s.", at.Format(time.RFC3339), reason)
	if person != "" {
		details += " " + reference + ": " + person + "."
	}
	a.routeInfo(c, appdgo.PageFireEvent{
		EventID: rand.Text(), IncidentKey: "alarm-mode", Event: "info", Severity: "low",
		Summary: fmt.Sprintf("Alarm %s (%s)", action, mode), Details: details,
	})
}

func (a *alarmApp) openIncident(c *appdgo.AppContext) {
	prefs := a.notifySettings()
	if !prefs.L3 {
		return
	}
	summary := fmt.Sprintf("Alarm triggered (%s)", a.mode)
	details := a.alertDetails(c, a.decision.Reason)
	if prefs.Telegram {
		_, _ = a.telegram(c, summary+"\n"+details)
	}
	if !prefs.PageFire {
		return
	}
	key := "alarm-" + rand.Text()
	a.incidentToStart = &appdgo.PageFireEvent{
		EventID: key + "-start", IncidentKey: key, Event: "start", Severity: "high",
		Summary: summary, Details: details,
	}
	a.checkpoint.Incident = key
	a.incidentStopAttempts = 0
	a.syncCheckpoint(c)
}

func (a *alarmApp) sendPendingIncident(c *appdgo.AppContext) {
	if a.incidentToStart == nil || !a.checkpointMatches() {
		return
	}
	event := *a.incidentToStart
	a.incidentToStart = nil
	if a.alert != alertIncident {
		a.forgetIncident(c)
		return
	}
	_, err := a.pageFire(c, event, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		a.incidentStartPending = false
		if result.Status == "failed" {
			a.forgetIncident(c)
			return
		}
		a.maybeStopIncident(c)
	})
	a.incidentStartPending = err == nil
	if err != nil {
		a.forgetIncident(c)
	}
}

func (a *alarmApp) forgetIncident(c *appdgo.AppContext) {
	a.checkpoint.Incident = ""
	a.syncCheckpoint(c)
	a.evaluate(c)
}

func (a *alarmApp) maybeStopIncident(c *appdgo.AppContext) {
	key := a.checkpoint.Incident
	if key == "" || !a.checkpointMatches() || a.isArmed() || a.incidentToStart != nil || a.incidentStartPending || a.incidentStopPending ||
		a.incidentStopRetry.Active() || a.incidentStopAttempts >= 3 || a.sirenOff.Active() ||
		value(c, a.cfg.Policy.Outputs.Siren) != "off" {
		return
	}
	a.incidentStopAttempts++
	event := appdgo.PageFireEvent{
		EventID: key + "-stop", IncidentKey: key, Event: "stop",
		Summary: "Alarm cleared", Details: a.incidentClearDetails,
	}
	_, err := a.pageFire(c, event, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		a.incidentStopPending = false
		if result.Status == "acknowledged" {
			a.forgetIncident(c)
			return
		}
		a.retryIncidentStop(c)
	})
	a.incidentStopPending = err == nil
	if err != nil {
		a.retryIncidentStop(c)
	}
}

func (a *alarmApp) retryIncidentStop(c *appdgo.AppContext) {
	if a.incidentStopAttempts >= 3 {
		return
	}
	if err := a.incidentStopRetry.Start(c, 5*time.Second, a.maybeStopIncident); err != nil {
		a.fail(c, "schedule PageFire stop retry", err)
	}
}

func (a *alarmApp) pageFire(c *appdgo.AppContext, event appdgo.PageFireEvent, done appdgo.Completion) (appdgo.OperationHandle, error) {
	label := "alarm PageFire " + event.Event + " " + event.IncidentKey
	id, err := c.NotifyPageFire(event, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status == "acknowledged" {
			c.Log("%s acknowledged", label)
			if event.Event == "info" {
				_ = c.Inc("pagefire_info_total", 1)
			}
		} else {
			_ = c.Inc("pagefire_failures_total", 1)
			a.fail(c, label, operationError(result))
		}
		if done != nil {
			done(c, result)
		}
	})
	if err != nil {
		_ = c.Inc("pagefire_failures_total", 1)
		a.fail(c, label, err)
	}
	return id, err
}
