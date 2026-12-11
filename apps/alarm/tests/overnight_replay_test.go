package alarm_test

import (
	"appdgo"
	"appdgo/internal/testsupport"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"
)

const rivi = "device_tracker.alarm_example_resident_3"

func startDanielReplay(t *testing.T, completePath bool) *scenario {
	t.Helper()
	h := newScenario(t, date(t, 23, 29, 59), func(config map[string]any) {
		zones := config["zones"].(map[string]any)
		zones["z6"] = map[string]any{"name": "Main door", "location": "in", "pirs": []any{"binary_sensor.alarm_example_z6_1"}}
		policy := config["policy"].(map[string]any)
		policy["people"] = []any{resident, rivi, remaining}
		policy["person_names"] = map[string]string{resident: "Hhaim", rivi: "Rivi", remaining: "Daniel"}
		policy["overnight_entry"] = map[string]any{"path": []string{"z1", "z2"}, "window_seconds": 300}
		config["notifications"] = map[string]bool{}
	})
	h.SetObservedState(rivi, "home")
	h.Advance(30*time.Minute+time.Second, true)
	requireAlarmPolicies(t, h, true, true, "idle")
	h.Advance(4*time.Minute, true)
	h.motion("z1")
	h.Advance(20*time.Second, true)
	if completePath {
		h.motion("z2")
		h.SetObservedState("binary_sensor.alarm_example_z2_1", "off")
	}
	h.SetObservedState("binary_sensor.alarm_example_z1_1", "off")
	h.Advance(20*time.Second, true)
	h.motion("z6")
	requireAlarmPolicies(t, h, true, true, "delay")
	return h
}

func requireAlarmPolicies(t *testing.T, h *scenario, day, night bool, phase string) {
	t.Helper()
	got := testsupport.ReadAppStatus[struct {
		Day   bool `json:"day_armed"`
		Night bool `json:"night_armed"`
		Phase string
		Alert string `json:"alert_policy"`
	}](t, h.Runtime, instance)
	if got.Day != day || got.Night != night || got.Phase != phase || (phase != "idle" && got.Alert != "Armed_night") {
		t.Fatalf("Day armed=%t Night armed=%t Phase=%s Alert=%s, want Day=%t Night=%t Phase=%s",
			got.Day, got.Night, got.Phase, got.Alert, day, night, phase)
	}
}

func requireDanielDashboard(t *testing.T, h *scenario) {
	t.Helper()
	response, err := h.Runtime.RequestApp(t.Context(), instance, appdgo.AppRequest{Method: http.MethodGet, Path: "dashboard-status"})
	var status struct {
		DayHistory      [][4]any `json:"day_history"`
		NightHistory    [][4]any `json:"night_history"`
		PresenceHistory [][4]any `json:"presence_history"`
		Presence        struct{ People []struct{ Initial string } }
		IssueHistory    []struct{ Policy, Mode, Person string } `json:"issue_history"`
	}
	if err != nil || response.Status != http.StatusOK || json.Unmarshal(response.Body, &status) != nil {
		t.Fatalf("dashboard response: %s (%v)", response.Body, err)
	}
	for name, history := range map[string][][4]any{"Armed_day": status.DayHistory, "Armed_night": status.NightHistory} {
		if len(history) != 3 || history[1][1] != name || history[2][1] != "Disarmed" {
			t.Fatalf("%s history did not capture arm and disarm: %#v", name, history)
		}
	}
	var initials []string
	for _, resident := range status.Presence.People {
		initials = append(initials, resident.Initial)
	}
	if !slices.Equal(initials, []string{"H", "R", "D"}) || len(status.PresenceHistory) < 2 ||
		status.PresenceHistory[len(status.PresenceHistory)-2][3] != "Hhaim, Rivi" ||
		status.PresenceHistory[len(status.PresenceHistory)-1][3] != "Hhaim, Rivi, Daniel" {
		t.Fatalf("unexpected current residents and presence track: %v, %#v", initials, status.PresenceHistory)
	}
	issues := status.IssueHistory
	if len(issues) < 2 || issues[0].Policy != "Armed_night" || issues[1].Policy != "Armed_day" ||
		issues[0].Mode != "Disarmed" || issues[1].Mode != "Disarmed" || issues[0].Person != "Daniel" {
		t.Fatalf("latest issue does not show both disarms first: %+v", issues)
	}
}

func TestOvernightArrivalReplay(t *testing.T) {
	t.Run("Daniel disarms both during Night silent delay and both rearm", func(t *testing.T) {
		h := startDanielReplay(t, true)
		h.Advance(20*time.Second, true)
		h.SetObservedState(remaining, "home")
		requireAlarmPolicies(t, h, false, false, "idle")
		requireDanielDashboard(t, h)
		h.Advance(20*time.Second, true)
		h.SetObservedState("binary_sensor.alarm_example_z6_1", "off")
		h.Advance(30*time.Minute-time.Second, true)
		requireAlarmPolicies(t, h, false, false, "idle")
		h.Advance(1200*time.Millisecond, true)
		requireAlarmPolicies(t, h, true, true, "idle")
		if h.HA.State(household) != "home" || h.HA.State(remaining) != "home" || h.HA.ServiceCount.Load() != 0 {
			t.Fatal("expected household to stay home throughout, Daniel to arrive, and no bell or siren calls")
		}
	})

	t.Run("late but valid arrival switches off the active bell", func(t *testing.T) {
		h := startDanielReplay(t, true)
		h.Advance(31*time.Second, true)
		h.WaitForState(bell, "on")
		requireAlarmPolicies(t, h, true, true, "bell")
		h.SetObservedState(remaining, "home")
		h.WaitForState(bell, "off")
		requireAlarmPolicies(t, h, false, false, "idle")
		h.Advance(time.Minute, true)
		if h.HA.State(siren) != "off" {
			t.Fatal("siren ran after the confirmed arrival")
		}
	})

	t.Run("Wi-Fi without a complete path keeps both armed", func(t *testing.T) {
		h := startDanielReplay(t, false)
		h.Advance(20*time.Second, true)
		h.SetObservedState(remaining, "home")
		requireAlarmPolicies(t, h, true, true, "delay")
		h.Advance(71*time.Second, true)
		h.WaitForState(siren, "on")
		requireAlarmPolicies(t, h, true, true, "incident")
	})

	t.Run("aggregate arrival leaves Night armed and dawn clears Night only when away", func(t *testing.T) {
		h := startDanielReplay(t, true)
		h.SetObservedState(household, "not_home")
		h.SetObservedState(household, "home")
		requireAlarmPolicies(t, h, true, true, "delay")
		h.SetObservedState(household, "not_home")
		h.Advance(6*time.Hour, true)
		requireAlarmPolicies(t, h, true, false, "idle")
	})

	for _, tc := range []struct {
		name  string
		after time.Duration
		armed bool
	}{
		{"arrival at five minutes", 4*time.Minute + 40*time.Second, false},
		{"arrival after five minutes", 4*time.Minute + 41*time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := startDanielReplay(t, true)
			h.Advance(tc.after, true)
			h.SetObservedState(remaining, "home")
			phase := "idle"
			if tc.armed {
				phase = "incident"
			}
			requireAlarmPolicies(t, h, tc.armed, tc.armed, phase)
		})
	}
}
