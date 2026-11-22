package appdgo_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"appdgo"
)

func TestHARecoveryRecreatesPrivateStateAndNotifiesOnce(t *testing.T) {
	h := newHA(t, map[string]string{})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "recovery.sqlite"))
	configure(t, r, h)
	notices := make(chan appdgo.PageFireEvent, 4)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var event appdgo.PageFireEvent
		if err := json.NewDecoder(request.Body).Decode(&event); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		notices <- event
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]any{"event_id": event.EventID, "status": "applied"})
	}))
	defer receiver.Close()
	key := "fake-key"
	id, err := r.SavePageFireSettings(context.Background(), appdgo.PageFireInput{URL: receiver.URL, Key: &key, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, id)
	var constructed atomic.Int64
	factory := func() (appdgo.AppSpec, error) {
		constructed.Add(1)
		private := 0
		return appdgo.AppSpec{ID: "fresh", Initialize: func(c *appdgo.AppContext) error {
			_, err := c.RunIn(time.Hour, func(*appdgo.AppContext, appdgo.TimerEvent) { private++ })
			return err
		}, HTTP: func(c *appdgo.AppContext, req appdgo.AppRequest) (appdgo.AppResponse, error) {
			if req.Method == "POST" {
				private++
			}
			return appdgo.JSONResponse(200, private)
		}}, nil
	}
	if err := r.RegisterAppFactory(context.Background(), factory); err != nil {
		t.Fatal(err)
	}
	waitAppReady(t, r, "fresh")
	value, err := r.RequestApp(context.Background(), "fresh", appdgo.AppRequest{Method: "POST"})
	if err != nil || string(value.Body) != "1" {
		t.Fatal(value, err)
	}
	epoch := snap(t, r).Status.ExecutionEpoch
	h.CloseClients()
	waitFor(t, func() bool { s := snap(t, r); return s.Status.AutomationRestarts == 1 && !s.Status.Ready })
	if s := snap(t, r); s.Status.ExecutionEpoch != epoch+1 || s.Apps[0].Ready {
		t.Fatal("old execution stayed active", s.Status)
	}
	waitAppReady(t, r, "fresh")
	value, err = r.RequestApp(context.Background(), "fresh", appdgo.AppRequest{Method: "GET"})
	if err != nil || string(value.Body) != "0" {
		t.Fatal("private state survived", value, err)
	}
	if constructed.Load() != 2 {
		t.Fatalf("constructed %d instances", constructed.Load())
	}
	select {
	case notice := <-notices:
		if !strings.Contains(notice.Summary, "1 running, 0 waiting, 0 failed") {
			t.Fatal(notice)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("restart notification missing")
	}
	metrics, err := r.Metrics(context.Background())
	if err != nil || !strings.Contains(metrics, "appdgo_automation_restarts_total 1\n") {
		t.Fatal(metrics, err)
	}
	time.Sleep(150 * time.Millisecond)
	select {
	case event := <-notices:
		t.Fatal("duplicate restart notification", event)
	default:
	}
}
