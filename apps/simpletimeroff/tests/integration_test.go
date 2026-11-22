package simpletimeroff_test

import (
	"appdgo/apps/simpletimeroff"
	"appdgo/internal/testsupport"
	"context"
	"path/filepath"
	"testing"
)

func TestSimpleTimerOffExample(t *testing.T) {
	h := testsupport.NewHA(t, map[string]string{"input_boolean.start": "off", "input_number.minutes": "0", "switch.desk": "on"})
	r, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "app.sqlite"))
	testsupport.Configure(t, r, h)
	if err := testsupport.RegisterApp(r, context.Background(), simpletimeroff.New("timer-off", simpletimeroff.Config{InputStart: "input_boolean.start", InputTime: "input_number.minutes", Switches: []string{"switch.desk"}})); err != nil {
		t.Fatal(err)
	}
	testsupport.WaitFor(t, func() bool {
		s := testsupport.Snapshot(t, r)
		return s.Status.Ready && len(s.Apps) == 1 && s.Apps[0].Ready
	})
	h.SetState("input_boolean.start", "on")
	testsupport.WaitFor(t, func() bool {
		return h.ServiceCount.Load() == 2 && h.State("input_boolean.start") == "off" && h.State("switch.desk") == "off"
	})
	if h.State("input_boolean.start") != "off" || h.State("switch.desk") != "off" {
		t.Fatal("example did not turn off the input and on switches")
	}
}
