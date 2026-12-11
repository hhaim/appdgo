package alarm

import (
	"appdgo"
	"fmt"
	"time"
)

type motionConfirmation struct {
	first  motionDecision
	until  time.Time
	seen   map[string]struct{}
	expiry appdgo.OneShotTimer
}

func (a *alarmApp) confirmFallback(c *appdgo.AppContext, lane *policyState, now time.Time, motion motionDecision) (motionDecision, bool) {
	needsConfirmation := motion.fallback && motion.level != "L0"
	required := a.cfg.UnexpectedMotionMinSensors
	if required == 1 {
		if needsConfirmation {
			motion.confirmingSensors = 1
		}
		return motion, true
	}
	if check := lane.confirmation; check != nil {
		if !now.Before(check.until) {
			a.clearMotionConfirmation(c, lane)
		} else {
			check.seen[motion.entity] = struct{}{}
			if count := len(check.seen); count >= required {
				confirmed := check.first
				confirmed.confirmingSensors = count
				confirmed.reason += fmt.Sprintf(" · Confirmed by %d PIRs", count)
				a.clearMotionConfirmation(c, lane)
				return confirmed, true
			}
		}
	}
	if !needsConfirmation {
		return motion, true
	}
	if lane.confirmation == nil {
		a.startMotionConfirmation(c, lane, now, motion)
	}
	return motion, false
}

func (a *alarmApp) startMotionConfirmation(c *appdgo.AppContext, lane *policyState, now time.Time, motion motionDecision) {
	window := a.cfg.confirmationWindow
	check := &motionConfirmation{
		first: motion,
		until: now.Add(window),
		seen:  map[string]struct{}{motion.entity: {}},
	}
	lane.confirmation = check
	c.Log("alarm awaiting PIR confirmation mode=%s zone=%s entity=%s required=%d window=%s", lane.mode, motion.zone,
		motion.entity, a.cfg.UnexpectedMotionMinSensors, window)
	if err := check.expiry.Start(c, window, func(c *appdgo.AppContext) {
		if lane.confirmation == check {
			lane.confirmation = nil
			c.Log("alarm PIR confirmation expired mode=%s count=%d", lane.mode, len(check.seen))
		}
	}); err != nil {
		a.fail(c, "start alarm PIR confirmation timer", err)
	}
}

func (a *alarmApp) clearMotionConfirmation(c *appdgo.AppContext, lane *policyState) {
	check := lane.confirmation
	if check == nil {
		return
	}
	lane.confirmation = nil
	if _, err := check.expiry.Cancel(c); err != nil {
		a.fail(c, "cancel alarm PIR confirmation timer", err)
	}
}

type policyMotionCount struct {
	Pending       int `json:"pending"`
	LastConfirmed int `json:"last_confirmed,omitempty"`
}

func (lane *policyState) motionCount(now time.Time) policyMotionCount {
	var count policyMotionCount
	if check := lane.confirmation; check != nil && now.Before(check.until) {
		count.Pending = len(check.seen)
	}
	if lane.decision != nil {
		count.LastConfirmed = lane.decision.confirmingSensors
	}
	return count
}
