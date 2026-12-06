package pirtimeroff_test

import (
	"appdgo"
	"appdgo/ada"
	"appdgo/apps/pirtimeroff"
	"appdgo/internal/testsupport"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func newPIRTimerHarness(t *testing.T, start time.Time, config pirtimeroff.Config, initial, calendar string) *testsupport.SystemHarness {
	t.Helper()
	states := map[string]string{config.Entity: initial, appdgo.HebcalEntity: calendar}
	for _, entity := range config.PIREntities {
		states[entity] = "off"
	}
	spec, err := pirtimeroff.New("motion", config)
	if err != nil {
		t.Fatal(err)
	}
	h := testsupport.NewSystemHarness(t, start, start.Location().String(), states, spec)
	h.SuspendKeepalive()
	return h
}

func pirStatus(t *testing.T, r *appdgo.Runtime) pirtimeroff.Status {
	t.Helper()
	return testsupport.ReadAppStatus[pirtimeroff.Status](t, r, "motion")
}

func waitPIRPhase(t *testing.T, r *appdgo.Runtime, phase string) {
	t.Helper()
	testsupport.WaitFor(t, func() bool { return pirStatus(t, r).Phase == phase })
}

func TestPIRTimerOffActivityBitAndIndividualEdges(t *testing.T) {
	config := pirtimeroff.Config{Entity: "light.room", DurationMinutes: 15, PIREntities: []string{"binary_sensor.a", "binary_sensor.b"}}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "off", "off")
	h.SetObservedState("binary_sensor.a", "on")
	if status := pirStatus(t, h.Runtime); status.Activity || status.Timer != nil || h.HA.ServiceCount.Load() != 0 {
		t.Fatal("PIR started an idle output", status)
	}
	h.SetObservedState(config.Entity, "on")
	waitPIRPhase(t, h.Runtime, "countdown")
	deadline := pirStatus(t, h.Runtime).Timer.Deadline
	h.SetObservedState("binary_sensor.a", "off")
	if status := pirStatus(t, h.Runtime); !status.Activity || !status.Timer.Deadline.Equal(deadline) {
		t.Fatal("falling edge did not latch activity or moved the current deadline", status)
	}
	h.Advance(time.Minute, true)
	h.SetObservedState("binary_sensor.a", "on")
	status := pirStatus(t, h.Runtime)
	if !status.Activity || !status.Timer.Deadline.Equal(deadline) {
		t.Fatal("rising edge did not latch activity or moved the current deadline", status)
	}
	h.Advance(14*time.Minute+200*time.Millisecond, true)
	status = pirStatus(t, h.Runtime)
	if status.Activity || status.Phase != "countdown" || h.HA.ServiceCount.Load() != 0 {
		t.Fatal("activity was not consumed into another interval", status)
	}
	// Sensor B must count even while sensor A remains ON.
	h.SetObservedState("binary_sensor.b", "on")
	if !pirStatus(t, h.Runtime).Activity {
		t.Fatal("individual PIR was reduced to the aggregate OR edge")
	}
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	if pirStatus(t, h.Runtime).Activity || h.HA.ServiceCount.Load() != 0 {
		t.Fatal("second sensor did not extend the interval")
	}
	h.SetObservedState("binary_sensor.a", "off")
	h.SetObservedState("binary_sensor.b", "off")
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	if status := pirStatus(t, h.Runtime); status.Activity || status.Phase != "countdown" || h.HA.ServiceCount.Load() != 0 {
		t.Fatal("falling edges did not extend the countdown", status)
	}
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	waitPIRPhase(t, h.Runtime, "idle")
	call := <-h.HA.ServiceCalls
	if call.Domain != "light" || call.Service != "turn_off" || call.Target["entity_id"] != config.Entity {
		t.Fatal("incorrect light shutdown", call)
	}
	h.Advance(25*time.Second, true)
	if h.HA.ServiceCount.Load() != 1 || pirStatus(t, h.Runtime).VerificationTimer != nil {
		t.Fatal("observed OFF did not cancel shutdown verification")
	}
}

func TestPIRTimerOffScheduleOnlyMasksMotionAtExactBoundaries(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15, PIREntities: []string{"binary_sensor.a"}, PIRSchedule: &ada.ScheduleConfig{
		Rules: []ada.Rule{{Start: ada.Point{Day: 1, Time: "12:00"}, End: ada.Point{Day: 1, Time: "12:10"}}},
	}}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 11, 59, 59, 0, time.UTC), config, "on", "off")
	h.SetObservedState("binary_sensor.a", "on")
	if pirStatus(t, h.Runtime).Activity {
		t.Fatal("motion before schedule start was accepted")
	}
	h.SetObservedState("binary_sensor.a", "off")
	h.Advance(time.Second, true)
	h.SetObservedState("binary_sensor.a", "on")
	if !pirStatus(t, h.Runtime).Activity {
		t.Fatal("motion at inclusive start was rejected")
	}
	h.Advance(15*time.Minute, true)
	status := pirStatus(t, h.Runtime)
	if status.Phase != "countdown" || status.Activity || status.PIRPermitted {
		t.Fatal("schedule closing paused the countdown or lost accepted activity", status)
	}
	h.SetObservedState("binary_sensor.a", "off")
	h.SetObservedState("binary_sensor.a", "on")
	if pirStatus(t, h.Runtime).Activity {
		t.Fatal("motion outside schedule was accepted")
	}
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	waitPIRPhase(t, h.Runtime, "idle")
	if h.HA.ServiceCount.Load() != 1 {
		t.Fatal("auto-off did not run outside the PIR window")
	}
}

func TestPIRTimerOffClimateStartupAndModeChanges(t *testing.T) {
	config := pirtimeroff.Config{Entity: "climate.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "cool", "off")
	status := pirStatus(t, h.Runtime)
	if status.Phase != "countdown" || status.Timer == nil {
		t.Fatal("already-enabled climate did not start at initialization", status)
	}
	deadline := status.Timer.Deadline
	h.Advance(time.Minute, true)
	h.SetObservedState(config.Entity, "heat")
	if !pirStatus(t, h.Runtime).Timer.Deadline.Equal(deadline) {
		t.Fatal("HVAC mode change restarted the countdown")
	}
	h.Advance(14*time.Minute+200*time.Millisecond, true)
	waitPIRPhase(t, h.Runtime, "idle")
	call := <-h.HA.ServiceCalls
	if call.Domain != "climate" || call.Service != "turn_off" {
		t.Fatal("incorrect climate action", call)
	}
	h.SetObservedState(config.Entity, "fan_only")
	waitPIRPhase(t, h.Runtime, "countdown")
	h.SetObservedState(config.Entity, "off")
	h.Advance(16*time.Minute, true)
	if h.HA.ServiceCount.Load() != 1 {
		t.Fatal("manual OFF did not cancel the new interval")
	}
	requireOffCounters(t, h, "1", "0", "1")
}

func TestPIRTimerOffVerifiesAcknowledgementAndBoundsRetries(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15, PIREntities: []string{"binary_sensor.a"}}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off")
	h.HA.HoldServiceState.Store(true) // ACK succeeds while device remains ON.
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	waitPIRPhase(t, h.Runtime, "verifying_off")
	if status := pirStatus(t, h.Runtime); status.Attempts != 1 || status.VerificationTimer == nil {
		t.Fatal("receipt was mistaken for observed OFF", status)
	}
	h.SetObservedState("binary_sensor.a", "on")
	for i := 1; i <= 3; i++ {
		h.Advance(5*time.Second+200*time.Millisecond, true)
		status := pirStatus(t, h.Runtime)
		if status.Retries != i || status.Attempts != i+1 || status.Phase != "verifying_off" || status.Activity {
			t.Fatalf("retry %d: %+v", i, status)
		}
	}
	h.Advance(5*time.Second+200*time.Millisecond, true)
	status := pirStatus(t, h.Runtime)
	if status.Phase != "failed" || status.VerificationTimer != nil || !strings.Contains(status.LastError, "4 attempts (3 retries)") || !strings.Contains(status.LastError, `state="on"`) {
		t.Fatal("retry exhaustion did not latch a diagnostic failure", status)
	}
	h.Advance(31*time.Minute, true)
	if h.HA.ServiceCount.Load() != 4 || pirStatus(t, h.Runtime).Timer != nil {
		t.Fatal("shutdown kept retrying or rearmed a failed countdown")
	}
	requireOffCounters(t, h, "0", "1", "0")
	h.SetObservedState(config.Entity, "off")
	if status := pirStatus(t, h.Runtime); status.Phase != "idle" || status.LastError != "" {
		t.Fatal("late observed OFF did not clear failure", status)
	}
	h.SetObservedState(config.Entity, "on")
	waitPIRPhase(t, h.Runtime, "countdown")
}

func TestPIRTimerOffLateAsyncOffCancelsRetry(t *testing.T) {
	config := pirtimeroff.Config{Entity: "light.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off")
	h.HA.HoldServiceState.Store(true)
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	h.Advance(5*time.Second, true)
	if h.HA.ServiceCount.Load() != 2 {
		t.Fatal("first retry missing")
	}
	h.SetObservedState(config.Entity, "off")
	h.Advance(30*time.Second, true)
	if status := pirStatus(t, h.Runtime); status.Phase != "idle" || status.VerificationTimer != nil || h.HA.ServiceCount.Load() != 2 {
		t.Fatal("late OFF did not stop retry loop", status)
	}
	// This OFF was sent by the test while the app was waiting for verification.
	requireOffCounters(t, h, "1", "0", "0")
}

func TestPIRTimerOffAttributesOneShutoffAfterRetry(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off")
	h.HA.HoldServiceState.Store(true)
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	h.RequireService("switch", "turn_off", config.Entity)
	h.HA.HoldServiceState.Store(false)
	h.Advance(5*time.Second+200*time.Millisecond, true)
	h.RequireService("switch", "turn_off", config.Entity)
	waitPIRPhase(t, h.Runtime, "idle")
	h.Advance(30*time.Second, true)
	requireOffCounters(t, h, "1", "0", "1")
}

func requireOffCounters(t *testing.T, h *testsupport.SystemHarness, confirmed, failures, attributed string) {
	t.Helper()
	metrics, err := h.Runtime.Metrics(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	const labels = "{app=\"motion\",app_type=\"compiled\"} "
	for name, value := range map[string]string{
		"off_confirmed_total": confirmed, "off_verification_failures_total": failures,
		"timer_off_attributed_total": attributed,
	} {
		want := "appdgo_app_dynamic_" + name + labels + value + "\n"
		if !strings.Contains(metrics, want) {
			t.Fatalf("missing metric %q in:\n%s", want, metrics)
		}
	}
}

func TestPIRTimerOffUnavailableStateDoesNotBypassRetryLimit(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off")
	h.HA.HoldServiceState.Store(true)
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	h.SetObservedState(config.Entity, "unavailable")
	h.Advance(21*time.Second, true)
	status := pirStatus(t, h.Runtime)
	if status.Phase != "failed" || status.Attempts != 4 || h.HA.ServiceCount.Load() != 4 || !strings.Contains(status.LastError, "usable=false") {
		t.Fatal("unavailable state bypassed bounded shutdown", status)
	}
}

func TestPIRTimerOffShabbatSkipsOffAndRearming(t *testing.T) {
	config := pirtimeroff.Config{Entity: "climate.room", DurationMinutes: 15, PIREntities: []string{"binary_sensor.a"}}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC), config, "cool", "on")
	if !pirStatus(t, h.Runtime).Shabbat {
		t.Fatal("SDK did not load the retained Shabbat flag")
	}
	h.SetObservedState("binary_sensor.a", "on")
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	status := pirStatus(t, h.Runtime)
	if status.Timer != nil || status.VerificationTimer != nil || status.Activity || status.Phase != "idle" || h.HA.ServiceCount.Load() != 0 {
		t.Fatal("Shabbat did not skip OFF and timer rearming", status)
	}
	h.SetObservedState(appdgo.HebcalEntity, "off")
	h.Advance(31*time.Minute, true)
	if h.HA.ServiceCount.Load() != 0 || pirStatus(t, h.Runtime).Timer != nil {
		t.Fatal("calendar update restarted automation")
	}
	if h.HA.FireCount.Load() != 0 {
		t.Fatal("published a synthetic event")
	}
}

func TestPIRTimerOffShabbatStopsVerification(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC), config, "on", "off")
	h.HA.HoldServiceState.Store(true)
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	waitPIRPhase(t, h.Runtime, "verifying_off")
	h.SetObservedState(appdgo.HebcalEntity, "on")
	h.Advance(6*time.Second, true)
	status := pirStatus(t, h.Runtime)
	if h.HA.ServiceCount.Load() != 1 || status.VerificationTimer != nil || status.Timer != nil || status.LastError != "" {
		t.Fatal("retry continued into Shabbat", status)
	}
}

func TestPIRTimerOffCalendarUpdateCannotClearFailure(t *testing.T) {
	config := pirtimeroff.Config{Entity: "switch.room", DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off")
	h.HA.HoldServiceState.Store(true)
	h.Advance(15*time.Minute+21*time.Second, true)
	waitPIRPhase(t, h.Runtime, "failed")
	h.SetObservedState(appdgo.HebcalEntity, "on")
	h.SetObservedState(appdgo.HebcalEntity, "off")
	h.Advance(31*time.Minute, true)
	if h.HA.ServiceCount.Load() != 4 || pirStatus(t, h.Runtime).Phase != "failed" {
		t.Fatal("calendar update cleared failure")
	}
}

func TestPIRTimerOffMetadataLiveSliderAndValidation(t *testing.T) {
	ctx := context.Background()
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), pirtimeroff.Config{Entity: "light.fixture", DurationMinutes: 15}, "off", "off")
	if err := h.Runtime.RegisterType(ctx, pirtimeroff.Type()); err != nil {
		t.Fatal(err)
	}
	input := appdgo.InstanceInput{ID: "saved-motion", Type: "pir-timer-off", Name: "Motion timer", Enabled: true, Config: json.RawMessage(`{"entity":"light.fixture"}`)}
	op, err := h.Runtime.SaveInstance(ctx, input, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, op); result.Status != "completed" {
		t.Fatal(result)
	}
	testsupport.WaitAppReady(t, h.Runtime, input.ID)
	read := func() pirtimeroff.Status {
		t.Helper()
		return testsupport.ReadAppStatus[pirtimeroff.Status](t, h.Runtime, input.ID)
	}
	h.SetObservedState("light.fixture", "on")
	testsupport.WaitFor(t, func() bool { return read().Timer != nil })
	deadline := read().Timer.Deadline
	input.Config = json.RawMessage(`{"entity":"light.fixture","duration_minutes":30}`)
	input.ExpectedRevision = 1
	input.SliderRanges = map[string]appdgo.SliderRange{"duration_minutes": {Min: 20, Max: 30}}
	op, err = h.Runtime.SaveInstance(ctx, input, false)
	if err != nil {
		t.Fatal(err)
	}
	testsupport.WaitOperation(t, h.Runtime, op)
	status := read()
	if status.Config.DurationMinutes != 30 || !status.Timer.Deadline.Equal(deadline) {
		t.Fatal("live duration update changed the running deadline or was not applied", status)
	}
	for _, app := range testsupport.Snapshot(t, h.Runtime).Apps {
		if app.ID == input.ID && (app.RestartRequired || app.AppliedRevision != 2) {
			t.Fatal("slider update unexpectedly required restart", app)
		}
	}
	raw, err := h.Runtime.AppInstances(ctx)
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
	h.Advance(time.Minute, true)
	op, err = h.Runtime.RestartInstance(ctx, input.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	testsupport.WaitOperation(t, h.Runtime, op)
	testsupport.WaitAppReady(t, h.Runtime, input.ID)
	status = read()
	if status.Timer == nil || !status.Timer.Deadline.Equal(deadline.Add(16*time.Minute)) || status.Activity {
		t.Fatal("restart did not use a fresh full saved interval", status)
	}
	for _, invalid := range []string{
		`{"entity":"climate.room","duration_minutes":15.5}`,
		`{"entity":["light.a","light.b"],"duration_minutes":15}`,
		`{"entity":"input_boolean.room","duration_minutes":15}`,
		`{"entity":"light.room","pir_entities":["switch.motion"],"duration_minutes":15}`,
		`{"entity":"light.room","duration_minutes":15,"auto_start":true}`,
		`{"entity":"light.room","duration_minutes":15,"shabbat_enabled":false}`,
	} {
		input.ID, input.Config = "invalid-motion", json.RawMessage(invalid)
		input.ExpectedRevision, input.SliderRanges = 0, nil
		if _, err := h.Runtime.SaveInstance(ctx, input, true); err == nil {
			t.Fatal("invalid config accepted", invalid)
		}
	}
}
