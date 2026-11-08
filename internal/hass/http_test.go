package hass

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"appdgo/internal/model"
)

func TestStateWriteProtocolAndFailureReceipts(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		code             int
	}{
		{"created", `{"entity_id":"sensor.output","state":"21"}`, "acknowledged", 201},
		{"updated", `{"entity_id":"sensor.output","state":"21"}`, "acknowledged", 200},
		{"wrong entity", `{"entity_id":"sensor.other","state":"21"}`, "unknown", 201},
		{"missing state", `{"entity_id":"sensor.output"}`, "unknown", 201},
		{"rejected", `token must not appear in error`, "failed", 401},
		{"oversized", strings.Repeat("x", (64<<10)+1), "unknown", 201},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/api/states/sensor.output" || r.Header.Get("Authorization") != "Bearer fake-token" || r.Header.Get("Content-Type") != "application/json" {
					t.Error("invalid REST state-write request")
				}
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil || body["state"] != "21" {
					t.Error("state JSON lost")
				}
				w.WriteHeader(tc.code)
				w.Write([]byte(tc.body))
			}))
			defer server.Close()
			result := writeState(server.Client(), StateWriteJob{ID: "one", Settings: model.Settings{URL: server.URL, AccessToken: "fake-token"}, Entity: "sensor.output", Body: json.RawMessage(`{"state":"21"}`), Context: context.Background()})
			if result.Status != tc.want || strings.Contains(result.Error, "token") {
				t.Fatalf("result: %+v", result)
			}
		})
	}
}

func TestStateWriteCancellationAndNoRedirect(t *testing.T) {
	var sent atomic.Int64
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		w.Write([]byte(`{"entity_id":"sensor.output","state":"1"}`))
	}))
	defer destination.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	job := StateWriteJob{ID: "one", Settings: model.Settings{URL: server.URL, AccessToken: "private"}, Entity: "sensor.output", Body: json.RawMessage(`{"state":"1"}`), Context: context.Background()}
	if result := writeState(client, job); result.Status != "failed" || sent.Load() != 0 {
		t.Fatalf("redirect followed: %+v", result)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	job.Context = ctx
	job.Settings.URL = destination.URL
	if result := writeState(client, job); result.Status != "cancelled" || sent.Load() != 0 {
		t.Fatalf("cancelled queued write transmitted: %+v", result)
	}
}

func TestStateWriteEpochOrderingSkipsObsoleteJobs(t *testing.T) {
	var sent atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		w.Write([]byte(`{"entity_id":"sensor.output","state":"new"}`))
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	jobs := make(chan StateWriteJob, 3)
	results := make(chan StateWriteResult, 3)
	epochs := make(chan uint64, 1)
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	// The fresh job intentionally arrives before the epoch-control message.
	for _, epoch := range []uint64{2, 1} {
		jobs <- StateWriteJob{ID: fmt.Sprint(epoch), Epoch: epoch, Settings: model.Settings{URL: server.URL, AccessToken: "fake"}, Entity: "sensor.output", Body: []byte(`{"state":"new"}`), Context: context.Background()}
	}
	epochs <- 1 // A delayed older update must not move the worker backwards.
	go func() { defer close(done); RunStateWrites(ctx, jobs, results, epochs) }()
	for i := 0; i < 2; i++ {
		select {
		case result := <-results:
			if result.Epoch == 2 && result.Status != "acknowledged" {
				t.Fatal(result)
			}
			if result.Epoch == 1 && result.Status != "cancelled" {
				t.Fatal(result)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("worker did not settle queued work")
		}
	}
	if sent.Load() != 1 {
		t.Fatalf("sent %d requests, want only fresh job", sent.Load())
	}
}
