package pirtimeroff_test

import (
	"appdgo"
	"appdgo/apps/pirtimeroff"
	"appdgo/internal/testsupport"
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestPIRTimerWithSimulatedHebcal(t *testing.T) {
	sim := testsupport.NewSimulator(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	r, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "pir.sqlite"))
	if err := r.SetSimulationTimerFactor(ctx, 60); err != nil {
		t.Fatal(err)
	}
	spec, err := pirtimeroff.New("pir", pirtimeroff.Config{Entity: "switch.boiler", DurationMinutes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterApp(ctx, spec); err != nil {
		t.Fatal(err)
	}
	token := sim.Token
	if _, err := r.SaveSettings(ctx, appdgo.SettingsInput{URL: sim.URL, AccessToken: &token, Timezone: "Asia/Jerusalem"}); err != nil {
		t.Fatal(err)
	}
	status := func() pirtimeroff.Status {
		t.Helper()
		return testsupport.ReadAppStatus[pirtimeroff.Status](t, r, "pir")
	}
	testsupport.WaitAppReady(t, r, "pir")
	if s := status(); !s.ShabbatKnown || s.Shabbat {
		t.Fatal("seeded Hebcal did not hydrate the SDK", s)
	}
	sim.SetState(ctx, "switch.boiler", "on")
	testsupport.WaitFor(t, func() bool { return status().Phase == "countdown" })
	testsupport.WaitFor(t, func() bool { return status().Phase == "idle" })
	if s := status(); s.States[0].Value != "off" || s.Attempts != 1 || s.Timer != nil || s.VerificationTimer != nil {
		t.Fatal("one-minute timer did not confirm OFF", s)
	}
	sim.SetState(ctx, "hebcal.hebcal", "on")
	testsupport.WaitFor(t, func() bool { return status().Shabbat })
	sim.SetState(ctx, "switch.boiler", "on")
	testsupport.WaitFor(t, func() bool { return status().Phase == "paused" })
	if s := status(); s.States[0].Value != "on" || s.Timer != nil || s.VerificationTimer != nil {
		t.Fatal("Shabbat did not pause the shutoff", s)
	}
	sim.SetState(ctx, "hebcal.hebcal", "off")
	testsupport.WaitFor(t, func() bool { return status().Phase == "countdown" })
	testsupport.WaitFor(t, func() bool { return status().Phase == "idle" })
	if s := status(); s.States[0].Value != "off" || s.Timer != nil || s.VerificationTimer != nil {
		t.Fatal("resumed timer did not confirm OFF", s)
	}
}
