package boilerautomation_test

import (
	"appdgo"
	boilerautomation "appdgo/apps/bolier"
	"appdgo/internal/testsupport"
	"encoding/json"
	"io/fs"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

func TestHebcalBoostStartsOnSundayAndEndsOnMonday(t *testing.T) {
	start := time.Date(2026, 11, 22, 17, 0, 0, 0, time.UTC)
	h := newBoostHarness(t, start.Add(-2*time.Hour-3*time.Minute), start, "46", "60")
	h.SuspendKeepalive()
	h.Advance(3*time.Minute-time.Second, true)
	requireBoostStatus(t, h, false)
	requireBoilerServiceCount(t, h, 1)
	h.Advance(2*time.Second, true)
	requireBoostStatus(t, h, true)
	h.Advance(time.Minute, true)
	h.RequireService("homeassistant", "turn_on", "switch.boiler")
	h.WaitForState("switch.boiler", "on")

	h.SetObservedState("sensor.temperature", "75")
	h.Advance(time.Minute+time.Second, true)
	h.RequireService("homeassistant", "turn_off", "switch.boiler")
	h.WaitForState("switch.boiler", "off")
	requireBoostStatus(t, h, true)

	h.SetObservedState("sensor.temperature", "74")
	h.Advance(time.Minute+time.Second, true)
	h.RequireService("homeassistant", "turn_on", "switch.boiler")
	h.WaitForState("switch.boiler", "on")

	h.EmitObservedEvent("hebcal.event", map[string]any{"state": "pre"})
	h.RequireService("homeassistant", "turn_off", "switch.boiler")
	h.WaitForState("switch.boiler", "off")
	requireBoostStatus(t, h, false)
	h.SetObservedState("sensor.temperature", "40")
	h.SetObservedState("sensor.solar", "1000")
	h.Advance(2*time.Minute, true)
	requireBoilerServiceCount(t, h, 5)

	h.SetObservedState(appdgo.HebcalEntity, "on")
	h.Advance(24*time.Hour, true)
	h.RequireService("notify", "notify", "")
	requireBoilerServiceCount(t, h, 6)
	h.SetObservedState(appdgo.HebcalEntity, "off")
	h.EmitObservedEvent("hebcal.event", map[string]any{"state": "off"})
	h.Advance(time.Minute+time.Second, true)
	h.RequireService("homeassistant", "turn_on", "switch.boiler")
}

func TestHebcalBoostSkipsMissedStartAtStartup(t *testing.T) {
	start := time.Date(2026, 11, 23, 17, 0, 0, 0, time.UTC)
	h := newBoostHarness(t, start.Add(-time.Hour), start, "46", "60")
	h.Advance(time.Minute+time.Second, true)
	requireBoostStatus(t, h, false)
	requireBoilerServiceCount(t, h, 1)
}

func TestHebcalPreBeforeTimerKeepsBoilerOff(t *testing.T) {
	start := time.Date(2026, 11, 23, 17, 0, 0, 0, time.UTC)
	h := newBoostHarness(t, start.Add(-2*time.Hour-time.Minute), start, "40", "60")
	h.SetObservedState("sensor.solar", "1000")
	h.EmitObservedEvent("hebcal.event", map[string]any{"state": "pre"})
	h.RequireService("homeassistant", "turn_off", "switch.boiler")
	h.Advance(2*time.Minute, true)
	requireBoostStatus(t, h, false)
	requireBoilerServiceCount(t, h, 2)
}

func TestHebcalBoostTargetRespectsWatchdog(t *testing.T) {
	start := time.Date(2026, 11, 23, 17, 0, 0, 0, time.UTC)
	h := newBoostHarness(t, start.Add(-2*time.Hour-time.Minute), start, "46", "85")
	h.Advance(2*time.Minute+time.Second, true)
	requireBoostStatus(t, h, true)
	requireBoilerServiceCount(t, h, 1)
}

func TestBoilerDashboardAssets(t *testing.T) {
	dashboard := boilerautomation.Type().Dashboard
	for _, name := range []string{"index.html", "app.css", "app.js"} {
		if contents, err := fs.ReadFile(dashboard, name); err != nil || len(contents) == 0 {
			t.Fatalf("dashboard asset %s is missing or empty: %v", name, err)
		}
	}
}

func newBoostHarness(t *testing.T, now, start time.Time, temperature, high string) *testsupport.SystemHarness {
	t.Helper()
	spec, err := boilerautomation.Type().New("boiler", []byte(boilerConfig))
	if err != nil {
		t.Fatal(err)
	}
	ha := testsupport.NewHA(t, map[string]string{
		"switch.boiler": "off", "sensor.temperature": temperature, "input_boolean.auto": "on",
		"input_number.min": "45", "input_number.max": high, "sensor.solar": "4000",
		"sun.sun": "above_horizon", "variable.efficiency": "unset", appdgo.HebcalEntity: "off",
	})
	ha.SetAttributes("sun.sun", map[string]any{"next_setting": now.Add(6 * time.Hour).Format(time.RFC3339)})
	ha.SetAttributes(appdgo.HebcalEntity, map[string]any{"start": start.Format("2006-01-02T15:04:05")})
	h, _ := testsupport.StartSystemHarness(t, filepath.Join(t.TempDir(), "boiler.sqlite"), now, ha)
	if err := testsupport.RegisterApp(h.Runtime, t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	testsupport.Connect(t, h.Runtime, ha, "UTC")
	testsupport.WaitAppReady(t, h.Runtime, spec.ID)
	h.RequireService("homeassistant", "turn_off", "switch.boiler")
	h.WaitForState("switch.boiler", "off")
	return h
}

func requireBoostStatus(t *testing.T, h *testsupport.SystemHarness, want bool) {
	t.Helper()
	response, err := h.Runtime.RequestApp(t.Context(), "boiler", appdgo.AppRequest{Method: http.MethodGet, Path: "dashboard-status"})
	if err != nil || response.Status != http.StatusOK {
		t.Fatalf("dashboard status: %d %v", response.Status, err)
	}
	var status struct {
		BoostActive *bool `json:"boost_active"`
	}
	if err := json.Unmarshal(response.Body, &status); err != nil {
		t.Fatal(err)
	}
	if status.BoostActive == nil || *status.BoostActive != want {
		t.Fatalf("dashboard boost status = %s, want %t", response.Body, want)
	}
}

func requireBoilerServiceCount(t *testing.T, h *testsupport.SystemHarness, want int64) {
	t.Helper()
	if got := h.HA.ServiceCount.Load(); got != want {
		t.Fatalf("got %d boiler service calls, want %d", got, want)
	}
}
