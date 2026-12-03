package cwbirrigation_test

import (
	"appdgo"
	"appdgo/apps/cwbirrigation"
	"appdgo/internal/testsupport"
	"appdgo/internal/web"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const dashboardConfig = `{
	"enabled":"input_boolean.irrigation", "rain_total_sensor":"sensor.rain",
	"taps":[
		{"name":"p1","switch":"switch.p1","start_time":"05:45","days":[5,6],"queue_sensor":"sensor.p1"},
		{"name":"p2","switch":"switch.p2","start_time":"05:00","days":[1,3,5,6],"queue_sensor":"sensor.p2"}
	],
	"duration_overrides":[
		{"tap":"p1","manual_minutes":1,"weekly_minutes":20},
		{"tap":"p2","manual_minutes":1,"weekly_minutes":20}
	]
}`

type dashboardSample struct {
	Value   *float64 `json:"value"`
	Partial bool     `json:"partial"`
}

type irrigationDashboard struct {
	Dates        [7]string `json:"dates"`
	EVRate       *float64  `json:"ev_rate"`
	EVToday      *float64  `json:"ev_today"`
	PreviousRate bool      `json:"rate_is_previous_day"`
	Rain         [7]dashboardSample
	Taps         []struct {
		Name         string
		Queue        *float64
		Watering     [7]dashboardSample
		QueueHistory [7]*float64 `json:"queue_history"`
		LastRun      *struct {
			StartedAt time.Time `json:"started_at"`
			Minutes   float64
		} `json:"last_run"`
		Today struct {
			State    string
			Minutes  float64
			Rain     bool
			ResumeAt *time.Time `json:"resume_at"`
		}
	}
}

func irrigationDashboardRequest(h *testsupport.SystemHarness, method, path string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "http://localhost:8080"+path, nil)
	request.Header.Set("X-AppdGo", "1")
	response := httptest.NewRecorder()
	(&web.Server{Runtime: h.Runtime, ListenPort: "8080"}).Handler().ServeHTTP(response, request)
	return response
}

const dashboardStatusPath = "/api/apps/irrigation/dashboard-status"

func snapshot(t *testing.T, h *testsupport.SystemHarness) irrigationDashboard {
	t.Helper()
	response := irrigationDashboardRequest(h, http.MethodGet, dashboardStatusPath)
	var status irrigationDashboard
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &status) != nil {
		t.Fatalf("dashboard response %d: %s", response.Code, response.Body)
	}
	return status
}

func startIrrigationDashboard(t *testing.T, start time.Time, states map[string]string) *testsupport.SystemHarness {
	t.Helper()
	ha := testsupport.NewHA(t, states)
	ha.SetAttributes("sensor.wb_irrigation_fao56", map[string]any{"fao56": 26.4})
	h, _ := testsupport.StartSystemHarness(t, filepath.Join(t.TempDir(), "irrigation.sqlite"), start, ha)
	if err := h.Runtime.RegisterType(t.Context(), cwbirrigation.Type()); err != nil {
		t.Fatal(err)
	}
	operation, err := h.Runtime.SaveInstance(t.Context(), appdgo.InstanceInput{
		ID: "irrigation", Type: "cwb-irrigation", Name: "Irrigation", Enabled: true, Config: json.RawMessage(dashboardConfig),
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, operation); result.Status != "completed" {
		t.Fatal(result)
	}
	if response := irrigationDashboardRequest(h, http.MethodGet, "/dashboards/irrigation/"); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), "Irrigation today") {
		t.Fatalf("dashboard HTML %d: %s", response.Code, response.Body)
	}
	if response := irrigationDashboardRequest(h, http.MethodGet, dashboardStatusPath); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("dashboard before HA sync returned %d", response.Code)
	}
	testsupport.Connect(t, h.Runtime, ha, start.Location().String())
	testsupport.WaitAppReady(t, h.Runtime, "irrigation")
	h.SuspendKeepalive()
	return h
}

func TestDashboardObservationsAndRestart(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Jerusalem")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 3, 23, 59, 40, 0, zone)
	h := startIrrigationDashboard(t, start, map[string]string{
		"input_boolean.irrigation": "on", "switch.p1": "off", "switch.p2": "off",
		"sensor.p1": "-917", "sensor.p2": "-50", "sensor.rain": "4", "sensor.wb_irrigation_fao56": "150",
	})
	if response := irrigationDashboardRequest(h, http.MethodPost, dashboardStatusPath); response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("dashboard POST returned %d", response.Code)
	}
	before := snapshot(t, h)
	if len(before.Taps) != 2 || before.Dates[6] != "2026-12-03" || before.Rain[5].Value != nil ||
		before.Rain[6].Value == nil || *before.Rain[6].Value != 0 || !before.Rain[6].Partial {
		t.Fatalf("initial history: %+v", before)
	}
	if before.EVToday == nil || *before.EVToday != 26.4 || before.EVRate == nil || *before.EVRate != 150 || !before.PreviousRate {
		t.Fatalf("initial EV readings: %+v", before)
	}

	h.Advance(10*time.Second, true)
	h.SetObservedState("switch.p1", "on")
	h.SetObservedState("sensor.rain", "5.5")
	h.SetObservedState("sensor.p2", "420")
	h.Advance(20*time.Second, true)
	h.SetObservedState("switch.p1", "off")
	h.SetObservedState("sensor.rain", "0")
	h.SetObservedState("sensor.rain", "3")
	after := snapshot(t, h)
	p1, p2 := after.Taps[0], after.Taps[1]
	if after.Dates[6] != "2026-12-04" || after.Rain[5].Value == nil || *after.Rain[5].Value != 1.5 ||
		after.Rain[6].Value == nil || *after.Rain[6].Value != 3 {
		t.Fatalf("rain across midnight and counter reset: %+v", after.Rain)
	}
	if p1.LastRun == nil || !p1.LastRun.StartedAt.Equal(start.Add(10*time.Second)) || p1.LastRun.Minutes != 1.0/3 ||
		p1.Watering[5].Value == nil || *p1.Watering[5].Value != 1.0/6 ||
		p1.Watering[6].Value == nil || *p1.Watering[6].Value != 1.0/6 {
		t.Fatalf("watering across midnight: %+v", p1)
	}
	if p1.Queue == nil || *p1.Queue != -917 || p1.Today.State != "expected" || math.Abs(p1.Today.Minutes-9) > .01 ||
		p2.Queue == nil || *p2.Queue != 420 || p2.Today.State != "surplus" || !p2.Today.Rain ||
		p2.Today.ResumeAt == nil || p2.Today.ResumeAt.In(zone).Format("2006-01-02 15:04") != "2026-12-08 05:00" {
		t.Fatalf("tap plans: %+v %+v", p1, p2)
	}
	if p2.QueueHistory[5] == nil || *p2.QueueHistory[5] != 420 || p2.Watering[6].Value == nil || *p2.Watering[6].Value != 0 {
		t.Fatalf("queue history and observed zero for p2: %+v", p2)
	}

	h.SetObservedState("switch.p1", "on")
	h.SetObservedState("switch.p1", "unavailable")
	h.Advance(time.Second, true)
	h.SetObservedState("switch.p1", "off")
	gap := snapshot(t, h).Taps[0]
	if !gap.Watering[6].Partial || gap.LastRun == nil || !gap.LastRun.StartedAt.Equal(p1.LastRun.StartedAt) {
		t.Fatalf("an observation gap was counted as a complete run: %+v", gap)
	}

	saved, err := h.Runtime.SavedInstance(t.Context(), "irrigation")
	if err != nil {
		t.Fatal(err)
	}
	operation, err := h.Runtime.RestartInstance(t.Context(), saved.ID, saved.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, operation); result.Status != "completed" {
		t.Fatal(result)
	}
	testsupport.WaitAppReady(t, h.Runtime, "irrigation")
	restarted := snapshot(t, h)
	if restarted.Taps[0].LastRun != nil || restarted.Taps[0].Watering[5].Value != nil ||
		restarted.Taps[1].Queue == nil || *restarted.Taps[1].Queue != 420 || restarted.Taps[1].Today.Rain ||
		restarted.Rain[5].Value != nil || restarted.Rain[6].Value == nil || *restarted.Rain[6].Value != 0 {
		t.Fatalf("history survived in-memory restart or live queue was lost: %+v", restarted)
	}
}

func TestDashboardShowsObservedScheduledOutcomeWithoutWeatherSensors(t *testing.T) {
	start := time.Date(2026, 12, 3, 5, 44, 58, 0, time.UTC)
	h := startIrrigationDashboard(t, start, map[string]string{
		"input_boolean.irrigation": "on", "switch.p1": "off", "switch.p2": "off", "sensor.p1": "-917", "sensor.p2": "1",
	})
	before := snapshot(t, h)
	if before.EVToday != nil || before.EVRate != nil || before.Rain[6].Value != nil || before.Taps[0].Today.State != "expected" {
		t.Fatalf("missing optional weather inputs affected the plan: %+v", before)
	}
	h.Advance(2*time.Second, true)
	h.RequireService("homeassistant", "turn_on", "switch.p1")
	h.WaitForState("switch.p1", "on")
	h.Advance(30*time.Second, true)
	h.SetObservedState("switch.p1", "off")
	p1 := snapshot(t, h).Taps[0]
	if p1.Today.State != "completed" || p1.Today.Minutes != .5 || p1.Watering[6].Value == nil || *p1.Watering[6].Value != .5 {
		t.Fatalf("wanted observed 30 seconds in the result and daily chart: %+v", p1)
	}
}
