package watermonitor

import (
	"appdgo"
	"encoding/json"
	"net/http"
	"time"
)

const (
	volumeIssue   = "volume"
	durationIssue = "duration"
	leakIssue     = "leak"
	awayIssue     = "away"
	dailyIssue    = "daily"
	meterIssue    = "meter"

	durationRule   = "duration"
	normalRule     = "normal_volume"
	irrigationRule = "irrigation_volume"
	awayRule       = "away_volume"
	leakRule       = "leak"
	dailyRule      = "daily"

	notificationLimit = 50
)

type dashboardActivity struct {
	At       time.Time         `json:"at"`
	Kind     string            `json:"kind,omitempty"`
	Rule     string            `json:"rule,omitempty"`
	Message  string            `json:"message"`
	Channels map[string]string `json:"channels,omitempty"`
}

func (entry *dashboardActivity) delivery(channel, status string) {
	if entry != nil {
		entry.Channels[channel] = status
	}
}

// Keep exact daily counts separately from the capped list of notifications.
type dashboardHistory struct {
	since      time.Time
	lastGapEnd time.Time
	days       map[string]map[string]uint64
	recent     []*dashboardActivity
}

type savedHistory struct {
	Since      time.Time                    `json:"since"`
	LastGapEnd time.Time                    `json:"last_gap_end,omitzero"`
	Days       map[string]map[string]uint64 `json:"days"`
	Recent     []*dashboardActivity         `json:"recent"`
}

func (h *dashboardHistory) snapshot(now time.Time) (json.RawMessage, error) {
	first := firstHistoryDay(now.In(h.since.Location()))
	saved := savedHistory{Since: h.since, LastGapEnd: h.lastGapEnd, Days: make(map[string]map[string]uint64)}
	for day, counts := range h.days {
		if day >= first {
			saved.Days[day] = counts
		}
	}
	for _, entry := range h.recent {
		if entry.At.In(h.since.Location()).Format(time.DateOnly) >= first {
			saved.Recent = append(saved.Recent, entry)
		}
	}
	return json.Marshal(saved)
}

func (h *dashboardHistory) restore(now, capturedAt time.Time, payload json.RawMessage) error {
	var saved savedHistory
	if err := json.Unmarshal(payload, &saved); err != nil {
		return err
	}
	if saved.Since.IsZero() {
		return nil
	}
	h.since, h.days, h.lastGapEnd = saved.Since.In(now.Location()), saved.Days, saved.LastGapEnd
	if capturedAt.Before(now) {
		h.lastGapEnd = now
	}
	first := firstHistoryDay(now)
	for day := range h.days {
		if day < first {
			delete(h.days, day)
		}
	}
	for _, entry := range saved.Recent {
		if entry != nil && entry.At.In(now.Location()).Format(time.DateOnly) >= first {
			h.recent = append(h.recent, entry)
		}
	}
	return nil
}

func (h *dashboardHistory) record(c *appdgo.AppContext, kind, rule, message string) *dashboardActivity {
	now, _ := c.Now()
	entry := &dashboardActivity{At: now, Kind: kind, Rule: rule, Message: message, Channels: make(map[string]string)}
	if len(h.recent) == notificationLimit {
		copy(h.recent, h.recent[1:])
		h.recent = h.recent[:notificationLimit-1]
	}
	h.recent = append(h.recent, entry)
	if kind == "" {
		return entry
	}
	if h.days == nil {
		h.days = make(map[string]map[string]uint64)
	}
	now = now.In(h.since.Location())
	first := firstHistoryDay(now)
	for day := range h.days {
		if day < first {
			delete(h.days, day)
		}
	}
	today := now.Format(time.DateOnly)
	if h.days[today] == nil {
		h.days[today] = make(map[string]uint64)
	}
	h.days[today][kind]++
	return entry
}

func firstHistoryDay(now time.Time) string {
	return now.AddDate(0, 0, -6).Format(time.DateOnly)
}

type dashboardMetric struct {
	Value *int64 `json:"value"`
	Limit uint64 `json:"limit"`
	State string `json:"state,omitempty"`
}

type dashboardSnapshot struct {
	AsOf          time.Time                  `json:"as_of"`
	Timezone      string                     `json:"timezone"`
	HistoryZone   string                     `json:"history_timezone"`
	HistorySince  time.Time                  `json:"history_since"`
	HistoryGapEnd time.Time                  `json:"history_gap_end,omitzero"`
	Meter         string                     `json:"meter"`
	MeterState    string                     `json:"meter_state"`
	LastReadingAt *time.Time                 `json:"last_reading_at"`
	BurstStarted  *time.Time                 `json:"burst_started_at"`
	FlowStarted   *time.Time                 `json:"flow_started_at"`
	BurstLiters   *int64                     `json:"burst_liters"`
	Presence      string                     `json:"presence"`
	Irrigation    string                     `json:"irrigation"`
	Progress      map[string]dashboardMetric `json:"progress"`
	OpenIssues    []*dashboardActivity       `json:"open_issues"`
	Today         map[string]uint64          `json:"counts_today"`
	Week          map[string]uint64          `json:"counts_last_seven_days"`
	Notifications []*dashboardActivity       `json:"notifications"`
}

func (a *app) handleHTTP(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	if request.Path != "dashboard-status" {
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
	if request.Method != http.MethodGet {
		return appdgo.JSONResponse(http.StatusMethodNotAllowed, map[string]string{"error": "use GET"})
	}
	now, err := c.Now()
	if err != nil {
		return appdgo.AppResponse{}, err
	}
	active := a.flow.id != ""
	irrigating, tapsKnown := a.irrigation(c, now)
	presence, _ := c.GetState(a.config.Presence)
	away := presence.Usable && presence.Value == "not_home"
	awayEligible := away && tapsKnown && !irrigating
	waiting := a.awaitingQuiet
	if timer, err := a.quiet.Info(c); err == nil && !now.Before(timer.Deadline) {
		waiting = true
	}

	historyNow := now.In(a.history.since.Location())
	today, first := historyNow.Format(time.DateOnly), firstHistoryDay(historyNow)
	status := dashboardSnapshot{
		AsOf: now, Timezone: now.Location().String(), HistorySince: a.history.since,
		HistoryZone: historyNow.Location().String(),
		Meter:       a.config.Meter, MeterState: "reporting", Presence: "unknown", Irrigation: "unknown",
		OpenIssues: []*dashboardActivity{}, Today: a.history.days[today],
		Week: make(map[string]uint64), Notifications: []*dashboardActivity{},
	}
	if !a.history.lastGapEnd.IsZero() && a.history.lastGapEnd.In(historyNow.Location()).Format(time.DateOnly) >= first {
		status.HistoryGapEnd = a.history.lastGapEnd
	}
	if status.Today == nil {
		status.Today = make(map[string]uint64)
	}
	if !a.lastMeterAt.IsZero() {
		status.LastReadingAt = &a.lastMeterAt
	}
	switch {
	case !a.observing:
		status.MeterState = "unavailable"
	case waiting:
		status.MeterState = "awaiting_quiet"
	}
	if presence.Usable {
		status.Presence = presence.Value
	}
	switch {
	case irrigating:
		status.Irrigation = "allowance"
	case tapsKnown:
		status.Irrigation = "off"
	}
	if active {
		status.BurstStarted, status.BurstLiters = &a.flow.firstAt, &a.flow.liters
	}
	if !a.flow.startedAt.IsZero() {
		status.FlowStarted = &a.flow.startedAt
	}
	status.Progress = a.dashboardProgress(now, active, waiting, away, awayEligible, irrigating)
	for _, alert := range []*incident{&a.durationAlert, &a.volumeAlert} {
		if alert.open != nil {
			status.OpenIssues = append(status.OpenIssues, alert.open)
			metric := status.Progress[alert.open.Rule]
			metric.State = "alert_open"
			status.Progress[alert.open.Rule] = metric
		}
	}
	for day, counts := range a.history.days {
		if day >= first && day <= today {
			for kind, count := range counts {
				status.Week[kind] += count
			}
		}
	}
	for i := len(a.history.recent) - 1; i >= 0; i-- {
		entry := a.history.recent[i]
		if day := entry.At.In(historyNow.Location()).Format(time.DateOnly); day >= first && day <= today {
			status.Notifications = append(status.Notifications, entry)
		}
	}
	return appdgo.JSONResponse(http.StatusOK, status)
}

func (a *app) dashboardProgress(now time.Time, active, waiting, away, awayEligible, irrigating bool) map[string]dashboardMetric {
	progress := map[string]dashboardMetric{
		durationRule:   {Limit: uint64(a.config.DurationMinutes) * 60, State: "idle"},
		normalRule:     {Limit: uint64(a.config.BurstLimit), State: "idle"},
		irrigationRule: {Limit: uint64(a.config.IrrigationLimit), State: "inactive"},
		awayRule:       {Limit: uint64(a.config.AwayLimit), State: "inactive"},
		leakRule:       {Limit: uint64(a.config.LeakageBursts) + 1, State: "inactive"},
		dailyRule:      {Limit: uint64(a.config.DailyLimit), Value: &a.dailyLiters},
	}
	if active {
		duration, normal := progress[durationRule], progress[normalRule]
		elapsed := a.flow.elapsed
		switch {
		case !a.observing || waiting || a.flow.startedAt.IsZero():
			duration.State = "paused"
		default:
			elapsed = now.Sub(a.flow.startedAt)
			duration.State = ""
			if uint64(max(0, elapsed/time.Second)) >= duration.Limit {
				duration.State = "needs_confirmation"
			}
		}
		seconds := int64(max(0, elapsed/time.Second))
		duration.Value, normal.Value, normal.State = &seconds, &a.flow.normal, ""
		progress[durationRule], progress[normalRule] = duration, normal
	}
	if active && (irrigating || a.flow.liters > a.flow.normal) {
		progress[irrigationRule] = dashboardMetric{Limit: uint64(a.config.IrrigationLimit), Value: &a.flow.liters}
	}
	if awayEligible || a.flow.away > 0 {
		metric := dashboardMetric{Limit: uint64(a.config.AwayLimit), Value: &a.flow.away}
		if !awayEligible {
			metric.State = "paused"
		}
		progress[awayRule] = metric
	}
	if away && (awayEligible || a.leakBursts > 0) {
		leaks := int64(a.leakBursts)
		metric := dashboardMetric{Limit: uint64(a.config.LeakageBursts) + 1, Value: &leaks}
		if !awayEligible {
			metric.State = "paused"
		}
		progress[leakRule] = metric
	}
	if !a.observing {
		for key, metric := range progress {
			if metric.Value != nil {
				metric.State = "paused"
				progress[key] = metric
			}
		}
	}
	return progress
}
