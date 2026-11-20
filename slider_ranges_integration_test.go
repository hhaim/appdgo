package appdgo_test

import (
	"appdgo"
	"appdgo/apps/pirtimeroff"
	"appdgo/apps/tunableplayground"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestInstanceSliderRangesPersistAndDoNotChangeTypeOrRuntimeValues(t *testing.T) {
	ctx := context.Background()
	h := newHA(t, map[string]string{})
	path := filepath.Join(t.TempDir(), "ranges.sqlite")
	r, stop := startRuntime(t, path)
	if err := r.RegisterType(ctx, tunableplayground.Type()); err != nil {
		t.Fatal(err)
	}
	before, _ := r.AppTypes(ctx)
	in := appdgo.InstanceInput{ID: "ranges", Type: "tunable-playground", Name: "Ranges", Enabled: true, Config: json.RawMessage(`{"brightness":150,"temperature":50,"volume":200}`), SliderRanges: map[string]appdgo.SliderRange{"brightness": {Min: 10, Max: 90}}}
	in.SliderRanges["brightness"] = appdgo.SliderRange{Min: 0, Max: 200}
	op, err := r.SaveInstance(ctx, in, true)
	if err != nil {
		t.Fatal(err)
	}
	in.SliderRanges["brightness"] = appdgo.SliderRange{Min: 30, Max: 80}
	waitOp(t, r, op)
	read := func(runtime *appdgo.Runtime) appdgo.AppConfig {
		t.Helper()
		raw, err := runtime.AppInstances(ctx)
		var apps []appdgo.AppConfig
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &apps); err != nil || len(apps) != 1 {
			t.Fatal(string(raw), err)
		}
		return apps[0]
	}
	if got := read(r).SliderRanges["brightness"]; got != (appdgo.SliderRange{Min: 0, Max: 200}) {
		t.Fatal("caller mutation changed saved ranges", got)
	}
	configure(t, r, h)
	waitFor(t, func() bool { return snap(t, r).Apps[0].Ready })
	in.ExpectedRevision, in.SliderRanges = 1, map[string]appdgo.SliderRange{"brightness": {Min: 20, Max: 80}}
	op, err = r.SaveInstance(ctx, in, false)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, op)
	if status := tuningStatus(t, r, in.ID); status["brightness"] != float64(150) || status["temperature"] != float64(50) || status["volume"] != float64(200) || snap(t, r).Apps[0].RestartRequired || snap(t, r).Apps[0].AppliedRevision != 2 {
		t.Fatal("presentation preference changed the app value or required restart", status)
	}
	after, _ := r.AppTypes(ctx)
	if string(before) != string(after) {
		t.Fatal("instance ranges mutated the immutable type")
	}
	in.ExpectedRevision = 2
	in.SliderRanges["brightness"] = appdgo.SliderRange{Min: 90, Max: 70}
	if _, err := r.SaveInstance(ctx, in, false); err == nil || read(r).Revision != 2 {
		t.Fatal("inverted range was saved", err)
	}
	stop()
	restored, _ := startRuntime(t, path)
	if err := restored.RegisterType(ctx, tunableplayground.Type()); err != nil {
		t.Fatal(err)
	}
	if got := read(restored); got.Revision != 2 || got.SliderRanges["brightness"] != (appdgo.SliderRange{Min: 20, Max: 80}) {
		t.Fatal("slider preferences were lost after restart", got)
	}
	in.SliderRanges = nil
	op, err = restored.SaveInstance(ctx, in, false)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, restored, op)
	if len(read(restored).SliderRanges) != 0 {
		t.Fatal("clearing custom ranges did not restore app defaults")
	}
}

func TestPIRSliderDefaultRangeDoesNotCapSavedOrAppliedDuration(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	h := newPIRTimerHarness(t, start, pirtimeroff.Config{Entity: "light.range", DurationMinutes: 15}, "on", "off", nil)
	if err := h.r.RegisterType(ctx, pirtimeroff.Type()); err != nil {
		t.Fatal(err)
	}
	in := appdgo.InstanceInput{ID: "wide-duration", Type: "pir-timer-off", Name: "Wide duration", Enabled: true,
		Config:       json.RawMessage(`{"entity":"light.range","duration_minutes":60}`),
		SliderRanges: map[string]appdgo.SliderRange{"duration_minutes": {Min: 1, Max: 120}},
	}
	save := func(create bool) {
		t.Helper()
		op, err := h.r.SaveInstance(ctx, in, create)
		if err != nil {
			t.Fatal(err)
		}
		if result := waitOp(t, h.r, op); result.Status != "completed" {
			t.Fatal(result)
		}
	}
	read := func() pirtimeroff.Status {
		t.Helper()
		response, err := h.r.RequestApp(ctx, in.ID, appdgo.AppRequest{Method: "GET", Path: "status"})
		if err != nil {
			t.Fatal(err)
		}
		var status pirtimeroff.Status
		if err := json.Unmarshal(response.Body, &status); err != nil {
			t.Fatal(err)
		}
		return status
	}
	save(true)
	waitAppReady(t, h.r, in.ID)
	if status := read(); status.Config.DurationMinutes != 60 || status.Timer == nil || !status.Timer.Deadline.Equal(start.Add(time.Hour)) {
		t.Fatal("expanded duration did not reach the actual timer", status)
	}
	in.ExpectedRevision = 1
	in.Config = json.RawMessage(`{"entity":"light.range","duration_minutes":90}`)
	save(false)
	if status := read(); status.Config.DurationMinutes != 90 || !status.Timer.Deadline.Equal(start.Add(time.Hour)) {
		t.Fatal("expanded duration was not applied live or moved the existing deadline", status)
	}
	op, err := h.r.RestartInstance(ctx, in.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, h.r, op)
	waitAppReady(t, h.r, in.ID)
	if status := read(); status.Config.DurationMinutes != 90 || status.Timer == nil || !status.Timer.Deadline.Equal(start.Add(90*time.Minute)) {
		t.Fatal("expanded duration was capped during restart", status)
	}
}
