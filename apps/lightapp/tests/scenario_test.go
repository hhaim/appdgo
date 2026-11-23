package lightapp_test

import (
	"appdgo"
	"appdgo/ada"
	"appdgo/apps/lightapp"
	"appdgo/internal/testsupport"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

const pollInterval = 30 * time.Minute

type pollCounts struct {
	Checks   int `json:"lux_checks_total"`
	Skipped  int `json:"unusable_input_checks_total"`
	Requests int `json:"light_requests_total"`
}

func requirePollCounts(t *testing.T, h *testsupport.SystemHarness, want pollCounts) {
	t.Helper()
	raw, err := h.Runtime.Counters(t.Context(), instanceID, false, true)
	if err != nil {
		t.Fatal(err)
	}
	var counters map[string]struct {
		Values struct{ Dynamic pollCounts }
	}
	if err := json.Unmarshal(raw, &counters); err != nil {
		t.Fatal(err)
	}
	entry, ok := counters[instanceID]
	if !ok || entry.Values.Dynamic != want || h.HA.ServiceCount.Load() != int64(want.Requests) {
		t.Fatalf("want counts %+v, got %s with %d HA calls", want, raw, h.HA.ServiceCount.Load())
	}
}

func saveLightInstance(t *testing.T, h *testsupport.SystemHarness, input appdgo.InstanceInput, create bool) {
	t.Helper()
	op, err := h.Runtime.SaveInstance(t.Context(), input, create)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, op); result.Status != "completed" {
		t.Fatal(result)
	}
}

func newWeeklyLight(t *testing.T, raw json.RawMessage, lux, power string) *testsupport.SystemHarness {
	t.Helper()
	start := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	ha := testsupport.NewHA(t, map[string]string{luxSensor: lux, output: power})
	h, _ := testsupport.StartSystemHarness(t, filepath.Join(t.TempDir(), "light.sqlite"), start, ha)
	typ := lightapp.Type()
	if err := h.Runtime.RegisterType(t.Context(), typ); err != nil {
		t.Fatal(err)
	}
	saveLightInstance(t, h, appdgo.InstanceInput{
		ID: instanceID, Type: typ.ID, Name: typ.Name, Enabled: true, Config: raw,
	}, true)
	testsupport.Connect(t, h.Runtime, ha, "UTC")
	testsupport.WaitAppReady(t, h.Runtime, instanceID)
	h.SuspendKeepalive()
	return h
}

func TestScheduledPollUsesObservedOutputAndStrictThresholds(t *testing.T) {
	h := newWeeklyLight(t, lightConfig(t, weeklyWindow("19:00"), nil), "700", "off")
	requirePollCounts(t, h, pollCounts{})
	h.Advance(time.Minute, true)
	requirePollCounts(t, h, pollCounts{Checks: 1})

	h.SetObservedState(luxSensor, "820")
	h.Advance(pollInterval, true)
	requirePollCounts(t, h, pollCounts{Checks: 2})

	h.SetObservedState(luxSensor, "699.5")
	h.Advance(pollInterval, true)
	h.RequireService("homeassistant", "turn_on", output)
	h.WaitForState(output, "on")
	requirePollCounts(t, h, pollCounts{Checks: 3, Requests: 1})

	for i, lux := range []string{"820", "950"} {
		h.SetObservedState(luxSensor, lux)
		h.Advance(pollInterval, true)
		requirePollCounts(t, h, pollCounts{Checks: 4 + i, Requests: 1})
		h.WaitForState(output, "on")
	}

	h.HA.HoldServiceState.Store(true)
	h.SetObservedState(luxSensor, "950.5")
	h.Advance(pollInterval, true)
	h.RequireService("homeassistant", "turn_off", output)
	requirePollCounts(t, h, pollCounts{Checks: 6, Requests: 2})
	h.WaitForState(output, "on")

	h.HA.HoldServiceState.Store(false)
	h.Advance(pollInterval, true)
	h.RequireService("homeassistant", "turn_off", output)
	h.WaitForState(output, "off")
	requirePollCounts(t, h, pollCounts{Checks: 7, Requests: 3})
}

func TestUnavailableInputsSkipChecksAndRecover(t *testing.T) {
	h := newWeeklyLight(t, lightConfig(t, weeklyWindow("19:00"), nil), "unavailable", "on")
	h.Advance(time.Minute, true)
	requirePollCounts(t, h, pollCounts{Checks: 1, Skipped: 1})

	for i, inputs := range []struct{ lux, power string }{
		{"not numeric", "on"},
		{"NaN", "on"},
		{"+Inf", "on"},
		{"-1", "off"},
		{"500", "unknown"},
		{"500", "unavailable"},
	} {
		h.SetObservedState(luxSensor, inputs.lux)
		h.SetObservedState(output, inputs.power)
		h.Advance(pollInterval, true)
		requirePollCounts(t, h, pollCounts{Checks: i + 2, Skipped: i + 2})
	}

	h.SetObservedState(output, "off")
	h.Advance(pollInterval, true)
	h.RequireService("homeassistant", "turn_on", output)
	h.WaitForState(output, "on")
	requirePollCounts(t, h, pollCounts{Checks: 8, Skipped: 7, Requests: 1})
}

func TestWindowCloseTakesPrecedenceOverDuePoll(t *testing.T) {
	h := newWeeklyLight(t, lightConfig(t, weeklyWindow("12:31"), nil), "800", "on")
	h.Advance(time.Minute, true)
	requirePollCounts(t, h, pollCounts{Checks: 1})

	h.SetObservedState(luxSensor, "1000")
	h.Advance(2*pollInterval, true)
	requirePollCounts(t, h, pollCounts{Checks: 1})
	h.WaitForState(output, "on")
}

func TestLiveThresholdsApplyOnExistingPoll(t *testing.T) {
	schedule := weeklyWindow("19:00")
	h := newWeeklyLight(t, lightConfig(t, schedule, nil), "750", "off")
	h.Advance(time.Minute+10*time.Minute, true)
	requirePollCounts(t, h, pollCounts{Checks: 1})

	updated := lightConfig(t, schedule, map[string]any{"turn_on_below_lux": 780, "turn_off_above_lux": 1000})
	saveLightInstance(t, h, appdgo.InstanceInput{
		ID: instanceID, Type: instanceID, Name: lightapp.Type().Name, Enabled: true, Config: updated, ExpectedRevision: 1,
	}, false)
	apps := testsupport.Snapshot(t, h.Runtime).Apps
	if len(apps) != 1 || apps[0].RestartRequired || apps[0].AppliedRevision != 2 {
		t.Fatalf("threshold update was not applied live: %+v", apps)
	}
	h.Advance(20*time.Minute-100*time.Millisecond, true)
	requirePollCounts(t, h, pollCounts{Checks: 1})
	h.Advance(300*time.Millisecond, true)
	h.RequireService("homeassistant", "turn_on", output)
	h.WaitForState(output, "on")
	requirePollCounts(t, h, pollCounts{Checks: 2, Requests: 1})

	h.SetObservedState(luxSensor, "975")
	h.Advance(pollInterval, true)
	requirePollCounts(t, h, pollCounts{Checks: 3, Requests: 1})
	h.SetObservedState(luxSensor, "1000.5")
	h.Advance(pollInterval, true)
	h.RequireService("homeassistant", "turn_off", output)
	h.WaitForState(output, "off")
	requirePollCounts(t, h, pollCounts{Checks: 4, Requests: 2})
}

func TestHebcalEventOpensAndClosesDatedWindow(t *testing.T) {
	schedule := ada.ScheduleConfig{DisableStartup: true, Rules: []ada.Rule{{
		Start: ada.Point{Time: "07:00"}, End: ada.Point{Time: "15:07"},
	}}}
	testsupport.RunHebcalScenarios(t, lightapp.Type(), string(lightConfig(t, schedule, nil)),
		map[string]string{luxSensor: "500", output: "off"}, func(t *testing.T, h *testsupport.SystemHarness, _ string) {
			testsupport.WaitFor(t, func() bool { return h.HA.EventSubscriptionCount() == 1 })
			h.Advance(time.Minute, true)
			requirePollCounts(t, h, pollCounts{})

			h.EmitObservedEvent("hebcal.event", map[string]any{
				"state": "pre", "start": "2026-11-22T16:00:00Z", "end": "2026-11-22T18:00:00Z",
			})
			h.Advance(29*time.Second, true)
			requirePollCounts(t, h, pollCounts{})
			h.Advance(2*time.Second, true)
			h.RequireService("homeassistant", "turn_on", output)
			h.WaitForState(output, "on")
			requirePollCounts(t, h, pollCounts{Checks: 1, Requests: 1})

			h.EmitObservedEvent("hebcal.event", map[string]any{"state": "off"})
			h.SetObservedState(luxSensor, "1000")
			h.Advance(pollInterval, true)
			requirePollCounts(t, h, pollCounts{Checks: 1, Requests: 1})
			h.WaitForState(output, "on")
		})
}
