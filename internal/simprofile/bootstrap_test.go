package simprofile_test

import (
	"appdgo"
	"appdgo/apps"
	"appdgo/internal/hasssim"
	"appdgo/internal/simprofile"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func until(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition timed out")
}

const testSimulatorToken = "test-hass-simulator-token"

func TestSimulatorRoundTripAndSavedProfile(t *testing.T) {
	sim, err := hasssim.New("", testSimulatorToken)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(sim.Handler())
	defer server.Close()
	defer sim.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, err := appdgo.New(filepath.Join(t.TempDir(), "sim.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	go r.Run(ctx)
	defer func() { cancel(); <-r.Done() }()
	if err := apps.RegisterTypes(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := simprofile.Bootstrap(ctx, r, server.URL, testSimulatorToken, "Asia/Jerusalem"); err != nil {
		t.Fatal(err)
	}
	var snap appdgo.Snapshot
	until(t, func() bool {
		snap, err = r.Snapshot(ctx)
		return err == nil && snap.Status.Ready && len(snap.Apps) == 2 && snap.Apps[0].Ready && snap.Apps[1].Ready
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
	post := func(path, body string) {
		t.Helper()
		req, _ := http.NewRequest("POST", server.URL+path, strings.NewReader(body))
		req.Header.Set("X-Hass-Sim", "1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatal("sim request failed", res.StatusCode)
		}
	}
	post("/sim/states/sensor.temperature", `{"state":"27.5"}`)
	until(t, func() bool { return state("sensor.temperature") == "27.5" })
	post("/sim/events/appdgo_activate", `{"source":"ui"}`)
	until(t, func() bool { return state("light.kitchen") == "on" })
	op, err := r.Control(ctx, "light.kitchen", "turn_off")
	if err != nil {
		t.Fatal(err)
	}
	until(t, func() bool {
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
	until(t, func() bool {
		s, _ := r.Snapshot(ctx)
		for _, a := range s.Apps {
			if a.ID == "sim-sdk" {
				return a.Ready
			}
		}
		return false
	})
	post("/sim/events/sim.sdk", `{}`)
	until(t, func() bool { return state("sensor.temperature") == "19" })
	until(t, func() bool {
		res, err := http.Get(server.URL + "/sim/snapshot")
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
	if snap.Settings.URL != server.URL || snap.Settings.Revision != 1 || snap.Settings.Timezone != "Asia/Jerusalem" {
		t.Fatal(snap.Settings)
	}
	// Dropping the connection must restore selected states and event listeners.
	sim.Close()
	until(t, func() bool {
		s, _ := r.Snapshot(ctx)
		return s.Status.Ready && s.Entities[0].State.Session > snap.Entities[0].State.Session
	})
	post("/sim/events/appdgo_activate", `{}`)
	until(t, func() bool { return state("light.kitchen") == "on" })
}
