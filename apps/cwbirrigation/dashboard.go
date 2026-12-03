package cwbirrigation

import (
	"appdgo"
	"appdgo/ada"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"
)

type dashboardSample struct {
	Value   *float64 `json:"value"`
	Partial bool     `json:"partial,omitempty"`
}

type dashboardRun struct {
	StartedAt time.Time `json:"started_at"`
	Minutes   float64   `json:"minutes"`
}

type scheduledDecision struct {
	at      time.Time
	state   string
	minutes float64
}

type dashboardTap struct {
	Name         string                       `json:"name"`
	Queue        *float64                     `json:"queue"`
	QueueHistory [historyDays]*float64        `json:"queue_history"`
	Watering     [historyDays]dashboardSample `json:"watering"`
	LastRun      *dashboardRun                `json:"last_run"`
	Today        dashboardPlan                `json:"today"`
}

type dashboardPlan struct {
	State       string     `json:"state"`
	ScheduledAt *time.Time `json:"scheduled_at,omitempty"`
	Minutes     float64    `json:"minutes,omitempty"`
	Rain        bool       `json:"rain,omitempty"`
	ResumeAt    *time.Time `json:"resume_at,omitempty"`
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
	var days [historyDays]time.Time
	var dates [historyDays]string
	civil := ada.CivilDate(now)
	for i := range days {
		days[i] = civil.AddDate(0, 0, i+1-historyDays)
		dates[i] = days[i].Format(time.DateOnly)
	}
	ev, _ := c.GetState(a.config.EVRateSensor)
	rate := sensorNumber(ev, "")
	if rate != nil && *rate < 0 {
		rate = nil
	}
	evToday := sensorNumber(ev, "fao56")
	if evToday != nil && *evToday < 0 {
		evToday = nil
	}
	rateIsPreviousDay := a.config.EVRateSensor == defaultEVRateSensor || evToday != nil

	taps := make([]dashboardTap, 0, len(a.config.Taps))
	gate := switchState(c, a.config.Enabled)
	for i, cfg := range a.config.Taps {
		state, _ := c.GetState(cfg.Queue)
		queue := sensorNumber(state, "")
		h := &a.history[i]
		taps = append(taps, dashboardTap{
			Name: cfg.Name, Queue: queue, LastRun: h.lastRun, QueueHistory: h.queue.samples(days),
			Watering: h.watering.samples(now, days),
			Today:    a.dashboardPlan(c, i, now, gate, queue, rate),
		})
	}
	return appdgo.JSONResponse(http.StatusOK, struct {
		AsOf          time.Time                    `json:"as_of"`
		Timezone      string                       `json:"timezone"`
		Dates         [historyDays]string          `json:"dates"`
		EVRate        *float64                     `json:"ev_rate"`
		EVToday       *float64                     `json:"ev_today"`
		PreviousRate  bool                         `json:"rate_is_previous_day"`
		MinRunMinutes float64                      `json:"minimum_run_minutes"`
		Rain          [historyDays]dashboardSample `json:"rain"`
		Taps          []dashboardTap               `json:"taps"`
	}{
		AsOf: now, Timezone: now.Location().String(), Dates: dates, EVRate: rate, EVToday: evToday,
		PreviousRate: rateIsPreviousDay, MinRunMinutes: a.config.MinRunMinutes,
		Rain: a.rain.samples(now, days), Taps: taps,
	})
}

func (a *app) dashboardPlan(c *appdgo.AppContext, i int, now time.Time, gate string, queue, rate *float64) dashboardPlan {
	cfg, tap, h := a.config.Taps[i], &a.taps[i], &a.history[i]
	clock, _ := ada.ParseClock(cfg.Start)
	civil := ada.CivilDate(now)
	today, valid := ada.ClockOnDate(civil, clock, now.Location())
	plan := dashboardPlan{State: "unscheduled"}
	if valid && slices.Contains(cfg.Days, int(civil.Weekday())+1) {
		plan.ScheduledAt = &today
	}
	switch tap.phase {
	case starting:
		plan.State, plan.Minutes = "starting", tap.duration.Minutes()
		return plan
	case running:
		plan.State, plan.Minutes = "running", tap.duration.Minutes()
		return plan
	case stopping, failed:
		plan.State = string(tap.phase)
		return plan
	}
	if !h.decision.at.IsZero() && h.decision.at.In(now.Location()).Format(time.DateOnly) == now.Format(time.DateOnly) {
		plan.State, plan.Minutes = h.decision.state, h.decision.minutes
	} else if plan.ScheduledAt != nil && !today.After(now) {
		plan.State = "passed"
	}

	// A recorded result still explains today's slot. Refresh the estimate
	// after a surplus skip while the latest queue still has a surplus.
	if plan.State != "unscheduled" && plan.State != "surplus" {
		return plan
	}
	state := switchState(c, cfg.Switch)
	if plan.State == "surplus" && (queue == nil || *queue <= 0 || gate != "on" || state != "off") {
		return plan
	}
	weekly, err := a.durationMinutes(c, cfg, true)
	switch {
	case gate == "off":
		plan.State = "disabled"
	case gate != "on" || queue == nil || state != "off":
		plan.State = "unavailable"
	case *queue == 0:
		plan.State = "balanced"
	case *queue > 0:
		plan.State = "surplus"
		plan.Rain = h.queue.rainCredit
		if err == nil && rate != nil && *rate > 0 && weekly >= a.config.MinRunMinutes {
			plan.ResumeAt = estimatedResume(cfg, clock, now, (*queue+a.referenceEV()*a.config.MinRunMinutes/weekly) / *rate)
		}
	case err != nil:
		plan.State = "unavailable"
	case weekly == 0:
		plan.State = "tap_disabled"
	default:
		minutes := weatherMinutes(*queue, weekly, a.referenceEV())
		if plan.ScheduledAt != nil {
			plan.State, plan.Minutes = "expected", minutes
			if minutes < a.config.MinRunMinutes {
				plan.State = "below_minimum"
			}
		} else if minutes >= a.config.MinRunMinutes {
			plan.Minutes = minutes
		}
	}
	return plan
}

func estimatedResume(cfg tapConfig, clock time.Duration, now time.Time, days float64) *time.Time {
	if days > 365 {
		return nil
	}
	ready := now.Add(time.Duration(days * float64(24*time.Hour)))
	date := ada.CivilDate(ready)
	for offset := range 14 {
		day := date.AddDate(0, 0, offset)
		if slices.Contains(cfg.Days, int(day.Weekday())+1) {
			if at, valid := ada.ClockOnDate(day, clock, now.Location()); valid && !at.Before(ready) {
				return &at
			}
		}
	}
	return nil
}

func sensorNumber(state appdgo.StateSnapshot, attribute string) *float64 {
	if !state.Usable {
		return nil
	}
	var raw any = state.Value
	if attribute != "" {
		raw = state.Attributes[attribute]
	}
	var value float64
	var err error
	switch raw := raw.(type) {
	case float64:
		value = raw
	case json.Number:
		value, err = raw.Float64()
	case string:
		value, err = strconv.ParseFloat(raw, 64)
	default:
		return nil
	}
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}
