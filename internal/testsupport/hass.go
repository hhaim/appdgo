package testsupport

import (
	"appdgo"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const HAToken = "fake-ha-private-test-token"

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

type HA struct {
	server             *httptest.Server
	mu                 sync.Mutex
	clients            map[*fakeClient]bool
	states             map[string]string
	attributes         map[string]map[string]any
	ServiceCount       atomic.Int64
	FireCount          atomic.Int64
	DropAction         atomic.Bool
	RejectService      atomic.Bool
	SilentService      atomic.Bool
	HoldServiceState   atomic.Bool
	lastServiceID      atomic.Int64
	DropPong           atomic.Bool
	AuthCount          atomic.Int64
	Subscriptions      chan []string
	eventSubscriptions chan string
	ServiceCalls       chan appdgo.ServiceCall
	FiredEvents        chan appdgo.Event
}

func NewHA(t *testing.T, states map[string]string) *HA {
	t.Helper()
	h := &HA{clients: map[*fakeClient]bool{}, states: states, attributes: map[string]map[string]any{}, Subscriptions: make(chan []string, 64), eventSubscriptions: make(chan string, 64), ServiceCalls: make(chan appdgo.ServiceCall, 64), FiredEvents: make(chan appdgo.Event, 64)}
	h.server = httptest.NewServer(h)
	t.Cleanup(func() { h.CloseClients(); h.server.Close() })
	return h
}
func (h *HA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if entity, ok := strings.CutPrefix(r.URL.Path, "/api/states/"); ok && r.Method == http.MethodPost {
		h.writeState(w, r, entity)
		return
	}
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
	h.AuthCount.Add(1)
	if auth.Type != "auth" || auth.Token != HAToken {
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
			h.FireCount.Add(1)
			h.FiredEvents <- appdgo.Event{Type: msg.EventType, Data: msg.EventData}
			if h.DropAction.Load() {
				conn.Close()
				return
			}
			if msg.EventType == "rejected_event" {
				c.send(map[string]any{"id": msg.ID, "type": "result", "success": false})
				continue
			}
			h.EmitEvent(msg.EventType, msg.EventData)
			c.send(map[string]any{"id": msg.ID, "type": "result", "success": true, "result": map[string]any{"context": map[string]any{"id": "published"}}})
		case "ping":
			if h.DropPong.Load() {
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
			h.Subscriptions <- append([]string(nil), msg.EntityIDs...)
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
			h.ServiceCount.Add(1)
			contextID := "service-" + strconv.Itoa(msg.ID)
			h.lastServiceID.Store(int64(msg.ID))
			call := appdgo.ServiceCall{Domain: msg.Domain, Service: msg.Service, Data: msg.Data, ReturnResponse: msg.ReturnResponse}
			if msg.Target.EntityID != "" {
				call.Target = map[string]any{"entity_id": msg.Target.EntityID}
			}
			h.ServiceCalls <- call
			if h.RejectService.Load() {
				c.send(map[string]any{"id": msg.ID, "type": "result", "success": false})
				continue
			}
			if h.SilentService.Load() {
				continue
			}
			if h.DropAction.Load() {
				conn.Close()
				return
			}
			if !h.HoldServiceState.Load() && (msg.Service == "turn_on" || msg.Service == "turn_off") {
				value := "off"
				if msg.Service == "turn_on" {
					value = "on"
				}
				h.setState(msg.Target.EntityID, value, map[string]string{"id": contextID})
			}
			// Observation deliberately precedes acknowledgement.
			result := map[string]any{"context": map[string]any{"id": contextID}}
			if msg.ReturnResponse {
				result["response"] = map[string]any{"value": "service response"}
			}
			c.send(map[string]any{"id": msg.ID, "type": "result", "success": true, "result": result})
		default:
			c.send(map[string]any{"id": msg.ID, "type": "result", "success": false})
		}
	}
}

// writeState handles the state-only REST updates used by app scenarios.
func (h *HA) writeState(w http.ResponseWriter, r *http.Request, entity string) {
	if r.Header.Get("Authorization") != "Bearer "+HAToken {
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	var body struct {
		State *string `json:"state"`
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil || body.State == nil || entity == "" {
		http.Error(w, "expected entity and state", http.StatusBadRequest)
		return
	}
	h.SetState(entity, *body.State)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"entity_id": entity, "state": *body.State})
}

func (h *HA) SetState(id, value string) {
	h.setState(id, value, "external")
}

func (h *HA) setState(id, value string, context any) {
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
		d.c.send(map[string]any{"id": d.subscription, "type": "event", "event": map[string]any{"c": map[string]any{id: map[string]any{"+": map[string]any{"s": value, "c": context}}}}})
	}
}
func (h *HA) CloseClients() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.conn.Close()
	}
}
func (h *HA) EmitEvent(eventType string, data map[string]any) {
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

func (h *HA) URL() string { return h.server.URL }

func (h *HA) State(id string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.states[id]
}

func (h *HA) SetAttributes(id string, attrs map[string]any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.attributes[id] = attrs
}

func (h *HA) EventSubscriptionCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	count := 0
	for c := range h.clients {
		count += len(c.events)
	}
	return count
}

func (h *HA) SendLateServiceAcknowledgement() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.send(map[string]any{"id": h.lastServiceID.Load(), "type": "result", "success": true})
	}
}

func (h *HA) SendInvalidEntitySnapshot() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.send(map[string]any{"id": c.subscription, "type": "event", "event": map[string]any{"a": "invalid entities"}})
	}
}
