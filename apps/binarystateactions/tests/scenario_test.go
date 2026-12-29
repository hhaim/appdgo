package binarystateactions_test

import (
	"appdgo"
	"appdgo/apps/binarystateactions"
	"appdgo/internal/testsupport"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

const (
	trigger  = "binary_sensor.trigger"
	shutters = "group.shutters"
	message  = "House was left with the shutters open."
)

var start = time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)

func TestTransitionModesAndCommandOrder(t *testing.T) {
	for _, mode := range []string{"off_to_on", "on_to_off", "any"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t, fmt.Sprintf(`{
				"trigger_entity":"binary_sensor.trigger","transition":%q,"pause_for_hebcal":false,
				"turn_off_entities":["input_boolean.ac_request","climate.ac","switch.fan","light.room"],
				"turn_on_entities":["group.shutters"]
			}`, mode), map[string]string{
				trigger: "on", shutters: "off", appdgo.HebcalEntity: "on",
				"input_boolean.ac_request": "on", "climate.ac": "cool", "switch.fan": "on", "light.room": "on",
			})
			h.SetObservedState(trigger, "on")
			h.SetObservedState(trigger, "unavailable")
			h.SetObservedState(trigger, "off")
			assertOperations(t, h, 0)

			wantCalls := 0
			h.SetObservedState(trigger, "on")
			if mode != "on_to_off" {
				requireCommands(t, h)
				wantCalls += 5
			}
			assertOperations(t, h, wantCalls)

			h.SetObservedState(trigger, "off")
			if mode != "off_to_on" {
				requireCommands(t, h)
				wantCalls += 5
			}
			assertOperations(t, h, wantCalls)
		})
	}
}

func requireCommands(t *testing.T, h *testsupport.SystemHarness) {
	t.Helper()
	h.RequireService("input_boolean", "turn_off", "input_boolean.ac_request")
	h.RequireService("climate", "turn_off", "climate.ac")
	h.RequireService("switch", "turn_off", "switch.fan")
	h.RequireService("light", "turn_off", "light.room")
	h.RequireService("homeassistant", "turn_on", shutters)
	testsupport.WaitFor(t, func() bool {
		return h.HA.State(shutters) == "on" && h.HA.State("input_boolean.ac_request") == "off" &&
			h.HA.State("climate.ac") == "off" && h.HA.State("switch.fan") == "off" && h.HA.State("light.room") == "off"
	})
}

func TestNotificationUsesPreCommandState(t *testing.T) {
	for _, initial := range []string{"off", "on", "unavailable", "missing"} {
		t.Run(initial, func(t *testing.T) {
			states := map[string]string{trigger: "off"}
			target := shutters
			if initial != "missing" {
				states[shutters] = initial
			} else {
				target = "group.other_shutters"
				states[target] = "off"
			}
			h := newHarness(t, fmt.Sprintf(`{
				"trigger_entity":"binary_sensor.trigger","transition":"off_to_on","pause_for_hebcal":false,
				"turn_on_entities":[%q],
				"notify_if":{"entity_id":"group.shutters","state":"off","message":%q}
			}`, target, message), states)
			h.SetObservedState(trigger, "on")
			h.RequireService("homeassistant", "turn_on", target)
			testsupport.WaitFor(t, func() bool { return h.HA.State(target) == "on" })
			if initial == "off" {
				if call := h.RequireService("notify", "notify", ""); call.Data["message"] != message {
					t.Fatalf("unexpected notification message: %v", call.Data)
				}
				assertOperations(t, h, 2)
			} else {
				assertOperations(t, h, 1)
			}
		})
	}
}

func TestHebcalPauseAcrossRestart(t *testing.T) {
	typ := binarystateactions.Type()
	path := filepath.Join(t.TempDir(), "restart.sqlite")
	ha := testsupport.NewHA(t, map[string]string{trigger: "on", appdgo.HebcalEntity: "off", "light.room": "on"})
	h, stop := testsupport.StartSystemHarness(t, path, start, ha)
	register := func(h *testsupport.SystemHarness) {
		t.Helper()
		if err := h.Runtime.RegisterType(t.Context(), typ); err != nil {
			t.Fatal(err)
		}
	}
	register(h)
	op, err := h.Runtime.SaveInstance(t.Context(), appdgo.InstanceInput{
		ID: "test", Type: typ.ID, Name: "Binary actions", Enabled: true,
		Config: json.RawMessage(`{
			"trigger_entity":"binary_sensor.trigger","transition":"any","turn_off_entities":["light.room"],
			"notify_if":{"entity_id":"binary_sensor.trigger","state":"on","message":"Trigger on"}
		}`),
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if saved := testsupport.WaitOperation(t, h.Runtime, op); saved.Status != "completed" {
		t.Fatal(saved)
	}
	testsupport.Connect(t, h.Runtime, ha, "UTC")
	testsupport.WaitAppReady(t, h.Runtime, "test")
	h.SetObservedState(appdgo.HebcalEntity, "on")
	h.SetObservedState(trigger, "off")
	assertOperations(t, h, 0)
	stop()

	h, _ = testsupport.StartSystemHarness(t, path, start.Add(time.Hour), ha)
	register(h)
	testsupport.WaitAppReady(t, h.Runtime, "test")
	h.SetObservedState(trigger, "on")
	h.SetObservedState(appdgo.HebcalEntity, "unavailable")
	h.SetObservedState(trigger, "off")
	h.SetObservedState(appdgo.HebcalEntity, "off")
	assertOperations(t, h, 0)
	if n := ha.ServiceCount.Load(); n != 0 {
		t.Fatalf("got %d service calls before the first allowed transition", n)
	}
	h.SetObservedState(trigger, "on")
	h.RequireService("light", "turn_off", "light.room")
	h.RequireService("notify", "notify", "")
	assertOperations(t, h, 2)
}

func TestRejectedCommandsDoNotStopRemainingRequests(t *testing.T) {
	h := newHarness(t, fmt.Sprintf(`{
		"trigger_entity":"binary_sensor.trigger","transition":"off_to_on","pause_for_hebcal":false,
		"turn_off_entities":["switch.fan"],"turn_on_entities":["group.shutters"],
		"notify_if":{"entity_id":"group.shutters","state":"off","message":%q}
	}`, message), map[string]string{trigger: "off", shutters: "off", "switch.fan": "on"})
	h.HA.RejectService.Store(true)
	h.SetObservedState(trigger, "on")
	h.RequireService("switch", "turn_off", "switch.fan")
	h.RequireService("homeassistant", "turn_on", shutters)
	h.RequireService("notify", "notify", "")
	testsupport.WaitFor(t, func() bool {
		finished := 0
		for _, op := range testsupport.Snapshot(t, h.Runtime).Operations {
			if op.Kind == "call_service" && op.FinishedAt != nil && op.Status != "acknowledged" {
				finished++
			}
		}
		return finished == 3
	})
}

func newHarness(t *testing.T, config string, states map[string]string) *testsupport.SystemHarness {
	t.Helper()
	spec, err := binarystateactions.Type().New("test", json.RawMessage(config))
	if err != nil {
		t.Fatal(err)
	}
	return testsupport.NewSystemHarness(t, start, "UTC", states, spec)
}

func assertOperations(t *testing.T, h *testsupport.SystemHarness, want int) {
	t.Helper()
	calls := 0
	for _, op := range testsupport.Snapshot(t, h.Runtime).Operations {
		if op.Kind == "call_service" {
			calls++
		}
	}
	if calls != want {
		t.Fatalf("got %d admitted service operations, want %d", calls, want)
	}
}
