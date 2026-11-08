package appdgo_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"appdgo/apps/eventservice"
	"appdgo/apps/simpletimeroff"
	"appdgo/internal/web"
)

func TestAppsOwnHTTPAPIAndEmbeddedUX(t *testing.T) {
	h := newHA(t, map[string]string{"input_boolean.first": "off", "input_boolean.second": "off", "input_number.minutes": "10", "switch.desk": "on"})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "app-http.sqlite"))
	for _, id := range []string{"first", "second"} {
		if err := registerFixtureApp(r, context.Background(), simpletimeroff.New(id, simpletimeroff.Config{InputStart: "input_boolean." + id, InputTime: "input_number.minutes", Switches: []string{"switch.desk"}})); err != nil {
			t.Fatal(err)
		}
	}
	if err := registerFixtureApp(r, context.Background(), eventservice.New("events", eventservice.Config{EventType: "test_action", EntityID: "switch.desk", Domain: "homeassistant", Service: "turn_on"})); err != nil {
		t.Fatal(err)
	}
	handler := (&web.Server{Runtime: r, AdminPassword: "app-http-test"}).Handler()
	request := func(method, path string, auth, header bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://localhost:8080"+path, nil)
		if auth {
			req.SetBasicAuth("admin", "app-http-test")
		}
		if header {
			req.Header.Set("X-AppdGo", "1")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	for _, path := range []string{"/apps/first/", "/apps/first/app.js", "/api/apps/first/status"} {
		if w := request("GET", path, false, false); w.Code != 401 {
			t.Fatalf("app route bypassed auth: %s = %d", path, w.Code)
		}
	}
	if w := request("GET", "/apps/first/", true, false); w.Code != 200 || !strings.Contains(w.Body.String(), "Simple timer off") {
		t.Fatalf("pre-init app UX unavailable: %d %s", w.Code, w.Body.String())
	}
	if w := request("GET", "/api/apps/first/status", true, false); w.Code != 503 {
		t.Fatal("uninitialized app API was called")
	}
	configure(t, r, h)
	waitFor(t, func() bool {
		s := snap(t, r)
		if len(s.Apps) != 3 {
			return false
		}
		for _, a := range s.Apps {
			if !a.Ready {
				return false
			}
		}
		return true
	})
	for _, test := range []struct{ path, body string }{{"/apps/first/app.js", "/api/apps/"}, {"/apps/first/app.css", "app-page"}, {"/apps/events/", "Event service"}, {"/apps/events/app.js", "service requested"}} {
		w := request("GET", test.path, true, false)
		if w.Code != 200 || !strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(test.body)) {
			t.Fatalf("embedded asset %s unavailable: %d", test.path, w.Code)
		}
	}
	if w := request("GET", "/api/apps", true, false); w.Code != 200 || !strings.Contains(w.Body.String(), `"url":"/apps/first/"`) {
		t.Fatal("app discovery missing UX link")
	}
	if w := request("POST", "/api/apps/first/start", true, false); w.Code != 403 {
		t.Fatal("app mutation bypassed request-header protection")
	}
	if w := request("GET", "/api/apps/first/start", true, false); w.Code != 405 {
		t.Fatal("GET started an automation")
	}
	if w := request("GET", "/api/apps/first/missing", true, false); w.Code != 404 {
		t.Fatalf("unknown app route returned %d", w.Code)
	}
	running := func(id string) bool {
		t.Helper()
		w := request("GET", "/api/apps/"+id+"/status", true, false)
		if w.Code != 200 {
			t.Fatalf("status: %d %s", w.Code, w.Body.String())
		}
		var status struct {
			Running bool `json:"running"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		return status.Running
	}
	for _, id := range []string{"first", "second"} {
		w := request("POST", "/api/apps/"+id+"/start", true, true)
		if w.Code != 202 {
			t.Fatalf("start: %d %s", w.Code, w.Body.String())
		}
		waitFor(t, func() bool { return running(id) })
	}
	if w := request("POST", "/api/apps/first/cancel", true, true); w.Code != 200 {
		t.Fatal("app timer cancellation failed")
	}
	if running("first") || !running("second") {
		t.Fatal("app API changed another app's private timer")
	}
	if w := request("POST", "/api/apps/events/trigger", true, true); w.Code != 202 {
		t.Fatalf("event app HTTP service trigger: %d %s", w.Code, w.Body.String())
	}
	waitFor(t, func() bool {
		w := request("GET", "/api/apps/events/status", true, false)
		return strings.Contains(w.Body.String(), `"invocations":1`) && strings.Contains(w.Body.String(), `"last_status":"acknowledged"`)
	})
	if err := r.StopApp(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/apps/first/", "/api/apps/first/status"} {
		if w := request("GET", path, true, false); w.Code != 404 {
			t.Fatalf("stopped app route %s remained available", path)
		}
	}
	waitFor(t, func() bool { return snap(t, r).Status.Ready })
	if !running("second") {
		t.Fatal("stopping one app removed another app's timer")
	}
}
