package inverteracapp

import (
	"appdgo"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"time"
)

const (
	dashboardWindow = 24 * time.Hour
	dashboardLimit  = 64 * 1024
	maxHeatReadings = 2048
	maxModeChanges  = 1024
)

type heatReading struct {
	At    time.Time `json:"at"`
	Value *float64  `json:"value"`
}

type heatHistory []heatReading

func (h *heatHistory) observe(at time.Time, state appdgo.StateSnapshot) {
	value := reportedNumber(state)
	points := h.window(at.Add(-dashboardWindow))
	if len(points) > 0 {
		last := points[len(points)-1].Value
		if (last == nil && value == nil) || (last != nil && value != nil && *last == *value) {
			*h = points
			return
		}
	}
	if len(points) == maxHeatReadings {
		points = points[1:]
	}
	*h = append(points, heatReading{At: at, Value: value})
}

func (h heatHistory) window(start time.Time) heatHistory {
	i := sort.Search(len(h), func(i int) bool { return h[i].At.After(start) })
	return h[max(0, i-1):]
}

func reportedNumber(state appdgo.StateSnapshot) *float64 {
	value, valid := numericState(state)
	if !valid {
		return nil
	}
	return &value
}

type modeObservation struct {
	At         time.Time    `json:"at"`
	Mode       string       `json:"mode"`
	Start      *demandCheck `json:"start,omitempty"`
	StopReason string       `json:"stop_reason,omitempty"`
	Recheck    *demandCheck `json:"recheck,omitempty"`
}

type dashboardHistory struct {
	inside, outside heatHistory
	modes           []*modeObservation
	startRequested  *demandCheck
	awaitingRecheck *modeObservation
}

type savedHistory struct {
	Inside  heatHistory        `json:"inside"`
	Outside heatHistory        `json:"outside"`
	Modes   []*modeObservation `json:"modes"`
}

func (h *dashboardHistory) snapshot(now time.Time) (json.RawMessage, error) {
	start := now.Add(-dashboardWindow)
	saved := savedHistory{h.inside.window(start), h.outside.window(start), h.modeWindow(start)}
	for {
		payload, err := json.Marshal(saved)
		if err != nil || len(payload) <= appdgo.MaxDashboardHistoryBytes {
			return payload, err
		}
		// Prefer recent samples and keep HVAC cycle details while space allows.
		switch {
		case len(saved.Inside) > 1 && len(saved.Inside) >= len(saved.Outside):
			saved.Inside = saved.Inside[len(saved.Inside)/2:]
		case len(saved.Outside) > 1:
			saved.Outside = saved.Outside[len(saved.Outside)/2:]
		case len(saved.Modes) > 1:
			saved.Modes = saved.Modes[len(saved.Modes)/2:]
		default:
			return payload, nil
		}
	}
}

func (h *dashboardHistory) restore(now, capturedAt time.Time, payload json.RawMessage) error {
	start := now.Add(-dashboardWindow)
	if !capturedAt.After(start) {
		return nil
	}
	var saved savedHistory
	if err := json.Unmarshal(payload, &saved); err != nil {
		return err
	}
	for _, mode := range saved.Modes {
		if mode == nil {
			return errors.New("dashboard history contains a missing mode observation")
		}
	}
	h.inside, h.outside, h.modes = saved.Inside.window(start), saved.Outside.window(start), saved.Modes
	h.modes = h.modeWindow(start)
	if capturedAt.Before(now) {
		unknown := appdgo.StateSnapshot{}
		h.inside.observe(capturedAt, unknown)
		h.outside.observe(capturedAt, unknown)
		h.observeClimate(capturedAt, unknown, idle)
	}
	return nil
}

func observedMode(state appdgo.StateSnapshot) string {
	if state.Usable {
		switch state.Value {
		case "off", "heat", "cool":
			return state.Value
		default:
			return "other"
		}
	}
	return "unknown"
}

func (h *dashboardHistory) modeWindow(start time.Time) []*modeObservation {
	i := sort.Search(len(h.modes), func(i int) bool { return h.modes[i].At.After(start) })
	return h.modes[max(0, i-1):]
}

func (h *dashboardHistory) observeClimate(at time.Time, state appdgo.StateSnapshot, current phase) {
	mode := observedMode(state)
	periods := h.modeWindow(at.Add(-dashboardWindow))
	var previous *modeObservation
	if len(periods) > 0 {
		previous = periods[len(periods)-1]
		if previous.Mode == mode {
			h.modes = periods
			return
		}
	}
	h.awaitingRecheck = nil
	if mode == "off" && previous != nil && (previous.Mode == "heat" || previous.Mode == "cool") &&
		(current == running || current == stopping || current == failed) {
		h.awaitingRecheck = previous
	}
	entry := &modeObservation{At: at, Mode: mode}
	if start := h.startRequested; current == starting && start != nil && start.Outcome == mode {
		entry.Start, h.startRequested = start, nil
	}
	if len(periods) == maxModeChanges {
		periods = periods[1:]
	}
	h.modes = append(periods, entry)
}

func (h *dashboardHistory) stop(reason string) {
	h.startRequested = nil
	if len(h.modes) > 0 {
		last := h.modes[len(h.modes)-1]
		if last.Mode == "heat" || last.Mode == "cool" {
			last.StopReason = reason
		}
	}
}

type heatSummary struct {
	Current *float64     `json:"current"`
	Fresh   bool         `json:"fresh"`
	High    *heatReading `json:"high,omitempty"`
	Low     *heatReading `json:"low,omitempty"`
	Points  [][2]any     `json:"points"`
}

func (h heatHistory) summary(start time.Time, current *float64, fresh bool, extremes bool) heatSummary {
	points := h.window(start)
	summary := heatSummary{Current: current, Fresh: fresh, Points: make([][2]any, 0, len(points))}
	for _, reading := range points {
		if reading.At.Before(start) {
			reading.At = start
		}
		summary.Points = append(summary.Points, [2]any{reading.At.UnixMilli() - start.UnixMilli(), reading.Value})
		if !extremes || reading.Value == nil {
			continue
		}
		if summary.High == nil || *reading.Value > *summary.High.Value {
			summary.High = &reading
		}
		if summary.Low == nil || *reading.Value < *summary.Low.Value {
			summary.Low = &reading
		}
	}
	return summary
}

type profileLimits struct {
	Name      string  `json:"name"`
	CoolAbove float64 `json:"cool_above"`
	HeatBelow float64 `json:"heat_below"`
}

type demandCheck struct {
	At      time.Time      `json:"at"`
	Outcome string         `json:"outcome"`
	Indoor  *float64       `json:"indoor,omitempty"`
	Outdoor *float64       `json:"outdoor,omitempty"`
	Limits  *profileLimits `json:"limits,omitempty"`
}

func (p profile) limits() profileLimits {
	return profileLimits{p.Name, p.Cool.Midpoint + p.Cool.HalfBand, p.Heat.Midpoint - p.Heat.HalfBand}
}

func (a *app) profile(name string) profile {
	for _, p := range a.config.Profiles {
		if p.Name == name {
			return p
		}
	}
	return profile{}
}

func (a *app) handleHTTP(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	if request.Path != "dashboard-status" {
		return a.tuningContext(c, request)
	}
	if request.Method != http.MethodGet {
		return appdgo.JSONResponse(http.StatusMethodNotAllowed, map[string]string{"error": "use GET"})
	}
	now, err := c.Now()
	if err != nil {
		return appdgo.AppResponse{}, err
	}
	start := now.Add(-dashboardWindow)
	inside, _ := c.GetState(a.config.SensorInside)
	outside, _ := c.GetState(a.config.SensorOutside)
	climate, _ := c.GetState(a.config.ClimateEntity)
	maxAge := minutes(a.config.SensorMaxAgeMinutes)
	_, insideFresh := a.inside.read(c, now, maxAge)
	_, outsideFresh := a.outside.read(c, now, maxAge)
	requested := a.requestedProfile(c, now)
	name := requested
	if name == "" {
		name = a.config.Default
	}
	snapshot := struct {
		AsOf        time.Time          `json:"as_of"`
		WindowStart time.Time          `json:"window_start"`
		Timezone    string             `json:"timezone"`
		Phase       phase              `json:"phase"`
		Mode        string             `json:"mode"`
		Requested   string             `json:"requested_profile"`
		Limits      profileLimits      `json:"limits"`
		Indoor      heatSummary        `json:"indoor"`
		Outdoor     heatSummary        `json:"outdoor"`
		Modes       []*modeObservation `json:"modes"`
	}{
		AsOf: now, WindowStart: start, Timezone: now.Location().String(), Phase: a.phase,
		Mode: observedMode(climate), Requested: requested, Limits: a.profile(name).limits(),
		Indoor:  a.history.inside.summary(start, reportedNumber(inside), insideFresh, true),
		Outdoor: a.history.outside.summary(start, reportedNumber(outside), outsideFresh, false),
		Modes:   a.history.modeWindow(start),
	}
	for {
		body, err := json.Marshal(snapshot)
		if err != nil {
			return appdgo.AppResponse{}, err
		}
		if len(body) <= dashboardLimit {
			return appdgo.AppResponse{Status: http.StatusOK, Body: body}, nil
		}
		// Prefer reported HVAC transitions and cycle details when the response is crowded.
		switch {
		case len(snapshot.Indoor.Points) > 1 || len(snapshot.Outdoor.Points) > 1:
			if len(snapshot.Indoor.Points) >= len(snapshot.Outdoor.Points) {
				snapshot.Indoor.Points = snapshot.Indoor.Points[len(snapshot.Indoor.Points)/2:]
			} else {
				snapshot.Outdoor.Points = snapshot.Outdoor.Points[len(snapshot.Outdoor.Points)/2:]
			}
		default:
			snapshot.Modes = snapshot.Modes[len(snapshot.Modes)/2:]
		}
	}
}
