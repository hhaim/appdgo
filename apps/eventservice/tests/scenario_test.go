package eventservice_test

import (
	"appdgo/apps/eventservice"
	"appdgo/internal/testsupport"
	"testing"
	"time"
)

func TestConfigRequiresServiceDomain(t *testing.T) {
	raw := []byte(`{"event_type":"fixture.event","entity_id":"light.room","service":"turn_on"}`)
	if _, err := eventservice.Type().New("event", raw); err == nil {
		t.Fatal("accepted an empty service domain")
	}
}

func TestEventAndDailyTimeCallService(t *testing.T) {
	testsupport.RunHebcalScenarios(t, eventservice.Type(),
		`{"event_type":"fixture.event","at":"12:01","entity_id":"light.room","domain":"light","service":"turn_on"}`,
		map[string]string{"light.room": "off"},
		func(t *testing.T, h *testsupport.SystemHarness, _ string) {
			h.EmitObservedEvent("fixture.event", nil)
			h.RequireService("light", "turn_on", "light.room")
			h.Advance(time.Minute-100*time.Millisecond, true)
			if n := h.HA.ServiceCount.Load(); n != 1 {
				t.Fatalf("calls before daily deadline: %d", n)
			}
			h.Advance(300*time.Millisecond, true)
			h.RequireService("light", "turn_on", "light.room")
			if got := h.HA.State("light.room"); got != "on" {
				t.Fatalf("light state after service calls: %q", got)
			}
		})
}
