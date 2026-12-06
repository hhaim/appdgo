package solaredgemonitor

import (
	"appdgo"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type issueKind string

const (
	inverterFault      issueKind = "inverter_fault"
	gridIssue          issueKind = "grid_issue"
	missingTelemetry   issueKind = "missing_telemetry"
	lowDaytimeOutput   issueKind = "low_daytime_output"
	lowDailyYield      issueKind = "low_daily_yield"
	belowForecastYield issueKind = "below_forecast_yield"
)

var alertText = map[issueKind]string{
	gridIssue:        "SolarEdge reports an abnormal grid condition",
	missingTelemetry: "SolarEdge daytime telemetry unavailable",
	lowDaytimeOutput: "SolarEdge output stayed low in good daylight",
}

var recoveryText = map[issueKind]string{
	gridIssue:        "SolarEdge grid status returned to normal",
	missingTelemetry: "SolarEdge telemetry restored",
	lowDaytimeOutput: "SolarEdge daytime output recovered",
}

type issue struct {
	ID                string    `json:"id"`
	Kind              issueKind `json:"kind"`
	Priority          string    `json:"priority"`
	Summary           string    `json:"summary"`
	Details           string    `json:"details"`
	EscalationDetails string    `json:"escalation_details,omitempty"`
	RecoveryDetails   string    `json:"recovery_details,omitempty"`
	StartedAt         time.Time `json:"started_at"`
	ConditionSince    time.Time `json:"condition_since,omitzero"`
	EscalatedAt       time.Time `json:"escalated_at,omitzero"`
	RecoveredAt       time.Time `json:"recovered_at,omitzero"`
	Finding           bool      `json:"finding,omitempty"`
	Continuous        bool      `json:"continuous,omitempty"`
	SendNotifications bool      `json:"send_notifications,omitempty"`
	OpenRecorded      bool      `json:"open_recorded,omitempty"`
	StartSubmitted    bool      `json:"start_submitted,omitempty"`
	StopConfirmed     bool      `json:"stop_confirmed,omitempty"`
}

type dayCounts struct {
	Issues      int `json:"issues"`
	Escalations int `json:"escalations"`
}

type issueHistory struct {
	Recent   []*issue             `json:"recent"`
	Active   map[issueKind]*issue `json:"active"`
	Days     map[string]dayCounts `json:"days"`
	GapAt    time.Time            `json:"gap_at,omitzero"`
	Sequence uint64               `json:"sequence"`
}

func (h *issueHistory) initialize() {
	if h.Active == nil {
		h.Active = make(map[issueKind]*issue)
	}
	if h.Days == nil {
		h.Days = make(map[string]dayCounts)
	}
}

func firstDate(now time.Time) string {
	return localDate(now.AddDate(0, 0, -6))
}

func (h *issueHistory) prune(now time.Time) {
	start := firstDate(now)
	for date := range h.Days {
		if date < start || date > localDate(now) {
			delete(h.Days, date)
		}
	}
	for len(h.Recent) > 0 && localDate(h.Recent[len(h.Recent)-1].StartedAt.In(now.Location())) < start {
		h.Recent = h.Recent[:len(h.Recent)-1]
	}
}

func (h *issueHistory) count(now time.Time, escalation bool) {
	h.prune(now)
	date := localDate(now)
	totals := h.Days[date]
	if escalation {
		totals.Escalations++
	} else {
		totals.Issues++
	}
	h.Days[date] = totals
}

func (a *monitor) newIssue(c *appdgo.AppContext, kind issueKind, now time.Time, summary, details string) *issue {
	h := &a.history
	h.Sequence++
	row := &issue{
		ID:   fmt.Sprintf("%s-%d-%d", kind, now.UnixNano(), h.Sequence),
		Kind: kind, Priority: "mid", StartedAt: now, Summary: summary, Details: details,
		Continuous: true, SendNotifications: a.config.Notifications[kind],
	}
	h.count(now, false)
	h.Recent = append([]*issue{row}, h.Recent...)
	if len(h.Recent) > 5 {
		h.Recent = h.Recent[:5]
	}
	c.Inc("issues_detected_total", 1)
	return row
}

func (a *monitor) open(c *appdgo.AppContext, kind issueKind, now time.Time, summary, details string) *issue {
	row := a.newIssue(c, kind, now, summary, details)
	a.history.Active[kind] = row
	return row
}

func (a *monitor) announce(c *appdgo.AppContext, row *issue) {
	row.OpenRecorded = true
	c.Log("%s. %s", row.Summary, row.Details)
	if row.SendNotifications && a.config.Notifications[row.Kind] {
		a.send(c, row, "start", "mid", row.Summary, row.Details, 0)
	}
}

func (a *monitor) finding(c *appdgo.AppContext, kind issueKind, now time.Time, summary, details string) {
	row := a.newIssue(c, kind, now, summary, details)
	row.Finding = true
	c.Log("%s. %s", summary, details)
	if row.SendNotifications {
		a.send(c, row, "info", "mid", summary, details, 0)
	}
}

func (a *monitor) recover(c *appdgo.AppContext, row *issue, now time.Time, summary string) {
	delete(a.history.Active, row.Kind)
	row.RecoveredAt = now
	if row.Continuous {
		start := row.ConditionSince
		if start.IsZero() {
			start = row.StartedAt
		}
		row.RecoveryDetails = fmt.Sprintf("Recovered after %s.", now.Sub(start).Round(time.Second))
	} else {
		row.RecoveryDetails = "Recovery confirmed. The full duration could not be observed."
	}
	if power, ok := measurement(read(c, a.config.Entities.Power), "W"); ok {
		row.RecoveryDetails += fmt.Sprintf(" AC output at recovery was %.0f W.", power)
	}
	if !row.EscalatedAt.IsZero() {
		row.RecoveryDetails += " This issue reached high priority."
	}
	c.Inc("issues_recovered_total", 1)
	c.Log("%s. %s", summary, row.RecoveryDetails)
	if row.StartSubmitted {
		a.send(c, row, "stop", "", summary, row.RecoveryDetails, 0)
	}
}

func (a *monitor) sendStop(c *appdgo.AppContext, row *issue) {
	summary := recoveryText[row.Kind]
	if row.Kind == inverterFault {
		summary = "SolarEdge inverter fault cleared"
	}
	a.send(c, row, "stop", "", summary, row.RecoveryDetails, 0)
}

func (a *monitor) send(c *appdgo.AppContext, row *issue, event, severity, summary, details string, attempt int) {
	if event != "stop" && (!a.config.Notifications[row.Kind] || !row.RecoveredAt.IsZero()) {
		return
	}
	retry := func(c *appdgo.AppContext, err error) {
		c.LogError(fmt.Sprintf("SolarEdge PageFire %s for %s attempt %d", event, row.Kind, attempt+1), err)
		if attempt < 2 && !errors.Is(err, appdgo.ErrNotReady) {
			if _, timerErr := c.RunIn(10*time.Second, func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
				a.send(c, row, event, severity, summary, details, attempt+1)
			}); timerErr != nil {
				c.LogError("Schedule SolarEdge PageFire retry", timerErr)
			}
		}
	}
	_, err := c.NotifyPageFire(appdgo.PageFireEvent{
		EventID: row.ID + "-" + event, IncidentKey: row.ID, Event: event, Severity: severity,
		Summary: summary, Details: details,
	}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "acknowledged" {
			retry(c, fmt.Errorf("%s: %s", result.Status, result.Error))
		} else if event == "stop" {
			row.StopConfirmed = true
		}
	})
	if err != nil {
		retry(c, err)
	} else if event == "start" {
		// Resolve even when the eventual start acknowledgement is lost.
		row.StartSubmitted = true
	}
}

func (a *monitor) checkpoint(now time.Time) (json.RawMessage, error) {
	a.history.prune(now)
	return json.Marshal(struct {
		History       issueHistory `json:"history"`
		EvaluatedDate string       `json:"evaluated_date,omitempty"`
	}{a.history, a.evaluatedDate()})
}

func (a *monitor) evaluatedDate() string {
	if a.day.Evaluated {
		return a.day.Date
	}
	return ""
}

func (a *monitor) restore(now, captured time.Time, payload json.RawMessage) error {
	var saved struct {
		History       issueHistory `json:"history"`
		EvaluatedDate string       `json:"evaluated_date"`
	}
	if err := json.Unmarshal(payload, &saved); err != nil {
		return err
	}
	a.history = saved.History
	a.history.initialize()
	for _, row := range a.history.Recent {
		if active := a.history.Active[row.Kind]; active != nil && active.ID == row.ID {
			a.history.Active[row.Kind] = row
		}
	}
	for _, row := range a.history.Active {
		row.Continuous = false
	}
	if captured.Before(now) {
		a.history.GapAt = captured
	}
	a.history.prune(now)
	if saved.EvaluatedDate == localDate(now) {
		a.day = productionDay{Date: saved.EvaluatedDate, Evaluated: true}
	}
	return nil
}
