package appdgo_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"appdgo"
	"appdgo/apps"
	"appdgo/apps/eventservice"
	"appdgo/apps/simpletimeroff"
	watermetadata "appdgo/examples/configuration/watermonitor"
	"appdgo/internal/web"
)

func addEntity(t *testing.T, r *appdgo.Runtime, id string) {
	t.Helper()
	op, err := r.SaveEntity(context.Background(), appdgo.Entity{ID: id, Name: "Desk lamp"})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitOp(t, r, op); result.Status != "completed" {
		t.Fatal(result)
	}
}

func TestSubscriptionsOnlyIncludeRegisteredEntities(t *testing.T) {
	h := newHA(t, map[string]string{"light.desk": "off", "sensor.shared": "20", "sensor.unregistered": "99"})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "app.sqlite"))
	configure(t, r, h)
	select {
	case ids := <-h.Subscriptions:
		t.Fatalf("empty registration list created a subscription: %v", ids)
	default:
	}
	for _, spec := range []appdgo.AppSpec{
		{ID: "first", ReadDependencies: []string{"light.desk", "sensor.shared"}, Initialize: func(*appdgo.AppContext) error { return nil }},
		{ID: "second", ReadDependencies: []string{"sensor.shared"}, Initialize: func(*appdgo.AppContext) error { return nil }},
	} {
		if err := registerFixtureApp(r, context.Background(), spec); err != nil {
			t.Fatal(err)
		}
		if spec.ID == "first" {
			select {
			case ids := <-h.Subscriptions:
				if strings.Join(ids, ",") != "light.desk,sensor.shared" {
					t.Fatalf("unexpected entity subscription: %v", ids)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("entity subscription was not sent")
			}
		}
		waitFor(t, func() bool { return snap(t, r).Status.Ready })
		select {
		case ids := <-h.Subscriptions:
			t.Fatalf("unchanged entity filter created a subscription: %v", ids)
		default:
		}
	}
	if err := r.StopApp(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	select {
	case ids := <-h.Subscriptions:
		if strings.Join(ids, ",") != "sensor.shared" {
			t.Fatalf("stopped app retained its subscription or removed a shared entity: %v", ids)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stopping an app did not refresh the subscription")
	}
	waitFor(t, func() bool { return snap(t, r).Status.Ready })
	if err := r.StopApp(context.Background(), "second"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return snap(t, r).Status.Ready })
	select {
	case ids := <-h.Subscriptions:
		t.Fatalf("stopping the last app created a subscription: %v", ids)
	default:
	}
}

func TestSettingsPersistAndStayRedacted(t *testing.T) {
	h := newHA(t, map[string]string{"light.desk": "off"})
	path := filepath.Join(t.TempDir(), "app.sqlite")
	r, stop := startRuntime(t, path)
	addEntity(t, r, "light.desk")
	configure(t, r, h)
	view := snap(t, r)
	data, _ := json.Marshal(view)
	if strings.Contains(string(data), testToken) || !view.Settings.TokenConfigured {
		t.Fatal("token leaked or was not marked configured")
	}
	id, err := r.SaveSettings(context.Background(), appdgo.SettingsInput{ExpectedRevision: 1, URL: h.URL(), Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if op := waitOp(t, r, id); op.Status != "completed" {
		t.Fatal(op)
	}
	if _, err := r.SaveSettings(context.Background(), appdgo.SettingsInput{ExpectedRevision: 1, URL: h.URL(), Timezone: "UTC"}); err == nil {
		t.Fatal("stale revision accepted")
	}
	stop()
	restored, _ := startRuntime(t, path)
	waitFor(t, func() bool { return snap(t, restored).Status.Ready })
	s := snap(t, restored)
	if s.Settings.Revision != 2 || s.Settings.Timezone != "UTC" || len(s.Entities) != 1 {
		t.Fatalf("settings/entities did not survive restart: %+v", s)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatal("database permissions are not 0600")
	}
}

func TestStateCallbacksCachedReadsAndRelativeCommand(t *testing.T) {
	h := newHA(t, map[string]string{"light.desk": "off"})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "app.sqlite"))
	configure(t, r, h)
	observed := make(chan string, 8)
	completed := make(chan string, 1)
	readErrors := make(chan error, 8)
	err := registerFixtureApp(r, context.Background(), appdgo.AppSpec{ID: "test", ReadDependencies: []string{"light.desk"}, Initialize: func(c *appdgo.AppContext) error {
		_, err := c.ListenState(appdgo.StateSpec{Entity: "light.desk"}, func(c *appdgo.AppContext, change appdgo.StateChange) {
			s, err := c.GetState("light.desk")
			if err != nil || s.Value != change.New.Value {
				readErrors <- fmt.Errorf("cache was not applied before callback")
			}
			if s.Attributes != nil {
				nested := s.Attributes["nested"].(map[string]any)
				nested["value"] = "changed copy"
				again, _ := c.GetState("light.desk")
				if again.Attributes["nested"].(map[string]any)["value"] != "original" {
					readErrors <- fmt.Errorf("nested cache map escaped")
				}
			}
			observed <- change.New.Value
			if change.New.Value == "on" {
				_, err := c.RunIn(200*time.Millisecond, func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
					_, err := c.TurnOff("light.desk", func(c *appdgo.AppContext, result appdgo.OperationResult) { completed <- result.Status })
					if err != nil {
						readErrors <- err
					}
				})
				if err != nil {
					readErrors <- err
				}
			}
		})
		return err
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { s := snap(t, r); return s.Status.Ready && len(s.Apps) == 1 && s.Apps[0].Ready })
	select {
	case <-observed:
		t.Fatal("bootstrap snapshot replayed as a state change")
	default:
	}
	id, err := r.Control(context.Background(), "light.desk", "turn_on")
	if err != nil {
		t.Fatal(err)
	}
	if op := waitOp(t, r, id); op.Status != "acknowledged" {
		t.Fatal(op)
	}
	for _, want := range []string{"on", "off"} {
		select {
		case got := <-observed:
			if got != want {
				t.Fatalf("change %q, want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("state callback timeout")
		}
	}
	select {
	case status := <-completed:
		if status != "acknowledged" {
			t.Fatal(status)
		}
	case <-time.After(time.Second):
		t.Fatal("completion callback timeout")
	}
	select {
	case err := <-readErrors:
		t.Fatal(err)
	default:
	}
}

func TestUnknownOutcomeIsNotReplayed(t *testing.T) {
	h := newHA(t, map[string]string{"light.desk": "off"})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "app.sqlite"))
	addEntity(t, r, "light.desk")
	configure(t, r, h)
	h.DropAction.Store(true)
	id, err := r.Control(context.Background(), "light.desk", "turn_on")
	if err != nil {
		t.Fatal(err)
	}
	if op := waitOp(t, r, id); op.Status != "unknown" {
		t.Fatalf("expected unknown outcome: %+v", op)
	}
	h.DropAction.Store(false)
	waitFor(t, func() bool { return snap(t, r).Status.Ready })
	if h.ServiceCount.Load() != 1 {
		t.Fatal("uncertain command was replayed")
	}
}

func TestDraftConnectionTestDoesNotSaveOrChangeActiveSession(t *testing.T) {
	h := newHA(t, map[string]string{})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "app.sqlite"))
	token := testToken
	if _, err := r.SaveSettings(context.Background(), appdgo.SettingsInput{URL: h.URL(), AccessToken: &token, Timezone: "Local"}); err == nil {
		t.Fatal("process-local timezone accepted as explicit configuration")
	}
	id, err := r.TestConnection(context.Background(), appdgo.SettingsInput{URL: h.URL(), AccessToken: &token, Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if op := waitOp(t, r, id); op.Status != "completed" {
		t.Fatal(op)
	}
	if s := snap(t, r); s.Settings.Revision != 0 || s.Status.Phase != "unconfigured" {
		t.Fatal("draft activated or persisted")
	}
	bad := "bad-token"
	id, err = r.SaveSettings(context.Background(), appdgo.SettingsInput{URL: h.URL(), AccessToken: &bad, Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, id)
	waitFor(t, func() bool { return snap(t, r).Status.Phase == "auth_error" })
}

func TestBrowserSmoke(t *testing.T) {
	node := os.Getenv("APPDGO_BROWSER_NODE")
	if node == "" {
		t.Skip("set APPDGO_BROWSER_NODE to run browser smoke checks")
	}
	h := newHA(t, map[string]string{"light.desk": "off", "input_boolean.start": "off", "input_number.minutes": "10", "switch.desk": "on"})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "app.sqlite"))
	if err := apps.RegisterTypes(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []appdgo.AppSpec{
		simpletimeroff.New("timer-off", simpletimeroff.Config{InputStart: "input_boolean.start", InputTime: "input_number.minutes", Switches: []string{"switch.desk"}}),
		eventservice.New("event-service", eventservice.Config{EventType: "appdgo_activate", EntityID: "switch.desk", Domain: "homeassistant", Service: "turn_on"}),
	} {
		if err := registerFixtureApp(r, context.Background(), spec); err != nil {
			t.Fatal(err)
		}
	}
	metadataType, err := watermetadata.Type(func(id string, cfg watermetadata.Config) (appdgo.AppSpec, error) {
		return appdgo.AppSpec{ID: id, Initialize: func(*appdgo.AppContext) error { return nil }}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.RegisterType(context.Background(), metadataType); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer((&web.Server{Runtime: r, AdminPassword: "browser-test-password"}).Handler())
	defer server.Close()
	pagefire := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event appdgo.PageFireEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			http.Error(w, "bad event", 400)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fake-pagefire-browser-key" {
			http.Error(w, "bad key", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]any{"event_id": event.EventID, "status": "applied", "deliveries": 1})
	}))
	defer pagefire.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "internal/web/testdata/browser-smoke.cjs", server.URL, h.URL(), os.Getenv("APPDGO_SCREENSHOT_DIR"), pagefire.URL)
	cmd.Env = append(os.Environ(), "APPDGO_TEST_TOKEN="+testToken)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser check failed: %v\n%s", err, out)
	}
}
