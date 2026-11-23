package appdgo_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"appdgo"
	"appdgo/apps"
	"appdgo/internal/storage"
)

func TestInstanceRoomAndTagsSurviveEditsAndRestore(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "metadata.sqlite")
	r, stop := startRuntime(t, path)
	if err := apps.RegisterTypes(ctx, r); err != nil {
		t.Fatal(err)
	}
	in := appdgo.InstanceInput{ID: "bedroom-timer", Type: "event-service", Name: "Bedroom timer", RoomName: " bedroom ", Tags: []string{" global ", "timer", "GLOBAL", ""}, Config: json.RawMessage(`{"event_type":"test","entity_id":"light.test","domain":"light","service":"turn_on"}`)}
	save := func(create bool) {
		t.Helper()
		op, err := r.SaveInstance(ctx, in, create)
		if err != nil {
			t.Fatal(err)
		}
		if result := waitOp(t, r, op); result.Status != "completed" {
			t.Fatal(result)
		}
	}
	save(true)
	check := func(runtime *appdgo.Runtime, room string, tags []string, revision int64) {
		t.Helper()
		raw, err := runtime.AppInstances(ctx)
		var values []appdgo.AppConfig
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(raw, &values); err != nil {
			t.Fatal(err)
		}
		if len(values) != 1 || values[0].RoomName != room || !reflect.DeepEqual(values[0].Tags, tags) || values[0].Revision != revision {
			t.Fatal("incorrect instance metadata", string(raw))
		}
	}
	check(r, "bedroom", []string{"global", "timer"}, 1)
	in.ExpectedRevision, in.RoomName, in.Tags = 1, "main", []string{"evening"}
	save(false)
	check(r, "main", []string{"evening"}, 2)
	in.ExpectedRevision = 2
	for _, bad := range []appdgo.InstanceInput{
		func() appdgo.InstanceInput { x := in; x.RoomName = strings.Repeat("r", 201); return x }(),
		func() appdgo.InstanceInput { x := in; x.Tags = []string{strings.Repeat("t", 65)}; return x }(),
		func() appdgo.InstanceInput { x := in; x.Tags = make([]string, 33); return x }(),
	} {
		if _, err := r.SaveInstance(ctx, bad, false); err == nil {
			t.Fatal("oversized instance metadata accepted")
		}
	}
	check(r, "main", []string{"evening"}, 2)
	stop()
	restored, _ := startRuntime(t, path)
	check(restored, "main", []string{"evening"}, 2)
}

func TestConfiguredInstancesPersistAndOwnCounters(t *testing.T) {
	h := newHA(t, map[string]string{"input_boolean.first": "off", "input_boolean.second": "off", "input_number.minutes": "10", "switch.desk": "on"})
	path := filepath.Join(t.TempDir(), "platform.sqlite")
	r, stop := startRuntime(t, path)
	if err := apps.RegisterTypes(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	types, err := r.AppTypes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(types), `"config_description"`) || !strings.Contains(string(types), `"help"`) || !strings.Contains(string(types), `"entity_list"`) {
		t.Fatal("catalogue metadata incomplete")
	}
	makeInput := func(id, input string) appdgo.InstanceInput {
		return appdgo.InstanceInput{ID: id, Type: "simple-timer-off", Name: id, Enabled: true, Config: json.RawMessage(`{"input_start":"` + input + `","input_time":"input_number.minutes","switchs":["switch.desk"]}`)}
	}
	first := makeInput("bedroom-a", "input_boolean.first")
	second := makeInput("bedroom_a", "input_boolean.second")
	for _, input := range []appdgo.InstanceInput{first, second} {
		op, err := r.SaveInstance(context.Background(), input, true)
		if err != nil {
			t.Fatal(err)
		}
		if result := waitOp(t, r, op); result.Status != "completed" {
			t.Fatal(result)
		}
	}
	configure(t, r, h)
	waitFor(t, func() bool { s := snap(t, r); return len(s.Apps) == 2 && s.Apps[0].Ready && s.Apps[1].Ready })
	op, err := r.Control(context.Background(), "input_boolean.first", "turn_on")
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, op)
	var payload map[string]struct {
		Values map[string]map[string]uint64 `json:"values"`
	}
	waitFor(t, func() bool {
		raw, err := r.Counters(context.Background(), "", true, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatal(err)
		}
		return payload[first.ID].Values["automation"]["starts_total"] == 1
	})
	if payload[second.ID].Values["automation"]["starts_total"] != 0 {
		t.Fatal("counter pointers shared between instances")
	}
	metrics, err := r.Metrics(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(metrics, `app="bedroom-a",app_type="simple-timer-off"`) || !strings.Contains(metrics, `app="bedroom_a",app_type="simple-timer-off"`) {
		t.Fatal("metric labels collapsed distinct IDs")
	}
	if strings.Count(metrics, "# TYPE appdgo_app_automation_starts_total counter") != 1 {
		t.Fatal("duplicate Prometheus family metadata")
	}
	first.ExpectedRevision = 1
	first.Enabled = false
	op, err = r.SaveInstance(context.Background(), first, false)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, op)
	waitFor(t, func() bool { s := snap(t, r); return !s.Apps[0].Enabled && s.Apps[1].Ready })
	if _, err := r.SaveInstance(context.Background(), first, false); !errors.Is(err, storage.ErrConflict) {
		t.Fatalf("stale config accepted: %v", err)
	}
	bad := makeInput("invalid", "input_boolean.first")
	bad.Config = []byte(`{"input_start":"not_an_entity","input_time":"input_number.minutes","switchs":[]}`)
	if _, err := r.SaveInstance(context.Background(), bad, true); err == nil {
		t.Fatal("invalid typed configuration was saved")
	}
	stop()
	restored, _ := startRuntime(t, path)
	if err := apps.RegisterTypes(context.Background(), restored); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		s := snap(t, restored)
		return len(s.Apps) == 2 && !s.Apps[0].Enabled && s.Apps[0].Revision == 2 && s.Apps[1].Ready
	})
	stored, err := restored.AppInstances(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stored), `"input_start":"input_boolean.second"`) {
		t.Fatal("JSON config did not survive restart")
	}
	op, err = restored.DeleteInstance(context.Background(), first.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, restored, op)
	if len(snap(t, restored).Apps) != 1 {
		t.Fatal("deleted instance remained registered")
	}
}

func TestPageFireWorkerCopiesSettingsAndSuppressesStoppedCompletion(t *testing.T) {
	const secret = "fake-pagefire-private-key"
	started := make(chan appdgo.PageFireEvent, 2)
	release := make(chan struct{})
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.URL.Path != "/api/v1/events" || request.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("incorrect PageFire request")
		}
		var event appdgo.PageFireEvent
		if err := json.NewDecoder(request.Body).Decode(&event); err != nil {
			t.Error(err)
		}
		started <- event
		select {
		case <-release:
		case <-request.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]any{"event_id": event.EventID, "status": "applied", "deliveries": 1, "ignored_secret": secret})
	}))
	defer server.Close()
	defer close(release)
	h := newHA(t, map[string]string{})
	path := filepath.Join(t.TempDir(), "notify.sqlite")
	r, stop := startRuntime(t, path)
	configure(t, r, h)
	key := secret
	op, err := r.SavePageFireSettings(context.Background(), appdgo.PageFireInput{URL: server.URL, Key: &key, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, op)
	key = "changed caller input"
	view, err := r.PageFireSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), secret) || !view.KeyConfigured {
		t.Fatal("ingestion key leaked")
	}
	completed := make(chan bool, 1)
	operation := make(chan appdgo.OperationHandle, 1)
	err = registerFixtureApp(r, context.Background(), appdgo.AppSpec{ID: "notify-app", Initialize: func(c *appdgo.AppContext) error {
		handle, err := c.NotifyPageFire(appdgo.PageFireEvent{EventID: "start-1", IncidentKey: "water", Event: "start", Severity: "high", Summary: "Test only"}, func(*appdgo.AppContext, appdgo.OperationResult) { completed <- true })
		operation <- handle
		return err
	}})
	if err != nil {
		t.Fatal(err)
	}
	var event appdgo.PageFireEvent
	select {
	case event = <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("notification did not reach worker")
	}
	if event.EventID != "notify-app/start-1" || event.IncidentKey != "notify-app/water" || event.RepeatIntervalSeconds != 300 {
		t.Fatalf("incorrect notification identity/validation: %+v", event)
	}
	begin := time.Now()
	snap(t, r)
	if time.Since(begin) > 500*time.Millisecond {
		t.Fatal("slow HTTP worker blocked G1")
	}
	if err := r.StopApp(context.Background(), "notify-app"); err != nil {
		t.Fatal(err)
	}
	release <- struct{}{}
	result := waitOp(t, r, string(<-operation))
	if result.Status != "acknowledged" || strings.Contains(string(result.Result), secret) {
		t.Fatalf("bad receipt/redaction: %+v", result)
	}
	select {
	case <-completed:
		t.Fatal("stopped app received completion")
	case <-time.After(150 * time.Millisecond):
	}
	if calls.Load() != 1 {
		t.Fatal("notification was replayed")
	}
	op, err = r.SavePageFireSettings(context.Background(), appdgo.PageFireInput{ExpectedRevision: 1, URL: server.URL, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, op)
	stop()
	restored, _ := startRuntime(t, path)
	view, err = restored.PageFireSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !view.KeyConfigured || view.Revision != 2 || view.URL != server.URL {
		t.Fatal("PageFire settings did not persist")
	}
}

func TestPageFireDoesNotFollowRedirects(t *testing.T) {
	var leaked atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked.Add(1) }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 307) }))
	defer redirect.Close()
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "redirect.sqlite"))
	key := "fake-secret"
	op, err := r.SavePageFireSettings(context.Background(), appdgo.PageFireInput{URL: redirect.URL, Key: &key, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, op)
	op, err = r.TestPageFire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result := waitOp(t, r, op); result.Status != "failed" {
		t.Fatal(result)
	}
	if leaked.Load() != 0 {
		t.Fatal("credentialed request followed a redirect")
	}
}

func TestInstanceCreateConflictIdentifiesDuplicateAndPreservesOriginal(t *testing.T) {
	ctx := context.Background()
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "create.sqlite"))
	if err := apps.RegisterTypes(ctx, r); err != nil {
		t.Fatal(err)
	}
	input := appdgo.InstanceInput{ID: "playground-create", Type: "tunable-playground", Name: "Created playground", Enabled: true, Config: json.RawMessage(`{}`)}
	op, err := r.SaveInstance(ctx, input, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := waitOp(t, r, op); result.Status != "completed" {
		t.Fatal(result)
	}
	input.Name = "Must not overwrite"
	if _, err := r.SaveInstance(ctx, input, true); !errors.Is(err, storage.ErrConflict) || !strings.Contains(err.Error(), "already exists") {
		t.Fatal("duplicate create did not return an actionable conflict", err)
	}
	raw, err := r.AppInstances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var saved []appdgo.AppConfig
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0].Name != "Created playground" || saved[0].Revision != 1 {
		t.Fatal("failed create changed an existing instance", string(raw))
	}
	input.ExpectedRevision = 0
	if _, err := r.SaveInstance(ctx, input, false); !errors.Is(err, storage.ErrConflict) || !strings.Contains(err.Error(), "changed since") {
		t.Fatal("stale update did not retain concurrency protection", err)
	}
	input.ID = "playground-create-2"
	op, err = r.SaveInstance(ctx, input, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := waitOp(t, r, op); result.Status != "completed" {
		t.Fatal(result)
	}
}
