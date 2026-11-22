package pirtimeroff_test

import (
	"appdgo"
	"appdgo/apps/pirtimeroff"
	"appdgo/internal/testsupport"
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestPIRSliderDefaultRangeDoesNotCapSavedOrAppliedDuration(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	h := newPIRTimerHarness(t, start, pirtimeroff.Config{Entity: "light.range", DurationMinutes: 15}, "on", "off")
	if err := h.Runtime.RegisterType(ctx, pirtimeroff.Type()); err != nil {
		t.Fatal(err)
	}
	in := appdgo.InstanceInput{ID: "wide-duration", Type: "pir-timer-off", Name: "Wide duration", Enabled: true,
		Config:       json.RawMessage(`{"entity":"light.range","duration_minutes":60}`),
		SliderRanges: map[string]appdgo.SliderRange{"duration_minutes": {Min: 1, Max: 120}},
	}
	save := func(create bool) {
		t.Helper()
		op, err := h.Runtime.SaveInstance(ctx, in, create)
		if err != nil {
			t.Fatal(err)
		}
		if result := testsupport.WaitOperation(t, h.Runtime, op); result.Status != "completed" {
			t.Fatal(result)
		}
	}
	read := func() pirtimeroff.Status {
		t.Helper()
		return testsupport.ReadAppStatus[pirtimeroff.Status](t, h.Runtime, in.ID)
	}
	save(true)
	testsupport.WaitAppReady(t, h.Runtime, in.ID)
	if status := read(); status.Config.DurationMinutes != 60 || status.Timer == nil || !status.Timer.Deadline.Equal(start.Add(time.Hour)) {
		t.Fatal("expanded duration did not reach the actual timer", status)
	}
	in.ExpectedRevision = 1
	in.Config = json.RawMessage(`{"entity":"light.range","duration_minutes":90}`)
	save(false)
	if status := read(); status.Config.DurationMinutes != 90 || !status.Timer.Deadline.Equal(start.Add(time.Hour)) {
		t.Fatal("expanded duration was not applied live or moved the existing deadline", status)
	}
	op, err := h.Runtime.RestartInstance(ctx, in.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	testsupport.WaitOperation(t, h.Runtime, op)
	testsupport.WaitAppReady(t, h.Runtime, in.ID)
	if status := read(); status.Config.DurationMinutes != 90 || status.Timer == nil || !status.Timer.Deadline.Equal(start.Add(90*time.Minute)) {
		t.Fatal("expanded duration was capped during restart", status)
	}
}
