package testsupport

import (
	"appdgo"
	"encoding/json"
	"maps"
	"path/filepath"
	"testing"
	"time"
)

// RunHebcalScenarios starts a fresh, configured app for each retained Hebcal
// state. The test watch list keeps Hebcal observable even for apps that do not
// subscribe to it themselves. Both cases start on Sunday at noon UTC.
func RunHebcalScenarios(t *testing.T, typ appdgo.AppType, config string, initial map[string]string, run func(*testing.T, *SystemHarness, string)) {
	t.Helper()
	start := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	for _, hebcal := range []string{"off", "on"} {
		t.Run("Hebcal_"+hebcal, func(t *testing.T) {
			states := make(map[string]string, len(initial)+1)
			maps.Copy(states, initial)
			states[appdgo.HebcalEntity] = hebcal
			ha := NewHA(t, states)
			if _, ok := states["sun.sun"]; ok {
				ha.SetAttributes("sun.sun", map[string]any{"next_setting": start.Add(6 * time.Hour).Format(time.RFC3339)})
			}
			h, _ := StartSystemHarness(t, filepath.Join(t.TempDir(), "scenario.sqlite"), start, ha)
			ctx := t.Context()
			if err := h.Runtime.RegisterType(ctx, typ); err != nil {
				t.Fatal(err)
			}
			watch, err := h.Runtime.SaveEntity(ctx, appdgo.Entity{ID: appdgo.HebcalEntity, Name: "Test Hebcal"})
			if err != nil {
				t.Fatal(err)
			}
			if op := WaitOperation(t, h.Runtime, watch); op.Status != "completed" {
				t.Fatal(op)
			}
			instance, err := h.Runtime.SaveInstance(ctx, appdgo.InstanceInput{
				ID: typ.ID, Type: typ.ID, Name: typ.Name, Enabled: true, Config: json.RawMessage(config),
			}, true)
			if err != nil {
				t.Fatal(err)
			}
			if op := WaitOperation(t, h.Runtime, instance); op.Status != "completed" {
				t.Fatal(op)
			}
			Connect(t, h.Runtime, ha, start.Location().String())
			WaitAppReady(t, h.Runtime, typ.ID)
			h.SuspendKeepalive()
			h.WaitForState(appdgo.HebcalEntity, hebcal)
			run(t, h, hebcal)
		})
	}
}

// EmitObservedEvent waits for a later Hebcal frame on the same WebSocket so
// the app has handled the event before the scenario advances its clock.
func (h *SystemHarness) EmitObservedEvent(event string, data map[string]any) {
	h.t.Helper()
	h.HA.EmitEvent(event, data)
	h.SetObservedState(appdgo.HebcalEntity, h.HA.State(appdgo.HebcalEntity))
}

// RequireService reads the next HA service call and checks its routing.
func (h *SystemHarness) RequireService(domain, service, entity string) appdgo.ServiceCall {
	h.t.Helper()
	select {
	case call := <-h.HA.ServiceCalls:
		target, _ := call.Target["entity_id"].(string)
		if call.Domain != domain || call.Service != service || target != entity {
			h.t.Fatalf("want HA service %s.%s targeting %q, got %+v", domain, service, entity, call)
		}
		return call
	case <-time.After(time.Second):
		h.t.Fatalf("HA service %s.%s targeting %q did not arrive", domain, service, entity)
		return appdgo.ServiceCall{}
	}
}
