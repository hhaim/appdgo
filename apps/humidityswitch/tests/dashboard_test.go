package humidityswitch_test

import (
	"appdgo"
	"appdgo/apps/humidityswitch"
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

type dashboardHumidity struct {
	Current *float64 `json:"current"`
	High    *struct {
		At    time.Time `json:"at"`
		Value float64   `json:"value"`
	} `json:"high"`
	Low *struct {
		Value float64 `json:"value"`
	} `json:"low"`
	Points [][2]int64 `json:"points"`
}

type dashboardStatus struct {
	AsOf        time.Time         `json:"as_of"`
	WindowStart time.Time         `json:"window_start"`
	Humidity    dashboardHumidity `json:"humidity"`
	Baseline    dashboardHumidity `json:"baseline"`
	Fan         [][3]int64        `json:"fan"`
}

func TestDashboardReportsObservedHistory(t *testing.T) {
	start := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	ha := testsupport.NewHA(t, map[string]string{
		"switch.fan": "off", "sensor.humidity": "50", "sensor.baseline": "48", "input_boolean.auto": "on", appdgo.HebcalEntity: "off",
	})
	ha.HoldServiceState.Store(true)
	h, _ := testsupport.StartSystemHarness(t, filepath.Join(t.TempDir(), "humidity.sqlite"), start, ha)
	ctx := t.Context()
	if err := h.Runtime.RegisterType(ctx, humidityswitch.Type()); err != nil {
		t.Fatal(err)
	}
	const id = "bathroom-ventilation"
	operation, err := h.Runtime.SaveInstance(ctx, appdgo.InstanceInput{
		ID: id, Type: "humidity-switch", Name: "Bathroom ventilation", Enabled: true, Config: json.RawMessage(humidityConfig),
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, operation); result.Status != "completed" {
		t.Fatal(result)
	}
	handler := (&web.Server{Runtime: h.Runtime, ListenPort: "8080"}).Handler()
	request := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://localhost:8080"+path, nil))
		return response
	}
	if response := request("/dashboards/" + id + "/"); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "24h high") {
		t.Fatalf("dashboard assets: %d %s", response.Code, response.Body)
	}
	const endpoint = "/api/apps/" + id + "/dashboard-status"
	if response := request(endpoint); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected readiness gate, got %d", response.Code)
	}
	read := func() dashboardStatus {
		t.Helper()
		response := request(endpoint)
		var status dashboardStatus
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &status) != nil {
			t.Fatalf("dashboard status: %d %s", response.Code, response.Body)
		}
		if status.AsOf.Sub(status.WindowStart) != 24*time.Hour {
			t.Fatalf("bad rolling window: %v to %v", status.WindowStart, status.AsOf)
		}
		return status
	}

	testsupport.Connect(t, h.Runtime, ha, "Asia/Jerusalem")
	testsupport.WaitAppReady(t, h.Runtime, id)
	h.SuspendKeepalive()
	h.Advance(10*time.Second, true)
	h.SetObservedState("sensor.humidity", "80.25")
	h.RequireService("switch", "turn_on", "switch.fan")
	status := read()
	if status.Humidity.Current == nil || *status.Humidity.Current != 80.25 || status.Humidity.High == nil || status.Humidity.High.Value != 80.25 ||
		status.Humidity.Low == nil || status.Humidity.Low.Value != 50 || status.Baseline.Current == nil || *status.Baseline.Current != 48 {
		t.Fatalf("missing live readings or extrema: %+v", status)
	}
	if len(status.Fan) != 1 || status.Fan[0][0] <= 0 || status.Fan[0][1] != 0 {
		t.Fatalf("unobserved time or a service request appeared as fan activity: %v", status.Fan)
	}

	h.Advance(10*time.Second, true)
	h.SetObservedState("switch.fan", "on")
	h.Advance(20*time.Second, true)
	h.SetObservedState("sensor.humidity", "54")
	h.RequireService("switch", "turn_off", "switch.fan")
	if status := read(); len(status.Fan) != 2 || status.Fan[1][1] != 1 {
		t.Fatalf("off request changed the observed timeline: %v", status.Fan)
	}
	h.Advance(5*time.Second, true)
	h.SetObservedState("switch.fan", "off")
	if status := read(); len(status.Fan) != 3 || status.Fan[2][1] != 0 || status.Fan[2][0]-status.Fan[1][0] != 25_000 || status.Fan[2][2] == 0 {
		t.Fatalf("expected a 25-second observed run with a stop request reason: %v", status.Fan)
	}

	h.Advance(5*time.Second, true)
	h.SetObservedState("switch.fan", "unavailable")
	h.SetObservedState("sensor.humidity", "unavailable")
	status = read()
	if status.Humidity.Current != nil || status.Humidity.Points[len(status.Humidity.Points)-1][1] != -1 || status.Fan[len(status.Fan)-1][1] != -1 {
		t.Fatalf("unavailable state did not become a gap: %+v", status)
	}
	h.Advance(time.Minute, true)
	h.SetObservedState("switch.fan", "off")
	h.SetObservedState("sensor.humidity", "51")
	h.Advance(24*time.Hour-30*time.Second, true)
	status = read()
	if status.Humidity.High == nil || status.Humidity.High.Value != 51 || !status.Humidity.High.At.Equal(status.WindowStart.Add(30*time.Second)) ||
		status.Humidity.Low == nil || status.Humidity.Low.Value != 51 ||
		len(status.Fan) != 2 || status.Fan[0][0] != 0 || status.Fan[0][1] != -1 || status.Fan[1][0] != 30_000 || status.Fan[1][1] != 0 {
		t.Fatalf("window did not expire older extremes and retain the boundary state: %+v", status)
	}
}
