package appdgo_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"appdgo"
)

func (h *fakeHA) emitEvent(eventType string, data map[string]any) {
	type destination struct {
		client *fakeClient
		id     int
	}
	var destinations []destination
	h.mu.Lock()
	for c := range h.clients {
		for id, subscribed := range c.events {
			if subscribed == eventType {
				destinations = append(destinations, destination{c, id})
			}
		}
	}
	h.mu.Unlock()
	for _, d := range destinations {
		d.client.send(map[string]any{"id": d.id, "type": "event", "event": map[string]any{"event_type": eventType, "data": data, "origin": "LOCAL", "time_fired": time.Now().UTC()}})
	}
}

func TestMultipleAppsOwnStateListenersAndServiceCompletions(t *testing.T) {
	h := newHA(t, map[string]string{"light.desk": "off"})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "multi.sqlite"))
	configure(t, r, h)
	type report struct {
		owner string
		count int
	}
	reports := make(chan report, 16)
	changes := make(chan string, 8)
	problems := make(chan error, 16)
	var firstListener appdgo.ListenerHandle
	var firstTimer appdgo.TimerHandle
	newApp := func(id, old, new string) appdgo.AppSpec {
		// Each constructor call owns its own private state, shared only by its callbacks.
		count := 0
		return appdgo.AppSpec{ID: id, ReadDependencies: []string{"light.desk"}, Initialize: func(c *appdgo.AppContext) error {
			if id == "second" {
				if _, err := c.CancelListener(firstListener); err == nil {
					problems <- fmt.Errorf("cross-app listener cancellation allowed")
				}
				if _, err := c.CancelTimer(firstTimer); err == nil {
					problems <- fmt.Errorf("cross-app timer cancellation allowed")
				}
			}
			_, err := c.ListenState(appdgo.StateSpec{Entity: "light.desk", Old: old, New: new}, func(c *appdgo.AppContext, change appdgo.StateChange) {
				cached, err := c.GetState(change.EntityID)
				if err != nil || cached.Value != change.New.Value {
					problems <- fmt.Errorf("state listener did not see updated cache")
				}
				changes <- id
			})
			if err != nil {
				return err
			}
			handle, err := c.ListenEvent(appdgo.EventSpec{Type: "automation_test", Data: map[string]any{"action": "go"}}, func(c *appdgo.AppContext, event appdgo.Event) {
				if event.Data["nested"].(map[string]any)["value"] != "original" {
					problems <- fmt.Errorf("event payload was shared across callbacks")
				}
				event.Data["nested"].(map[string]any)["value"] = id
				count++
				atAdmission := count
				data := map[string]any{"value": count, "owner": id}
				_, err := c.CallService(appdgo.ServiceCall{Domain: "input_number", Service: "set_value", Target: map[string]any{"entity_id": "input_number.unwatched"}, Data: data, ReturnResponse: true}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
					if result.Status != "acknowledged" || !json.Valid(result.Result) {
						problems <- fmt.Errorf("service did not deliver its result: %+v", result)
					}
					if _, err := c.GetState("light.desk"); err != nil {
						problems <- err
					}
					reports <- report{id, atAdmission}
				})
				data["value"] = -1 // The admitted command must retain its original copied input.
				if err != nil {
					problems <- err
				}
			})
			if err != nil {
				return err
			}
			if id == "first" {
				firstListener = handle
				firstTimer, err = c.RunIn(time.Hour, func(*appdgo.AppContext, appdgo.TimerEvent) { problems <- fmt.Errorf("hour timer fired unexpectedly") })
			}
			return err
		}}
	}
	readyApps := func(n int) bool {
		s := snap(t, r)
		if len(s.Apps) != n || !s.Status.Ready {
			return false
		}
		for _, a := range s.Apps {
			if !a.Ready {
				return false
			}
		}
		return true
	}
	if err := registerFixtureApp(r, context.Background(), newApp("first", "off", "on")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return readyApps(1) })
	auths := h.authCount.Load()
	if err := registerFixtureApp(r, context.Background(), newApp("second", "on", "off")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return readyApps(2) })
	if h.authCount.Load() != auths {
		t.Fatal("adding an app with shared inputs replaced the HA session")
	}
	h.mu.Lock()
	subscriptions := 0
	for c := range h.clients {
		subscriptions += len(c.events)
	}
	h.mu.Unlock()
	if subscriptions != 1 {
		t.Fatalf("shared event type used %d subscriptions", subscriptions)
	}
	h.setState("light.desk", "on")
	h.setState("light.desk", "off")
	for _, want := range []string{"first", "second"} {
		select {
		case got := <-changes:
			if got != want {
				t.Fatalf("transition callback %q, want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("state transition callback missing")
		}
	}
	emit := func(action string) {
		h.emitEvent("automation_test", map[string]any{"action": action, "nested": map[string]any{"value": "original"}})
	}
	checkReports := func(want map[string]int) {
		t.Helper()
		for range len(want) {
			select {
			case report := <-reports:
				if want[report.owner] != report.count {
					t.Fatalf("private state mismatch: %+v, want %v", report, want)
				}
				delete(want, report.owner)
			case <-time.After(3 * time.Second):
				t.Fatal("event/service completion missing")
			}
			select {
			case call := <-h.serviceCalls:
				if call.Data["value"].(float64) < 1 || call.Domain != "input_number" || call.Target["entity_id"] != "input_number.unwatched" || !call.ReturnResponse {
					t.Fatalf("service command was not copied/routed: %+v", call)
				}
			case <-time.After(time.Second):
				t.Fatal("generic service did not reach HA")
			}
		}
	}
	emit("ignore")
	emit("go")
	checkReports(map[string]int{"first": 1, "second": 1})
	h.closeClients()
	waitFor(t, func() bool { return h.authCount.Load() > auths && readyApps(2) })
	emit("go")
	checkReports(map[string]int{"first": 2, "second": 2})
	auths = h.authCount.Load()
	if err := r.StopApp(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return readyApps(1) })
	if h.authCount.Load() != auths {
		t.Fatal("stopping an app disrupted shared inputs")
	}
	emit("go")
	checkReports(map[string]int{"second": 3})
	if err := r.StopApp(context.Background(), "second"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return readyApps(0) })
	h.mu.Lock()
	defer h.mu.Unlock()
	for client := range h.clients {
		if len(client.events) != 0 {
			t.Fatal("stopped apps retained event subscriptions")
		}
	}
	select {
	case err := <-problems:
		t.Fatal(err)
	default:
	}
}

func TestRejectedEventSubscriptionIsVisible(t *testing.T) {
	h := newHA(t, map[string]string{})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "rejected.sqlite"))
	configure(t, r, h)
	if err := registerFixtureApp(r, context.Background(), appdgo.AppSpec{ID: "rejected", Initialize: func(c *appdgo.AppContext) error {
		_, err := c.ListenEvent(appdgo.EventSpec{Type: "rejected_event"}, func(*appdgo.AppContext, appdgo.Event) {})
		return err
	}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { s := snap(t, r); return len(s.Apps) == 1 && !s.Apps[0].Ready && s.Apps[0].Error != "" })
	if !snap(t, r).Status.Ready {
		t.Fatal("one rejected listener disconnected the whole runtime")
	}
}
