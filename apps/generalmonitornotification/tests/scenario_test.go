package generalmonitornotification_test

import (
	"appdgo"
	"appdgo/apps/generalmonitornotification"
	"appdgo/internal/storage"
	"appdgo/internal/testsupport"
	"appdgo/internal/web"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	instance  = "test-monitor"
	appType   = "general-monitor-notification"
	kitchen   = "binary_sensor.kitchen_smoke"
	hallway   = "binary_sensor.hallway_smoke"
	water     = "sensor.house_water_pressure"
	office    = "sensor.office_co2"
	timerTick = 200 * time.Millisecond
)

var start = time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)

func designConfig(t *testing.T) json.RawMessage {
	t.Helper()
	body, err := os.ReadFile("../../../docs/general-monitor-notification.md")
	if err != nil {
		t.Fatal(err)
	}
	_, yamlBody, ok := strings.Cut(string(body), "```yaml\n")
	if !ok {
		t.Fatal("design is missing the example rulebook")
	}
	yamlBody, _, _ = strings.Cut(yamlBody, "\n```")
	var manifest struct {
		Instances []struct{ Config map[string]any }
	}
	if err := yaml.Unmarshal([]byte(yamlBody), &manifest); err != nil || len(manifest.Instances) != 1 {
		t.Fatalf("invalid example rulebook: %v", err)
	}
	raw, err := json.Marshal(manifest.Instances[0].Config)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func testHA(t *testing.T, states map[string]string) *testsupport.HA {
	t.Helper()
	ha := testsupport.NewHA(t, states)
	for id, attributes := range map[string]map[string]any{
		kitchen: {"friendly_name": "Kitchen smoke"},
		hallway: {"friendly_name": "Hallway smoke"},
		water:   {"friendly_name": "House water pressure", "unit_of_measurement": "bar"},
		office:  {"friendly_name": "Office CO₂", "unit_of_measurement": "ppm"},
	} {
		ha.SetAttributes(id, attributes)
	}
	return ha
}

func receiver(t *testing.T, fail func(appdgo.PageFireEvent) bool) (*httptest.Server, <-chan appdgo.PageFireEvent) {
	t.Helper()
	events := make(chan appdgo.PageFireEvent, 128)
	active := make(map[string]bool)
	seen := make(map[string]bool)
	var mu sync.Mutex
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e appdgo.PageFireEvent
		if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.HasPrefix(e.IncidentKey, instance+"/") {
			events <- e
		}
		if fail != nil && fail(e) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		status := "applied"
		switch {
		case seen[e.EventID]:
			status = "already_seen"
		case e.Event == "start" && active[e.IncidentKey]:
			status = "duplicate_active"
		case e.Event == "start":
			active[e.IncidentKey] = true
		case e.Event == "stop" && !active[e.IncidentKey]:
			status = "not_active"
		case e.Event == "stop":
			delete(active, e.IncidentKey)
		}
		seen[e.EventID] = true
		_ = json.NewEncoder(w).Encode(map[string]string{"status": status, "event_id": e.EventID})
	}))
	t.Cleanup(sink.Close)
	return sink, events
}

func boot(t *testing.T, path string, now time.Time, ha *testsupport.HA) (*testsupport.SystemHarness, func()) {
	t.Helper()
	h, stop := testsupport.StartSystemHarness(t, path, now, ha)
	if err := h.Runtime.RegisterType(t.Context(), generalmonitornotification.Type()); err != nil {
		t.Fatal(err)
	}
	return h, stop
}

func save(t *testing.T, h *testsupport.SystemHarness, id string, config json.RawMessage) {
	t.Helper()
	op, err := h.Runtime.SaveInstance(t.Context(), appdgo.InstanceInput{
		ID: id, Type: appType, Name: "Test monitor", Enabled: true, Config: config,
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, op); result.Status != "completed" {
		t.Fatalf("save instance: %+v", result)
	}
}

func configurePageFire(t *testing.T, h *testsupport.SystemHarness, sink *httptest.Server) {
	t.Helper()
	key := "test-ingestion-key"
	op, err := h.Runtime.SavePageFireSettings(t.Context(), appdgo.PageFireInput{URL: sink.URL, Enabled: true, Key: &key})
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, op); result.Status != "completed" {
		t.Fatalf("save PageFire: %+v", result)
	}
}

func connect(t *testing.T, h *testsupport.SystemHarness) {
	t.Helper()
	testsupport.Connect(t, h.Runtime, h.HA, "UTC")
	testsupport.WaitAppReady(t, h.Runtime, instance)
	h.SuspendKeepalive()
}

func next[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for notification")
		var zero T
		return zero
	}
}

func noEvent[T any](t *testing.T, values <-chan T) {
	t.Helper()
	select {
	case value := <-values:
		t.Fatalf("unexpected notification: %+v", value)
	case <-time.After(30 * time.Millisecond):
	}
}

type report struct {
	Status      string
	Open        int
	Weekly      int
	Unavailable int
	Rules       []struct {
		Entity, Phase, Unavailable string
		Deadline                   time.Time
		Routes                     []struct{ ID, Opening, Recovery string }
	}
	Recent []struct {
		ID, Entity, Summary string
		Started, Recovered  time.Time
		ObservationGap      bool `json:"observation_gap"`
		Deliveries          map[string]struct {
			Opening, Recovery struct{ Status string }
		}
	}
}

func dashboard(t *testing.T, h *testsupport.SystemHarness, id string) report {
	t.Helper()
	result, err := h.Runtime.RequestApp(t.Context(), id, appdgo.AppRequest{Method: "GET", Path: "dashboard-status"})
	var view report
	if err != nil || result.Status != 200 || json.Unmarshal(result.Body, &view) != nil {
		t.Fatalf("dashboard response status=%d body=%s error=%v", result.Status, result.Body, err)
	}
	return view
}

func metric(t *testing.T, h *testsupport.SystemHarness, name string, value int) {
	t.Helper()
	want := fmt.Sprintf("appdgo_app_dynamic_%s{app=%q,app_type=%q} %d", name, instance, appType, value)
	testsupport.WaitFor(t, func() bool {
		metrics, err := h.Runtime.Metrics(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(metrics, want+"\n") {
			return true
		}
		// Transport receipts are delivered to app callbacks on the next runtime tick.
		h.Advance(timerTick, false)
		return false
	})
}

func TestSmokeTimersFanOutAndRecoverSeparately(t *testing.T) {
	ha := testHA(t, map[string]string{kitchen: "off", hallway: "off", water: "2.4", office: "900"})
	sink, events := receiver(t, nil)
	h, _ := boot(t, filepath.Join(t.TempDir(), "app.sqlite"), start, ha)
	save(t, h, instance, designConfig(t))
	configurePageFire(t, h, sink)
	connect(t, h)
	// Initial normal readings reconcile possible incidents from a previous process.
	for range 2 {
		if e := next(t, events); e.Event != "stop" || !strings.Contains(e.IncidentKey, "/smoke/") {
			t.Fatalf("unexpected startup reconciliation: %+v", e)
		}
	}

	h.SetObservedState(kitchen, "on")
	h.Advance(4*time.Second, true)
	h.SetObservedState(hallway, "on")
	view := dashboard(t, h, instance)
	if view.Rules[1].Deadline.Sub(view.Rules[0].Deadline) != 4*time.Second || view.Open != 0 {
		t.Fatalf("expected independent deadlines: %+v", view)
	}
	h.Advance(6*time.Second+timerTick, true)
	first := next(t, events)
	if first.Event != "start" || first.Severity != "high" || !strings.Contains(first.Summary, "Kitchen smoke") {
		t.Fatalf("unexpected kitchen start: %+v", first)
	}
	checkTelegram(t, ha, "Kitchen smoke")
	if view := dashboard(t, h, instance); view.Open != 1 || view.Rules[1].Phase != "qualifying" {
		t.Fatalf("hallway should still be qualifying: %+v", view)
	}
	h.Advance(4*time.Second, true)
	second := next(t, events)
	if second.Event != "start" || second.IncidentKey == first.IncidentKey || !strings.Contains(second.Summary, "Hallway smoke") {
		t.Fatalf("expected separate hallway start: %+v", second)
	}
	checkTelegram(t, ha, "Hallway smoke")

	h.SetObservedState(hallway, "unavailable")
	if view := dashboard(t, h, instance); view.Open != 2 || view.Rules[1].Unavailable == "" {
		t.Fatalf("unavailable sensor must preserve its incident: %+v", view)
	}
	noEvent(t, events)
	h.SetObservedState(hallway, "off")
	stop := next(t, events)
	if stop.Event != "stop" || stop.IncidentKey != second.IncidentKey || stop.EventID == second.EventID {
		t.Fatalf("hallway recovery used wrong identity: %+v", stop)
	}
	checkTelegram(t, ha, "Hallway smoke reports that its smoke alarm cleared")
	if view := dashboard(t, h, instance); view.Open != 1 || view.Rules[0].Phase != "open" || view.Recent[0].Recovered.IsZero() || !view.Recent[0].ObservationGap {
		t.Fatalf("kitchen incident should stay open: %+v", view)
	}
	metric(t, h, "issues_detected_total", 2)
	metric(t, h, "issues_recovered_total", 1)
	metric(t, h, "notifications_acknowledged_total", 9)
	metric(t, h, "rule_inputs_unavailable_total", 4)
	noEvent(t, events)
}

func checkTelegram(t *testing.T, ha *testsupport.HA, message string) {
	t.Helper()
	got := make(map[string]bool)
	for range 2 {
		call := next(t, ha.ServiceCalls)
		if call.Domain != "notify" || !strings.Contains(fmt.Sprint(call.Data["message"]), message) {
			t.Fatalf("unexpected Telegram call: %+v", call)
		}
		got[call.Service] = true
	}
	if !got["telegram_home"] || !got["telegram_oncall"] {
		t.Fatalf("expected both Telegram routes, got %+v", got)
	}
}

func TestSampledTelegramRecoveryAndPairedPageFireInfo(t *testing.T) {
	ha := testHA(t, map[string]string{water: "1.2", office: "1680"})
	sink, events := receiver(t, nil)
	h, _ := boot(t, filepath.Join(t.TempDir(), "app.sqlite"), start, ha)
	save(t, h, instance, designConfig(t))
	configurePageFire(t, h, sink)
	connect(t, h)
	for range 5 {
		h.Advance(time.Minute, true)
	}
	noEvent(t, ha.ServiceCalls)
	h.Advance(time.Minute+timerTick, true)
	opening := next(t, ha.ServiceCalls)
	if opening.Service != "telegram_home" || !strings.Contains(fmt.Sprint(opening.Data["message"]), "below 1.5 bar") {
		t.Fatalf("unexpected water-pressure alert: %+v", opening)
	}
	h.SetObservedState(water, "1.5")
	noEvent(t, ha.ServiceCalls)
	h.Advance(time.Minute, true)
	recovery := next(t, ha.ServiceCalls)
	if recovery.Service != opening.Service || recovery.Data["message"] != "[HIGH] STOP · House water pressure recovered to 1.5 bar." {
		t.Fatalf("unexpected water-pressure recovery: %+v", recovery)
	}
	for range 4 {
		h.Advance(time.Minute, true)
	}
	info := next(t, events)
	if info.Event != "info" || info.Severity != "low" || !strings.HasPrefix(info.Summary, "START · Office CO₂") {
		t.Fatalf("unexpected opening INFO: %+v", info)
	}
	h.SetObservedState(office, "1500")
	h.Advance(time.Minute, true)
	stop := next(t, events)
	if stop.Event != "info" || stop.Severity != "low" || stop.IncidentKey != info.IncidentKey || stop.EventID == info.EventID || !strings.HasPrefix(stop.Summary, "STOP · Office CO₂") {
		t.Fatalf("unexpected recovery INFO: %+v", stop)
	}
	metric(t, h, "issues_recovered_total", 2)
	metric(t, h, "notifications_acknowledged_total", 4)
	noEvent(t, ha.ServiceCalls)
	noEvent(t, events)
}

const highRule = `{"notification_routes":[{"id":"pf","type":"pagefire"}],"rules":[{"id":"smoke","label":"Smoke","category":"fire","sensors":["binary_sensor.kitchen_smoke"],"operator":"eq","threshold":"on","for_seconds":10,"routes":["pf"],"message":"{sensor} detected smoke."}]}`

func TestRetryKeepsIDAndColdRestartReconciles(t *testing.T) {
	var failed atomic.Bool
	ha := testHA(t, map[string]string{kitchen: "on"})
	sink, events := receiver(t, func(event appdgo.PageFireEvent) bool {
		return event.Event == "start" && failed.CompareAndSwap(false, true)
	})
	db := filepath.Join(t.TempDir(), "app.sqlite")
	h, stop := boot(t, db, start, ha)
	save(t, h, instance, json.RawMessage(highRule))
	configurePageFire(t, h, sink)
	connect(t, h)
	h.Advance(10*time.Second+timerTick, true)
	first := next(t, events)
	metric(t, h, "notification_attempt_failures_total", 1)
	h.Advance(5*time.Second+timerTick, true)
	retry := next(t, events)
	if first != retry || first.Event != "start" {
		t.Fatalf("retry changed the logical start: %+v vs %+v", first, retry)
	}
	metric(t, h, "notifications_acknowledged_total", 1)
	stop()

	// The process stopped before the first hourly history checkpoint.
	ha.SetState(kitchen, "off")
	h, _ = boot(t, db, start.Add(time.Minute), ha)
	if err := h.Clock.Advance(t.Context(), time.Second, nil); err != nil {
		t.Fatal(err)
	}
	testsupport.WaitAppReady(t, h.Runtime, instance)
	recovery := next(t, events)
	if recovery.Event != "stop" || recovery.IncidentKey != first.IncidentKey || recovery.EventID == first.EventID {
		t.Fatalf("startup did not reconcile remote incident: %+v", recovery)
	}
	if view := dashboard(t, h, instance); view.Open != 0 || view.Weekly != 0 || len(view.Recent) != 0 {
		t.Fatalf("startup reconciliation should not create a local issue: %+v", view)
	}
}

func TestDashboardAssetsAndInstanceStatusIsolation(t *testing.T) {
	ha := testHA(t, map[string]string{kitchen: "on"})
	h, _ := boot(t, filepath.Join(t.TempDir(), "app.sqlite"), start, ha)
	observe := strings.Replace(highRule, `"routes":["pf"]`, `"routes":[]`, 1)
	save(t, h, instance, json.RawMessage(observe))
	off := strings.Replace(observe, `"threshold":"on"`, `"threshold":"off"`, 1)
	save(t, h, "second-monitor", json.RawMessage(off))
	connect(t, h)
	testsupport.WaitAppReady(t, h.Runtime, "second-monitor")
	h.Advance(10*time.Second+timerTick, true)
	if one, two := dashboard(t, h, instance), dashboard(t, h, "second-monitor"); one.Open != 1 || two.Open != 0 || one.Weekly != 1 || two.Weekly != 0 {
		t.Fatalf("instances should have independent dashboard state: %+v and %+v", one, two)
	}
	handler := (&web.Server{Runtime: h.Runtime}).Handler()
	for _, id := range []string{instance, "second-monitor"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://localhost:8080/dashboards/"+id+"/", nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "General Monitor Notification") {
			t.Fatalf("missing dashboard assets for %s: %d %s", id, response.Code, response.Body)
		}
	}
	metrics := httptest.NewRecorder()
	handler.ServeHTTP(metrics, httptest.NewRequest(http.MethodGet, "http://localhost:8080/metrics", nil))
	if metrics.Code != http.StatusOK || !strings.Contains(metrics.Body.String(), `appdgo_app_dynamic_issues_detected_total{app="test-monitor",app_type="general-monitor-notification"} 1`) {
		t.Fatalf("missing instance metric on /metrics: %d %s", metrics.Code, metrics.Body)
	}
	h.Advance(7*24*time.Hour, false)
	if view := dashboard(t, h, instance); view.Open != 1 || view.Weekly != 0 || len(view.Recent) != 0 {
		t.Fatalf("the weekly window should expire while the active issue remains visible: %+v", view)
	}
}

func TestRecoveryWaitsForOpeningReceipt(t *testing.T) {
	ha := testHA(t, map[string]string{kitchen: "on"})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	sink, events := receiver(t, func(event appdgo.PageFireEvent) bool {
		if event.Event == "start" {
			<-release
		}
		return false
	})
	defer unblock()
	h, _ := boot(t, filepath.Join(t.TempDir(), "app.sqlite"), start, ha)
	save(t, h, instance, json.RawMessage(highRule))
	configurePageFire(t, h, sink)
	connect(t, h)
	h.Advance(10*time.Second+timerTick, false)
	opening := next(t, events)
	h.SetObservedState(kitchen, "off")
	view := dashboard(t, h, instance)
	delivery := view.Recent[0].Deliveries["pf"]
	if view.Open != 0 || delivery.Opening.Status != "sending" || delivery.Recovery.Status != "" {
		t.Fatalf("recovery must wait for the outstanding opening receipt: %+v", view)
	}
	unblock()
	metric(t, h, "notifications_acknowledged_total", 2)
	stop := next(t, events)
	if stop.Event != "stop" || stop.IncidentKey != opening.IncidentKey {
		t.Fatalf("wrong recovery after receipt: %+v", stop)
	}
	noEvent(t, events)
}

const lowRule = `{"notification_routes":[{"id":"pf","type":"pagefire"}],"rules":[{"id":"co2","label":"CO2 high","category":"air_quality","sensors":["sensor.office_co2"],"operator":"gt","threshold":1500,"unit":"ppm","priority":"low","routes":["pf"],"notify_recovery":true,"message":"{sensor} above {threshold} {unit}."}]}`

func TestCheckpointPreservesPairedInfoAcrossRestart(t *testing.T) {
	ha := testHA(t, map[string]string{office: "1700"})
	sink, events := receiver(t, nil)
	dbPath := filepath.Join(t.TempDir(), "app.sqlite")
	h, stop := boot(t, dbPath, start, ha)
	save(t, h, instance, json.RawMessage(lowRule))
	configurePageFire(t, h, sink)
	connect(t, h)
	opening := next(t, events)
	metric(t, h, "notifications_acknowledged_total", 1)
	before := dashboard(t, h, instance)
	h.Advance(time.Hour, true)
	db, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testsupport.WaitFor(t, func() bool {
		history, err := db.LoadAppHistory()
		if err != nil {
			t.Fatal(err)
		}
		return !history[instance].CapturedAt.IsZero()
	})
	stop()

	h, _ = boot(t, dbPath, start.Add(70*time.Minute), ha)
	testsupport.WaitAppReady(t, h.Runtime, instance)
	if view := dashboard(t, h, instance); view.Open != 1 || view.Weekly != 1 || view.Recent[0].ID != before.Recent[0].ID {
		t.Fatalf("checkpoint did not restore the same episode: %+v", view)
	}
	noEvent(t, events)
	h.SetObservedState(office, "1500")
	recovery := next(t, events)
	if recovery.Event != "info" || recovery.Severity != "low" || recovery.IncidentKey != opening.IncidentKey || !strings.HasPrefix(recovery.Summary, "STOP · ") {
		t.Fatalf("expected restored INFO recovery: %+v", recovery)
	}
	metric(t, h, "issues_recovered_total", 1)
}

func TestNumericHoldResetsAndRecoveryUsesSameIncident(t *testing.T) {
	const sensor = "sensor.leak_flag"
	ha := testHA(t, map[string]string{sensor: "0"})
	sink, events := receiver(t, nil)
	h, _ := boot(t, filepath.Join(t.TempDir(), "app.sqlite"), start, ha)
	config := strings.ReplaceAll(strings.Replace(highRule, `"threshold":"on"`, `"threshold":1`, 1), kitchen, sensor)
	save(t, h, instance, json.RawMessage(config))
	configurePageFire(t, h, sink)
	connect(t, h)
	if e := next(t, events); e.Event != "stop" {
		t.Fatalf("expected startup reconciliation: %+v", e)
	}
	h.SetObservedState(sensor, "1")
	h.Advance(4*time.Second, true)
	h.SetObservedState(sensor, "0")
	h.Advance(7*time.Second, true)
	noEvent(t, events)
	h.SetObservedState(sensor, "1")
	h.Advance(5*time.Second, true)
	h.SetObservedState(sensor, "unavailable")
	h.SetObservedState(sensor, "1.0")
	h.Advance(5*time.Second+timerTick, true)
	noEvent(t, events)
	h.Advance(5*time.Second, true)
	opening := next(t, events)
	if opening.Event != "start" {
		t.Fatalf("expected new qualification after outage: %+v", opening)
	}
	metric(t, h, "notifications_acknowledged_total", 1)
	h.SetObservedState(sensor, "0")
	stop := next(t, events)
	if stop.Event != "stop" || stop.IncidentKey != opening.IncidentKey {
		t.Fatalf("expected numeric rule recovery: %+v", stop)
	}
	metric(t, h, "issues_recovered_total", 1)
}

func TestRejectedTelegramDoesNotBlockOneShotPageFire(t *testing.T) {
	ha := testHA(t, map[string]string{office: "1700"})
	ha.RejectService.Store(true)
	sink, events := receiver(t, nil)
	h, _ := boot(t, filepath.Join(t.TempDir(), "app.sqlite"), start, ha)
	config := strings.Replace(lowRule, `"type":"pagefire"}`, `"type":"pagefire"},{"id":"chat","type":"telegram","service":"notify.telegram_home"}`, 1)
	config = strings.Replace(config, `"routes":["pf"],"notify_recovery":true`, `"routes":["pf","chat"]`, 1)
	save(t, h, instance, json.RawMessage(config))
	configurePageFire(t, h, sink)
	connect(t, h)
	if event := next(t, events); event.Event != "info" || event.Severity != "low" || strings.HasPrefix(event.Summary, "START") {
		t.Fatalf("expected standalone low INFO: %+v", event)
	}
	_ = next(t, ha.ServiceCalls)
	metric(t, h, "notification_attempt_failures_total", 1)
	metric(t, h, "notifications_acknowledged_total", 1)
	view := dashboard(t, h, instance)
	if view.Recent[0].Deliveries["chat"].Opening.Status != "failed" || view.Recent[0].Deliveries["pf"].Opening.Status != "applied" {
		t.Fatalf("dashboard should show independent delivery outcomes: %+v", view)
	}
	h.SetObservedState(office, "1500")
	metric(t, h, "issues_recovered_total", 1)
	noEvent(t, events)
	noEvent(t, ha.ServiceCalls)
}

func TestMainManifestRoutesAlertsAndRecoveries(t *testing.T) {
	body, err := os.ReadFile("../../../examples/apps/appdgo-instances.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Instances []struct {
			ID, Type string
			Enabled  bool
			Config   map[string]any
		}
	}
	if err := yaml.Unmarshal(body, &manifest); err != nil {
		t.Fatal(err)
	}
	var raw json.RawMessage
	for _, entry := range manifest.Instances {
		if entry.ID == "home-safety-monitor" && entry.Type == appType && entry.Enabled {
			raw, err = json.Marshal(entry.Config)
			break
		}
	}
	var config struct {
		Routes []struct{ ID, Service, Target string } `json:"notification_routes"`
		Rules  []struct {
			ID         string
			Sensors    []string
			ForSeconds int `json:"for_seconds"`
		}
	}
	if err != nil || json.Unmarshal(raw, &config) != nil || len(config.Rules) != 4 {
		t.Fatalf("expected the enabled monitor with four rules: %s (%v)", raw, err)
	}
	var telegramTarget string
	for _, route := range config.Routes {
		if route.ID == "telegram-house" && route.Service == "notify.send_message" {
			telegramTarget = route.Target
		}
	}
	if !strings.HasPrefix(telegramTarget, "notify.") {
		t.Fatal("expected a Telegram notify entity in the manifest")
	}
	states := make(map[string]string)
	for _, rule := range config.Rules {
		for _, sensor := range rule.Sensors {
			states[sensor] = "off"
		}
	}
	if len(states) != 5 {
		t.Fatalf("expected five distinct monitored sensors, got %d", len(states))
	}
	ha := testHA(t, states)
	sink, events := receiver(t, nil)
	h, _ := boot(t, filepath.Join(t.TempDir(), "app.sqlite"), start, ha)
	save(t, h, instance, raw)
	configurePageFire(t, h, sink)
	connect(t, h)
	for range 4 {
		if e := next(t, events); e.Event != "stop" {
			t.Fatalf("unexpected startup reconciliation: %+v", e)
		}
	}
	acknowledged := 0
	for _, rule := range config.Rules {
		for _, sensor := range rule.Sensors {
			h.SetObservedState(sensor, "on")
			if rule.ForSeconds > 0 {
				h.Advance(time.Duration(rule.ForSeconds)*time.Second+timerTick, true)
			}
			if rule.ID == "ac-dust" {
				assertTelegram := func(want string) {
					call := next(t, ha.ServiceCalls)
					if call.Domain != "notify" || call.Service != "send_message" || call.Target["entity_id"] != telegramTarget || !strings.Contains(fmt.Sprint(call.Data["message"]), want) {
						t.Fatalf("wrong Telegram action, target, or message: %+v", call)
					}
				}
				assertTelegram("dust warning for 10 minutes")
				metric(t, h, "notifications_acknowledged_total", acknowledged+1)
				h.SetObservedState(sensor, "off")
				assertTelegram("dust warning cleared")
			} else {
				opening := next(t, events)
				if opening.Event != "start" || opening.Severity != "high" {
					t.Fatalf("expected a high PageFire start for %s: %+v", sensor, opening)
				}
				metric(t, h, "notifications_acknowledged_total", acknowledged+1)
				h.SetObservedState(sensor, "off")
				if e := next(t, events); e.Event != "stop" || e.IncidentKey != opening.IncidentKey {
					t.Fatalf("expected matching PageFire stop for %s: %+v", sensor, e)
				}
			}
			acknowledged += 2
			metric(t, h, "notifications_acknowledged_total", acknowledged)
		}
	}
	if view := dashboard(t, h, instance); view.Open != 0 || view.Weekly != 5 || view.Status != "all_clear" {
		t.Fatalf("expected all five episodes to recover: %+v", view)
	}
}

func TestRuleValidation(t *testing.T) {
	for _, tc := range []struct{ name, before, after, errorPart string }{
		{"unknown placeholder", "{sensor}", "{site}", "placeholder"},
		{"unknown route", `"routes":["pf"]`, `"routes":["missing"]`, "unknown route"},
		{"duplicate destination", `"routes":["pf"]`, `"routes":["pf","pf"]`, "repeats destination"},
		{"unsupported connection", `"type":"pagefire"`, `"type":"pagefire","connection":"remote"`, "default PageFire connection"},
		{"hold shorter than sampling interval", `"for_seconds":10`, `"for_seconds":10,"sample_every_seconds":60`, "invalid hold"},
		{"nonnumeric ordering", `"operator":"eq"`, `"operator":"lt"`, "string thresholds require eq"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := json.RawMessage(strings.Replace(highRule, tc.before, tc.after, 1))
			_, err := generalmonitornotification.Type().New(instance, raw)
			if err == nil || !strings.Contains(err.Error(), tc.errorPart) {
				t.Fatalf("expected %s, got %v", tc.errorPart, err)
			}
		})
	}
}
