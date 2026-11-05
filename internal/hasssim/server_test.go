package hasssim_test

import (
	"appdgo/internal/hasssim"
	"bufio"
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func connect(t *testing.T, base, token string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(base, "http")+"/api/websocket", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if read(t, c)["type"] != "auth_required" {
		t.Fatal("missing auth handshake")
	}
	if err := c.WriteJSON(map[string]any{"type": "auth", "access_token": token}); err != nil {
		t.Fatal(err)
	}
	if read(t, c)["type"] != "auth_ok" {
		t.Fatal("authentication failed")
	}
	return c
}
func read(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var value map[string]any
	if err := c.ReadJSON(&value); err != nil {
		t.Fatal(err)
	}
	return value
}
func send(t *testing.T, c *websocket.Conn, value any) {
	t.Helper()
	if err := c.WriteJSON(value); err != nil {
		t.Fatal(err)
	}
}
func post(t *testing.T, base, path, body string, want int) []byte {
	t.Helper()
	req, _ := http.NewRequest("POST", base+path, strings.NewReader(body))
	req.Header.Set("X-Hass-Sim", "1")
	req.Header.Set("Authorization", "Bearer "+testSimulatorToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out bytes.Buffer
	out.ReadFrom(res.Body)
	if res.StatusCode != want {
		t.Fatalf("POST %s: %d %s", path, res.StatusCode, out.String())
	}
	return out.Bytes()
}

const testSimulatorToken = "test-hass-simulator-token"

func TestStatesServicesEventsAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "home.json")
	sim, err := hasssim.New(path, testSimulatorToken)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(sim.Handler())
	defer server.Close()
	defer sim.Close()
	c := connect(t, server.URL, testSimulatorToken)
	send(t, c, map[string]any{"id": 1, "type": "subscribe_entities", "entity_ids": []string{"light.kitchen", "sensor.new"}})
	if read(t, c)["success"] != true {
		t.Fatal("subscription failed")
	}
	baseline := read(t, c)["event"].(map[string]any)["a"].(map[string]any)
	if len(baseline) != 1 || baseline["light.kitchen"].(map[string]any)["s"] != "off" {
		t.Fatal(baseline)
	}
	send(t, c, map[string]any{"id": 2, "type": "subscribe_events", "event_type": "custom.test"})
	read(t, c)
	post(t, server.URL, "/sim/states/light.kitchen", `{"state":"on","attributes":{"friendly_name":"Updated"}}`, 200)
	delta := read(t, c)["event"].(map[string]any)["c"].(map[string]any)["light.kitchen"].(map[string]any)
	if delta["+"].(map[string]any)["s"] != "on" || delta["-"].(map[string]any)["a"].([]any)[0] != "brightness" {
		t.Fatal(delta)
	}
	post(t, server.URL, "/api/states/sensor.new", `{"state":"12","attributes":{}}`, 201)
	if read(t, c)["event"].(map[string]any)["a"] == nil {
		t.Fatal("new tracked entity needs add baseline")
	}
	send(t, c, map[string]any{"id": 3, "type": "call_service", "domain": "light", "service": "toggle", "target": map[string]any{"entity_id": "light.kitchen"}})
	read(t, c) // observed state precedes command result
	if read(t, c)["success"] != true {
		t.Fatal("service failed")
	}
	send(t, c, map[string]any{"id": 4, "type": "call_service", "domain": "light", "service": "unsupported", "target": map[string]any{"entity_id": "light.kitchen"}})
	if read(t, c)["success"] != false {
		t.Fatal("unsupported service acknowledged")
	}
	post(t, server.URL, "/sim/events/custom.test", `{"source":"ui"}`, 200)
	if read(t, c)["event"].(map[string]any)["data"].(map[string]any)["source"] != "ui" {
		t.Fatal("UI event not delivered")
	}
	send(t, c, map[string]any{"id": 5, "type": "fire_event", "event_type": "custom.test", "event_data": map[string]any{"source": "sdk"}})
	if read(t, c)["event"].(map[string]any)["data"].(map[string]any)["source"] != "sdk" {
		t.Fatal("SDK event not delivered")
	}
	if read(t, c)["success"] != true {
		t.Fatal("event not acknowledged")
	}
	send(t, c, map[string]any{"id": 6, "type": "unsubscribe_events", "subscription": 2})
	read(t, c)
	post(t, server.URL, "/sim/events/custom.test", `{}`, 200)
	send(t, c, map[string]any{"id": 7, "type": "ping"})
	if read(t, c)["type"] != "pong" {
		t.Fatal("unsubscribed event delivered")
	}
	loaded, err := hasssim.New(path, testSimulatorToken)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", "/api/states/light.kitchen", nil)
	request.Header.Set("Authorization", "Bearer "+testSimulatorToken)
	w := httptest.NewRecorder()
	loaded.Handler().ServeHTTP(w, request)
	if !strings.Contains(w.Body.String(), `"state":"off"`) || strings.Contains(w.Body.String(), `brightness`) {
		t.Fatal("saved state/attribute removal not restored: ", w.Body.String())
	}
}

func TestAccessValidationAndLiveEventStream(t *testing.T) {
	sim, err := hasssim.New("", testSimulatorToken)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(sim.Handler())
	defer server.Close()
	defer sim.Close()
	handler := sim.Handler()
	blocked := httptest.NewRecorder()
	handler.ServeHTTP(blocked, httptest.NewRequest("GET", "http://attacker.example/sim/snapshot", nil))
	if blocked.Code != 403 {
		t.Fatal("non-loopback UI host accepted")
	}
	for _, test := range []struct {
		method, path, body, origin, header string
		code                               int
	}{
		{"GET", "/api/states", "", "", "", 401},
		{"POST", "/sim/states/light.kitchen", `{"state":"on"}`, "", "", 403},
		{"POST", "/sim/events/test", `{}`, "http://evil.test", "1", 403},
		{"POST", "/sim/events/test", `[]`, "", "1", 400},
		{"POST", "/sim/events/test", `null`, "", "1", 400},
		{"POST", "/sim/states/invalid", `{"state":"on"}`, "", "1", 400},
		{"POST", "/sim/states/light.kitchen", `{}`, "", "1", 400},
		{"POST", "/sim/states/light.kitchen", `{"state":"on"} {}`, "", "1", 400},
	} {
		req := httptest.NewRequest(test.method, "http://localhost"+test.path, strings.NewReader(test.body))
		req.Header.Set("Origin", test.origin)
		req.Header.Set("X-Hass-Sim", test.header)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != test.code {
			t.Fatalf("%s %s: %d %s", test.method, test.path, w.Code, w.Body.String())
		}
	}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/websocket", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	read(t, conn)
	send(t, conn, map[string]string{"type": "auth", "access_token": "wrong"})
	if read(t, conn)["type"] != "auth_invalid" {
		t.Fatal("bad token accepted")
	}
	res, err := http.Get(server.URL + "/sim/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	reader := bufio.NewReader(res.Body)
	reader.ReadString('\n')
	reader.ReadString('\n')
	post(t, server.URL, "/sim/events/test.stream", `{"value":42}`, 200)
	line, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(line, `"event_type":"test.stream"`) {
		t.Fatal(line, err)
	}
}
