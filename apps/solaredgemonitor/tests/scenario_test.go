package solaredgemonitor_test

import (
	"appdgo"
	"appdgo/apps/solaredgemonitor"
	"appdgo/internal/testsupport"
	"appdgo/internal/web"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const instanceID = "test-solar"

const config = `{
	"entities": {
		"problem": "binary_sensor.inverter_problem", "status": "sensor.inverter_status",
		"vendor_status": "sensor.vendor", "grid_status": "binary_sensor.grid", "ac_power": "sensor.solar_power",
		"ac_energy": "sensor.energy", "cloud_coverage": "sensor.cloud", "precipitation_kind": "sensor.precipitation"
	},
	"limits": {}, "notifications": {"low_daily_yield":true,"low_daytime_output":true}
}`

func solarHA(t *testing.T, start time.Time, sun string) *testsupport.HA {
	t.Helper()
	ha := testsupport.NewHA(t, map[string]string{
		"binary_sensor.inverter_problem": "off", "sensor.inverter_status": "I_STATUS_MPPT",
		"sensor.vendor": "0x0", "binary_sensor.grid": "on", "sensor.solar_power": "4200", "sensor.energy": "1000",
		"sensor.cloud": "90", "sensor.precipitation": "None", "sun.sun": sun,
	})
	ha.SetAttributes("sun.sun", map[string]any{
		"elevation":    34.0,
		"next_rising":  start.Add(time.Hour).Format(time.RFC3339),
		"next_setting": start.Add(12 * time.Hour).Format(time.RFC3339),
	})
	return ha
}

func startApp(t *testing.T, ha *testsupport.HA, start time.Time) (*testsupport.SystemHarness, chan appdgo.PageFireEvent) {
	t.Helper()
	h, _ := testsupport.StartSystemHarness(t, filepath.Join(t.TempDir(), "solar.sqlite"), start, ha)
	if err := h.Runtime.RegisterType(t.Context(), solaredgemonitor.Type()); err != nil {
		t.Fatal(err)
	}
	save(t, h, json.RawMessage(config), 0)
	events := make(chan appdgo.PageFireEvent, 32)
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event appdgo.PageFireEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.HasPrefix(event.IncidentKey, instanceID+"/") {
			events <- event
		}
		json.NewEncoder(w).Encode(map[string]string{"event_id": event.EventID, "status": "applied"})
	}))
	t.Cleanup(sink.Close)
	key := "solar-test-pagefire"
	id, err := h.Runtime.SavePageFireSettings(t.Context(), appdgo.PageFireInput{URL: sink.URL, Key: &key, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, id); result.Status != "completed" {
		t.Fatal(result)
	}
	testsupport.Connect(t, h.Runtime, ha, "UTC")
	testsupport.WaitAppReady(t, h.Runtime, instanceID)
	h.SuspendKeepalive()
	return h, events
}

func save(t *testing.T, h *testsupport.SystemHarness, raw json.RawMessage, revision int64) appdgo.Operation {
	t.Helper()
	id, err := h.Runtime.SaveInstance(t.Context(), appdgo.InstanceInput{
		ID: instanceID, Type: "solaredge-monitor", Name: "SolarEdge", Enabled: true, ExpectedRevision: revision, Config: raw,
	}, revision == 0)
	if err != nil {
		t.Fatal(err)
	}
	op := testsupport.WaitOperation(t, h.Runtime, id)
	if op.Status != "completed" {
		t.Fatalf("save SolarEdge instance: %+v", op)
	}
	return op
}

func event(t *testing.T, events chan appdgo.PageFireEvent, kind, severity string) appdgo.PageFireEvent {
	t.Helper()
	select {
	case e := <-events:
		if e.Event != kind || e.Severity != severity {
			t.Fatalf("want %s/%s, got %+v", kind, severity, e)
		}
		return e
	case <-time.After(2 * time.Second):
		t.Fatalf("missing PageFire %s/%s", kind, severity)
		return appdgo.PageFireEvent{}
	}
}

type status struct {
	Status string                            `json:"status"`
	Open   int                               `json:"open"`
	Weekly struct{ Issues, Escalations int } `json:"weekly"`
	Recent []struct {
		Kind        string     `json:"kind"`
		Priority    string     `json:"priority"`
		Details     string     `json:"details"`
		RecoveredAt *time.Time `json:"recovered_at"`
	} `json:"recent"`
	Notifications map[string]bool `json:"notifications"`
}

func dashboard(t *testing.T, h *testsupport.SystemHarness) status {
	t.Helper()
	result, err := h.Runtime.RequestApp(t.Context(), instanceID, appdgo.AppRequest{Method: "GET", Path: "dashboard-status"})
	var resultStatus status
	if err != nil || result.Status != 200 || json.Unmarshal(result.Body, &resultStatus) != nil {
		t.Fatalf("dashboard lookup: %+v, %v", result, err)
	}
	return resultStatus
}

func TestFaultEscalationRecoveryAndLiveMute(t *testing.T) {
	start := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	h, events := startApp(t, solarHA(t, start, "above_horizon"), start)
	if d := dashboard(t, h); d.Status != "all_clear" || d.Weekly.Issues != 0 {
		t.Fatal(d)
	}
	h.SetObservedState("binary_sensor.inverter_problem", "on")
	h.SetObservedState("sensor.vendor", "0xabc")
	h.SetObservedState("sensor.solar_power", "0")
	h.Advance(6*time.Second, true)
	open := event(t, events, "start", "mid")
	if !strings.Contains(open.Details, "0xabc") {
		t.Fatalf("vendor evidence missing: %+v", open)
	}

	h.Advance(15*time.Minute, true)
	high := event(t, events, "info", "high")
	if high.IncidentKey != open.IncidentKey || high.EventID == open.EventID {
		t.Fatalf("wrong escalation identity: %+v → %+v", open, high)
	}
	if d := dashboard(t, h); d.Open != 1 || d.Weekly.Issues != 1 || d.Weekly.Escalations != 1 || d.Recent[0].Priority != "high" {
		t.Fatal(d)
	}

	saved, err := h.Runtime.SavedInstance(t.Context(), instanceID)
	if err != nil {
		t.Fatal(err)
	}
	var pending map[string]any
	json.Unmarshal(saved.Config, &pending)
	pending["notifications"].(map[string]any)["inverter_fault"] = false
	raw, _ := json.Marshal(pending)
	op := save(t, h, raw, saved.Revision)
	if strings.Contains(string(op.Result), `"restart_required":true`) || dashboard(t, h).Notifications["inverter_fault"] {
		t.Fatalf("mute did not apply live: %s", op.Result)
	}
	h.SetObservedState("binary_sensor.inverter_problem", "unavailable")
	if d := dashboard(t, h); d.Open != 1 {
		t.Fatalf("unavailable closed fault: %+v", d)
	}
	h.SetObservedState("binary_sensor.inverter_problem", "off")
	if stop := event(t, events, "stop", ""); stop.IncidentKey != open.IncidentKey || stop.EventID == open.EventID {
		t.Fatalf("incorrect recovery: %+v", stop)
	}
	h.SetObservedState("binary_sensor.inverter_problem", "on")
	h.Advance(16*time.Minute, true)
	h.SetObservedState("binary_sensor.inverter_problem", "off")
	if d := dashboard(t, h); d.Open != 0 || d.Weekly.Issues != 2 || d.Weekly.Escalations != 2 {
		t.Fatal(d)
	}
	handler := (&web.Server{Runtime: h.Runtime, ListenPort: "8080"}).Handler()
	metrics := httptest.NewRecorder()
	handler.ServeHTTP(metrics, httptest.NewRequest(http.MethodGet, "http://localhost:8080/metrics", nil))
	if !strings.Contains(metrics.Body.String(), `appdgo_app_dynamic_issues_detected_total{app="test-solar",app_type="solaredge-monitor"} 2`) {
		t.Fatalf("missing app counter in /metrics (HTTP %d)", metrics.Code)
	}
	select {
	case extra := <-events:
		t.Fatalf("muted fault sent %+v", extra)
	default:
	}
}

func TestDaylightWeatherAndTelemetry(t *testing.T) {
	start := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	h, events := startApp(t, solarHA(t, start, "above_horizon"), start)
	h.SetObservedState("sensor.solar_power", "20")
	h.Advance(50*time.Minute, true)
	if d := dashboard(t, h); d.Open != 0 {
		t.Fatalf("unverified weather qualified: %+v", d)
	}

	h.SetObservedState("sensor.cloud", "12")
	h.Advance(30*time.Minute, true)
	h.SetObservedState("sensor.precipitation", "Rain")
	h.Advance(20*time.Minute, true)
	if d := dashboard(t, h); d.Open != 0 {
		t.Fatalf("rain did not reset timer: %+v", d)
	}
	h.SetObservedState("sensor.precipitation", "None")
	h.SetObservedState("sensor.cloud", "13")
	h.Advance(45*time.Minute+time.Second, true)
	open := event(t, events, "start", "mid")
	if !strings.Contains(open.IncidentKey, "low_daytime_output") {
		t.Fatal(open)
	}
	h.SetObservedState("sensor.solar_power", "1500")
	event(t, events, "stop", "")
	h.SetObservedState("sensor.solar_power", "unavailable")
	h.Advance(15*time.Minute+time.Second, true)
	if received := event(t, events, "start", "mid"); !strings.Contains(received.IncidentKey, "missing_telemetry") {
		t.Fatal(received)
	}
	h.SetObservedState("sensor.solar_power", "1500")
	event(t, events, "stop", "")
}

func TestCompleteDayReportsYieldAndNightDoesNotAlert(t *testing.T) {
	start := time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)
	ha := solarHA(t, start, "below_horizon")
	ha.SetState("sensor.solar_power", "0")
	h, events := startApp(t, ha, start)
	h.Advance(2*time.Hour, true)
	h.SetObservedState("sun.sun", "above_horizon")
	h.SetObservedState("sensor.energy", "1000.4")
	h.Advance(10*time.Hour, true)
	h.SetObservedState("sun.sun", "below_horizon")
	h.Advance(21*time.Minute, true)
	result := event(t, events, "info", "mid")
	if !strings.Contains(result.Summary, "0.40 kWh") || !strings.Contains(result.IncidentKey, "low_daily_yield") {
		t.Fatal(result)
	}
	if d := dashboard(t, h); d.Open != 0 || d.Weekly.Issues != 1 || d.Recent[0].Kind != "low_daily_yield" {
		t.Fatal(d)
	}
}

func TestReviewedManifestAndDashboardAssets(t *testing.T) {
	raw, err := os.ReadFile("../../../examples/apps/appdgo-instances.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Instances []struct {
			ID, Name, Type string
			Enabled        bool
			Config         map[string]any
		}
	}
	if err = yaml.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, instance := range manifest.Instances {
		if instance.ID != "solaredge-monitor-i1" {
			continue
		}
		if !instance.Enabled || instance.Type != "solaredge-monitor" {
			t.Fatal(instance)
		}
		runtime, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "manifest.sqlite"))
		if err := runtime.RegisterType(t.Context(), solaredgemonitor.Type()); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(instance.Config)
		id, err := runtime.SaveInstance(t.Context(), appdgo.InstanceInput{
			ID: instance.ID, Type: instance.Type, Name: instance.Name, Enabled: true, Config: data,
		}, true)
		if err != nil {
			t.Fatal(err)
		}
		if result := testsupport.WaitOperation(t, runtime, id); result.Status != "completed" {
			t.Fatal(result)
		}
		handler := (&web.Server{Runtime: runtime, ListenPort: "8080"}).Handler()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest("GET", "http://localhost:8080/dashboards/"+instance.ID+"/", nil))
		if response.Code != 200 || !strings.Contains(response.Body.String(), "Last 5") {
			t.Fatalf("dashboard was not served: %d %s", response.Code, response.Body)
		}
		return
	}
	t.Fatal("enabled SolarEdge instance missing from the example manifest")
}

func TestDashboardCapsRowsAndPreservesAnOpenFaultAcrossReconnect(t *testing.T) {
	start := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	h, events := startApp(t, solarHA(t, start, "above_horizon"), start)
	for i := 0; i < 5; i++ {
		h.SetObservedState("binary_sensor.inverter_problem", "on")
		h.SetObservedState("binary_sensor.inverter_problem", "off")
		open := event(t, events, "start", "mid")
		stop := event(t, events, "stop", "")
		if open.IncidentKey != stop.IncidentKey {
			t.Fatalf("unpaired short fault: %+v then %+v", open, stop)
		}
	}
	h.SetObservedState("binary_sensor.inverter_problem", "on")
	h.Advance(6*time.Second, true)
	open := event(t, events, "start", "mid")
	h.Advance(12*time.Minute, true)
	revision := testsupport.Snapshot(t, h.Runtime).Status.ExecutionEpoch
	if _, err := h.Runtime.Reconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	testsupport.WaitFor(t, func() bool {
		status := testsupport.Snapshot(t, h.Runtime).Status
		return status.Ready && status.ExecutionEpoch > revision
	})
	testsupport.WaitAppReady(t, h.Runtime, instanceID)
	h.SuspendKeepalive()
	h.Advance(4*time.Minute, true)
	if d := dashboard(t, h); d.Open != 1 || d.Weekly.Issues != 6 || d.Weekly.Escalations != 0 || len(d.Recent) != 5 {
		t.Fatalf("reconnect duplicated the issue or resumed an interrupted escalation: %+v", d)
	}
	h.SetObservedState("binary_sensor.inverter_problem", "off")
	if stop := event(t, events, "stop", ""); stop.IncidentKey != open.IncidentKey {
		t.Fatalf("reconnect lost the original fault incident: %+v", stop)
	}
	h.Advance(7*24*time.Hour, true)
	if d := dashboard(t, h); d.Open != 0 || d.Weekly.Issues != 0 || len(d.Recent) != 0 {
		t.Fatalf("expired weekly history remained visible: %+v", d)
	}
}
