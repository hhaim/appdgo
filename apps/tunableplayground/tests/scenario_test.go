package tunableplayground_test

import (
	"appdgo"
	"appdgo/apps/tunableplayground"
	"appdgo/internal/testsupport"
	"testing"
	"time"
)

func TestConfigRejectsInvalidBrightnessType(t *testing.T) {
	if _, err := tunableplayground.Type().New("playground", []byte(`{"brightness":"high"}`)); err == nil {
		t.Fatal("accepted a nonnumeric brightness")
	}
}

func TestConfiguredControlsProduceNoHAWork(t *testing.T) {
	typ := tunableplayground.Type()
	testsupport.RunHebcalScenarios(t, typ, `{"brightness":42,"active":true}`, nil,
		func(t *testing.T, h *testsupport.SystemHarness, hebcal string) {
			next := "on"
			if hebcal == "on" {
				next = "off"
			}
			h.SetObservedState(appdgo.HebcalEntity, next)
			h.Advance(time.Hour, true)
			status := testsupport.ReadAppStatus[tunableplayground.Config](t, h.Runtime, typ.ID)
			if status.Brightness != 42 || !status.Active || h.HA.ServiceCount.Load() != 0 || h.HA.FireCount.Load() != 0 {
				t.Fatalf("expected inert configured controls, got %+v, service calls=%d events=%d", status, h.HA.ServiceCount.Load(), h.HA.FireCount.Load())
			}
		})
}
