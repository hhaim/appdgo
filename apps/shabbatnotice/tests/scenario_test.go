package shabbatnotice_test

import (
	"appdgo"
	"appdgo/apps/shabbatnotice"
	"appdgo/internal/testsupport"
	"reflect"
	"testing"
	"time"
)

func TestSpecDependsOnRetainedHebcal(t *testing.T) {
	spec := shabbatnotice.New("notice")
	if want := []string{appdgo.HebcalEntity}; !reflect.DeepEqual(spec.ReadDependencies, want) {
		t.Fatalf("read dependencies = %v, want %v", spec.ReadDependencies, want)
	}
}

func TestOnlyShabbatEdgesSendNotices(t *testing.T) {
	testsupport.RunHebcalScenarios(t, shabbatnotice.Type(), `{}`, nil,
		func(t *testing.T, h *testsupport.SystemHarness, initial string) {
			h.SetObservedState(appdgo.HebcalEntity, initial)
			h.Advance(time.Second, true)
			if n := h.HA.ServiceCount.Load(); n != 0 {
				t.Fatalf("startup or duplicate state sent %d notices", n)
			}
			next := "on"
			if initial == "on" {
				next = "off"
			}
			for _, state := range []string{next, initial} {
				h.SetObservedState(appdgo.HebcalEntity, state)
				call := h.RequireService("notify", "notify", "")
				if want := "Shabbat is " + state; call.Data["message"] != want {
					t.Fatalf("message = %q, want %q", call.Data["message"], want)
				}
			}
			h.SetObservedState(appdgo.HebcalEntity, initial)
			h.Advance(time.Second, true)
			if n := h.HA.ServiceCount.Load(); n != 2 {
				t.Fatalf("expected two transition notices, got %d", n)
			}
		})
}
