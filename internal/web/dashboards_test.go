package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"appdgo"
	"appdgo/apps"
	"appdgo/internal/testsupport"
)

func TestDashboardOptInAndLayoutSurvivesRestart(t *testing.T) {
	database := filepath.Join(t.TempDir(), "dashboard.sqlite")
	start := func() (*appdgo.Runtime, http.Handler, func()) {
		t.Helper()
		r, stop := testsupport.StartRuntime(t, database)
		if err := apps.RegisterTypes(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		return r, (&Server{Runtime: r, AdminPassword: "dashboard-test"}).Handler(), stop
	}
	r, handler, stop := start()
	request := func(method, path string, body any, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "http://localhost:8080"+path, bytes.NewReader(encoded))
		if auth {
			req.SetBasicAuth("admin", "dashboard-test")
		}
		req.Header.Set("X-AppdGo", "1")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	awaitSave := func(response *httptest.ResponseRecorder) {
		t.Helper()
		var result struct {
			ID string `json:"operation_id"`
		}
		if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &result) != nil {
			t.Fatalf("operation request: %d %s", response.Code, response.Body)
		}
		if op := testsupport.WaitOperation(t, r, result.ID); op.Status != "completed" {
			t.Fatalf("save operation: %+v", op)
		}
	}
	readLayout := func() appdgo.DashboardLayout {
		t.Helper()
		response := request("GET", "/api/dashboards", nil, true)
		var layout appdgo.DashboardLayout
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &layout) != nil {
			t.Fatalf("read layout: %d %s", response.Code, response.Body)
		}
		return layout
	}
	createAlarm := func(id string) {
		t.Helper()
		awaitSave(request("POST", "/api/app-instances", appdgo.InstanceInput{
			ID: id, Type: "alarm", Name: id, Enabled: true, RoomName: "House", Tags: []string{"sample"}, Config: json.RawMessage(`{}`),
		}, true))
	}
	createAlarm("alarm-a")
	createAlarm("alarm-b")
	awaitSave(request("POST", "/api/app-instances", appdgo.InstanceInput{
		ID: "existing-app", Type: "event-service", Name: "Existing app", Enabled: true,
		Config: json.RawMessage(`{"event_type":"test.sample","entity_id":"light.sample","domain":"light","service":"turn_on"}`),
	}, true))
	layout := readLayout()
	if len(layout.Entries) != 2 || layout.Entries[0].ID != "alarm-a" || layout.Entries[1].ID != "alarm-b" || layout.Entries[0].RoomName != "House" {
		t.Fatalf("default layout: %+v", layout)
	}
	if response := request("GET", "/dashboards/existing-app/", nil, true); response.Code != 404 {
		t.Fatalf("app without dashboard opted in: %d", response.Code)
	}
	if response := request("GET", "/dashboards/alarm-a/", nil, false); response.Code != 401 {
		t.Fatalf("dashboard served without admin authentication: %d", response.Code)
	}
	response := request("GET", "/dashboards/alarm-a/", nil, true)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "Zone history") || !strings.Contains(response.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'") {
		t.Fatalf("dashboard response: %d %s", response.Code, response.Body)
	}
	if response := request("GET", "/apps/existing-app/", nil, true); !strings.Contains(response.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("existing runtime controls became frameable")
	}
	input := appdgo.DashboardLayoutInput{ExpectedRevision: layout.Revision, Entries: []appdgo.DashboardPlacement{
		{ID: "alarm-b"}, {ID: "alarm-a", Hidden: true},
	}}
	awaitSave(request("PUT", "/api/dashboards", input, true))
	if response := request("PUT", "/api/dashboards", input, true); response.Code != 409 {
		t.Fatalf("stale layout accepted: %d %s", response.Code, response.Body)
	}
	stop()
	r, handler, _ = start()
	assertSaved := func(want []appdgo.DashboardPlacement) {
		t.Helper()
		entries := readLayout().Entries
		got := make([]appdgo.DashboardPlacement, 0, len(entries))
		for _, entry := range entries {
			got = append(got, entry.DashboardPlacement)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("layout = %+v, want %+v", got, want)
		}
	}
	assertSaved(input.Entries)
	awaitSave(request("DELETE", "/api/app-instances/alarm-a?expected_revision=1", nil, true))
	createAlarm("alarm-a")
	assertSaved([]appdgo.DashboardPlacement{{ID: "alarm-b"}, {ID: "alarm-a"}})
}
