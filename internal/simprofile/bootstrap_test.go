package simprofile_test

import (
	"appdgo"
	"appdgo/apps"
	"appdgo/internal/hasssim"
	"appdgo/internal/simprofile"
	"appdgo/internal/testsupport"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

func TestSimulatorRoundTripAndSavedProfile(t *testing.T) {
	sim := testsupport.NewSimulator(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	r, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "sim.sqlite"))
	if err := apps.RegisterTypes(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := simprofile.Bootstrap(ctx, r, sim.URL, sim.Token, "Asia/Jerusalem"); err != nil {
		t.Fatal(err)
	}
	var snap appdgo.Snapshot
	testsupport.WaitFor(t, func() bool {
		var err error
		snap, err = r.Snapshot(ctx)
		if err != nil || !snap.Status.Ready || len(snap.Apps) != 8 {
			return false
		}
		for _, app := range snap.Apps {
			if !app.Ready {
				return false
			}
		}
		return true
	})
	if len(snap.Entities) != len(hasssim.SeedStates()) {
		t.Fatal("demo watch list missing")
	}
	state := func(id string) string {
		s, _ := r.Snapshot(ctx)
		for _, e := range s.Entities {
			if e.ID == id {
				return e.State.Value
			}
		}
		return ""
	}
	sim.SetState(ctx, "sensor.temperature", "27.5")
	testsupport.WaitFor(t, func() bool { return state("sensor.temperature") == "27.5" })
	sim.Post(ctx, "/sim/events/appdgo_activate", map[string]string{"source": "ui"})
	testsupport.WaitFor(t, func() bool { return state("light.kitchen") == "on" })
	op, err := r.Control(ctx, "light.kitchen", "turn_off")
	if err != nil {
		t.Fatal(err)
	}
	testsupport.WaitFor(t, func() bool {
		o, _ := r.Operation(ctx, op)
		return o.Status == "acknowledged" && state("light.kitchen") == "off"
	})
	// Exercise the SDK's REST state write and websocket event publication against
	// the same standalone simulator, not the older test-only fake.
	if err := r.RegisterAppFactory(ctx, func() (appdgo.AppSpec, error) {
		return appdgo.AppSpec{ID: "sim-sdk", Initialize: func(c *appdgo.AppContext) error {
			_, err := c.ListenEvent(appdgo.EventSpec{Type: "sim.sdk"}, func(c *appdgo.AppContext, _ appdgo.Event) {
				if _, err := c.SetState("sensor.temperature", appdgo.StateWrite{State: "19", Attributes: map[string]any{"unit_of_measurement": "°C"}}, nil); err != nil {
					t.Error(err)
				}
				if _, err := c.FireHAEvent("sim.echo", map[string]any{"source": "sdk"}, nil); err != nil {
					t.Error(err)
				}
			})
			return err
		}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	// Runtime app readiness includes its event stream acknowledgement.
	testsupport.WaitAppReady(t, r, "sim-sdk")
	sim.Post(ctx, "/sim/events/sim.sdk", map[string]any{})
	testsupport.WaitFor(t, func() bool { return state("sensor.temperature") == "19" })
	testsupport.WaitFor(t, func() bool {
		res, err := http.Get(sim.URL + "/sim/snapshot")
		if err != nil {
			return false
		}
		defer res.Body.Close()
		var value struct {
			Events []hasssim.Event `json:"events"`
		}
		json.NewDecoder(res.Body).Decode(&value)
		for _, e := range value.Events {
			if e.Type == "sim.echo" {
				return true
			}
		}
		return false
	})
	// A second bootstrap does not overwrite the saved URL/token/timezone or seed
	// duplicates, even when its defaults are different.
	if err := simprofile.Bootstrap(ctx, r, "http://unused.invalid", "different", "UTC"); err != nil {
		t.Fatal(err)
	}
	snap, _ = r.Snapshot(ctx)
	if snap.Settings.URL != sim.URL || snap.Settings.Revision != 1 || snap.Settings.Timezone != "Asia/Jerusalem" {
		t.Fatal(snap.Settings)
	}
	// Dropping the connection must restore selected states and event listeners.
	sim.DisconnectClients()
	testsupport.WaitFor(t, func() bool {
		s, _ := r.Snapshot(ctx)
		return s.Status.Ready && s.Entities[0].State.Session > snap.Entities[0].State.Session
	})
	sim.Post(ctx, "/sim/events/appdgo_activate", map[string]any{})
	testsupport.WaitFor(t, func() bool { return state("light.kitchen") == "on" })
}
