package simprofile_test

import (
	"appdgo"
	"appdgo/apps/pirtimeroff"
	"appdgo/internal/hasssim"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPIRTimerWithSimulatedHebcal(t *testing.T) {
	sim, err := hasssim.New("", testSimulatorToken)
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	server := httptest.NewServer(sim.Handler())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, err := appdgo.New(filepath.Join(t.TempDir(), "pir.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	go r.Run(ctx)
	defer func() { cancel(); <-r.Done() }()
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
	token := testSimulatorToken
	if _, err := r.SaveSettings(ctx, appdgo.SettingsInput{URL: server.URL, AccessToken: &token, Timezone: "Asia/Jerusalem"}); err != nil {
		t.Fatal(err)
	}
	status := func() pirtimeroff.Status {
		t.Helper()
		var state pirtimeroff.Status
		response, err := r.RequestApp(ctx, "pir", appdgo.AppRequest{Method: "GET", Path: "status"})
		if err == nil {
			err = json.Unmarshal(response.Body, &state)
		}
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	until(t, func() bool {
		snapshot, _ := r.Snapshot(ctx)
		return len(snapshot.Apps) == 1 && snapshot.Apps[0].Ready
	})
	set := func(entity, value string) {
		t.Helper()
		req, _ := http.NewRequest("POST", server.URL+"/sim/states/"+entity, strings.NewReader(`{"state":"`+value+`"}`))
		req.Header.Set("X-Hass-Sim", "1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatal("state write failed", res.StatusCode)
		}
	}
	if s := status(); !s.ShabbatKnown || s.Shabbat {
		t.Fatal("seeded Hebcal did not hydrate the SDK", s)
	}
	set("switch.boiler", "on")
	until(t, func() bool { return status().Phase == "countdown" })
	until(t, func() bool { return status().Phase == "idle" })
	if s := status(); s.States[0].Value != "off" || s.Attempts != 1 || s.Timer != nil || s.VerificationTimer != nil {
		t.Fatal("one-minute timer did not confirm OFF", s)
	}
	set("hebcal.hebcal", "on")
	until(t, func() bool { return status().Shabbat })
	set("switch.boiler", "on")
	until(t, func() bool { return status().Phase == "countdown" })
	until(t, func() bool { return status().Phase == "idle" })
	if s := status(); s.States[0].Value != "on" || s.Timer != nil || s.VerificationTimer != nil {
		t.Fatal("Shabbat did not suppress OFF and timer rearming", s)
	}
	set("hebcal.hebcal", "off")
	until(t, func() bool { return !status().Shabbat })
	if s := status(); s.Phase != "idle" || s.Timer != nil {
		t.Fatal("ending Shabbat restarted the timer without an output edge", s)
	}
}
