package boilerautomation

import (
	"appdgo"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"time"
)

const (
	dashboardWindow = 24 * time.Hour
	// At one sample per minute this also leaves room for switch and boost edges.
	// Compact API rows fit within the 64 KiB response limit at this capacity.
	dashboardSampleLimit = 1750
)

type dashboardSample struct {
	At    int64        `json:"at"`
	Tank  *float64     `json:"tank"`
	Low   *float64     `json:"low"`
	High  *float64     `json:"high"`
	Power appdgo.Power `json:"power"`
	Boost *bool        `json:"boost"`
	Solar bool         `json:"solar,omitempty"`
}

type dashboardHistory []dashboardSample

func (h dashboardHistory) window(start int64) dashboardHistory {
	i := sort.Search(len(h), func(i int) bool { return h[i].At >= start })
	return h[i:]
}

func (h *dashboardHistory) record(sample dashboardSample) {
	points := h.window(sample.At - int64(dashboardWindow/time.Second))
	if n := len(points); n > 0 && sample.At <= points[n-1].At {
		if sample.At == points[n-1].At {
			points[n-1] = sample
		}
		return
	}
	if len(points) == dashboardSampleLimit {
		// Compact in place when activity pushes the 24-hour window over capacity.
		copy(points, points[1:])
		points = points[:len(points)-1]
	}
	*h = append(points, sample)
}

func (h *dashboardHistory) snapshot(now time.Time) (json.RawMessage, error) {
	return json.Marshal(h.window(now.Add(-dashboardWindow).Unix()))
}

func (h *dashboardHistory) restore(now, capturedAt time.Time, payload json.RawMessage) error {
	var saved dashboardHistory
	if err := json.Unmarshal(payload, &saved); err != nil {
		return err
	}
	points := saved.window(now.Add(-dashboardWindow).Unix())
	*h = points[max(0, len(points)-dashboardSampleLimit):]
	if n := len(*h); n != 0 {
		// Keep the last reading and mark the unobserved interval before reconnection.
		if gapAt := max(capturedAt.Unix(), (*h)[n-1].At+1); gapAt < now.Unix() {
			h.record(dashboardSample{At: gapAt})
		}
	}
	return nil
}

func dashboardTemperature(value float64) *float64 {
	// Hide malformed or physically implausible graph readings without changing control.
	if math.IsNaN(value) || value < -100 || value > 999.9 {
		return nil
	}
	rounded := math.Round(value*10) / 10
	return &rounded
}

func (a *app) dashboardBoost(c *appdgo.AppContext) *bool {
	shabbat, err := c.IsSaturday()
	if err != nil {
		return nil
	}
	active := a.boostActive && !a.sabbathBlock && !shabbat
	return &active
}

func (a *app) recordDashboard(c *appdgo.AppContext) {
	now, err := c.Now()
	if err != nil {
		return
	}
	power := a.switchPower(c)
	solar := false
	if power == appdgo.PowerOff && a.config.InputSensor != "" {
		sunUp, err := c.SunUp()
		solar = err == nil && sunUp && a.readFloat(c, a.config.InputSensor, 0) > 0
	}
	a.history.record(dashboardSample{
		At: now.Unix(), Power: power, Solar: solar, Boost: a.dashboardBoost(c),
		Tank: dashboardTemperature(a.readFloat(c, a.config.Temp, math.NaN())),
		Low:  dashboardTemperature(a.readFloat(c, a.config.InputTempMin, math.NaN())),
		High: dashboardTemperature(a.readFloat(c, a.config.InputTempMax, math.NaN())),
	})
}

type dashboardStatus struct {
	AsOf        int64   `json:"as_of"`
	WindowStart int64   `json:"window_start"`
	Timezone    string  `json:"timezone"`
	BoostActive *bool   `json:"boost_active"`
	BoostRise   float64 `json:"boost_rise"`
	WatchdogMax float64 `json:"watchdog_max"`
	// Each row is [seconds from window start, tank, low, high, power, boost, solar].
	Samples [][7]any `json:"samples"`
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
	start := now.Add(-dashboardWindow).Unix()
	points := a.history.window(start)
	status := dashboardStatus{
		AsOf: now.Unix(), WindowStart: start, Timezone: now.Location().String(),
		BoostActive: a.dashboardBoost(c), BoostRise: boostIncrease, WatchdogMax: watchdogMaxTemp,
		Samples: make([][7]any, 0, len(points)),
	}
	for _, point := range points {
		if point.At > status.AsOf {
			break
		}
		status.Samples = append(status.Samples, [7]any{point.At - start, point.Tank, point.Low, point.High, point.Power, point.Boost, point.Solar})
	}
	return appdgo.JSONResponse(http.StatusOK, status)
}
