package alarm

import (
	"appdgo"
	"fmt"
	"strings"
	"time"
)

type alarmMode string

const (
	disarmed   alarmMode = "Disarmed"
	armedDay   alarmMode = "Armed_day"
	armedNight alarmMode = "Armed_night"
	masked     alarmMode = "Masked"
)

type alarmApp struct {
	cfg  configuration
	mode alarmMode

	checkpoint     checkpoint
	stateSaved     checkpoint
	stateCommitted bool
	stateLoaded    bool
	savingState    bool
	stateWrite     checkpoint
	stateAttempts  int
	stateRetry     appdgo.OneShotTimer

	quietSince, awaySince time.Time
	evaluateTimer         appdgo.OneShotTimer
	evaluateAt            time.Time

	presenceEdge       residentEdge
	awayBegan          time.Time
	lastDeparture      string
	deferredArrival    *string
	deferredNightClose bool
	arrivalNotice      *arrivalNotice
	arrivalTimer       appdgo.OneShotTimer

	path          []zoneMotion
	pathPositions map[pathPosition]struct{}
	maskedZones   map[string]bool
	decision      *alarmDecision
	history       map[string][]zoneChange
	historyEvents []historyEvent

	alert                alertPhase
	alertTimer           appdgo.OneShotTimer
	bellOff, sirenOff    *appdgo.OffVerification
	incidentToStart      *appdgo.PageFireEvent
	incidentStartPending bool
	incidentStopPending  bool
	incidentClearDetails string
	incidentStopAttempts int
	incidentStopRetry    appdgo.OneShotTimer
	lastError            string
}

func (a *alarmApp) initialize(c *appdgo.AppContext) error {
	for _, counter := range []struct{ name, help string }{
		{"arms_total", "Automatic transitions into an armed mode."},
		{"disarms_total", "Transitions out of an armed mode."},
		{"masks_total", "Accepted manual mask presses."},
		{"motion_steps_total", "Distinct armed zone steps evaluated by the policy."},
		{"escalations_total", "L3 alerts that reached the siren phase."},
		{"escalations_cancelled_total", "L3 delay or bell phases cancelled before the siren."},
		{"output_off_requests_total", "Output OFF requests, including retries."},
		{"output_off_failures_total", "Output OFF verification failures."},
		{"pagefire_info_total", "Standalone PageFire info events acknowledged."},
		{"pagefire_failures_total", "PageFire submission or ingestion failures."},
		{"checkpoint_failures_total", "Alarm checkpoint read or write failures."},
	} {
		if err := c.AddCount(counter.name, counter.help); err != nil {
			return err
		}
	}
	p := a.cfg.Policy
	var err error
	a.bellOff, err = a.newOutputVerifier(p.Outputs.Bell)
	if err != nil {
		return err
	}
	a.sirenOff, err = a.newOutputVerifier(p.Outputs.Siren)
	if err != nil {
		return err
	}

	for entity, zone := range a.cfg.zoneByPIR {
		if err := listen(c, entity, func(c *appdgo.AppContext, change appdgo.StateChange) {
			a.pirChanged(c, zone, change)
		}); err != nil {
			return err
		}
	}
	if err := listen(c, p.Household, a.householdChanged); err != nil {
		return err
	}
	for _, entity := range p.People {
		if err := listen(c, entity, a.residentChanged); err != nil {
			return err
		}
	}
	for _, mask := range p.Masks {
		if err := a.listenMask(c, mask); err != nil {
			return err
		}
	}
	if p.SabathAware {
		// Reevaluate when the SDK's calendar state changes, including recovery.
		if err := listen(c, appdgo.HebcalEntity, a.hebrewCalendarChanged); err != nil {
			return err
		}
	}
	for _, entity := range []string{p.Outputs.Bell, p.Outputs.Siren} {
		if err := listen(c, entity, a.outputChanged); err != nil {
			return err
		}
	}
	if _, err := c.RunDaily(p.Night.Start, nil, func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
		a.evaluate(c)
	}); err != nil {
		return err
	}
	if _, err := c.RunDaily(p.Night.Stop, nil, func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
		a.checkNightEnd(c)
		a.evaluate(c)
	}); err != nil {
		return err
	}

	now, _ := c.Now()
	for _, zone := range a.cfg.zoneIDs {
		a.recordZone(c, zone, now)
	}
	c.Log("alarm initialized zones=%d PIRs=%d transition_info=%t; reconciling outputs and checkpoint",
		len(a.cfg.zoneIDs), len(a.cfg.zoneByPIR), p.PageFireOnStateChange)
	a.loadCheckpoint(c)
	a.verifyOff(c, a.bellOff, p.Outputs.Bell, false)
	a.verifyOff(c, a.sirenOff, p.Outputs.Siren, false)
	a.evaluate(c)
	return nil
}

func listen(c *appdgo.AppContext, entity string, callback appdgo.StateCallback) error {
	_, err := c.ListenState(appdgo.StateSpec{Entity: entity}, callback)
	return err
}

func value(c *appdgo.AppContext, entity string) string {
	state, _ := c.GetState(entity)
	if state.Usable {
		return state.Value
	}
	return ""
}

func (a *alarmApp) automaticAllowed(c *appdgo.AppContext) bool {
	if !a.cfg.Policy.SabathAware {
		return true
	}
	shabbat, err := c.IsSaturday()
	return err == nil && !shabbat
}

func (a *alarmApp) inNight(now time.Time) bool {
	clock := time.Duration(now.Hour())*time.Hour + time.Duration(now.Minute())*time.Minute +
		time.Duration(now.Second())*time.Second
	start, stop := a.cfg.nightStart, a.cfg.nightStop
	if start < stop {
		return start <= clock && clock < stop
	}
	return clock >= start || clock < stop
}

func (a *alarmApp) evaluate(c *appdgo.AppContext) {
	now, _ := c.Now()
	if a.mode == masked {
		until := a.checkpoint.maskUntil()
		if now.Before(until) {
			a.scheduleEvaluation(c, now, until)
			return
		}
		a.checkpoint.Mask = 0
		a.syncCheckpoint(c)
		a.mode = disarmed
		a.recordMode(now, disarmed, "Mask expired", "")
		a.resetQualification()
		c.Log("alarm mask expired; starting fresh qualification")
	}
	if !a.automaticAllowed(c) {
		a.resetQualification()
		a.scheduleEvaluation(c, now, time.Time{})
		return
	}
	if a.mode == disarmed && !a.readyToArm(c) {
		a.resetQualification()
		a.scheduleEvaluation(c, now, time.Time{})
		return
	}

	if resetAt := a.pathResetAt(); !resetAt.IsZero() && !now.Before(resetAt) {
		a.resetPaths()
		c.Log("alarm zone paths and masks reset mode=%s quiet_seconds=%d", a.mode, a.modePolicy().PathQuietSeconds)
	}
	if a.allClear(c) {
		if a.quietSince.IsZero() {
			a.quietSince = now
		}
	} else {
		a.quietSince = time.Time{}
	}
	if a.mode == disarmed && value(c, a.cfg.Policy.Household) == "not_home" {
		if a.awaySince.IsZero() {
			a.awaySince = now
		}
	} else {
		a.awaySince = time.Time{}
	}

	var deadline time.Time
	if !a.quietSince.IsZero() {
		clearAt := a.quietSince.Add(a.cfg.duration("all_clear_seconds"))
		switch {
		case a.isArmed():
			deadline = a.pathResetAt()
		case a.inNight(now):
			if now.Before(clearAt) {
				deadline = clearAt
			} else {
				a.arm(c, armedNight, "Night window open and PIRs clear")
			}
		case !a.awaySince.IsZero():
			awayAt := a.awaySince.Add(a.cfg.duration("away_seconds"))
			if awayAt.After(clearAt) {
				clearAt = awayAt
			}
			if now.Before(clearAt) {
				deadline = clearAt
			} else {
				a.arm(c, armedDay, "Household away and PIRs clear")
			}
		}
	}
	a.scheduleEvaluation(c, now, deadline)
}

func (a *alarmApp) readyToArm(c *appdgo.AppContext) bool {
	p := a.cfg.Policy
	return a.checkpointMatches() && a.checkpoint.Incident == "" &&
		!a.bellOff.Active() && !a.sirenOff.Active() &&
		value(c, p.Outputs.Bell) == "off" && value(c, p.Outputs.Siren) == "off"
}

func (a *alarmApp) allClear(c *appdgo.AppContext) bool {
	for entity := range a.cfg.zoneByPIR {
		if value(c, entity) != "off" {
			return false
		}
	}
	return true
}

func (a *alarmApp) scheduleEvaluation(c *appdgo.AppContext, now, at time.Time) {
	if a.evaluateAt.Equal(at) {
		return
	}
	a.evaluateAt = time.Time{}
	if at.IsZero() {
		if _, err := a.evaluateTimer.Cancel(c); err != nil {
			a.fail(c, "cancel alarm qualification timer", err)
		}
		return
	}
	err := a.evaluateTimer.Start(c, at.Sub(now), func(c *appdgo.AppContext) {
		a.evaluateAt = time.Time{}
		a.evaluate(c)
	})
	if err != nil {
		a.fail(c, "start alarm qualification timer", err)
		return
	}
	a.evaluateAt = at
	c.Log("alarm next evaluation mode=%s at=%s", a.mode, at.Format(time.RFC3339))
}

func (a *alarmApp) resetQualification() {
	a.quietSince, a.awaySince = time.Time{}, time.Time{}
}

func (a *alarmApp) isArmed() bool {
	return a.mode == armedDay || a.mode == armedNight
}

func (a *alarmApp) pathResetAt() time.Time {
	hasPath := len(a.maskedZones) > 0 || (a.alert == alertIdle && len(a.path) > 0)
	if !a.isArmed() || a.quietSince.IsZero() || !hasPath {
		return time.Time{}
	}
	return a.quietSince.Add(time.Duration(a.modePolicy().PathQuietSeconds) * time.Second)
}

func (a *alarmApp) resetPaths() {
	clear(a.pathPositions)
	clear(a.maskedZones)
	// Keep the trigger details until any active alert is cleared.
	if a.alert == alertIdle {
		a.path, a.decision = nil, nil
	}
}

func (a *alarmApp) modePolicy() modeConfig {
	if a.mode == armedNight {
		return a.cfg.Policy.Night
	}
	return a.cfg.Policy.Day
}

func (a *alarmApp) arm(c *appdgo.AppContext, mode alarmMode, reason string) {
	a.flushArrivalNotice(c, "")
	a.mode = mode
	a.resetPaths()
	_ = c.Inc("arms_total", 1)
	c.Log("alarm disarmed -> %s reason=%s attributed=%t", mode, reason, a.lastDeparture != "")
	now, _ := c.Now()
	a.recordMode(now, mode, reason, a.lastDeparture)
	a.modeNotice(c, now, mode, true, reason, a.lastDeparture)
}

func (a *alarmApp) disarm(c *appdgo.AppContext, next alarmMode, event, reason, person string) {
	if !a.isArmed() {
		return
	}
	now, _ := c.Now()
	previous := a.mode
	a.mode = next
	a.recordMode(now, next, reason, person)
	_ = c.Inc("disarms_total", 1)
	c.Log("alarm %s -> %s reason=%s attributed=%t", previous, next, reason, person != "")
	a.clearAlert(c, reason)
	a.resetPaths()
	a.resetQualification()
	a.deferredArrival = nil
	a.deferredNightClose = false
	if event == householdArrived && person == "" && a.waitForArrivalNotice(c, now, previous, reason) {
		return
	}
	a.modeNotice(c, now, previous, false, reason, person)
}

func (a *alarmApp) disarmForEvent(c *appdgo.AppContext, event, person string) {
	if !a.isArmed() || !a.automaticAllowed(c) {
		return
	}
	now, _ := c.Now()
	for _, tree := range a.modePolicy().Trees {
		if tree.When.matches(event, a.inNight(now)) {
			a.disarm(c, disarmed, event, tree.Reason, person)
			return
		}
	}
}

func (a *alarmApp) checkNightEnd(c *appdgo.AppContext) {
	now, _ := c.Now()
	if !a.isArmed() || a.inNight(now) {
		return
	}
	if !a.automaticAllowed(c) {
		a.deferredNightClose = true
		return
	}
	a.disarmForEvent(c, nightWindowClosed, "")
}

func (a *alarmApp) hebrewCalendarChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	if !a.automaticAllowed(c) {
		c.Log("alarm automation paused calendar=%q usable=%t", event.New.Value, event.New.Usable)
		if a.alert == alertDelay || a.alert == alertBell {
			a.cancelWarning(c, "Shabbat or unavailable calendar")
		}
		if a.alert == alertIdle {
			a.resetPaths()
		}
	} else {
		c.Log("alarm automation resumed")
		if a.deferredArrival != nil && value(c, a.cfg.Policy.Household) == "home" {
			a.disarmForEvent(c, householdArrived, *a.deferredArrival)
		}
		a.deferredArrival = nil
		if a.deferredNightClose {
			a.deferredNightClose = false
			a.disarmForEvent(c, nightWindowClosed, "")
		}
	}
	a.evaluate(c)
}

const maskHelperResetDelay = 3 * time.Second

func (a *alarmApp) listenMask(c *appdgo.AppContext, mask maskConfig) error {
	autoReset := strings.HasPrefix(mask.Entity, "input_boolean.")
	var reset appdgo.OneShotTimer
	scheduleReset := func(c *appdgo.AppContext) {
		if err := reset.Start(c, maskHelperResetDelay, func(c *appdgo.AppContext) {
			if value(c, mask.Entity) == "on" {
				a.requestOutput(c, mask.Entity, "turn_off")
			}
		}); err != nil {
			a.fail(c, "schedule alarm mask helper reset for "+mask.Entity, err)
		}
	}
	if autoReset && value(c, mask.Entity) == "on" {
		scheduleReset(c)
	}
	return listen(c, mask.Entity, func(c *appdgo.AppContext, change appdgo.StateChange) {
		if maskPressed(change) {
			a.applyMask(c, a.cfg.duration(mask.Timer))
		}
		if autoReset && change.New.Usable && change.New.Value == "on" && (!change.Old.Usable || change.Old.Value != "on") {
			scheduleReset(c)
		}
	})
}

func maskPressed(change appdgo.StateChange) bool {
	if !change.New.Usable {
		return false
	}
	if strings.HasPrefix(change.EntityID, "input_button.") {
		// HA reports an unpressed input_button as unknown until its first press.
		if !change.Old.Usable && (change.Old.Value != "unknown" || change.Old.Session != change.New.Session) {
			return false
		}
		_, err := time.Parse(time.RFC3339Nano, change.New.Value)
		return err == nil && change.Old.Value != change.New.Value
	}
	return change.Old.Usable && change.Old.Value == "off" && change.New.Value == "on"
}

func (a *alarmApp) applyMask(c *appdgo.AppContext, duration time.Duration) {
	now, _ := c.Now()
	until := now.Add(duration)
	if a.checkpoint.maskUntil().After(until) {
		until = a.checkpoint.maskUntil()
	}
	a.checkpoint.Mask = until.UnixMilli()
	_ = c.Inc("masks_total", 1)
	c.Log("alarm manual mask until=%s", until.Format(time.RFC3339))
	a.disarm(c, masked, "", "Manual mask applied", "")
	a.mode = masked
	a.recordMode(now, masked, "Manual mask applied", "")
	a.syncCheckpoint(c)
	a.resetQualification()
	a.evaluate(c)
}

func (a *alarmApp) fail(c *appdgo.AppContext, message string, err error) {
	a.lastError = fmt.Sprintf("%s: %v", message, err)
	c.LogError(message, err)
}
