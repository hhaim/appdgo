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
	cfg        configuration
	day, night policyState
	masked     bool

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

	history         map[string][]zoneChange
	historyEvents   []historyEvent
	presenceHistory []presenceChange
	entryStep       int
	entryUntil      time.Time

	alert                alertPhase
	alertOwner           *policyState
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

type policyState struct {
	mode          alarmMode
	armed         bool
	alerting      bool
	disarmedAt    time.Time
	path          []zoneMotion
	pathPositions map[pathPosition]struct{}
	maskedZones   map[string]bool
	decision      *alarmDecision
	confirmation  *motionConfirmation
}

func (a *alarmApp) initialize(c *appdgo.AppContext) error {
	if err := c.SetPublishedState("day_armed", "off"); err != nil {
		return err
	}
	if err := c.SetPublishedState("night_armed", "off"); err != nil {
		return err
	}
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
	a.recordPresence(c, now)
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
	if a.masked {
		until := a.checkpoint.maskUntil()
		if now.Before(until) {
			a.scheduleEvaluation(c, now, until)
			return
		}
		a.checkpoint.Mask = 0
		a.syncCheckpoint(c)
		a.masked = false
		a.recordSharedMode(c, now, disarmed, "Mask expired")
		a.resetQualification()
		c.Log("alarm mask expired; starting fresh qualification")
	}
	if !a.automaticAllowed(c) || (!a.isArmed() && !a.readyToArm(c)) {
		a.resetQualification()
		a.scheduleEvaluation(c, now, time.Time{})
		return
	}

	var deadline time.Time
	for _, lane := range []*policyState{&a.day, &a.night} {
		resetAt := lane.pathResetAt(a.quietSince, a.modePolicy(lane).PathQuietSeconds)
		if !resetAt.IsZero() && !now.Before(resetAt) {
			lane.resetPaths()
			if lane == &a.day {
				a.entryStep = 0
			}
			c.Log("alarm zone paths and masks reset mode=%s quiet_seconds=%d", lane.mode, a.modePolicy(lane).PathQuietSeconds)
		}
	}
	if a.allClear(c) {
		if a.quietSince.IsZero() {
			a.quietSince = now
		}
	} else {
		a.quietSince = time.Time{}
	}
	if !a.day.armed && value(c, a.cfg.Policy.Household) == "not_home" {
		if a.awaySince.IsZero() {
			a.awaySince = now
		}
	} else {
		a.awaySince = time.Time{}
	}

	if !a.quietSince.IsZero() && a.readyToArm(c) {
		if a.inNight(now) {
			if a.cfg.Policy.OvernightEntry != nil {
				deadline = a.qualify(c, &a.day, now, time.Time{}, "Overnight entry policy qualified")
				deadline = earlier(deadline, a.qualify(c, &a.night, now, time.Time{}, "Night window open and PIRs clear"))
			} else if !a.isArmed() {
				deadline = a.qualify(c, &a.night, now, time.Time{}, "Night window open and PIRs clear")
			}
		} else if !a.night.armed && !a.awaySince.IsZero() {
			deadline = a.qualify(c, &a.day, now, a.awaySince, "Household away and PIRs clear")
		}
	}
	for _, lane := range []*policyState{&a.day, &a.night} {
		deadline = earlier(deadline, lane.pathResetAt(a.quietSince, a.modePolicy(lane).PathQuietSeconds))
	}
	a.scheduleEvaluation(c, now, deadline)
}

func earlier(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

func (a *alarmApp) qualify(c *appdgo.AppContext, lane *policyState, now, awaySince time.Time, reason string) time.Time {
	if lane.armed {
		return time.Time{}
	}
	quiet := a.quietSince
	if lane.disarmedAt.After(quiet) {
		quiet = lane.disarmedAt
	}
	clearAt := quiet.Add(a.cfg.duration("all_clear_seconds"))
	if !awaySince.IsZero() {
		if awayAt := awaySince.Add(a.cfg.duration("away_seconds")); awayAt.After(clearAt) {
			clearAt = awayAt
		}
	}
	if now.Before(clearAt) {
		return clearAt
	}
	a.arm(c, lane, reason)
	return time.Time{}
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
	c.Log("alarm next evaluation mode=%s at=%s", a.mode(), at.Format(time.RFC3339))
}

func (a *alarmApp) resetQualification() {
	a.quietSince, a.awaySince = time.Time{}, time.Time{}
}

func (a *alarmApp) isArmed() bool { return a.day.armed || a.night.armed }

func (a *alarmApp) mode() alarmMode {
	if a.masked {
		return masked
	}
	if a.night.armed {
		return armedNight
	}
	if a.day.armed {
		return armedDay
	}
	return disarmed
}

func (p *policyState) pathResetAt(quietSince time.Time, seconds int) time.Time {
	if !p.armed || quietSince.IsZero() || (len(p.maskedZones) == 0 && (p.alerting || len(p.path) == 0)) {
		return time.Time{}
	}
	return quietSince.Add(time.Duration(seconds) * time.Second)
}

func (p *policyState) resetPaths() {
	clear(p.pathPositions)
	clear(p.maskedZones)
	if !p.alerting {
		p.path, p.decision = nil, nil
	}
}

func (a *alarmApp) modePolicy(lane *policyState) modeConfig {
	if lane == &a.night {
		return a.cfg.Policy.Night
	}
	return a.cfg.Policy.Day
}

func (a *alarmApp) arm(c *appdgo.AppContext, lane *policyState, reason string) {
	a.flushArrivalNotice(c, "")
	lane.armed = true
	a.publishArmed(c, lane)
	lane.resetPaths()
	_ = c.Inc("arms_total", 1)
	now, _ := c.Now()
	person := a.lastDeparture
	if a.cfg.Policy.OvernightEntry != nil && a.inNight(now) {
		person = ""
	}
	c.Log("alarm disarmed -> %s reason=%s attributed=%t", lane.mode, reason, person != "")
	a.recordPolicyMode(c, now, lane.mode, lane.mode, reason, person)
	a.modeNotice(c, now, lane.mode, true, reason, person)
}

func (a *alarmApp) disarm(c *appdgo.AppContext, lane *policyState, next alarmMode, event, reason, person string) {
	if !lane.armed {
		return
	}
	now, _ := c.Now()
	lane.armed, lane.disarmedAt = false, now
	a.publishArmed(c, lane)
	a.recordPolicyMode(c, now, lane.mode, next, reason, person)
	_ = c.Inc("disarms_total", 1)
	c.Log("alarm %s -> %s reason=%s attributed=%t", lane.mode, next, reason, person != "")
	a.clearMotionConfirmation(c, lane)
	a.releaseAlert(c, lane, reason)
	lane.resetPaths()
	if lane == &a.day {
		a.entryStep, a.entryUntil = 0, time.Time{}
		a.awaySince = time.Time{}
	}
	if !a.isArmed() {
		a.resetQualification()
	}
	if event == householdArrived && person == "" && a.waitForArrivalNotice(c, now, lane.mode, reason) {
		return
	}
	a.modeNotice(c, now, lane.mode, false, reason, person)
}

func (a *alarmApp) publishArmed(c *appdgo.AppContext, lane *policyState) {
	key, state := "day_armed", "off"
	if lane.mode == armedNight {
		key = "night_armed"
	}
	if lane.armed {
		state = "on"
	}
	if err := c.SetPublishedState(key, state); err != nil {
		a.fail(c, "publish alarm armed state", err)
	}
}

func (a *alarmApp) disarmForEvent(c *appdgo.AppContext, event, person string) {
	if !a.isArmed() || !a.automaticAllowed(c) {
		return
	}
	now, _ := c.Now()
	inNight := a.inNight(now)
	if event == householdArrived && a.cfg.Policy.OvernightEntry != nil && inNight {
		return
	}
	for _, lane := range []*policyState{&a.day, &a.night} {
		if !lane.armed {
			continue
		}
		for _, tree := range a.modePolicy(lane).Trees {
			if tree.When.matches(event, inNight) {
				a.disarm(c, lane, disarmed, event, tree.Reason, person)
				break
			}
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
	a.deferredNightClose = false
	a.disarmForEvent(c, nightWindowClosed, "")
	if a.cfg.Policy.OvernightEntry != nil {
		a.entryStep, a.entryUntil = 0, time.Time{}
		if value(c, a.cfg.Policy.Household) == "home" {
			a.disarm(c, &a.day, disarmed, "", "Overnight entry policy ended", "")
		}
	}
}

func (a *alarmApp) hebrewCalendarChanged(c *appdgo.AppContext, event appdgo.StateChange) {
	if !a.automaticAllowed(c) {
		c.Log("alarm automation paused calendar=%q usable=%t", event.New.Value, event.New.Usable)
		if a.alert == alertDelay || a.alert == alertBell {
			a.cancelWarning(c, "Shabbat or unavailable calendar")
		}
		a.clearMotionConfirmation(c, &a.day)
		a.clearMotionConfirmation(c, &a.night)
		a.day.resetPaths()
		a.night.resetPaths()
		a.entryStep, a.entryUntil = 0, time.Time{}
	} else {
		c.Log("alarm automation resumed")
		if a.deferredArrival != nil && value(c, a.cfg.Policy.Household) == "home" {
			a.disarmForEvent(c, householdArrived, *a.deferredArrival)
		}
		a.deferredArrival = nil
		if a.deferredNightClose {
			a.deferredNightClose = false
			a.checkNightEnd(c)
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
	a.masked = true
	a.disarm(c, &a.day, masked, "", "Manual mask applied", "")
	a.disarm(c, &a.night, masked, "", "Manual mask applied", "")
	a.recordSharedMode(c, now, masked, "Manual mask applied")
	a.syncCheckpoint(c)
	a.resetQualification()
	a.evaluate(c)
}

func (a *alarmApp) fail(c *appdgo.AppContext, message string, err error) {
	a.lastError = fmt.Sprintf("%s: %v", message, err)
	c.LogError(message, err)
}
