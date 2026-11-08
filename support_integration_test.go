package appdgo_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"appdgo"
	"appdgo/ada"
)

func appRequest(t *testing.T, r *appdgo.Runtime, id, path string, body string) json.RawMessage {
	t.Helper()
	response, err := r.RequestApp(context.Background(), id, appdgo.AppRequest{Method: "POST", Path: path, Body: json.RawMessage(body)})
	if err != nil {
		t.Fatal(err)
	}
	return response.Body
}
func operationHandle(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var handle string
	if err := json.Unmarshal(raw, &handle); err != nil {
		t.Fatal(err)
	}
	return handle
}
func waitAppReady(t *testing.T, r *appdgo.Runtime, id string) {
	t.Helper()
	waitFor(t, func() bool {
		for _, a := range snap(t, r).Apps {
			if a.ID == id {
				return a.Ready
			}
		}
		return false
	})
}

func TestPublishHAEventCopiesPayloadAndDoesNotReplay(t *testing.T) {
	h := newHA(t, map[string]string{})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "publish.sqlite"))
	configure(t, r, h)
	received := make(chan appdgo.Event, 8)
	done := make(chan appdgo.OperationResult, 8)
	if err := registerFixtureApp(r, context.Background(), appdgo.AppSpec{ID: "publisher", Initialize: func(c *appdgo.AppContext) error {
		_, err := c.ListenEvent(appdgo.EventSpec{Type: "shared_event"}, func(_ *appdgo.AppContext, e appdgo.Event) { received <- e })
		return err
	}, HTTP: func(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
		data := map[string]any{"nested": map[string]any{"value": "original"}}
		if request.Path == "empty" {
			data = nil
		}
		eventType := "shared_event"
		if request.Path == "reject" {
			eventType = "rejected_event"
		}
		handle, err := c.FireHAEvent(eventType, data, func(_ *appdgo.AppContext, result appdgo.OperationResult) { done <- result })
		if data != nil {
			data["nested"].(map[string]any)["value"] = "changed"
		}
		if err != nil {
			return appdgo.AppResponse{}, err
		}
		return appdgo.JSONResponse(202, handle)
	}}); err != nil {
		t.Fatal(err)
	}
	waitAppReady(t, r, "publisher")
	id := operationHandle(t, appRequest(t, r, "publisher", "publish", ""))
	if op := waitOp(t, r, id); op.Status != "acknowledged" || !json.Valid(op.Result) {
		t.Fatalf("publication: %+v", op)
	}
	select {
	case event := <-received:
		if event.Data["nested"].(map[string]any)["value"] != "original" {
			t.Fatal("payload was not copied")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("HA event not received")
	}
	select {
	case result := <-done:
		if result.Status != "acknowledged" {
			t.Fatal(result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("completion missing")
	}
	<-h.firedEvents
	id = operationHandle(t, appRequest(t, r, "publisher", "empty", ""))
	waitOp(t, r, id)
	if event := <-h.firedEvents; event.Data == nil || len(event.Data) != 0 {
		t.Fatalf("nil event data should be an empty object: %+v", event)
	}
	id = operationHandle(t, appRequest(t, r, "publisher", "reject", ""))
	if op := waitOp(t, r, id); op.Status != "failed" {
		t.Fatal(op)
	}
	before, auths := h.fireCount.Load(), h.authCount.Load()
	h.dropAction.Store(true)
	id = operationHandle(t, appRequest(t, r, "publisher", "publish", ""))
	if op := waitOp(t, r, id); op.Status != "unknown" {
		t.Fatal(op)
	}
	waitFor(t, func() bool { return h.authCount.Load() > auths && snap(t, r).Status.Ready })
	waitAppReady(t, r, "publisher")
	if h.fireCount.Load() != before+1 {
		t.Fatal("uncertain publication was replayed")
	}
}

func TestStateWritesStayOffG1AndOnlySubscriptionsChangeCache(t *testing.T) {
	h := newHA(t, map[string]string{"sensor.output": "old"})
	type request struct {
		body       map[string]any
		auth, path string
	}
	requests := make(chan request, 8)
	release := make(chan struct{})
	var first atomic.Bool
	first.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/websocket" {
			h.serve(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/states/") {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		requests <- request{body, r.Header.Get("Authorization"), r.URL.Path}
		if first.Swap(false) {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]any{"entity_id": "sensor.output", "state": body["state"]})
	}))
	defer server.Close()
	defer close(release)
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "writes.sqlite"))
	token := testToken
	save, err := r.SaveSettings(context.Background(), appdgo.SettingsInput{URL: server.URL, AccessToken: &token, Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, save)
	results := make(chan appdgo.OperationResult, 8)
	timer := make(chan struct{}, 1)
	if err := registerFixtureApp(r, context.Background(), appdgo.AppSpec{ID: "writer", ReadDependencies: []string{"sensor.output"}, Initialize: func(c *appdgo.AppContext) error { return nil }, HTTP: func(c *appdgo.AppContext, req appdgo.AppRequest) (appdgo.AppResponse, error) {
		if req.Path == "cache" {
			state, err := c.GetState("sensor.output")
			if err != nil {
				return appdgo.AppResponse{}, err
			}
			return appdgo.JSONResponse(200, state.Value)
		}
		if req.Path == "timer" {
			_, err := c.RunIn(150*time.Millisecond, func(*appdgo.AppContext, appdgo.TimerEvent) { timer <- struct{}{} })
			return appdgo.JSONResponse(200, err == nil)
		}
		var write appdgo.StateWrite
		if err := json.Unmarshal(req.Body, &write); err != nil {
			return appdgo.AppResponse{}, err
		}
		handle, err := c.SetState("sensor.output", write, func(_ *appdgo.AppContext, result appdgo.OperationResult) { results <- result })
		if write.Attributes != nil {
			write.Attributes["mutated"] = true
		}
		if err != nil {
			return appdgo.AppResponse{}, err
		}
		return appdgo.JSONResponse(202, handle)
	}}); err != nil {
		t.Fatal(err)
	}
	waitAppReady(t, r, "writer")
	id1 := operationHandle(t, appRequest(t, r, "writer", "set", `{"state":"first","attributes":{},"force_update":true}`))
	select {
	case got := <-requests:
		if got.path != "/api/states/sensor.output" || got.auth != "Bearer "+testToken || len(got.body["attributes"].(map[string]any)) != 0 || got.body["force_update"] != true {
			t.Fatalf("write protocol/copy: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("write not sent")
	}
	id2 := operationHandle(t, appRequest(t, r, "writer", "set", `{"state":"second"}`))
	appRequest(t, r, "writer", "timer", "")
	if string(appRequest(t, r, "writer", "cache", "")) != `"old"` {
		t.Fatal("pending write optimistically changed cache")
	}
	select {
	case <-timer:
	case <-time.After(3 * time.Second):
		t.Fatal("slow REST write blocked G1 timer")
	}
	release <- struct{}{}
	for _, id := range []string{id1, id2} {
		if op := waitOp(t, r, id); op.Status != "acknowledged" {
			t.Fatal(op)
		}
	}
	select {
	case got := <-requests:
		if got.body["state"] != "second" {
			t.Fatal("write order changed")
		}
		if _, ok := got.body["attributes"]; ok {
			t.Fatal("omitted attributes became replacement attributes")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second write not sent")
	}
	for range 2 {
		select {
		case result := <-results:
			if result.Status != "acknowledged" {
				t.Fatal(result)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("write completion missing")
		}
	}
	if string(appRequest(t, r, "writer", "cache", "")) != `"old"` {
		t.Fatal("HTTP receipt changed cache")
	}
	h.setState("sensor.output", "observed")
	waitFor(t, func() bool { return string(appRequest(t, r, "writer", "cache", "")) == `"observed"` })
}

func TestStoppedAppCancelsQueuedStateWritesAndCallbacks(t *testing.T) {
	h := newHA(t, map[string]string{})
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/websocket" {
			h.serve(w, r)
			return
		}
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "cancel-writes.sqlite"))
	token := testToken
	id, err := r.SaveSettings(context.Background(), appdgo.SettingsInput{URL: server.URL, AccessToken: &token, Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, id)
	waitFor(t, func() bool { return snap(t, r).Status.Ready })
	var callbacks atomic.Int64
	spec := appdgo.AppSpec{ID: "writer", Initialize: func(*appdgo.AppContext) error { return nil }, HTTP: func(c *appdgo.AppContext, _ appdgo.AppRequest) (appdgo.AppResponse, error) {
		handle, err := c.SetState("sensor.output", appdgo.StateWrite{State: "pending"}, func(*appdgo.AppContext, appdgo.OperationResult) { callbacks.Add(1) })
		if err != nil {
			return appdgo.AppResponse{}, err
		}
		return appdgo.JSONResponse(202, handle)
	}}
	if err := registerFixtureApp(r, context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	waitAppReady(t, r, "writer")
	id1 := operationHandle(t, appRequest(t, r, "writer", "set", ""))
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("active write missing")
	}
	id2 := operationHandle(t, appRequest(t, r, "writer", "set", ""))
	if err := r.StopApp(context.Background(), "writer"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{id1, id2} {
		if op := waitOp(t, r, id); op.Status != "unknown" {
			t.Fatal(op)
		}
	}
	if err := registerFixtureApp(r, context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	waitAppReady(t, r, "writer")
	// Give the ordered worker and deferred G1 deliveries a chance to drain.
	time.Sleep(250 * time.Millisecond)
	if callbacks.Load() != 0 {
		t.Fatal("stopped owner received completion")
	}
	select {
	case <-started:
		t.Fatal("cancelled queued write was transmitted")
	default:
	}
}

func TestScheduleRestoresCurrentPhaseAfterReconnect(t *testing.T) {
	h := newHA(t, map[string]string{})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "schedule-reconnect.sqlite"))
	configure(t, r, h)
	events := make(chan appdgo.ScheduleEvent, 8)
	if err := registerFixtureApp(r, context.Background(), appdgo.AppSpec{ID: "weekly", Initialize: func(c *appdgo.AppContext) error {
		now, _ := c.Now()
		day := int(now.Weekday()) + 1
		endDay := (day % 7) + 1
		_, err := c.RegisterSchedule(ada.ScheduleConfig{Rules: []ada.Rule{{Start: ada.Point{Time: "00:00", Day: day}, End: ada.Point{Time: "00:00", Day: endDay}, Mode: "active"}}}, func(_ *appdgo.AppContext, e appdgo.ScheduleEvent) { events <- e })
		return err
	}}); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		select {
		case e := <-events:
			if e.State != "on" || e.Mode != "active" {
				t.Fatal(fmt.Sprintf("wrong phase: %+v", e))
			}
		case <-time.After(3 * time.Second):
			t.Fatal("schedule reconciliation missing")
		}
	}
	waitAppReady(t, r, "weekly")
	check()
	auths := h.authCount.Load()
	h.closeClients()
	waitFor(t, func() bool { return h.authCount.Load() > auths && snap(t, r).Status.Ready })
	check()
}
