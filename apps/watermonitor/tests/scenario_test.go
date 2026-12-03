package watermonitor_test

import (
	"appdgo"
	"appdgo/apps/watermonitor"
	"appdgo/internal/testsupport"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestConfigRejectsSharedBurstAndLeakOutput(t *testing.T) {
	raw := []byte(`{"sensor_water_total":"sensor.water","sensor_water_bursts":"variable.water","sensor_water_leak_detector":"variable.water"}`)
	if _, err := watermonitor.Type().New("water", raw); err == nil {
		t.Fatal("accepted identical burst and leak outputs")
	}
}

func TestQuietReadingCompletesBurstAndPulsesOutput(t *testing.T) {
	testsupport.RunHebcalScenarios(t, watermonitor.Type(), `{
		"sensor_water_total":"sensor.water","sensor_water_bursts":"variable.burst",
		"sensor_water_leak_detector":"variable.leak","presence_entity":"person.resident","flow_quiet_seconds":30,
		"xiaomi_gateway_mac":"02:00:00:00:00:0a"
	}`, map[string]string{"sensor.water": "100", "person.resident": "home", "sun.sun": "above_horizon"},
		func(t *testing.T, h *testsupport.SystemHarness, _ string) {
			h.SetObservedState("sensor.water", "102")
			h.Advance(29900*time.Millisecond, true)
			h.SetObservedState("sensor.water", "102")
			h.Advance(300*time.Millisecond, true)
			if n := h.HA.ServiceCount.Load(); n != 0 {
				t.Fatalf("burst completed without a fresh quiet reading: %d calls", n)
			}
			h.SetObservedState("sensor.water", "102")
			pulse := h.RequireService("variable", "set_variable", "")
			if pulse.Data["variable"] != "burst" || pulse.Data["value"] != float64(2) {
				t.Fatalf("unexpected burst pulse: %+v", pulse)
			}
			h.Advance(200*time.Millisecond, true)
			h.Advance(1200*time.Millisecond, true)
			clear := h.RequireService("variable", "set_variable", "")
			if clear.Data["variable"] != "burst" || clear.Data["value"] != float64(0) {
				t.Fatalf("unexpected pulse reset: %+v", clear)
			}
			if n := h.HA.ServiceCount.Load(); n != 2 {
				t.Fatalf("ordinary burst sent extra HA calls: %d total", n)
			}
		})
}

func TestHANoticesAndXiaomiRingTrackBurstIndependentlyOfPageFire(t *testing.T) {
	testsupport.RunHebcalScenarios(t, watermonitor.Type(), `{
		"sensor_water_total":"sensor.water","sensor_water_bursts":"variable.burst",
		"sensor_water_leak_detector":"variable.leak","presence_entity":"person.resident",
		"flow_quiet_seconds":90,"max_burst_l0":10,"watchdog_duration_min":1,
		"xiaomi_gateway_mac":"02-00-00-00-00-0A"
	}`, map[string]string{"sensor.water": "100", "person.resident": "home", "sun.sun": "above_horizon"},
		func(t *testing.T, h *testsupport.SystemHarness, _ string) {
			requireNotice := func(want string) {
				t.Helper()
				call := h.RequireService("notify", "notify", "")
				message, _ := call.Data["message"].(string)
				if !strings.Contains(message, want) {
					t.Fatalf("HA notice %q does not contain %q", message, want)
				}
			}
			h.SetObservedState("sensor.water", "112")
			requireNotice("reached 12 L") // PageFire is still disabled.
			open := waterDashboard(t, h)
			if len(open.OpenIssues) != 1 || open.OpenIssues[0].Rule != "normal_volume" ||
				open.CountsToday["volume"] != 1 || open.OpenIssues[0].Channels["pagefire"] != "not_queued" {
				t.Fatalf("dashboard did not record the locally detected volume alert: %+v", open)
			}
			requireProgress(t, open, "normal_volume", 12, 10, "alert_open")

			events := make(chan appdgo.PageFireEvent, 8)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var event appdgo.PageFireEvent
				if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				events <- event
				_ = json.NewEncoder(w).Encode(map[string]string{"event_id": event.EventID, "status": "applied"})
			}))
			defer server.Close()
			key := "test-pagefire-key"
			id, err := h.Runtime.SavePageFireSettings(t.Context(), appdgo.PageFireInput{URL: server.URL, Key: &key, Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			if result := testsupport.WaitOperation(t, h.Runtime, id); result.Status != "completed" {
				t.Fatal(result)
			}
			requireEvent := func(kind, key string) {
				t.Helper()
				select {
				case event := <-events:
					if event.Event != kind || event.IncidentKey != "water-monitor/"+key {
						t.Fatalf("want PageFire %s for %s, got %+v", kind, key, event)
					}
				case <-time.After(time.Second):
					t.Fatalf("missing PageFire %s for %s", kind, key)
				}
			}
			h.Advance(48*time.Second, true)
			near := waterDashboard(t, h)
			requireProgress(t, near, "duration", 48, 60, "")
			if len(near.OpenIssues) != 1 || near.CountsToday["duration"] != 0 {
				t.Fatalf("duration opened ahead of the threshold: %+v", near)
			}
			h.SetObservedState("sensor.water", "113")
			requireEvent("start", "water")
			h.Advance(12*time.Second+200*time.Millisecond, true)
			unconfirmed := waterDashboard(t, h)
			requireProgress(t, unconfirmed, "duration", 60, 60, "needs_confirmation")
			if len(unconfirmed.OpenIssues) != 1 || unconfirmed.CountsToday["duration"] != 0 {
				t.Fatalf("duration opened before a confirming increase: %+v", unconfirmed)
			}
			h.SetObservedState("sensor.water", "114")
			requireNotice("configured flow limit")
			requireEvent("start", "water-total")
			both := waterDashboard(t, h)
			requireProgress(t, both, "duration", 60, 60, "alert_open")
			if len(both.OpenIssues) != 2 || both.CountsToday["volume"] != 1 || both.CountsToday["duration"] != 1 || len(both.Notifications) != 2 {
				t.Fatalf("PageFire retry changed the logical incident counts: %+v", both)
			}

			h.SetObservedState("sensor.water", "unavailable")
			h.Advance(10*time.Second, true)
			unavailable := waterDashboard(t, h)
			requireProgress(t, unavailable, "duration", 60, 60, "alert_open")
			if unavailable.MeterState != "unavailable" || len(unavailable.OpenIssues) != 2 || unavailable.LastReadingAt == nil {
				t.Fatalf("dashboard cleared an alert or lost the last reading during the outage: %+v", unavailable)
			}
			h.SetObservedState("sensor.water", "114")

			h.Advance(90*time.Second+200*time.Millisecond, true)
			if n := h.HA.ServiceCount.Load(); n != 2 {
				t.Fatalf("expected only the two HA start notices before confirming quiet, got %d calls", n)
			}
			h.SetObservedState("sensor.water", "114")
			requireNotice("Water flow ended")
			requireEvent("stop", "water")
			requireEvent("stop", "water-total")
			h.RequireService("variable", "set_variable", "") // Only one HA all-clear.
			ring := h.RequireService("xiaomi_aqara", "play_ringtone", "")
			if ring.Data["gw_mac"] != "02:00:00:00:00:0a" || ring.Data["ringtone_id"] != float64(23) {
				t.Fatalf("unexpected all-clear ringtone payload: %+v", ring.Data)
			}
			testsupport.WaitFor(t, func() bool {
				h.Advance(100*time.Millisecond, true)
				clear := waterDashboard(t, h)
				if len(clear.OpenIssues) != 0 || clear.CountsToday["volume"] != 1 || clear.CountsToday["duration"] != 1 || len(clear.Notifications) != 3 {
					t.Fatalf("confirmed quiet did not resolve both issues exactly once: %+v", clear)
				}
				channels := clear.Notifications[0].Channels
				return channels["home_assistant"] == "acknowledged" && channels["xiaomi_gateway"] == "acknowledged" &&
					channels["pagefire_water"] == "applied" && channels["pagefire_water-total"] == "applied"
			})
			h.SetObservedState("sensor.water", "114")

			h.SetObservedState("sensor.water", "126")
			requireNotice("reached 12 L")
			requireEvent("start", "water")
			if next := waterDashboard(t, h); len(next.OpenIssues) != 1 || next.CountsToday["volume"] != 2 {
				t.Fatalf("next burst did not start a separate issue: %+v", next)
			}
		})
}
