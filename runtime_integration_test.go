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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"appdgo"
	"appdgo/apps"
	"appdgo/apps/eventservice"
	"appdgo/apps/simpletimeroff"
	watermetadata "appdgo/examples/configuration/watermonitor"
	"appdgo/internal/web"
	"github.com/gorilla/websocket"
)

const testToken = "fake-ha-private-test-token"

type fakeClient struct {
	conn         *websocket.Conn
	write        sync.Mutex
	subscription int
	entities     map[string]bool
	events       map[int]string
}

func (c *fakeClient) send(v any) error {
	c.write.Lock()
	defer c.write.Unlock()
	return c.conn.WriteJSON(v)
}

type fakeHA struct {
	server             *httptest.Server
	mu                 sync.Mutex
	clients            map[*fakeClient]bool
	states             map[string]string
	attributes         map[string]map[string]any
	serviceCount       atomic.Int64
	fireCount          atomic.Int64
	dropAction         atomic.Bool
	rejectService      atomic.Bool
	silentService      atomic.Bool
	holdServiceState   atomic.Bool
	lastServiceID      atomic.Int64
	dropPong           atomic.Bool
	authCount          atomic.Int64
	subscriptions      chan []string
	eventSubscriptions chan string
	serviceCalls       chan appdgo.ServiceCall
	firedEvents        chan appdgo.Event
}

func newHA(t *testing.T, states map[string]string) *fakeHA {
	t.Helper()
	h := &fakeHA{clients: map[*fakeClient]bool{}, states: states, attributes: map[string]map[string]any{}, subscriptions: make(chan []string, 64), eventSubscriptions: make(chan string, 64), serviceCalls: make(chan appdgo.ServiceCall, 64), firedEvents: make(chan appdgo.Event, 64)}
	h.server = httptest.NewServer(http.HandlerFunc(h.serve))
	t.Cleanup(func() { h.closeClients(); h.server.Close() })
	return h
}
func (h *fakeHA) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/websocket" {
		http.NotFound(w, r)
		return
	}
	u := websocket.Upgrader{}
	conn, err := u.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	c := &fakeClient{conn: conn, entities: map[string]bool{}, events: map[int]string{}}
	c.send(map[string]any{"type": "auth_required", "ha_version": "test"})
	var auth struct {
		Type  string `json:"type"`
		Token string `json:"access_token"`
	}
	if conn.ReadJSON(&auth) != nil {
		return
	}
	h.authCount.Add(1)
	if auth.Type != "auth" || auth.Token != testToken {
		c.send(map[string]any{"type": "auth_invalid"})
		return
	}
	c.send(map[string]any{"type": "auth_ok", "ha_version": "test"})
	h.mu.Lock()
	h.clients[c] = true
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.clients, c); h.mu.Unlock() }()
	for {
		var msg struct {
			ID             int            `json:"id"`
			Type           string         `json:"type"`
			EntityIDs      []string       `json:"entity_ids"`
			Service        string         `json:"service"`
			Domain         string         `json:"domain"`
			Data           map[string]any `json:"service_data"`
			ReturnResponse bool           `json:"return_response"`
			EventType      string         `json:"event_type"`
			EventData      map[string]any `json:"event_data"`
			Subscription   int            `json:"subscription"`
			Target         struct {
				EntityID string `json:"entity_id"`
			} `json:"target"`
		}
		if conn.ReadJSON(&msg) != nil {
			return
		}
		switch msg.Type {
		case "fire_event":
			h.fireCount.Add(1)
			h.firedEvents <- appdgo.Event{Type: msg.EventType, Data: msg.EventData}
			if h.dropAction.Load() {
				conn.Close()
				return
			}
			if msg.EventType == "rejected_event" {
				c.send(map[string]any{"id": msg.ID, "type": "result", "success": false})
				continue
			}
			h.emitEvent(msg.EventType, msg.EventData)
			c.send(map[string]any{"id": msg.ID, "type": "result", "success": true, "result": map[string]any{"context": map[string]any{"id": "published"}}})
		case "ping":
			if h.dropPong.Load() {
				continue
			}
			c.send(map[string]any{"id": msg.ID, "type": "pong"})
		case "subscribe_events":
			if msg.EventType == "rejected_event" {
				c.send(map[string]any{"id": msg.ID, "type": "result", "success": false})
				continue
			}
			h.mu.Lock()
			c.events[msg.ID] = msg.EventType
			h.mu.Unlock()
			h.eventSubscriptions <- msg.EventType
			c.send(map[string]any{"id": msg.ID, "type": "result", "success": true})
		case "unsubscribe_events":
			h.mu.Lock()
			delete(c.events, msg.Subscription)
			h.mu.Unlock()
			c.send(map[string]any{"id": msg.ID, "type": "result", "success": true})
		case "subscribe_entities":
			h.subscriptions <- append([]string(nil), msg.EntityIDs...)
			c.write.Lock()
			h.mu.Lock()
			c.subscription = msg.ID
			states := map[string]any{}
			for _, id := range msg.EntityIDs {
				c.entities[id] = true
				if value, ok := h.states[id]; ok {
					attrs := h.attributes[id]
					if attrs == nil {
						attrs = map[string]any{"friendly_name": "Test entity", "nested": map[string]any{"value": "original"}}
					}
					states[id] = map[string]any{"s": value, "a": attrs}
				}
			}
			h.mu.Unlock()
			conn.WriteJSON(map[string]any{"id": msg.ID, "type": "result", "success": true, "result": nil})
			conn.WriteJSON(map[string]any{"id": msg.ID, "type": "event", "event": map[string]any{"a": states}})
			c.write.Unlock()
		case "call_service":
			h.serviceCount.Add(1)
			h.lastServiceID.Store(int64(msg.ID))
			call := appdgo.ServiceCall{Domain: msg.Domain, Service: msg.Service, Data: msg.Data, ReturnResponse: msg.ReturnResponse}
			if msg.Target.EntityID != "" {
				call.Target = map[string]any{"entity_id": msg.Target.EntityID}
			}
			h.serviceCalls <- call
			if h.rejectService.Load() {
				c.send(map[string]any{"id": msg.ID, "type": "result", "success": false})
				continue
			}
			if h.silentService.Load() {
				continue
			}
			if h.dropAction.Load() {
				conn.Close()
				return
			}
			if !h.holdServiceState.Load() && (msg.Service == "turn_on" || msg.Service == "turn_off") {
				value := "off"
				if msg.Service == "turn_on" {
					value = "on"
				}
				h.setState(msg.Target.EntityID, value)
			}
			// Observation deliberately precedes acknowledgement.
			result := map[string]any{"context": map[string]any{"id": "test"}}
			if msg.ReturnResponse {
				result["response"] = map[string]any{"value": "service response"}
			}
			c.send(map[string]any{"id": msg.ID, "type": "result", "success": true, "result": result})
		default:
			c.send(map[string]any{"id": msg.ID, "type": "result", "success": false})
		}
	}
}
func (h *fakeHA) setState(id, value string) {
	h.mu.Lock()
	h.states[id] = value
	type destination struct {
		c            *fakeClient
		subscription int
	}
	var clients []destination
	for c := range h.clients {
		if c.entities[id] {
			clients = append(clients, destination{c, c.subscription})
		}
	}
	h.mu.Unlock()
	for _, d := range clients {
		d.c.send(map[string]any{"id": d.subscription, "type": "event", "event": map[string]any{"c": map[string]any{id: map[string]any{"+": map[string]any{"s": value}}}}})
	}
}
func (h *fakeHA) closeClients() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.conn.Close()
	}
}
func startRuntime(t *testing.T, path string) (*appdgo.Runtime, func()) {
	t.Helper()
	r, err := appdgo.New(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case <-r.Done():
			case <-time.After(10 * time.Second):
				t.Error("runtime shutdown timed out")
			}
		})
	}
	t.Cleanup(stop)
	return r, stop
}
func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition did not become true")
}
func snap(t *testing.T, r *appdgo.Runtime) appdgo.Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	s, err := r.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func waitOp(t *testing.T, r *appdgo.Runtime, id string) appdgo.Operation {
	t.Helper()
	var op appdgo.Operation
	waitFor(t, func() bool {
		var err error
		op, err = r.Operation(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return op.FinishedAt != nil
	})
	return op
}
func configure(t *testing.T, r *appdgo.Runtime, h *fakeHA) {
	t.Helper()
	token := testToken
	id, err := r.SaveSettings(context.Background(), appdgo.SettingsInput{URL: h.server.URL, AccessToken: &token, Timezone: "Asia/Jerusalem"})
	if err != nil {
		t.Fatal(err)
	}
	if op := waitOp(t, r, id); op.Status != "completed" {
		t.Fatalf("save: %+v", op)
	}
	waitFor(t, func() bool { return snap(t, r).Status.Ready })
}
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
	case ids := <-h.subscriptions:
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
			case ids := <-h.subscriptions:
				if strings.Join(ids, ",") != "light.desk,sensor.shared" {
					t.Fatalf("unexpected entity subscription: %v", ids)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("entity subscription was not sent")
			}
		}
		waitFor(t, func() bool { return snap(t, r).Status.Ready })
		select {
		case ids := <-h.subscriptions:
			t.Fatalf("unchanged entity filter created a subscription: %v", ids)
		default:
		}
	}
	if err := r.StopApp(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	select {
	case ids := <-h.subscriptions:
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
	case ids := <-h.subscriptions:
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
	id, err := r.SaveSettings(context.Background(), appdgo.SettingsInput{ExpectedRevision: 1, URL: h.server.URL, Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if op := waitOp(t, r, id); op.Status != "completed" {
		t.Fatal(op)
	}
	if _, err := r.SaveSettings(context.Background(), appdgo.SettingsInput{ExpectedRevision: 1, URL: h.server.URL, Timezone: "UTC"}); err == nil {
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
	h.dropAction.Store(true)
	id, err := r.Control(context.Background(), "light.desk", "turn_on")
	if err != nil {
		t.Fatal(err)
	}
	if op := waitOp(t, r, id); op.Status != "unknown" {
		t.Fatalf("expected unknown outcome: %+v", op)
	}
	h.dropAction.Store(false)
	waitFor(t, func() bool { return snap(t, r).Status.Ready })
	if h.serviceCount.Load() != 1 {
		t.Fatal("uncertain command was replayed")
	}
}

func TestDraftConnectionTestDoesNotSaveOrChangeActiveSession(t *testing.T) {
	h := newHA(t, map[string]string{})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "app.sqlite"))
	token := testToken
	if _, err := r.SaveSettings(context.Background(), appdgo.SettingsInput{URL: h.server.URL, AccessToken: &token, Timezone: "Local"}); err == nil {
		t.Fatal("process-local timezone accepted as explicit configuration")
	}
	id, err := r.TestConnection(context.Background(), appdgo.SettingsInput{URL: h.server.URL, AccessToken: &token, Timezone: "UTC"})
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
	id, err = r.SaveSettings(context.Background(), appdgo.SettingsInput{URL: h.server.URL, AccessToken: &bad, Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, id)
	waitFor(t, func() bool { return snap(t, r).Status.Phase == "auth_error" })
}

func TestSimpleTimerOffExample(t *testing.T) {
	h := newHA(t, map[string]string{"input_boolean.start": "off", "input_number.minutes": "0", "switch.desk": "on"})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "app.sqlite"))
	configure(t, r, h)
	if err := registerFixtureApp(r, context.Background(), simpletimeroff.New("timer-off", simpletimeroff.Config{InputStart: "input_boolean.start", InputTime: "input_number.minutes", Switches: []string{"switch.desk"}})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { s := snap(t, r); return s.Status.Ready && len(s.Apps) == 1 && s.Apps[0].Ready })
	h.setState("input_boolean.start", "on")
	waitFor(t, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.serviceCount.Load() == 2 && h.states["input_boolean.start"] == "off" && h.states["switch.desk"] == "off"
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.states["input_boolean.start"] != "off" || h.states["switch.desk"] != "off" {
		t.Fatal("example did not turn off the input and on switches")
	}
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
	cmd := exec.CommandContext(ctx, node, "internal/web/testdata/browser-smoke.cjs", server.URL, h.server.URL, os.Getenv("APPDGO_SCREENSHOT_DIR"), pagefire.URL)
	cmd.Env = append(os.Environ(), "APPDGO_TEST_TOKEN="+testToken)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser check failed: %v\n%s", err, out)
	}
}
