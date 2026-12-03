package watermonitor_test

import (
	"appdgo"
	"appdgo/apps/watermonitor"
	"appdgo/internal/testsupport"
	"appdgo/internal/web"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type dashboardActivity struct {
	Kind     string            `json:"kind"`
	Rule     string            `json:"rule"`
	Channels map[string]string `json:"channels"`
}

type dashboardMetric struct {
	Value *int64 `json:"value"`
	Limit uint64 `json:"limit"`
	State string `json:"state"`
}

type dashboardStatus struct {
	MeterState    string                     `json:"meter_state"`
	LastReadingAt *time.Time                 `json:"last_reading_at"`
	Progress      map[string]dashboardMetric `json:"progress"`
	OpenIssues    []dashboardActivity        `json:"open_issues"`
	CountsToday   map[string]uint64          `json:"counts_today"`
	CountsWeek    map[string]uint64          `json:"counts_last_seven_days"`
	Notifications []dashboardActivity        `json:"notifications"`
}

func dashboardRequest(h *testsupport.SystemHarness, method, path string) *httptest.ResponseRecorder {
	handler := (&web.Server{Runtime: h.Runtime, ListenPort: "8080"}).Handler()
	request := httptest.NewRequest(method, "http://localhost:8080"+path, nil)
	request.Header.Set("X-AppdGo", "1")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func waterDashboard(t *testing.T, h *testsupport.SystemHarness) dashboardStatus {
	t.Helper()
	response := dashboardRequest(h, http.MethodGet, "/api/apps/water-monitor/dashboard-status")
	var status dashboardStatus
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &status) != nil {
		t.Fatalf("dashboard response %d: %s", response.Code, response.Body)
	}
	return status
}

func requireProgress(t *testing.T, status dashboardStatus, rule string, value int64, limit uint64, state string) {
	t.Helper()
	metric := status.Progress[rule]
	if metric.Value == nil || *metric.Value != value || metric.Limit != limit || metric.State != state {
		t.Fatalf("%s progress: got %+v; want %d/%d (%q)", rule, metric, value, limit, state)
	}
}

func TestDashboardAssetsAndHistoryAcrossLocalMidnight(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Jerusalem")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 3, 23, 59, 50, 0, zone)
	ha := testsupport.NewHA(t, map[string]string{"sensor.water": "100", "person.resident": "not_home", "sun.sun": "below_horizon", "switch.irrigation": "on"})
	ha.SetAttributes("sun.sun", map[string]any{"next_setting": start.Add(18 * time.Hour).Format(time.RFC3339)})
	h, _ := testsupport.StartSystemHarness(t, filepath.Join(t.TempDir(), "water.sqlite"), start, ha)
	ctx := t.Context()
	if err := h.Runtime.RegisterType(ctx, watermonitor.Type()); err != nil {
		t.Fatal(err)
	}
	operation, err := h.Runtime.SaveInstance(ctx, appdgo.InstanceInput{
		ID: "water-monitor", Type: "water-monitor", Name: "Water monitor", Enabled: true,
		Config: json.RawMessage(`{
			"sensor_water_total":"sensor.water", "sensor_water_bursts":"variable.burst",
			"sensor_water_leak_detector":"variable.leak", "presence_entity":"person.resident",
			"taps_switchs":["switch.irrigation"], "max_burst_l0":10, "max_burst_l1":20
		}`),
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, operation); result.Status != "completed" {
		t.Fatal(result)
	}
	if response := dashboardRequest(h, http.MethodGet, "/dashboards/water-monitor/"); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), "Threshold progress") {
		t.Fatalf("dashboard assets response %d: %s", response.Code, response.Body)
	}
	if response := dashboardRequest(h, http.MethodGet, "/api/apps/water-monitor/dashboard-status"); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected readiness gate, got %d", response.Code)
	}
	testsupport.Connect(t, h.Runtime, ha, zone.String())
	testsupport.WaitAppReady(t, h.Runtime, "water-monitor")
	h.SuspendKeepalive()
	if response := dashboardRequest(h, http.MethodPost, "/api/apps/water-monitor/dashboard-status"); response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected a read-only endpoint, got %d", response.Code)
	}

	h.SetObservedState("sensor.water", "95")
	before := waterDashboard(t, h)
	if before.CountsToday["meter"] != 1 || before.CountsWeek["meter"] != 1 || len(before.Notifications) != 1 {
		t.Fatalf("missing meter decrease before midnight: %+v", before)
	}
	h.Advance(20*time.Second, true)
	after := waterDashboard(t, h)
	if after.CountsToday["meter"] != 0 || after.CountsWeek["meter"] != 1 || len(after.Notifications) != 1 {
		t.Fatalf("today and seven-day counts did not follow local midnight: %+v", after)
	}
	h.SetObservedState("sensor.water", "117")
	irrigation := waterDashboard(t, h)
	requireProgress(t, irrigation, "normal_volume", 0, 10, "")
	requireProgress(t, irrigation, "irrigation_volume", 22, 20, "alert_open")
	if len(irrigation.OpenIssues) != 1 || irrigation.OpenIssues[0].Rule != "irrigation_volume" ||
		irrigation.CountsToday["volume"] != 1 || irrigation.Progress["away_volume"].Value != nil {
		t.Fatalf("dashboard attributed the irrigation issue to the wrong threshold: %+v", irrigation)
	}
	if _, err := h.Runtime.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	testsupport.WaitAppReady(t, h.Runtime, "water-monitor")
	reconnected := waterDashboard(t, h)
	if len(reconnected.OpenIssues) != 0 || reconnected.CountsToday["volume"] != 1 ||
		reconnected.CountsWeek["meter"] != 1 || len(reconnected.Notifications) != len(irrigation.Notifications) {
		t.Fatalf("reconnect should restore history with a fresh live incident state: %+v", reconnected)
	}
}
