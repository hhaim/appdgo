package outdoorlampwithpir_test

import (
	"appdgo"
	"appdgo/apps/outdoorlampwithpir"
	"appdgo/internal/testsupport"
	"strings"
	"testing"
	"time"
)

const lampConfig = `{
	"output":"light.yard","sensors":["binary_sensor.pir"],"delay_minutes":1,"auto_turn_on":true,
	"schedule":{"disable_startup":true,"rules":[{"start":{"d":1,"t":"18:00"},"end":{"d":1,"t":"19:00"}}]}
}`

func TestConfigRejectsEmptyPIRList(t *testing.T) {
	bad := strings.Replace(lampConfig, `["binary_sensor.pir"]`, "[]", 1)
	if _, err := outdoorlampwithpir.Type().New("yard", []byte(bad)); err == nil {
		t.Fatal("accepted an empty PIR list")
	}
}

func TestNightMotionExtendsLampRunOutsideShabbat(t *testing.T) {
	const motionThreshold = 3 * time.Second
	// The timer wheel dispatches these callbacks one tick after the deadline.
	const dispatchTick = 100 * time.Millisecond

	testsupport.RunHebcalScenarios(t, outdoorlampwithpir.Type(), lampConfig, map[string]string{
		"light.yard": "on", "binary_sensor.pir": "off", "sun.sun": "below_horizon",
	}, func(t *testing.T, h *testsupport.SystemHarness, hebcal string) {
		h.RequireService("light", "turn_off", "light.yard")
		testsupport.WaitFor(t, func() bool { return h.HA.State("light.yard") == "off" })
		h.SetObservedState("binary_sensor.pir", "on")
		if hebcal == "on" {
			h.Advance(time.Minute+200*time.Millisecond, true)
			if n := h.HA.ServiceCount.Load(); n != 1 {
				t.Fatalf("motion on Shabbat sent %d extra commands", n-1)
			}
			h.SetObservedState(appdgo.HebcalEntity, "off")
			h.SetObservedState("binary_sensor.pir", "off")
			h.SetObservedState("binary_sensor.pir", "on")
		}
		h.Advance(motionThreshold-dispatchTick, true)
		if n := h.HA.ServiceCount.Load(); n != 1 {
			t.Fatalf("motion triggered the lamp before the three-second threshold: %d calls", n)
		}
		h.Advance(2*dispatchTick, true)
		h.RequireService("light", "turn_on", "light.yard")
		testsupport.WaitFor(t, func() bool { return h.HA.State("light.yard") == "on" })
		h.Advance(40*time.Second, true)
		h.SetObservedState("binary_sensor.pir", "off")
		h.SetObservedState("binary_sensor.pir", "on")
		h.Advance(motionThreshold+dispatchTick, true)
		h.RequireService("light", "turn_on", "light.yard")
		h.Advance(time.Minute-100*time.Millisecond, true)
		if state := h.HA.State("light.yard"); state != "on" {
			t.Fatalf("lamp state before restarted deadline: %q", state)
		}
		if n := h.HA.ServiceCount.Load(); n != 3 {
			t.Fatalf("lamp shut down before the restarted deadline: %d calls", n)
		}
		h.Advance(300*time.Millisecond, true)
		h.RequireService("light", "turn_off", "light.yard")
		testsupport.WaitFor(t, func() bool { return h.HA.State("light.yard") == "off" })
	})
}
