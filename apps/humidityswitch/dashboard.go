package humidityswitch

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
	unobserved      = -1

	// These bounds keep even the largest compact snapshot under the app API's 64 KiB limit.
	humidityHistoryLimit = 1441
	fanHistoryLimit      = 800
	stopRequestWindow    = 15 * time.Second
)

type stopReason int

const (
	stopUnknown stopReason = iota
	stopHumidity
	stopMaxRuntime
	stopGated
	stopHumidityUnavailable
	stopBelowStart
	stopTimerError
)

type observation struct {
	At     time.Time  `json:"at"`
	Value  float64    `json:"value"`
	Reason stopReason `json:"reason,omitempty"`
}

type observedHistory []observation

func (h *observedHistory) observe(at time.Time, value float64, reason stopReason, limit int) {
	points := h.since(at.Add(-dashboardWindow))
	if len(points) > 0 && points[len(points)-1].Value == value {
		*h = points
		return
	}
	if len(points) == limit {
		points = points[1:]
	}
	*h = append(points, observation{at, value, reason})
}

// Retain the state in effect at the start of the window, when one was observed.
func (h observedHistory) since(start time.Time) observedHistory {
	i := sort.Search(len(h), func(i int) bool { return h[i].At.After(start) })
	return h[max(0, i-1):]
}

type dashboardHistory struct {
	humidity, baseline, fan observedHistory
	stopRequested           stopReason
	stopRequestedAt         time.Time
}

type savedHistory struct {
	Humidity observedHistory `json:"humidity"`
	Baseline observedHistory `json:"baseline"`
	Fan      observedHistory `json:"fan"`
}

func (h *dashboardHistory) snapshot(now time.Time) (json.RawMessage, error) {
	start := now.Add(-dashboardWindow)
	return json.Marshal(savedHistory{h.humidity.since(start), h.baseline.since(start), h.fan.since(start)})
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
	h.humidity, h.baseline, h.fan = saved.Humidity.since(start), saved.Baseline.since(start), saved.Fan.since(start)
	if capturedAt.Before(now) {
		h.humidity.observe(capturedAt, unobserved, stopUnknown, humidityHistoryLimit)
		h.baseline.observe(capturedAt, unobserved, stopUnknown, humidityHistoryLimit)
		h.fan.observe(capturedAt, unobserved, stopUnknown, fanHistoryLimit)
	}
	return nil
}

func (h *dashboardHistory) observeFan(at time.Time, state appdgo.StateSnapshot) {
	value, reason := float64(unobserved), stopUnknown
	switch appdgo.PowerState(state) {
	case appdgo.PowerOn:
		value = 1
	case appdgo.PowerOff:
		value = 0
		age := at.Sub(h.stopRequestedAt)
		if age >= 0 && age <= stopRequestWindow && len(h.fan) > 0 && h.fan[len(h.fan)-1].Value == 1 {
			reason = h.stopRequested
		}
	}
	if value != 1 {
		h.stopRequested = stopUnknown
	}
	h.fan.observe(at, value, reason, fanHistoryLimit)
}

type dashboardExtreme struct {
	At    time.Time `json:"at"`
	Value float64   `json:"value"`
}

type dashboardHumidity struct {
	Current *float64          `json:"current"`
	High    *dashboardExtreme `json:"high"`
	Low     *dashboardExtreme `json:"low"`
	// Each point holds milliseconds since window_start and hundredths of %RH (-1 is a gap).
	Points [][2]int64 `json:"points"`
}

func (h observedHistory) humiditySnapshot(start time.Time) dashboardHumidity {
	result := dashboardHumidity{Points: make([][2]int64, 0, len(h))}
	for _, point := range h {
		at := point.At
		if at.Before(start) {
			at = start
		}
		value := int64(unobserved)
		if point.Value != unobserved {
			value = int64(math.Round(point.Value * 100))
			if result.High == nil || point.Value > result.High.Value {
				result.High = &dashboardExtreme{at, point.Value}
			}
			if result.Low == nil || point.Value < result.Low.Value {
				result.Low = &dashboardExtreme{at, point.Value}
			}
		}
		result.Points = append(result.Points, [2]int64{at.UnixMilli() - start.UnixMilli(), value})
	}
	if len(h) != 0 && h[len(h)-1].Value != unobserved {
		value := h[len(h)-1].Value
		result.Current = &value
	}
	return result
}

func (h observedHistory) fanSnapshot(start time.Time) [][3]int64 {
	points := make([][3]int64, 0, len(h))
	for _, point := range h {
		// Milliseconds since window_start, reported state (-1/0/1), recent OFF request reason.
		offset := max(0, point.At.UnixMilli()-start.UnixMilli())
		points = append(points, [3]int64{offset, int64(point.Value), int64(point.Reason)})
	}
	return points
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
	start := now.Add(-dashboardWindow)
	return appdgo.JSONResponse(http.StatusOK, struct {
		AsOf        time.Time         `json:"as_of"`
		WindowStart time.Time         `json:"window_start"`
		Timezone    string            `json:"timezone"`
		Phase       phase             `json:"phase"`
		QuietReady  bool              `json:"schedule_ready"`
		StartLimit  float64           `json:"start_limit"`
		StopLimit   float64           `json:"stop_limit"`
		Humidity    dashboardHumidity `json:"humidity"`
		Baseline    dashboardHumidity `json:"baseline"`
		Fan         [][3]int64        `json:"fan"`
	}{
		AsOf: now, WindowStart: start, Timezone: now.Location().String(), Phase: a.phase, QuietReady: a.quietReady,
		StartLimit: a.config.InputStart, StopLimit: a.config.InputStop,
		Humidity: a.history.humidity.since(start).humiditySnapshot(start),
		Baseline: a.history.baseline.since(start).humiditySnapshot(start),
		Fan:      a.history.fan.since(start).fanSnapshot(start),
	})
}
