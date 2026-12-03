package gatewayringtone_test

import (
	"appdgo"
	"appdgo/apps/eventaction"
	"appdgo/apps/gatewayringtone"
	"appdgo/internal/testsupport"
	"encoding/json"
	"os"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func instanceConfig(t *testing.T, id string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../examples/apps/xiaomi-gateway-instances.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Instances []struct {
			ID     string
			Config map[string]any
		}
	}
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, instance := range manifest.Instances {
		if instance.ID == id {
			config, err := json.Marshal(instance.Config)
			if err != nil {
				t.Fatal(err)
			}
			return string(config)
		}
	}
	t.Fatalf("example manifest is missing instance %q", id)
	return ""
}

func requireRingtone(t *testing.T, h *testsupport.SystemHarness, id int) {
	t.Helper()
	call := h.RequireService("xiaomi_aqara", "play_ringtone", "")
	if call.Data["gw_mac"] != "02:00:00:00:00:01" || call.Data["ringtone_id"] != float64(id) {
		t.Fatalf("unexpected ringtone request: %+v", call.Data)
	}
}

func TestShabbatAnnouncementRules(t *testing.T) {
	testsupport.RunHebcalScenarios(t, eventaction.Type(), instanceConfig(t, "shabbat-gateway-announcements"), nil,
		func(t *testing.T, h *testsupport.SystemHarness, _ string) {
			h.EmitObservedEvent("hebcal.event", map[string]any{"entity_id": "hebcal.other", "state": "pre"})
			for _, phase := range []struct {
				state string
				tone  int
			}{{"pre", 20}, {"on", 26}, {"off", 21}} {
				h.EmitObservedEvent("hebcal.event", map[string]any{"entity_id": appdgo.HebcalEntity, "state": phase.state})
				requireRingtone(t, h, phase.tone)
			}
			if n := h.HA.ServiceCount.Load(); n != 3 {
				t.Fatalf("Shabbat announcements sent %d HA calls, want 3", n)
			}
		})
}

func TestManualRingtoneRequiresFreshTriggerAndUsableSelection(t *testing.T) {
	const trigger = "input_boolean.gateway_sound_enable"
	const selector = "input_number.gateway_sound_id"
	testsupport.RunHebcalScenarios(t, gatewayringtone.Type(), instanceConfig(t, "manual-gateway-ringtone"),
		map[string]string{trigger: "on", selector: "20"},
		func(t *testing.T, h *testsupport.SystemHarness, _ string) {
			h.SetObservedState(trigger, "off")
			h.SetObservedState(selector, "unavailable")
			h.SetObservedState(trigger, "on")
			h.SetObservedState(selector, "23.8")
			h.SetObservedState(trigger, "on")
			if n := h.HA.ServiceCount.Load(); n != 0 {
				t.Fatalf("startup, invalid selection, or unchanged trigger sent %d calls", n)
			}
			h.SetObservedState(trigger, "off")
			h.SetObservedState(trigger, "on")
			requireRingtone(t, h, 23)
		})
}

func TestWakeupUsesLocalTimeAndSelectedWeekdays(t *testing.T) {
	location, err := time.LoadLocation("Asia/Jerusalem")
	if err != nil {
		t.Fatal(err)
	}
	raw := instanceConfig(t, "gateway-wakeup")
	for _, day := range []struct {
		date int
		ring bool
	}{{26, true}, {27, false}} {
		start := time.Date(2026, 11, day.date, 5, 59, 58, 0, location)
		t.Run(start.Weekday().String(), func(t *testing.T) {
			spec, err := gatewayringtone.Type().New("gateway-wakeup", json.RawMessage(raw))
			if err != nil {
				t.Fatal(err)
			}
			h := testsupport.NewSystemHarness(t, start, location.String(), nil, spec)
			h.Advance(time.Second, true)
			if n := h.HA.ServiceCount.Load(); n != 0 {
				t.Fatalf("ringtone played before 06:00: %d calls", n)
			}
			h.Advance(1200*time.Millisecond, true)
			if day.ring {
				requireRingtone(t, h, 20)
			} else if n := h.HA.ServiceCount.Load(); n != 0 {
				t.Fatalf("ringtone played on an excluded weekday: %d calls", n)
			}
		})
	}
}
