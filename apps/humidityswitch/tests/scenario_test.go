package humidityswitch_test

import (
	"appdgo"
	"appdgo/apps/humidityswitch"
	"appdgo/internal/testsupport"
	"strings"
	"testing"
	"time"
)

const humidityConfig = `{
	"switch":"switch.fan","sensor":"sensor.humidity","base_sensor":"sensor.baseline","enable":"input_boolean.auto",
	"input_start":65,"input_stop":55,"baseline_start_ratio":1.2,"baseline_stop_ratio":1.1,
	"max_time_minutes":1,"cooldown_minutes":1,"quiet_start":"00:00","quiet_end":"06:00","notify_service":"notify/notify"
}`

func TestConfigRequiresDistinctStartAndStopThresholds(t *testing.T) {
	bad := strings.Replace(humidityConfig, `"input_start":65`, `"input_start":55`, 1)
	if _, err := humidityswitch.Type().New("fan", []byte(bad)); err == nil {
		t.Fatal("accepted equal start and stop thresholds")
	}
}

func TestHumidityRunStopsForShabbatAndAtRuntimeLimit(t *testing.T) {
	testsupport.RunHebcalScenarios(t, humidityswitch.Type(), humidityConfig, map[string]string{
		"switch.fan": "off", "sensor.humidity": "50", "sensor.baseline": "50", "input_boolean.auto": "on",
	}, func(t *testing.T, h *testsupport.SystemHarness, hebcal string) {
		h.Advance(200*time.Millisecond, true)
		h.SetObservedState("sensor.humidity", "80")
		if hebcal == "on" {
			h.Advance(time.Second, true)
			if n := h.HA.ServiceCount.Load(); n != 0 {
				t.Fatalf("high humidity started ventilation on Shabbat: %d calls", n)
			}
			h.SetObservedState(appdgo.HebcalEntity, "off")
		}
		h.RequireService("switch", "turn_on", "switch.fan")
		h.WaitForState("switch.fan", "on")
		h.SetObservedState(appdgo.HebcalEntity, "on")
		h.RequireService("switch", "turn_off", "switch.fan")
		h.WaitForState("switch.fan", "off")
		h.SetObservedState(appdgo.HebcalEntity, "off")
		h.RequireService("switch", "turn_on", "switch.fan")
		h.WaitForState("switch.fan", "on")
		h.Advance(time.Minute-100*time.Millisecond, true)
		if n := h.HA.ServiceCount.Load(); n != 3 {
			t.Fatalf("fan stopped before the fresh runtime limit: %d calls", n)
		}
		h.Advance(300*time.Millisecond, true)
		h.RequireService("switch", "turn_off", "switch.fan")
		notice := h.RequireService("notify", "notify", "")
		if notice.Data["message"] != "Humidity control stopped switch.fan after reaching its 1 minute maximum runtime." {
			t.Fatalf("unexpected max-runtime notification: %+v", notice.Data)
		}
		h.WaitForState("switch.fan", "off")
	})
}
