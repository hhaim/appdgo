package hass

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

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
