package alarm_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"appdgo"
	"appdgo/apps/alarm"
	"appdgo/internal/testsupport"
	"appdgo/internal/web"
)

func TestDashboardStatusUsesInstanceHTTPHandler(t *testing.T) {
	r, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "alarm.sqlite"))
	if err := r.RegisterType(t.Context(), alarm.Type()); err != nil {
		t.Fatal(err)
	}
	id, err := r.SaveInstance(t.Context(), appdgo.InstanceInput{
		ID: "sample-alarm", Type: "alarm", Name: "Sample alarm", Enabled: true, Config: json.RawMessage(`{}`),
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if op := testsupport.WaitOperation(t, r, id); op.Status != "completed" {
		t.Fatalf("create alarm: %+v", op)
	}
	handler := (&web.Server{Runtime: r, ListenPort: "8080"}).Handler()
	request := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://localhost:8080/api/apps/sample-alarm/"+path, nil)
		req.Header.Set("X-AppdGo", "1")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	if response := request(http.MethodGet, "dashboard-status"); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected app readiness gate: %d %s", response.Code, response.Body)
	}
	testsupport.Configure(t, r, testsupport.NewHA(t, nil))
	testsupport.WaitAppReady(t, r, "sample-alarm")
	response := request(http.MethodGet, "dashboard-status")
	var snapshot struct {
		AsOf  string            `json:"as_of"`
		Level int               `json:"level"`
		Zones []json.RawMessage `json:"zones"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &snapshot) != nil || snapshot.AsOf != "18:00:36" || snapshot.Level != 4 || len(snapshot.Zones) != 4 {
		t.Fatalf("unexpected dashboard snapshot: %d %s", response.Code, response.Body)
	}
	if response := request(http.MethodPost, "dashboard-status"); response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("dashboard snapshot accepts writes: %d", response.Code)
	}
	if response := request(http.MethodGet, "unknown"); response.Code != http.StatusNotFound {
		t.Fatalf("unregistered app endpoint returned %d", response.Code)
	}
}
