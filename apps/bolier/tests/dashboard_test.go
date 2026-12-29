package boilerautomation_test

import (
	"appdgo"
	boilerautomation "appdgo/apps/bolier"
	"appdgo/internal/storage"
	"appdgo/internal/testsupport"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

type dashboardSample struct {
	At              int64
	Tank, Low, High *float64
	Power           appdgo.Power
	Boost           *bool
	Solar           bool
}

func TestDashboardRecordsTemperatureLimitsAndHeatingInputs(t *testing.T) {
	start := time.Date(2026, 11, 22, 17, 0, 0, 0, time.UTC)
	h := newBoostHarness(t, start.Add(-2*time.Hour-time.Minute), start, "46", "60")
	initial := dashboardSamples(t, h)
	first := initial[0]
	if first.Power != appdgo.PowerOff || !first.Solar || !isTemperature(first.Tank, 46) ||
		!isTemperature(first.Low, 45) || !isTemperature(first.High, 60) || first.Boost == nil || *first.Boost {
		t.Fatalf("initial dashboard reading: %+v", first)
	}

	h.Advance(time.Minute+time.Second, true)
	h.RequireService("homeassistant", "turn_on", "switch.boiler")
	h.WaitForState("switch.boiler", "on")
	h.SetObservedState("sensor.temperature", "49.2")
	h.SetObservedState("input_number.max", "61")
	h.Advance(time.Minute, true)
	samples := dashboardSamples(t, h)
	last := samples[len(samples)-1]
	if last.Power != appdgo.PowerOn || last.Solar || last.Boost == nil || !*last.Boost ||
		!isTemperature(last.Tank, 49.2) || !isTemperature(last.High, 61) {
		t.Fatalf("heating dashboard reading: %+v", last)
	}

	h.EmitObservedEvent("hebcal.event", map[string]any{"state": "pre"})
	h.RequireService("homeassistant", "turn_off", "switch.boiler")
	h.WaitForState("switch.boiler", "off")
	h.SetObservedState("sensor.temperature", "unavailable")
	h.SetObservedState("sensor.solar", "unavailable")
	h.Advance(time.Minute, true)
	samples = dashboardSamples(t, h)
	last = samples[len(samples)-1]
	if last.Power != appdgo.PowerOff || last.Boost == nil || *last.Boost || last.Tank != nil || last.Solar {
		t.Fatalf("dashboard reading after pre and sensor loss: %+v", last)
	}
}

func TestBoilerDashboardRestoresHistoryAndLeavesGap(t *testing.T) {
	start := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "boiler.sqlite")
	ha := testsupport.NewHA(t, map[string]string{
		"switch.boiler": "off", "sensor.temperature": "50", "input_boolean.auto": "off",
		"input_number.min": "45", "input_number.max": "60", "sensor.solar": "0",
		"sun.sun": "above_horizon", "variable.efficiency": "unset", appdgo.HebcalEntity: "off",
	})
	ha.SetAttributes("sun.sun", map[string]any{"next_setting": start.Add(6 * time.Hour).Format(time.RFC3339)})
	h, stop := testsupport.StartSystemHarness(t, path, start, ha)
	if err := h.Runtime.RegisterType(t.Context(), boilerautomation.Type()); err != nil {
		t.Fatal(err)
	}
	op, err := h.Runtime.SaveInstance(t.Context(), appdgo.InstanceInput{
		ID: "boiler", Name: "Boiler", Type: "boiler-automation", Enabled: true, Config: json.RawMessage(boilerConfig),
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, op); result.Status != "completed" {
		t.Fatal(result)
	}
	testsupport.Connect(t, h.Runtime, ha, "UTC")
	testsupport.WaitAppReady(t, h.Runtime, "boiler")
	h.SuspendKeepalive()
	h.Advance(time.Hour+time.Minute, true)
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	testsupport.WaitFor(t, func() bool {
		history, err := db.LoadAppHistory()
		return err == nil && !history["boiler"].CapturedAt.IsZero()
	})
	stop()

	ha.SetState("sensor.temperature", "52")
	restarted, _ := testsupport.StartSystemHarness(t, path, start.Add(90*time.Minute), ha)
	if err := restarted.Runtime.RegisterType(t.Context(), boilerautomation.Type()); err != nil {
		t.Fatal(err)
	}
	testsupport.WaitAppReady(t, restarted.Runtime, "boiler")
	samples := dashboardSamples(t, restarted)
	if len(samples) < 3 || !isTemperature(samples[0].Tank, 50) || !isTemperature(samples[len(samples)-1].Tank, 52) {
		t.Fatalf("dashboard did not restore old and new readings: %d samples", len(samples))
	}
	gap := samples[len(samples)-2]
	if gap.Tank != nil || gap.Power != appdgo.PowerUnknown || gap.Boost != nil || gap.At >= samples[len(samples)-1].At {
		t.Fatalf("missing dashboard gap after restart: %+v", gap)
	}
}

func isTemperature(value *float64, want float64) bool {
	return value != nil && *value == want
}

func dashboardSamples(t *testing.T, h *testsupport.SystemHarness) []dashboardSample {
	t.Helper()
	response, err := h.Runtime.RequestApp(t.Context(), "boiler", appdgo.AppRequest{Method: http.MethodGet, Path: "dashboard-status"})
	if err != nil || response.Status != http.StatusOK {
		t.Fatalf("dashboard response: %d %v", response.Status, err)
	}
	var status struct {
		Samples [][7]json.RawMessage `json:"samples"`
	}
	if err := json.Unmarshal(response.Body, &status); err != nil {
		t.Fatal(err)
	}
	samples := make([]dashboardSample, 0, len(status.Samples))
	for _, row := range status.Samples {
		var sample dashboardSample
		for i, target := range []any{&sample.At, &sample.Tank, &sample.Low, &sample.High, &sample.Power, &sample.Boost, &sample.Solar} {
			if err := json.Unmarshal(row[i], target); err != nil {
				t.Fatalf("decode dashboard sample field %d: %v", i, err)
			}
		}
		samples = append(samples, sample)
	}
	if len(samples) == 0 {
		t.Fatal("dashboard returned no samples")
	}
	return samples
}
