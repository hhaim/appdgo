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

func TestDashboardShowsAlarmTimelineAndRecentEvents(t *testing.T) {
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

	check := func(wantMasks int, wantModes ...string) {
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
		if len(rows) != wantMasks+5 {
			t.Fatalf("unexpected recent events: %+v", rows)
		}
		for _, row := range rows[:wantMasks] {
			if row.Mode != "Masked" {
				t.Fatalf("expected mask events first: %+v", rows)
			}
		}
		for i := 1; i < len(rows); i++ {
			if rows[i-1].At.Before(rows[i].At) {
				t.Fatalf("events are not newest first: %+v", rows)
			}
		}
		rows = rows[wantMasks:]
		if rows[0].Mode != "Disarmed" || rows[0].Person != "Alex Example" ||
			rows[1].Level != 3 || rows[1].Sensor != "Test entity" || rows[2].Level != 1 || rows[2].Sensor != "Driveway" ||
			rows[3].Mode != "Armed_day" || rows[4].Mode != "Disarmed" {
			t.Fatalf("unexpected recent events: %+v", rows)
		}
		if zone := dashboard.Zones[0]; zone.ID != "z1" || len(zone.Sensors) == 0 || zone.Sensors[0] != "Driveway" {
			t.Fatalf("zone tooltip is missing its alias: %+v", zone)
		}
	}
	check(1, "Disarmed", "Armed_day", "Disarmed", "Masked")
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
	check(2, "Disarmed", "Armed_day", "Disarmed", "Masked", "no data", "Masked")
}

func TestDashboardRestoresEventsZonesAndPresenceBeforeHourlyCheckpoint(t *testing.T) {
	h := newScenario(t, date(t, 8, 0, 0), func(config map[string]any) {
		config["policy"].(map[string]any)["pagefire_on_state_change"] = false
		config["timers"].(map[string]any)["away_seconds"] = 0
		config["timers"].(map[string]any)["all_clear_seconds"] = 1
	})
	h.SetObservedState(resident, "not_home")
	for range 11 {
		h.SetObservedState(household, "not_home")
		h.Advance(1200*time.Millisecond, true)
		h.expect(t, "Armed_day", "idle", 0)
		h.Advance(100*time.Millisecond, true)
		h.SetObservedState(household, "home")
		h.expect(t, "Disarmed", "idle", 0)
	}

	type alarmEvent struct {
		At           time.Time
		Mode, Reason string
	}
	type dashboardHistory struct {
		IssueHistory    []alarmEvent `json:"issue_history"`
		PresenceHistory [][4]any     `json:"presence_history"`
		Zones           []struct {
			ID      string
			Changes [][3]any
		}
	}
	dashboard := func() dashboardHistory {
		t.Helper()
		resp, err := h.Runtime.RequestApp(t.Context(), instance, appdgo.AppRequest{Method: http.MethodGet, Path: "dashboard-status"})
		var history dashboardHistory
		if err != nil || resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &history) != nil {
			t.Fatalf("dashboard response: %s (%v)", resp.Body, err)
		}
		return history
	}
	rows := dashboard().IssueHistory
	if len(rows) != 20 {
		t.Fatalf("got %d recent events, want 20", len(rows))
	}
	for i, row := range rows {
		want := "Disarmed"
		if i%2 == 1 {
			want = "Armed_day"
		}
		if row.Mode != want || (i > 0 && row.At.After(rows[i-1].At)) {
			t.Fatalf("row %d = %+v, want %s in newest-first order", i, row, want)
		}
	}

	h.SetObservedState(remaining, "home")
	h.Advance(time.Second, true)
	h.motion("z1")
	h.Advance(time.Second, true)
	h.SetObservedState("binary_sensor.alarm_example_z1_1", "off")

	db, err := sql.Open("sqlite", "file:"+h.dbPath+"?mode=ro&_pragma=busy_timeout(1000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	type savedPresence struct {
		At           time.Time
		Household    string
		PersonStates []string `json:"person_states"`
	}
	type savedHistory struct {
		Events   []alarmEvent
		Presence []savedPresence
		Zones    map[string][]struct{ State string }
	}
	var captured time.Time
	testsupport.WaitFor(t, func() bool {
		var raw []byte
		var capturedAt int64
		err := db.QueryRowContext(t.Context(), "SELECT payload_json, captured_at FROM app_history WHERE app_id=?", instance).Scan(&raw, &capturedAt)
		var saved savedHistory
		if err != nil || json.Unmarshal(raw, &saved) != nil || len(saved.Presence) == 0 {
			return false
		}
		zone := saved.Zones["z1"]
		last := saved.Presence[len(saved.Presence)-1]
		captured = time.Unix(0, capturedAt)
		return len(saved.Events) >= 20 && len(zone) >= 3 && zone[len(zone)-2].State == "on" &&
			zone[len(zone)-1].State == "off" && last.Household == "home" &&
			slices.Equal(last.PersonStates, []string{"not_home", "home"})
	})
	if !captured.Before(date(t, 9, 0, 0)) {
		t.Fatalf("history waited for the hourly checkpoint: %v", captured)
	}
	h.Advance(2*time.Second, true)
	h.restart(t)

	restored := dashboard()
	if len(restored.IssueHistory) != 20 || restored.IssueHistory[0].Reason != "Startup" {
		t.Fatalf("missing restored events after startup: %+v", restored.IssueHistory)
	}
	for i, event := range restored.IssueHistory[1:] {
		if event.Mode != rows[i].Mode || event.Reason != rows[i].Reason || !event.At.Equal(rows[i].At) {
			t.Fatalf("restored event %d = %+v, want %+v", i, event, rows[i])
		}
	}
	if changes := restored.Zones[0].Changes; restored.Zones[0].ID != "z1" || len(changes) < 3 ||
		changes[1][1] != "on" || changes[2][1] != "off" {
		t.Fatalf("did not restore PIR zone transitions: %+v", restored.Zones[0])
	}
	var seenAway, seenResidentChange bool
	for _, change := range restored.PresenceHistory {
		seenAway = seenAway || change[1] == "away"
		seenResidentChange = seenResidentChange || change[1] == "home" && change[3] == "Casey Example"
	}
	if !seenAway || !seenResidentChange {
		t.Fatalf("did not restore the household and resident transitions: %+v", restored.PresenceHistory)
	}

	h.Advance(6*time.Hour+time.Second, true)
	h.SetObservedState(remaining, "not_home")
	testsupport.WaitFor(t, func() bool {
		var raw []byte
		var capturedAt int64
		err := db.QueryRowContext(t.Context(), "SELECT payload_json, captured_at FROM app_history WHERE app_id=?", instance).Scan(&raw, &capturedAt)
		var saved savedHistory
		if err != nil || json.Unmarshal(raw, &saved) != nil || len(saved.Presence) == 0 {
			return false
		}
		last := saved.Presence[len(saved.Presence)-1]
		if !last.At.After(captured.Add(6*time.Hour)) || !slices.Equal(last.PersonStates, []string{"not_home", "not_home"}) {
			return false
		}
		boundary := time.Unix(0, capturedAt).Add(-6 * time.Hour)
		for _, change := range saved.Presence {
			if change.At.Before(boundary) {
				t.Fatalf("kept a presence change from earlier than the six-hour window: %+v", change)
			}
		}
		return true
	})
}
