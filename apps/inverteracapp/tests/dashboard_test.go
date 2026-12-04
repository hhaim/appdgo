package inverteracapp_test

import (
	"appdgo"
	"appdgo/apps/inverteracapp"
	"appdgo/internal/storage"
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

type dashboardCheck struct {
	At      time.Time
	Outcome string
	Indoor  *float64
	Outdoor *float64
	Limits  struct {
		CoolAbove float64 `json:"cool_above"`
		HeatBelow float64 `json:"heat_below"`
	}
}

type dashboardReading struct {
	At    time.Time
	Value float64
}

type dashboardStatus struct {
	AsOf        time.Time `json:"as_of"`
	WindowStart time.Time `json:"window_start"`
	Mode        string
	Indoor      struct {
		Current   *float64
		Fresh     bool
		High, Low *dashboardReading
		Points    [][2]*float64
	}
	Outdoor struct {
		Current *float64
		Fresh   bool
	}
	Modes []struct {
		At         time.Time
		Mode       string
		StopReason string `json:"stop_reason"`
		Start      *dashboardCheck
		Recheck    *dashboardCheck
	}
}

func TestDashboardRestoresHistoryWhileBasementSensorsRecover(t *testing.T) {
	const id = "basement-ac"
	start := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "inverter.sqlite")
	ha := testsupport.NewHA(t, map[string]string{
		"climate.ac": "off", "input_boolean.manual": "off", "input_boolean.enabled": "on",
		"sensor.indoor": "30", "sensor.outdoor": "31", "sensor.temperature": "29", "sensor.humidity": "55",
	})
	h, stop := testsupport.StartSystemHarness(t, path, start, ha)
	ctx := t.Context()
	if err := h.Runtime.RegisterType(ctx, inverteracapp.Type()); err != nil {
		t.Fatal(err)
	}
	config := strings.Replace(inverterConfig, `"sensor_inside":"sensor.indoor"`,
		`"sensor_inside":"sensor.indoor","sensor_inside_sources":["sensor.temperature","sensor.humidity"]`, 1)
	op, err := h.Runtime.SaveInstance(ctx, appdgo.InstanceInput{
		ID: id, Type: "inverter-ac-app", Name: "Basement AC", Enabled: true, Config: json.RawMessage(config),
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, op); result.Status != "completed" {
		t.Fatal(result)
	}
	testsupport.Connect(t, h.Runtime, ha, "Asia/Jerusalem")
	testsupport.WaitAppReady(t, h.Runtime, id)
	h.SuspendKeepalive()
	h.Advance(time.Hour-time.Minute, true)
	h.SetObservedState("sensor.indoor", "32")
	h.Advance(time.Minute, true)
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testsupport.WaitFor(t, func() bool {
		history, err := db.LoadAppHistory()
		if err != nil {
			t.Fatal(err)
		}
		return history[id].CapturedAt.Equal(start.Add(time.Hour))
	})
	stop()

	ha.SetState("sensor.temperature", "unknown")
	ha.SetState("sensor.humidity", "unknown")
	ha.SetState("input_boolean.manual", "on")
	restarted, _ := testsupport.StartSystemHarness(t, path, start.Add(90*time.Minute), ha)
	if err := restarted.Runtime.RegisterType(ctx, inverteracapp.Type()); err != nil {
		t.Fatal(err)
	}
	testsupport.WaitAppReady(t, restarted.Runtime, id)
	restarted.SuspendKeepalive()
	read := func() dashboardStatus {
		t.Helper()
		response, err := restarted.Runtime.RequestApp(ctx, id, appdgo.AppRequest{Method: http.MethodGet, Path: "dashboard-status"})
		var status dashboardStatus
		if err != nil || response.Status != http.StatusOK || json.Unmarshal(response.Body, &status) != nil {
			t.Fatalf("dashboard response: %s (%v)", response.Body, err)
		}
		return status
	}
	status := read()
	points := status.Indoor.Points
	if status.Indoor.Current != nil || status.Indoor.Fresh || status.Indoor.High == nil || status.Indoor.High.Value != 32 ||
		len(points) != 3 || points[2][1] != nil {
		t.Fatalf("expected an unknown indoor reading with saved history and a gap: %+v", status.Indoor)
	}

	restarted.SetObservedState("sensor.indoor", "34") // A derived value while its sources are missing.
	restarted.SetObservedState("sensor.outdoor", "31")
	restarted.SetObservedState("sensor.temperature", "29")
	restarted.SetObservedState("sensor.humidity", "55")
	restarted.Advance(time.Second, true)
	if status := read(); status.Indoor.Current != nil || status.Indoor.Fresh || !status.Outdoor.Fresh || ha.ServiceCount.Load() != 0 {
		t.Fatalf("a cached or fallback reading was used before a new indoor sample: %+v", status)
	}
	restarted.SetObservedState("sensor.indoor", "34") // The recovered value may round to the same number.
	restarted.RequireService("climate", "set_temperature", "climate.ac")
	status = read()
	if status.Indoor.Current == nil || *status.Indoor.Current != 34 || !status.Indoor.Fresh {
		t.Fatalf("expected the new indoor reading: %+v", status.Indoor)
	}

	restarted.Advance(time.Second, true)
	restarted.SetObservedState("sensor.humidity", "unavailable")
	status = read()
	points = status.Indoor.Points
	if status.Indoor.Current != nil || status.Indoor.Fresh || points[len(points)-1][1] != nil {
		t.Fatalf("expected a new gap after losing a source: %+v", status.Indoor)
	}
}

func TestDashboardSeparatesACCommandsFromReportedCycles(t *testing.T) {
	start := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	ha := testsupport.NewHA(t, map[string]string{
		"climate.ac": "off", "input_boolean.manual": "on", "input_boolean.enabled": "on",
		"sensor.indoor": "24", "sensor.outdoor": "31",
	})
	ha.HoldServiceState.Store(true)
	h, _ := testsupport.StartSystemHarness(t, filepath.Join(t.TempDir(), "inverter.sqlite"), start, ha)
	ctx := t.Context()
	if err := h.Runtime.RegisterType(ctx, inverteracapp.Type()); err != nil {
		t.Fatal(err)
	}
	const id = "basement-ac"
	operation, err := h.Runtime.SaveInstance(ctx, appdgo.InstanceInput{
		ID: id, Type: "inverter-ac-app", Name: "Basement AC", Enabled: true, Config: json.RawMessage(inverterConfig),
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, operation); result.Status != "completed" {
		t.Fatal(result)
	}
	handler := (&web.Server{Runtime: h.Runtime, ListenPort: "8080"}).Handler()
	request := func(method, path string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(method, "http://localhost:8080"+path, nil))
		return response
	}
	if response := request(http.MethodGet, "/dashboards/"+id+"/"); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), "24h indoor high") {
		t.Fatalf("dashboard assets returned %d: %s", response.Code, response.Body)
	}
	const endpoint = "/api/apps/" + id + "/dashboard-status"
	if response := request(http.MethodGet, endpoint); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected readiness gate, got %d", response.Code)
	}
	read := func() dashboardStatus {
		t.Helper()
		response := request(http.MethodGet, endpoint)
		var status dashboardStatus
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &status) != nil {
			t.Fatalf("dashboard status: %d %s", response.Code, response.Body)
		}
		if status.AsOf.Sub(status.WindowStart) != 24*time.Hour {
			t.Fatalf("unexpected history window: %v to %v", status.WindowStart, status.AsOf)
		}
		return status
	}
	testsupport.Connect(t, h.Runtime, ha, "Asia/Jerusalem")
	testsupport.WaitAppReady(t, h.Runtime, id)
	h.SuspendKeepalive()
	initial := read()
	if initial.Indoor.Current == nil || *initial.Indoor.Current != 24 || initial.Indoor.Fresh ||
		len(initial.Modes) != 1 || initial.Modes[0].At.Before(start) {
		t.Fatalf("hydrated readings or initial mode: %+v", initial)
	}

	h.Advance(time.Second, true)
	h.SetObservedState("sensor.indoor", "28")
	h.SetObservedState("sensor.outdoor", "31")
	h.RequireService("climate", "set_temperature", "climate.ac")
	if status := read(); status.Mode != "off" || len(status.Modes) != 1 || !status.Indoor.Fresh || !status.Outdoor.Fresh {
		t.Fatalf("start request appeared as reported cooling: %+v", status)
	}
	h.Advance(3*time.Second, true)
	h.SetObservedState("climate.ac", "cool")
	h.Advance(20*time.Second, true)
	h.SetObservedState("sensor.indoor", "25")
	h.Advance(41*time.Second, true)
	h.RequireService("climate", "turn_off", "climate.ac")
	if status := read(); status.Mode != "cool" || len(status.Modes) != 2 || status.Modes[1].Recheck != nil {
		t.Fatalf("OFF request appeared as confirmation or recheck: %+v", status)
	}
	h.Advance(time.Second, true)
	h.SetObservedState("climate.ac", "off")
	h.Advance(time.Minute+time.Second, true)
	status := read()
	if len(status.Modes) != 3 || status.Modes[1].Mode != "cool" || status.Modes[2].Mode != "off" {
		t.Fatalf("missing observed cooling cycle: %+v", status)
	}
	cooling := status.Modes[1]
	if cooling.Start == nil || cooling.Start.Indoor == nil || *cooling.Start.Indoor != 28 ||
		cooling.Start.Limits.CoolAbove != 26 || !cooling.At.After(cooling.Start.At) || cooling.StopReason != "run limit reached" ||
		cooling.Recheck == nil || cooling.Recheck.Outcome != "thresholds_unmet" ||
		cooling.Recheck.Indoor == nil || *cooling.Recheck.Indoor != 25 || cooling.Recheck.At.Sub(status.Modes[2].At) < time.Minute {
		t.Fatalf("unexpected cooling details: %+v start=%+v recheck=%+v", cooling, cooling.Start, cooling.Recheck)
	}
	if status.Indoor.High == nil || status.Indoor.High.Value != 28 || status.Indoor.Low == nil || status.Indoor.Low.Value != 24 ||
		status.Outdoor.Current == nil || *status.Outdoor.Current != 31 {
		t.Fatalf("unexpected heat-index readings: %+v", status)
	}
	if response := request(http.MethodGet, "/api/apps/"+id+"/tuning-context"); response.Code != http.StatusOK {
		t.Fatalf("tuning context unavailable: %d %s", response.Code, response.Body)
	}

	h.SetObservedState("sensor.indoor", "18")
	h.SetObservedState("sensor.outdoor", "16")
	h.RequireService("climate", "set_temperature", "climate.ac")
	h.Advance(time.Second, true)
	h.SetObservedState("climate.ac", "heat")
	h.Advance(time.Second, true)
	h.SetObservedState("climate.ac", "unavailable")
	h.SetObservedState("sensor.indoor", "unavailable")
	status = read()
	if len(status.Modes) != 5 || status.Modes[3].Mode != "heat" || status.Modes[3].Start == nil ||
		status.Modes[3].Start.Limits.HeatBelow != 19 || status.Modes[4].Mode != "unknown" ||
		status.Indoor.Current != nil || status.Indoor.Points[len(status.Indoor.Points)-1][1] != nil {
		t.Fatalf("unavailable observations or heating not recorded: %+v", status)
	}
	h.Advance(time.Second, true)
	h.SetObservedState("climate.ac", "off")
	h.SetObservedState("sensor.indoor", "-1")
	h.Advance(24*time.Hour+time.Second, true)
	status = read()
	if len(status.Modes) != 1 || status.Modes[0].Mode != "off" || status.Indoor.High == nil ||
		status.Indoor.High.Value != -1 || status.Indoor.Low == nil || status.Indoor.Low.Value != -1 ||
		!status.Indoor.High.At.Equal(status.WindowStart) {
		t.Fatalf("24h window did not expire old observations and retain its boundary: %+v", status)
	}
}
