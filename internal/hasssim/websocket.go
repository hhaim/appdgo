package hasssim

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"appdgo/internal/model"
	"github.com/gorilla/websocket"
)

type command struct {
	ID             int            `json:"id"`
	Type           string         `json:"type"`
	EntityIDs      []string       `json:"entity_ids"`
	EventType      string         `json:"event_type"`
	EventData      map[string]any `json:"event_data"`
	Subscription   int            `json:"subscription"`
	Domain         string         `json:"domain"`
	Service        string         `json:"service"`
	Data           map[string]any `json:"service_data"`
	Target         map[string]any `json:"target"`
	ReturnResponse bool           `json:"return_response"`
}

func (s *Server) websocket(w http.ResponseWriter, r *http.Request) {
	conn, err := (&websocket.Upgrader{CheckOrigin: sameOrigin}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(64 << 10)
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if conn.WriteJSON(map[string]any{"type": "auth_required", "ha_version": "appdgo-sim-1"}) != nil {
		return
	}
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var auth struct {
		Type  string `json:"type"`
		Token string `json:"access_token"`
	}
	if conn.ReadJSON(&auth) != nil {
		return
	}
	if auth.Type != "auth" || subtle.ConstantTimeCompare([]byte(auth.Token), []byte(s.token)) != 1 {
		conn.WriteJSON(map[string]any{"type": "auth_invalid", "message": "Invalid access token"})
		return
	}
	if conn.WriteJSON(map[string]any{"type": "auth_ok", "ha_version": "appdgo-sim-1"}) != nil {
		return
	}
	conn.SetReadDeadline(time.Time{})
	c := &client{conn: conn, out: make(chan any, 128), entities: map[int]map[string]bool{}, events: map[int]string{}}
	s.mu.Lock()
	s.clients[c] = true
	s.mu.Unlock()
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		defer conn.Close()
		for value := range c.out {
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if conn.WriteJSON(value) != nil {
				return
			}
		}
	}()
	defer func() {
		s.mu.Lock()
		delete(s.clients, c)
		close(c.out)
		s.mu.Unlock()
		conn.Close()
		<-writerDone
	}()
	lastID := 0
	for {
		var cmd command
		if conn.ReadJSON(&cmd) != nil {
			return
		}
		s.mu.Lock()
		if cmd.ID <= lastID {
			s.result(c, cmd.ID, nil, errors.New("command IDs must increase"))
		} else {
			lastID = cmd.ID
			s.handleCommand(c, cmd)
		}
		s.mu.Unlock()
	}
}

func (s *Server) result(c *client, id int, value any, err error) {
	r := map[string]any{"id": id, "type": "result", "success": err == nil, "result": value}
	if err != nil {
		delete(r, "result")
		r["error"] = map[string]string{"code": "invalid_command", "message": err.Error()}
	}
	s.enqueue(c, r)
}

func (s *Server) handleCommand(c *client, cmd command) {
	switch cmd.Type {
	case "ping":
		s.enqueue(c, map[string]any{"id": cmd.ID, "type": "pong"})
	case "get_states":
		s.result(c, cmd.ID, sortedStates(s.states), nil)
	case "subscribe_entities":
		ids := map[string]bool{}
		if cmd.EntityIDs == nil {
			for id := range s.states {
				ids[id] = true
			}
		} else {
			for _, id := range cmd.EntityIDs {
				ids[id] = true
			}
		}
		c.entities[cmd.ID] = ids
		baseline := map[string]any{}
		for id := range ids {
			if state, ok := s.states[id]; ok {
				baseline[id] = compact(state)
			}
		}
		s.result(c, cmd.ID, nil, nil)
		s.enqueue(c, map[string]any{"id": cmd.ID, "type": "event", "event": map[string]any{"a": baseline}})
	case "subscribe_events":
		c.events[cmd.ID] = cmd.EventType
		s.result(c, cmd.ID, nil, nil)
	case "unsubscribe_events":
		_, entities := c.entities[cmd.Subscription]
		_, events := c.events[cmd.Subscription]
		if !entities && !events {
			s.result(c, cmd.ID, nil, errors.New("subscription not found"))
			return
		}
		delete(c.entities, cmd.Subscription)
		delete(c.events, cmd.Subscription)
		s.result(c, cmd.ID, nil, nil)
	case "fire_event":
		if cmd.EventType == "" || len(cmd.EventType) > 255 {
			s.result(c, cmd.ID, nil, errors.New("event type required"))
			return
		}
		if cmd.EventData == nil {
			cmd.EventData = map[string]any{}
		}
		s.emit(cmd.EventType, cmd.EventData)
		s.result(c, cmd.ID, map[string]any{"context": map[string]any{"id": fmt.Sprintf("sim-%d", time.Now().UnixNano())}}, nil)
	case "call_service":
		err := s.callService(cmd)
		s.result(c, cmd.ID, map[string]any{"context": map[string]any{"id": fmt.Sprintf("sim-%d", time.Now().UnixNano())}}, err)
	default:
		s.result(c, cmd.ID, nil, errors.New("unsupported simulator command: "+cmd.Type))
	}
}

func targets(value any) ([]string, error) {
	switch v := value.(type) {
	case string:
		ids := strings.Split(v, ",")
		for i := range ids {
			ids[i] = strings.TrimSpace(ids[i])
		}
		return ids, nil
	case []any:
		ids := make([]string, len(v))
		for i, item := range v {
			var ok bool
			ids[i], ok = item.(string)
			if !ok {
				return nil, errors.New("entity_id must contain strings")
			}
		}
		return ids, nil
	default:
		return nil, errors.New("entity_id target required")
	}
}

func (s *Server) callService(cmd command) error {
	if cmd.ReturnResponse {
		return errors.New("simulated services do not support response data")
	}
	if cmd.Domain == "notify" && cmd.Service == "notify" {
		message, ok := cmd.Data["message"].(string)
		if !ok || strings.TrimSpace(message) == "" || len(message) > 500 {
			return errors.New("notify.notify requires a non-empty message of at most 500 characters")
		}
		for key := range cmd.Data {
			if key != "message" {
				return errors.New("unsupported simulated notification field: " + key)
			}
		}
		s.emit("call_service", map[string]any{"domain": cmd.Domain, "service": cmd.Service, "service_data": cmd.Data, "target": cmd.Target})
		return nil
	}
	value := cmd.Target["entity_id"]
	if value == nil {
		value = cmd.Data["entity_id"]
	}
	ids, err := targets(value)
	if err != nil || len(ids) == 0 {
		return errors.New("entity_id target required")
	}
	for _, id := range ids {
		if !model.ValidEntity(id) {
			return errors.New("invalid target entity")
		}
		if _, ok := s.states[id]; !ok {
			return errors.New("target entity not found: " + id)
		}
		domain := strings.SplitN(id, ".", 2)[0]
		if cmd.Domain != "homeassistant" && cmd.Domain != domain {
			return errors.New("service domain does not match target")
		}
		switch cmd.Service {
		case "turn_on", "turn_off", "toggle":
			if domain != "light" && domain != "switch" && domain != "input_boolean" && domain != "fan" {
				return errors.New("target does not support on/off")
			}
		case "set_value":
			if (domain != "input_number" && domain != "number") || cmd.Domain != domain {
				return errors.New("set_value requires a number entity")
			}
			if _, ok := cmd.Data["value"].(float64); !ok {
				return errors.New("set_value requires numeric value")
			}
		default:
			return errors.New("unsupported simulated service: " + cmd.Service)
		}
		for key, v := range cmd.Data {
			if key == "entity_id" || (cmd.Service == "set_value" && key == "value") {
				continue
			}
			if key == "brightness" && domain == "light" && cmd.Service == "turn_on" {
				n, ok := v.(float64)
				if ok && n >= 0 && n <= 255 && n == float64(int(n)) {
					continue
				}
			}
			return errors.New("unsupported simulated service field: " + key)
		}
	}
	s.emit("call_service", map[string]any{"domain": cmd.Domain, "service": cmd.Service, "service_data": cmd.Data, "target": cmd.Target})
	for _, id := range ids {
		old := s.states[id]
		state := old.State
		attrs := make(map[string]any, len(old.Attributes))
		for k, v := range old.Attributes {
			attrs[k] = v
		}
		switch cmd.Service {
		case "turn_on":
			state = "on"
		case "turn_off":
			state = "off"
		case "toggle":
			state = "on"
			if old.State == "on" {
				state = "off"
			}
		case "set_value":
			state = strconv.FormatFloat(cmd.Data["value"].(float64), 'f', -1, 64)
		}
		if v, ok := cmd.Data["brightness"]; ok {
			attrs["brightness"] = v
		}
		if _, err := s.setState(id, state, attrs); err != nil {
			return errors.New("could not save simulated home")
		}
	}
	return nil
}
