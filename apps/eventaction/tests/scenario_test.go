package eventaction_test

import (
	"appdgo/apps/eventaction"
	"appdgo/internal/testsupport"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestDoorbellAcknowledgementDoesNotCountAsFailure(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/examples/doorbell-button-instance.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Instances []struct{ Config json.RawMessage }
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	testsupport.RunHebcalScenarios(t, eventaction.Type(), string(manifest.Instances[0].Config), nil,
		func(t *testing.T, h *testsupport.SystemHarness, _ string) {
			h.EmitObservedEvent("xiaomi_aqara.click", map[string]any{"entity_id": "binary_sensor.example_doorbell_button"})
			h.RequireService("notify", "notify", "")
			ring := h.RequireService("xiaomi_aqara", "play_ringtone", "")
			if ring.Data["ringtone_id"] != float64(10) {
				t.Fatalf("unexpected doorbell ringtone: %+v", ring.Data)
			}
			testsupport.WaitFor(t, func() bool {
				acknowledged := 0
				for _, op := range testsupport.Snapshot(t, h.Runtime).Operations {
					if op.Kind == "call_service" && op.Status == "acknowledged" {
						acknowledged++
					}
				}
				return acknowledged >= 2
			})
			raw, err := h.Runtime.Counters(t.Context(), "event-action", false, true)
			if err != nil {
				t.Fatal(err)
			}
			var counters map[string]struct{ Values map[string]map[string]uint64 }
			if err := json.Unmarshal(raw, &counters); err != nil {
				t.Fatal(err)
			}
			if n, ok := counters["event-action"].Values["dynamic"]["actions_failed_total"]; !ok || n != 0 {
				t.Fatalf("want zero doorbell action failures, got %d (counter present: %t)", n, ok)
			}
		})
}

func TestConfigRejectsRepeatedRuleValues(t *testing.T) {
	rule := eventaction.Rule{Value: "single", Actions: []eventaction.Action{{Domain: "light", Service: "turn_on"}}}
	_, err := eventaction.New("button", eventaction.Config{
		EventType: "fixture.button", EntityID: "sensor.button", MatchField: "click",
		Rules: []eventaction.Rule{rule, rule},
	})
	if err == nil {
		t.Fatal("accepted duplicate rule values")
	}
}

func TestNotificationActionsRetainExtraDataAndTarget(t *testing.T) {
	testsupport.RunHebcalScenarios(t, eventaction.Type(), `{
		"event_type":"fixture.button","entity_id":"sensor.button",
		"rules":[{"value":"*","actions":[
			{"domain":"notify","service":"notify","data":{"message":"Door open","title":"Entry"}},
			{"domain":"notify","service":"notify","target_entity":"notify.recipient","data":{"message":"Door open"}}
		]}]
	}`, nil, func(t *testing.T, h *testsupport.SystemHarness, _ string) {
		h.EmitObservedEvent("fixture.button", map[string]any{"entity_id": "sensor.button"})
		if call := h.RequireService("notify", "notify", ""); call.Data["title"] != "Entry" || call.Data["message"] != "Door open" {
			t.Fatalf("unexpected notification data: %+v", call.Data)
		}
		if call := h.RequireService("notify", "notify", "notify.recipient"); call.Data["message"] != "Door open" {
			t.Fatalf("unexpected targeted notification data: %+v", call.Data)
		}
	})
}

func TestMatchingEventRunsDelayedSequence(t *testing.T) {
	testsupport.RunHebcalScenarios(t, eventaction.Type(), `{
		"event_type":"fixture.button","entity_id":"sensor.button","match_field":"click",
		"rules":[{"value":"single","actions":[
			{"domain":"light","service":"turn_on","target_entity":"light.room","delay_seconds":5},
			{"domain":"light","service":"turn_off","target_entity":"light.room","delay_seconds":5}
		]}]
	}`, map[string]string{"light.room": "off"}, func(t *testing.T, h *testsupport.SystemHarness, _ string) {
		h.EmitObservedEvent("fixture.button", map[string]any{"entity_id": "sensor.other", "click": "single"})
		h.EmitObservedEvent("fixture.button", map[string]any{"entity_id": "sensor.button", "click": "double"})
		h.Advance(11*time.Second, true)
		if n := h.HA.ServiceCount.Load(); n != 0 {
			t.Fatalf("unmatched events sent %d service calls", n)
		}
		h.EmitObservedEvent("fixture.button", map[string]any{"entity_id": "sensor.button", "click": "single"})
		h.Advance(4900*time.Millisecond, true)
		if n := h.HA.ServiceCount.Load(); n != 0 {
			t.Fatalf("delayed sequence started early: %d calls", n)
		}
		h.Advance(300*time.Millisecond, true)
		h.RequireService("light", "turn_on", "light.room")
		h.Advance(5*time.Second, true)
		h.RequireService("light", "turn_off", "light.room")
		if got := h.HA.State("light.room"); got != "off" {
			t.Fatalf("light state after sequence: %q", got)
		}
	})
}
