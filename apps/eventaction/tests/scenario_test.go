package eventaction_test

import (
	"appdgo/apps/eventaction"
	"appdgo/internal/testsupport"
	"testing"
	"time"
)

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
