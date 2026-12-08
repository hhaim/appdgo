package alarm_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

func TestDashboardShowsAlarmTimelineAndLatestIssue(t *testing.T) {
	const pir = "binary_sensor.alarm_example_z1_1"
	h := newScenario(t, date(t, 8, 0, 0), func(config map[string]any) {
		zone := config["zones"].(map[string]any)["z1"].(map[string]any)
		zone["sensor_names"] = map[string]string{pir: "Driveway"}
		config["notifications"] = map[string]bool{}
		config["policy"].(map[string]any)["pagefire_on_state_change"] = false
	})
	h.leave()
	h.motion("z1")
	h.Advance(time.Second, true)
	h.motion("z4")
	h.Advance(time.Second, true)
	h.SetObservedState(household, "home")
	h.Advance(500*time.Millisecond, true)
	h.SetObservedState(resident, "home")
	h.pressMask(t)
	h.waitCheckpoint(t, func(raw string) bool { return strings.Contains(raw, `"mask":`) })

	check := func(wantModes ...string) {
		t.Helper()
		resp, err := h.Runtime.RequestApp(t.Context(), instance, appdgo.AppRequest{Method: http.MethodGet, Path: "dashboard-status"})
		var dashboard struct {
			ModeHistory  [][4]any `json:"mode_history"`
			IssueHistory []struct {
				At                   time.Time
				Mode, Person, Sensor string
				Level                int
			} `json:"issue_history"`
			Zones []struct {
				ID      string
				Sensors []string
			}
		}
		if err != nil || resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &dashboard) != nil {
			t.Fatalf("dashboard response: %s (%v)", resp.Body, err)
		}
		modes := make([]string, 0, len(dashboard.ModeHistory))
		for _, row := range dashboard.ModeHistory {
			mode, _ := row[1].(string)
			modes = append(modes, mode)
		}
		if !slices.Equal(modes, wantModes) {
			t.Fatalf("mode timeline = %v, want %v", modes, wantModes)
		}
		rows := dashboard.IssueHistory
		if len(rows) != 4 || rows[0].Mode != "Disarmed" || rows[0].Person != "Alex Example" ||
			rows[1].Level != 3 || rows[1].Sensor != "Test entity" || rows[2].Level != 1 || rows[2].Sensor != "Driveway" ||
			rows[3].Mode != "Armed_day" || rows[0].At.Before(rows[1].At) || rows[1].At.Before(rows[2].At) || rows[2].At.Before(rows[3].At) {
			t.Fatalf("unexpected latest issue: %+v", rows)
		}
		if zone := dashboard.Zones[0]; zone.ID != "z1" || len(zone.Sensors) == 0 || zone.Sensors[0] != "Driveway" {
			t.Fatalf("zone tooltip is missing its alias: %+v", zone)
		}
	}
	check("Disarmed", "Armed_day", "Disarmed", "Masked")
	h.Advance(31*time.Minute, true)
	db, err := sql.Open("sqlite", "file:"+h.dbPath+"?mode=ro&_pragma=busy_timeout(1000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testsupport.WaitFor(t, func() bool {
		var raw string
		err := db.QueryRowContext(t.Context(), `SELECT payload_json FROM app_history WHERE app_id=?`, instance).Scan(&raw)
		return err == nil && strings.Contains(raw, `"events"`)
	})
	h.restart(t)
	check("Disarmed", "Armed_day", "Disarmed", "Masked", "no data", "Masked")
}
