package appdgo_test

import (
	"appdgo"
	"appdgo/ada"
	"appdgo/apps"
	"appdgo/apps/pirtimeroff"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newPIRTimerHarness(t *testing.T, start time.Time, config pirtimeroff.Config, initial, calendar string, attrs map[string]any) *systemHarness {
	t.Helper()
	r, clock, err := appdgo.NewSystemTestRuntime(filepath.Join(t.TempDir(), "pir.sqlite"), start)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	t.Cleanup(func() { cancel(); <-r.Done() })
	states := map[string]string{config.Entity: initial, appdgo.HebcalEntity: calendar}
	for _, entity := range config.PIREntities {
		states[entity] = "off"
	}
	ha := newHA(t, states)
	ha.attributes[appdgo.HebcalEntity] = attrs
	spec, err := pirtimeroff.New("motion", config)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterApp(ctx, spec); err != nil {
		t.Fatal(err)
	}
	token := testToken
	op, err := r.SaveSettings(ctx, appdgo.SettingsInput{URL: ha.server.URL, AccessToken: &token, Timezone: start.Location().String()})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitOp(t, r, op); result.Status != "completed" {
		t.Fatal(result)
	}
	waitAppReady(t, r, "motion")
	h := &systemHarness{t, r, clock, ha}
	h.suspendKeepalive()
	return h
}

func pirStatus(t *testing.T, r *appdgo.Runtime) pirtimeroff.Status {
	t.Helper()
	response, err := r.RequestApp(context.Background(), "motion", appdgo.AppRequest{Method: "GET", Path: "status"})
	if err != nil {
		t.Fatal(err)
	}
	var status pirtimeroff.Status
	if err := json.Unmarshal(response.Body, &status); err != nil {
		t.Fatal(err)
	}
	return status
}

func waitPIRPhase(t *testing.T, r *appdgo.Runtime, phase string) {
	t.Helper()
	waitFor(t, func() bool { return pirStatus(t, r).Phase == phase })
}

func setPIRState(t *testing.T, h *systemHarness, entity, state string) {
	t.Helper()
	h.ha.setState(entity, state)
	waitFor(t, func() bool {
		for _, value := range pirStatus(t, h.r).States {
			if value.EntityID == entity {
				return value.Value == state
			}
		}
		return false
	})
}

func TestPIRTimerOffActivityBitAndIndividualRisingEdges(t *testing.T) {
	config := pirtimeroff.Config{Entity: "light.room", DurationMinutes: 15, PIREntities: []string{"binary_sensor.a", "binary_sensor.b"}}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "off", "off", nil)
	setPIRState(t, h, "binary_sensor.a", "on")
	if status := pirStatus(t, h.r); status.Activity || status.Timer != nil || h.ha.serviceCount.Load() != 0 {
		t.Fatal("PIR started an idle output", status)
	}
	setPIRState(t, h, config.Entity, "on")
	waitPIRPhase(t, h.r, "countdown")
	deadline := pirStatus(t, h.r).Timer.Deadline
	setPIRState(t, h, "binary_sensor.a", "off")
	if pirStatus(t, h.r).Activity {
		t.Fatal("falling edge set the activity bit")
	}
	h.advance(time.Minute, true)
	setPIRState(t, h, "binary_sensor.a", "on")
	status := pirStatus(t, h.r)
	if !status.Activity || !status.Timer.Deadline.Equal(deadline) {
		t.Fatal("rising edge did not latch activity or moved the current deadline", status)
	}
	h.advance(14*time.Minute+200*time.Millisecond, true)
	status = pirStatus(t, h.r)
	if status.Activity || status.Phase != "countdown" || h.ha.serviceCount.Load() != 0 {
		t.Fatal("activity was not consumed into another interval", status)
	}
	// Sensor B must count even while sensor A remains ON.
	setPIRState(t, h, "binary_sensor.b", "on")
	if !pirStatus(t, h.r).Activity {
		t.Fatal("individual PIR was reduced to the aggregate OR edge")
	}
	h.advance(15*time.Minute+200*time.Millisecond, true)
	if pirStatus(t, h.r).Activity || h.ha.serviceCount.Load() != 0 {
		t.Fatal("second sensor did not extend the interval")
	}
	// Remaining ON is not a new rising edge; the next idle interval expires.
	h.advance(15*time.Minute+200*time.Millisecond, true)
	waitPIRPhase(t, h.r, "idle")
	call := <-h.ha.serviceCalls
	if call.Domain != "light" || call.Service != "turn_off" || call.Target["entity_id"] != config.Entity {
		t.Fatal("incorrect light shutdown", call)
	}
	h.advance(25*time.Second, true)
	if h.ha.serviceCount.Load() != 1 || pirStatus(t, h.r).VerificationTimer != nil {
		t.Fatal("observed OFF did not cancel shutdown verification")
	}
}

func TestPIRTimerOffScheduleOnlyMasksMotionAtExactBoundaries(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15, PIREntities: []string{"binary_sensor.a"}, PIRSchedule: &ada.ScheduleConfig{
		Rules: []ada.Rule{{Start: ada.Point{Day: 1, Time: "12:00"}, End: ada.Point{Day: 1, Time: "12:10"}}},
	}}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 11, 59, 59, 0, time.UTC), config, "on", "off", nil)
	setPIRState(t, h, "binary_sensor.a", "on")
	if pirStatus(t, h.r).Activity {
		t.Fatal("motion before schedule start was accepted")
	}
	setPIRState(t, h, "binary_sensor.a", "off")
	h.advance(time.Second, true)
	setPIRState(t, h, "binary_sensor.a", "on")
	if !pirStatus(t, h.r).Activity {
		t.Fatal("motion at inclusive start was rejected")
	}
	h.advance(15*time.Minute, true)
	status := pirStatus(t, h.r)
	if status.Phase != "countdown" || status.Activity || status.PIRPermitted {
		t.Fatal("schedule closing paused the countdown or lost accepted activity", status)
	}
	setPIRState(t, h, "binary_sensor.a", "off")
	setPIRState(t, h, "binary_sensor.a", "on")
	if pirStatus(t, h.r).Activity {
		t.Fatal("motion outside schedule was accepted")
	}
	h.advance(15*time.Minute+200*time.Millisecond, true)
	waitPIRPhase(t, h.r, "idle")
	if h.ha.serviceCount.Load() != 1 {
		t.Fatal("auto-off did not run outside the PIR window")
	}
}

func TestPIRTimerOffClimateStartupAndModeChanges(t *testing.T) {
	config := pirtimeroff.Config{Entity: "climate.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "cool", "off", nil)
	status := pirStatus(t, h.r)
	if status.Phase != "countdown" || status.Timer == nil {
		t.Fatal("already-enabled climate did not start at initialization", status)
	}
	deadline := status.Timer.Deadline
	h.advance(time.Minute, true)
	setPIRState(t, h, config.Entity, "heat")
	if !pirStatus(t, h.r).Timer.Deadline.Equal(deadline) {
		t.Fatal("HVAC mode change restarted the countdown")
	}
	h.advance(14*time.Minute+200*time.Millisecond, true)
	waitPIRPhase(t, h.r, "idle")
	call := <-h.ha.serviceCalls
	if call.Domain != "climate" || call.Service != "turn_off" {
		t.Fatal("incorrect climate action", call)
	}
	setPIRState(t, h, config.Entity, "fan_only")
	waitPIRPhase(t, h.r, "countdown")
	setPIRState(t, h, config.Entity, "off")
	h.advance(16*time.Minute, true)
	if h.ha.serviceCount.Load() != 1 {
		t.Fatal("manual OFF did not cancel the new interval")
	}
}

func TestPIRTimerOffVerifiesAcknowledgementAndBoundsRetries(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15, PIREntities: []string{"binary_sensor.a"}}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off", nil)
	h.ha.holdServiceState.Store(true) // ACK succeeds while device remains ON.
	h.advance(15*time.Minute+200*time.Millisecond, true)
	waitPIRPhase(t, h.r, "verifying_off")
	if status := pirStatus(t, h.r); status.Attempts != 1 || status.VerificationTimer == nil {
		t.Fatal("receipt was mistaken for observed OFF", status)
	}
	setPIRState(t, h, "binary_sensor.a", "on")
	for i := 1; i <= 3; i++ {
		h.advance(5*time.Second+200*time.Millisecond, true)
		status := pirStatus(t, h.r)
		if status.Retries != i || status.Attempts != i+1 || status.Phase != "verifying_off" || status.Activity {
			t.Fatalf("retry %d: %+v", i, status)
		}
	}
	h.advance(5*time.Second+200*time.Millisecond, true)
	status := pirStatus(t, h.r)
	if status.Phase != "failed" || status.VerificationTimer != nil || !strings.Contains(status.LastError, "4 attempts (3 retries)") || !strings.Contains(status.LastError, `state="on"`) {
		t.Fatal("retry exhaustion did not latch a diagnostic failure", status)
	}
	h.advance(31*time.Minute, true)
	if h.ha.serviceCount.Load() != 4 || pirStatus(t, h.r).Timer != nil {
		t.Fatal("shutdown kept retrying or rearmed a failed countdown")
	}
	setPIRState(t, h, config.Entity, "off")
	if status := pirStatus(t, h.r); status.Phase != "idle" || status.LastError != "" {
		t.Fatal("late observed OFF did not clear failure", status)
	}
	setPIRState(t, h, config.Entity, "on")
	waitPIRPhase(t, h.r, "countdown")
}

func TestPIRTimerOffLateAsyncOffCancelsRetry(t *testing.T) {
	config := pirtimeroff.Config{Entity: "light.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off", nil)
	h.ha.holdServiceState.Store(true)
	h.advance(15*time.Minute+200*time.Millisecond, true)
	h.advance(5*time.Second, true)
	if h.ha.serviceCount.Load() != 2 {
		t.Fatal("first retry missing")
	}
	setPIRState(t, h, config.Entity, "off")
	h.advance(30*time.Second, true)
	if status := pirStatus(t, h.r); status.Phase != "idle" || status.VerificationTimer != nil || h.ha.serviceCount.Load() != 2 {
		t.Fatal("late OFF did not stop retry loop", status)
	}
}

func TestPIRTimerOffUnavailableStateDoesNotBypassRetryLimit(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off", nil)
	h.ha.holdServiceState.Store(true)
	h.advance(15*time.Minute+200*time.Millisecond, true)
	setPIRState(t, h, config.Entity, "unavailable")
	h.advance(21*time.Second, true)
	status := pirStatus(t, h.r)
	if status.Phase != "failed" || status.Attempts != 4 || h.ha.serviceCount.Load() != 4 || !strings.Contains(status.LastError, "usable=false") {
		t.Fatal("unavailable state bypassed bounded shutdown", status)
	}
}

func TestPIRTimerOffShabbatSkipsOffAndRearming(t *testing.T) {
	config := pirtimeroff.Config{Entity: "climate.room", DurationMinutes: 15, PIREntities: []string{"binary_sensor.a"}}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC), config, "cool", "on", nil)
	if !pirStatus(t, h.r).Shabbat {
		t.Fatal("SDK did not load the retained Shabbat flag")
	}
	setPIRState(t, h, "binary_sensor.a", "on")
	h.advance(15*time.Minute+200*time.Millisecond, true)
	status := pirStatus(t, h.r)
	if status.Timer != nil || status.VerificationTimer != nil || status.Activity || status.Phase != "idle" || h.ha.serviceCount.Load() != 0 {
		t.Fatal("Shabbat did not skip OFF and timer rearming", status)
	}
	setPIRState(t, h, appdgo.HebcalEntity, "off")
	h.advance(31*time.Minute, true)
	if h.ha.serviceCount.Load() != 0 || pirStatus(t, h.r).Timer != nil {
		t.Fatal("calendar update restarted automation")
	}
	if h.ha.fireCount.Load() != 0 {
		t.Fatal("published a synthetic event")
	}
}

func TestPIRTimerOffShabbatStopsVerification(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC), config, "on", "off", nil)
	h.ha.holdServiceState.Store(true)
	h.advance(15*time.Minute+200*time.Millisecond, true)
	waitPIRPhase(t, h.r, "verifying_off")
	setPIRState(t, h, appdgo.HebcalEntity, "on")
	h.advance(6*time.Second, true)
	status := pirStatus(t, h.r)
	if h.ha.serviceCount.Load() != 1 || status.VerificationTimer != nil || status.Timer != nil || status.LastError != "" {
		t.Fatal("retry continued into Shabbat", status)
	}
}

func TestPIRTimerOffCalendarUpdateCannotClearFailure(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off", nil)
	h.ha.holdServiceState.Store(true)
	h.advance(15*time.Minute+21*time.Second, true)
	waitPIRPhase(t, h.r, "failed")
	setPIRState(t, h, appdgo.HebcalEntity, "on")
	setPIRState(t, h, appdgo.HebcalEntity, "off")
	h.advance(31*time.Minute, true)
	if h.ha.serviceCount.Load() != 4 || pirStatus(t, h.r).Phase != "failed" {
		t.Fatal("calendar update cleared failure")
	}
}

func TestPIRTimerOffMetadataLiveSliderAndValidation(t *testing.T) {
	ctx := context.Background()
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), pirtimeroff.Config{Entity: "light.fixture", DurationMinutes: 15}, "off", "off", nil)
	if err := apps.RegisterTypes(ctx, h.r); err != nil {
		t.Fatal(err)
	}
	input := appdgo.InstanceInput{ID: "saved-motion", Type: "pir-timer-off", Name: "Motion timer", Enabled: true, Config: json.RawMessage(`{"entity":"light.fixture"}`)}
	op, err := h.r.SaveInstance(ctx, input, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := waitOp(t, h.r, op); result.Status != "completed" {
		t.Fatal(result)
	}
	waitAppReady(t, h.r, input.ID)
	read := func() pirtimeroff.Status {
		response, err := h.r.RequestApp(ctx, input.ID, appdgo.AppRequest{Method: "GET", Path: "status"})
		if err != nil {
			t.Fatal(err)
		}
		var status pirtimeroff.Status
		if err := json.Unmarshal(response.Body, &status); err != nil {
			t.Fatal(err)
		}
		return status
	}
	h.ha.setState("light.fixture", "on")
	waitFor(t, func() bool { return read().Timer != nil })
	deadline := read().Timer.Deadline
	input.Config = json.RawMessage(`{"entity":"light.fixture","duration_minutes":30}`)
	input.ExpectedRevision = 1
	input.SliderRanges = map[string]appdgo.SliderRange{"duration_minutes": {Min: 20, Max: 30}}
	op, err = h.r.SaveInstance(ctx, input, false)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, h.r, op)
	status := read()
	if status.Config.DurationMinutes != 30 || !status.Timer.Deadline.Equal(deadline) {
		t.Fatal("live duration update changed the running deadline or was not applied", status)
	}
	for _, app := range snap(t, h.r).Apps {
		if app.ID == input.ID && (app.RestartRequired || app.AppliedRevision != 2) {
			t.Fatal("slider update unexpectedly required restart", app)
		}
	}
	raw, err := h.r.AppInstances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var saved []appdgo.AppConfig
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0].SliderRanges["duration_minutes"].Min != 20 || !strings.Contains(string(saved[0].Config), `"duration_minutes":30`) {
		t.Fatal("slider configuration/range was not persisted", string(raw))
	}
	h.advance(time.Minute, true)
	op, err = h.r.RestartInstance(ctx, input.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, h.r, op)
	waitAppReady(t, h.r, input.ID)
	status = read()
	if status.Timer == nil || !status.Timer.Deadline.Equal(deadline.Add(16*time.Minute)) || status.Activity {
		t.Fatal("restart did not use a fresh full saved interval", status)
	}
	for _, invalid := range []string{
		`{"entity":"climate.room","duration_minutes":14}`,
		`{"entity":"light.room","duration_minutes":31}`,
		`{"entity":["light.a","light.b"],"duration_minutes":15}`,
		`{"entity":"input_boolean.room","duration_minutes":15}`,
		`{"entity":"light.room","pir_entities":["switch.motion"],"duration_minutes":15}`,
		`{"entity":"light.room","duration_minutes":15,"auto_start":true}`,
		`{"entity":"light.room","duration_minutes":15,"shabbat_enabled":false}`,
	} {
		input.ID, input.Config = "invalid-motion", json.RawMessage(invalid)
		input.ExpectedRevision, input.SliderRanges = 0, nil
		if _, err := h.r.SaveInstance(ctx, input, true); err == nil {
			t.Fatal("invalid config accepted", invalid)
		}
	}
}
