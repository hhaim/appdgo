package alarm_test

import (
	"appdgo"
	"appdgo/apps/alarm"
	"appdgo/internal/testsupport"
	"database/sql"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	instance  = "home-alarm"
	household = "device_tracker.alarm_example_household"
	resident  = "device_tracker.alarm_example_resident_1"
	remaining = "device_tracker.alarm_example_resident_2"
	bell      = "switch.alarm_example_bell"
	siren     = "switch.alarm_example_siren"
	mask      = "input_button.alarm_example_mask_1h"
)

type status struct {
	Mode        string
	Phase       string
	Level       int
	Trigger     []struct{ Zone string }
	Deadline    *struct{ Time string }
	ActivePaths []struct {
		Steps        [][]string
		MatchedSteps int `json:"matched_steps"`
	} `json:"active_paths"`
}

type scenario struct {
	*testsupport.SystemHarness
	notices <-chan appdgo.PageFireEvent
	photos  <-chan alarmPhotoNotice
	dbPath  string
	stop    func()
}

type alarmPhotoNotice struct {
	event appdgo.PageFireEvent
	jpeg  []byte
}

func date(t *testing.T, hour, minute, second int) time.Time {
	t.Helper()
	zone, err := time.LoadLocation("Asia/Jerusalem")
	if err != nil {
		t.Fatal(err)
	}
	return time.Date(2026, 11, 22, hour, minute, second, 0, zone)
}

func manifest(t *testing.T) (appdgo.InstanceInput, map[string]any) {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/examples/alarm-instance.json")
	if err != nil {
		t.Fatal(err)
	}
	var input appdgo.InstanceInput
	var config map[string]any
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(input.Config, &config); err != nil {
		t.Fatal(err)
	}
	return input, config
}

func newScenario(t *testing.T, start time.Time, edit func(map[string]any)) *scenario {
	t.Helper()
	input, config := manifest(t)
	policy := config["policy"].(map[string]any)
	delete(policy, "pagefire_on_state_change") // Exercise the default.
	if edit != nil {
		edit(config)
	}
	var err error
	input.Config, err = json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	input.Enabled = true
	states := map[string]string{
		appdgo.HebcalEntity: "off", household: "home", resident: "home", remaining: "not_home",
	}
	people, _ := policy["people"].([]any)
	for _, item := range people {
		entity := item.(string)
		if _, present := states[entity]; !present {
			states[entity] = "not_home"
		}
	}
	outputs := policy["outputs"].(map[string]any)
	states[outputs["bell"].(string)] = "off"
	states[outputs["siren"].(string)] = "off"
	masks, _ := policy["masks"].([]any)
	for _, binding := range masks {
		entity := binding.(map[string]any)["entity"].(string)
		states[entity] = "off"
		if strings.HasPrefix(entity, "input_button.") {
			states[entity] = "unknown"
		}
	}
	for _, zone := range config["zones"].(map[string]any) {
		for _, entity := range zone.(map[string]any)["pirs"].([]any) {
			states[entity.(string)] = "off"
		}
	}
	ha := testsupport.NewHA(t, states)
	ha.SetAttributes(resident, map[string]any{"friendly_name": "Alex Example"})
	ha.SetAttributes(remaining, map[string]any{"friendly_name": "Casey Example"})
	notices := make(chan appdgo.PageFireEvent, 32)
	photos := make(chan alarmPhotoNotice, 32)
	pageFire := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event appdgo.PageFireEvent
		var photo []byte
		var err error
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
			err = r.ParseMultipartForm(6 << 20)
			if err == nil {
				defer r.MultipartForm.RemoveAll()
				err = json.Unmarshal([]byte(r.FormValue("event")), &event)
			}
			if err == nil {
				var file multipart.File
				file, _, err = r.FormFile("image")
				if err == nil {
					defer file.Close()
					photo, err = io.ReadAll(file)
				}
			}
		} else {
			err = json.NewDecoder(r.Body).Decode(&event)
		}
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.HasPrefix(event.IncidentKey, instance+"/") {
			notices <- event
			if photo != nil {
				photos <- alarmPhotoNotice{event, photo}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"event_id": event.EventID, "status": "applied"})
	}))
	t.Cleanup(pageFire.Close)

	dbPath := filepath.Join(t.TempDir(), "alarm.sqlite")
	h, stop := testsupport.StartSystemHarness(t, dbPath, start, ha)
	r := h.Runtime
	if err := r.RegisterType(t.Context(), alarm.Type()); err != nil {
		t.Fatal(err)
	}
	result, err := r.ImportInstances(t.Context(), []appdgo.InstanceInput{input}, false)
	if err != nil {
		t.Fatal(err)
	}
	waitCompleted(t, r, result.OperationID)
	key := "simulation-pagefire-key"
	id, err := r.SavePageFireSettings(t.Context(), appdgo.PageFireInput{URL: pageFire.URL, Key: &key, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	waitCompleted(t, r, id)
	testsupport.Configure(t, r, ha)
	testsupport.WaitAppReady(t, r, instance)
	h.SuspendKeepalive()
	s := &scenario{SystemHarness: h, notices: notices, photos: photos, dbPath: dbPath, stop: stop}
	s.waitCheckpoint(t, func(raw string) bool { return raw == "{}" })
	s.waitStartup(t)
	return s
}

func (h *scenario) restart(t *testing.T) {
	t.Helper()
	now, err := time.Parse(time.RFC3339, testsupport.Snapshot(t, h.Runtime).Status.LocalTime)
	if err != nil {
		t.Fatal(err)
	}
	h.stop()
	h.SystemHarness, h.stop = testsupport.StartSystemHarness(t, h.dbPath, now, h.HA)
	if err := h.Runtime.RegisterType(t.Context(), alarm.Type()); err != nil {
		t.Fatal(err)
	}
	testsupport.WaitAppReady(t, h.Runtime, instance)
	h.SuspendKeepalive()
	h.waitStartup(t)
}

func (h *scenario) waitStartup(t *testing.T) {
	t.Helper()
	testsupport.WaitFor(t, func() bool {
		h.Advance(100*time.Millisecond, true)
		return h.status(t).Phase != "waiting_for_inputs"
	})
}

func (h *scenario) waitCheckpoint(t *testing.T, matches func(string) bool) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+h.dbPath+"?mode=ro&_pragma=busy_timeout(1000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testsupport.WaitFor(t, func() bool {
		h.Advance(100*time.Millisecond, true)
		var payload string
		err := db.QueryRowContext(t.Context(), `SELECT payload_json FROM app_state WHERE app_id=?`, instance).Scan(&payload)
		return err == nil && matches(payload)
	})
}

func waitCompleted(t *testing.T, r *appdgo.Runtime, id string) {
	t.Helper()
	if result := testsupport.WaitOperation(t, r, id); result.Status != "completed" {
		t.Fatalf("operation: %+v", result)
	}
}

func (h *scenario) status(t *testing.T) status {
	t.Helper()
	return testsupport.ReadAppStatus[status](t, h.Runtime, instance)
}

func (h *scenario) expect(t *testing.T, mode, phase string, level int) {
	t.Helper()
	actual := h.status(t)
	if actual.Mode != mode || actual.Phase != phase || actual.Level != level {
		t.Fatalf("want %s / %s / L%d, got %+v", mode, phase, level, actual)
	}
}

func (h *scenario) nextNotice(t *testing.T, kind, severity, details string) appdgo.PageFireEvent {
	t.Helper()
	select {
	case event := <-h.notices:
		if event.Event != kind || event.Severity != severity || !strings.Contains(event.Details, details) {
			t.Fatalf("want PageFire %s %s with %q, got %+v", kind, severity, details, event)
		}
		return event
	case <-time.After(3 * time.Second):
		t.Fatalf("missing PageFire %s %s with %q", kind, severity, details)
		return appdgo.PageFireEvent{}
	}
}

func (h *scenario) leave() {
	h.SetObservedState(resident, "not_home")
	h.SetObservedState(household, "not_home")
	h.Advance(30*time.Minute+200*time.Millisecond, true)
}

func (h *scenario) motion(zone string) {
	h.SetObservedState("binary_sensor.alarm_example_"+zone+"_1", "on")
}

func (h *scenario) route(t *testing.T) {
	t.Helper()
	h.motion("z1")
	h.expect(t, "Armed_day", "idle", 1)
	h.Advance(5*time.Second, true)
	h.motion("z2")
	h.expect(t, "Armed_day", "idle", 2)
	h.Advance(5*time.Second, true)
	h.motion("z3")
	h.expect(t, "Armed_day", "idle", 0)
	h.motion("z4")
	h.expect(t, "Armed_day", "delay", 3)
	if got := h.status(t).Trigger; len(got) != 3 || got[0].Zone != "z1" || got[1].Zone != "z2" || got[2].Zone != "z4" {
		t.Fatalf("want z1 → z2 → z4, got %+v", got)
	}
}

func (h *scenario) pressMask(t *testing.T) {
	t.Helper()
	// HA represents an input_button press by updating its timestamp.
	h.SetObservedState(mask, testsupport.Snapshot(t, h.Runtime).Status.LocalTime)
}

func TestAlarmSimulation(t *testing.T) {
	t.Run("Day arrival cancels the delay", func(t *testing.T) {
		h := newScenario(t, date(t, 8, 0, 0), nil)
		h.leave()
		h.expect(t, "Armed_day", "idle", 0)
		h.nextNotice(t, "info", "low", "Last resident to leave: Alex Example")
		h.route(t)
		h.SetObservedState(household, "home")
		h.expect(t, "Disarmed", "idle", 0)
		h.Advance(500*time.Millisecond, true)
		h.SetObservedState(resident, "home")
		h.Advance(2*time.Minute, true)
		h.nextNotice(t, "info", "low", "z1")
		h.nextNotice(t, "info", "mid", "z2")
		h.nextNotice(t, "info", "low", "First resident to return: Alex Example")
		if h.HA.ServiceCount.Load() != 0 {
			t.Fatal("an output service ran after arrival cancelled the delay")
		}
		raw, err := h.Runtime.Counters(t.Context(), instance, false, true)
		if err != nil || !strings.Contains(string(raw), `"arms_total":1`) ||
			!strings.Contains(string(raw), `"disarms_total":1`) ||
			!strings.Contains(string(raw), `"escalations_cancelled_total":1`) {
			t.Fatalf("unexpected alarm counters: %s, %v", raw, err)
		}
	})

	t.Run("Day 5G arrival rings the bell and a mask holds disarmed", func(t *testing.T) {
		h := newScenario(t, date(t, 8, 0, 0), nil)
		h.leave()
		h.nextNotice(t, "info", "low", "Last resident to leave")
		h.route(t)
		// The phone remains on 5G. No presence tracker reports home.
		h.Advance(30*time.Second+200*time.Millisecond, true)
		h.WaitForState(bell, "on")
		h.expect(t, "Armed_day", "bell", 3)
		h.pressMask(t)
		h.WaitForState(bell, "off")
		h.expect(t, "Masked", "masked", 0)
		h.waitCheckpoint(t, func(raw string) bool { return strings.Contains(raw, `"mask":`) })
		h.motion("z5")
		h.Advance(30*time.Minute, true)
		h.expect(t, "Masked", "masked", 0)
		beforeRestart := h.status(t).Deadline.Time
		h.restart(t)
		h.expect(t, "Masked", "masked", 0)
		if after := h.status(t).Deadline; after == nil || after.Time != beforeRestart {
			t.Fatalf("mask deadline changed after restart: before=%s after=%+v", beforeRestart, after)
		}
		h.Advance(35*time.Minute, true)
		h.waitCheckpoint(t, func(raw string) bool { return raw == "{}" })
		h.waitStartup(t)
		h.expect(t, "Disarmed", "idle", 0)
		h.WaitForState(siren, "off")
		h.nextNotice(t, "info", "low", "z1")
		h.nextNotice(t, "info", "mid", "z2")
		h.nextNotice(t, "info", "low", "Manual mask applied")
	})

	t.Run("Night noise delays arming until a full clear interval, then mask", func(t *testing.T) {
		h := newScenario(t, date(t, 23, 59, 50), nil)
		h.motion("z5")
		h.Advance(10*time.Second, true)
		for range 5 {
			h.Advance(10*time.Minute, true)
			h.SetObservedState("binary_sensor.alarm_example_z5_1", "off")
			h.Advance(time.Second, true)
			h.motion("z5")
			h.expect(t, "Disarmed", "idle", 0)
		}
		h.Advance(9*time.Minute+55*time.Second, true)
		h.SetObservedState("binary_sensor.alarm_example_z5_1", "off")
		h.Advance(29*time.Minute+59*time.Second, true)
		h.expect(t, "Disarmed", "idle", 0)
		h.Advance(1200*time.Millisecond, true)
		h.expect(t, "Armed_night", "idle", 0)
		event := h.nextNotice(t, "info", "low", "Night window open and PIRs clear")
		if strings.Contains(event.Details, "resident") {
			t.Fatalf("scheduled Night arming attributed a resident: %+v", event)
		}
		h.pressMask(t)
		h.expect(t, "Masked", "masked", 0)
		h.nextNotice(t, "info", "low", "Manual mask applied")
	})
}

func TestParallelNightPathsAndQuietReset(t *testing.T) {
	h := newScenario(t, date(t, 1, 0, 0), func(config map[string]any) {
		zones := config["zones"].(map[string]any)
		for _, zone := range []string{"z6", "z_n"} {
			zones[zone] = map[string]any{"name": zone, "location": "in", "pirs": []any{"binary_sensor.alarm_example_" + zone + "_1"}}
		}
		night := config["policy"].(map[string]any)["Armed_night"].(map[string]any)
		night["path_quiet_seconds"] = 10
		step := func(zones ...string) map[string]any { return map[string]any{"zones": zones, "level": "L0"} }
		night["paths"] = [][]map[string]any{
			{step("z5"), step("z4", "z6")},
			{step("z_n"), step("z5"), step("z4", "z6")},
		}
	})
	h.Advance(30*time.Minute+200*time.Millisecond, true)
	h.expect(t, "Armed_night", "idle", 0)
	h.motion("z5")
	h.motion("z_n")
	h.expect(t, "Armed_night", "idle", 0)
	if paths := h.status(t).ActivePaths; len(paths) != 2 || paths[0].MatchedSteps != 1 || paths[1].MatchedSteps != 1 {
		t.Fatalf("want both routes at their second step, got %+v", paths)
	}
	h.SetObservedState("binary_sensor.alarm_example_z5_1", "off")
	h.motion("z5")
	if paths := h.status(t).ActivePaths; len(paths) != 2 || paths[0].MatchedSteps != 1 || paths[1].MatchedSteps != 2 {
		t.Fatalf("masked z5 should advance the route from z_n, got %+v", paths)
	}
	h.motion("z4")
	h.motion("z6")
	h.expect(t, "Armed_night", "idle", 0)
	if actual := h.status(t); len(actual.ActivePaths) != 0 || len(actual.Trigger) != 3 {
		t.Fatalf("both paths should finish and z6 should be masked, got %+v", actual)
	}
	for _, zone := range []string{"z5", "z_n", "z4"} {
		h.SetObservedState("binary_sensor.alarm_example_"+zone+"_1", "off")
	}
	h.Advance(12*time.Second, true)
	if len(h.status(t).Trigger) == 0 {
		t.Fatal("a masked PIR that is still on should block the quiet timer")
	}
	h.SetObservedState("binary_sensor.alarm_example_z6_1", "off")
	h.Advance(8*time.Second, true)
	h.SetObservedState("binary_sensor.alarm_example_z4_1", "unavailable")
	h.Advance(5*time.Second, true)
	if len(h.status(t).Trigger) == 0 {
		t.Fatal("an unavailable PIR should interrupt the quiet timer")
	}
	h.SetObservedState("binary_sensor.alarm_example_z4_1", "off")
	h.Advance(10*time.Second+200*time.Millisecond, true)
	if actual := h.status(t); len(actual.Trigger) != 0 || len(actual.ActivePaths) != 0 {
		t.Fatalf("want a fresh path after all-clear, got %+v", actual)
	}
	h.motion("z6")
	h.expect(t, "Armed_night", "delay", 3)
}

func TestDayQuietResetUsesItsConfiguredDuration(t *testing.T) {
	h := newScenario(t, date(t, 8, 0, 0), func(config map[string]any) {
		config["policy"].(map[string]any)["Armed_day"].(map[string]any)["path_quiet_seconds"] = 5
	})
	h.leave()
	h.motion("z1")
	h.SetObservedState("binary_sensor.alarm_example_z1_1", "off")
	h.Advance(4*time.Second, true)
	h.expect(t, "Armed_day", "idle", 1)
	h.Advance(1200*time.Millisecond, true)
	h.expect(t, "Armed_day", "idle", 0)
	h.motion("z1")
	h.expect(t, "Armed_day", "idle", 1)
}

func TestAlarmBooleanTestControls(t *testing.T) {
	const testMask = "input_boolean.alarm_test_mask"
	const testSiren = "input_boolean.alarm_test_siren"
	h := newScenario(t, date(t, 8, 0, 0), func(config map[string]any) {
		policy := config["policy"].(map[string]any)
		policy["outputs"].(map[string]any)["siren"] = testSiren
		policy["masks"] = []any{map[string]any{"entity": testMask, "duration_timer": "mask_7h_seconds"}}
	})
	h.leave()
	h.motion("z4")
	h.Advance(30*time.Second+200*time.Millisecond, true)
	h.Advance(60*time.Second+200*time.Millisecond, true)
	h.WaitForState(testSiren, "on")
	h.SetObservedState(testMask, "on")
	h.expect(t, "Masked", "masked", 0)
	h.WaitForState(testSiren, "off")
	h.Advance(2*time.Second, true)
	if got := h.HA.State(testMask); got != "on" {
		t.Fatalf("mask helper before reset = %q, want on", got)
	}
	h.Advance(time.Second+100*time.Millisecond, true)
	h.WaitForState(testMask, "off")
	h.expect(t, "Masked", "masked", 0)
}

func TestAlarmClearsMaskHelperLeftOnAtStartup(t *testing.T) {
	const testMask = "input_boolean.alarm_test_mask"
	h := newScenario(t, date(t, 8, 0, 0), func(config map[string]any) {
		config["policy"].(map[string]any)["masks"] = []any{map[string]any{
			"entity": testMask, "duration_timer": "mask_7h_seconds",
		}}
	})
	// Restore ON without a manual press, then restart before the reset timer fires.
	h.SetObservedState(testMask, "unavailable")
	h.SetObservedState(testMask, "on")
	h.expect(t, "Disarmed", "idle", 0)
	h.restart(t)
	h.Advance(3100*time.Millisecond, true)
	h.WaitForState(testMask, "off")
	h.expect(t, "Disarmed", "idle", 0)
	h.waitCheckpoint(t, func(raw string) bool { return raw == "{}" })
}

func TestIncidentStopsAfterSirenOFFAndModeInfoCanBeDisabled(t *testing.T) {
	h := newScenario(t, date(t, 8, 0, 0), func(config map[string]any) {
		policy := config["policy"].(map[string]any)
		policy["pagefire_on_state_change"] = false
		day := policy["Armed_day"].(map[string]any)
		day["path_quiet_seconds"] = 5
		day["disarm_trees"] = []any{
			map[string]any{"reason": "First matching rule", "when": map[string]any{"event": "household_arrived"}},
			map[string]any{"reason": "Second matching rule", "when": map[string]any{"event": "household_arrived"}},
		}
	})
	h.leave()
	h.motion("z1")
	h.Advance(200*time.Millisecond, true)
	h.nextNotice(t, "info", "low", "z1")
	h.motion("z4")
	h.SetObservedState("binary_sensor.alarm_example_z1_1", "off")
	h.SetObservedState("binary_sensor.alarm_example_z4_1", "off")
	h.Advance(30*time.Second+200*time.Millisecond, true)
	h.WaitForState(bell, "on")
	if actual := h.status(t); len(actual.ActivePaths) != 0 || len(actual.Trigger) != 2 {
		t.Fatalf("quiet reset should clear active paths and preserve the alert trigger, got %+v", actual)
	}
	h.Advance(60*time.Second+200*time.Millisecond, true)
	h.WaitForState(siren, "on")
	h.waitCheckpoint(t, func(raw string) bool { return strings.Contains(raw, `"incident":`) })
	testsupport.WaitFor(t, func() bool { h.Advance(100*time.Millisecond, true); return len(h.notices) != 0 })
	start := h.nextNotice(t, "start", "high", "z4")
	h.saveNotifications(t, map[string]bool{"l1": false, "l2": false, "l3": false, "pagefire": false, "telegram": false})
	h.HA.HoldServiceState.Store(true)
	h.SetObservedState(resident, "home")
	h.SetObservedState(household, "home")
	h.expect(t, "Disarmed", "waiting_for_inputs", 0)
	h.Advance(500*time.Millisecond, true)
	select {
	case event := <-h.notices:
		t.Fatalf("incident closed before observed OFF: %+v", event)
	default:
	}
	h.SetObservedState(siren, "off")
	stop := h.nextNotice(t, "stop", "", "First matching rule")
	if start.IncidentKey != stop.IncidentKey || start.EventID == stop.EventID {
		t.Fatalf("incorrect incident pair: start=%+v stop=%+v", start, stop)
	}
	h.waitCheckpoint(t, func(raw string) bool { return raw == "{}" })
}

func TestAlarmRecoversCommittedIncidentAfterRestart(t *testing.T) {
	h := newScenario(t, date(t, 8, 0, 0), func(config map[string]any) {
		config["policy"].(map[string]any)["pagefire_on_state_change"] = false
	})
	h.leave()
	h.motion("z4")
	h.Advance(30*time.Second+200*time.Millisecond, true)
	h.Advance(60*time.Second+200*time.Millisecond, true)
	h.WaitForState(siren, "on")
	h.waitCheckpoint(t, func(raw string) bool { return strings.Contains(raw, `"incident":`) })
	testsupport.WaitFor(t, func() bool { h.Advance(100*time.Millisecond, true); return len(h.notices) != 0 })
	start := h.nextNotice(t, "start", "high", "z4")
	h.restart(t)
	h.WaitForState(siren, "off")
	stop := h.nextNotice(t, "stop", "", "startup reconciliation")
	if start.IncidentKey != stop.IncidentKey {
		t.Fatalf("restart cleared %s instead of %s", stop.IncidentKey, start.IncidentKey)
	}
	h.waitCheckpoint(t, func(raw string) bool { return raw == "{}" })
}

func TestDayArmingWithZeroAwayDelay(t *testing.T) {
	zeroAway := func(config map[string]any) {
		config["timers"].(map[string]any)["away_seconds"] = 0
	}

	t.Run("already quiet", func(t *testing.T) {
		h := newScenario(t, date(t, 10, 0, 0), zeroAway)
		h.Advance(30*time.Minute, true)
		h.SetObservedState(resident, "not_home")
		h.expect(t, "Disarmed", "idle", 0)
		h.SetObservedState(household, "not_home")
		h.expect(t, "Armed_day", "idle", 0)
	})

	t.Run("PIRs still qualifying", func(t *testing.T) {
		h := newScenario(t, date(t, 10, 0, 0), zeroAway)
		h.Advance(19*time.Minute, true)
		h.motion("z4")
		h.Advance(time.Minute, true)
		h.SetObservedState("binary_sensor.alarm_example_z4_1", "off")
		h.Advance(10*time.Minute, true)
		h.SetObservedState(household, "not_home")
		h.expect(t, "Disarmed", "idle", 0)
		h.Advance(19*time.Minute+59*time.Second, true)
		h.expect(t, "Disarmed", "idle", 0)
		h.Advance(1100*time.Millisecond, true)
		h.expect(t, "Armed_day", "idle", 0)
	})
}

func TestDayArmingKeepsConfiguredAwayDelay(t *testing.T) {
	h := newScenario(t, date(t, 10, 0, 0), nil)
	h.Advance(30*time.Minute, true)
	h.SetObservedState(household, "not_home")
	h.Advance(29*time.Minute+59*time.Second, true)
	h.expect(t, "Disarmed", "idle", 0)
	h.Advance(1100*time.Millisecond, true)
	h.expect(t, "Armed_day", "idle", 0)
}

func TestAlarmRestartsDisarmedBeforeFreshQualification(t *testing.T) {
	h := newScenario(t, date(t, 8, 0, 0), nil)
	h.leave()
	h.expect(t, "Armed_day", "idle", 0)
	h.nextNotice(t, "info", "low", "Last resident to leave")

	h.restart(t)
	h.expect(t, "Disarmed", "idle", 0)
	h.Advance(29*time.Minute+59*time.Second, true)
	h.expect(t, "Disarmed", "idle", 0)
	h.Advance(1200*time.Millisecond, true)
	h.expect(t, "Armed_day", "idle", 0)
	event := h.nextNotice(t, "info", "low", "Household away and PIRs clear")
	if strings.Contains(event.Details, "resident") {
		t.Fatalf("restart claimed a resident without observing the departure: %+v", event)
	}
}
