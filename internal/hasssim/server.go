// Package hasssim implements the HA API subset used by AppDGo, for local simulation.
package hasssim

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"appdgo/internal/model"
	"github.com/gorilla/websocket"
)

//go:embed static/*
var assets embed.FS

type State struct {
	EntityID    string         `json:"entity_id"`
	State       string         `json:"state"`
	Attributes  map[string]any `json:"attributes"`
	LastChanged time.Time      `json:"last_changed"`
	LastUpdated time.Time      `json:"last_updated"`
}

type Event struct {
	Type      string         `json:"event_type"`
	Data      map[string]any `json:"data"`
	Origin    string         `json:"origin"`
	TimeFired time.Time      `json:"time_fired"`
}

type client struct {
	conn     *websocket.Conn
	out      chan any
	entities map[int]map[string]bool
	events   map[int]string
}

// Server owns simulator state independently of the AppDGo runtime. Its mutex
// orders persistence, snapshots and queued observations; socket writes run outside it.
type Server struct {
	AppDGoURL   string
	mu          sync.Mutex
	path, token string
	states      map[string]State
	clients     map[*client]bool
	watchers    map[chan Event]bool
	recent      []Event
}

func SeedStates() []State {
	return append([]State{
		{EntityID: "light.kitchen", State: "off", Attributes: map[string]any{"friendly_name": "Kitchen light", "brightness": 180}},
		{EntityID: "switch.boiler", State: "off", Attributes: map[string]any{"friendly_name": "Boiler"}},
		{EntityID: "binary_sensor.motion_hall", State: "off", Attributes: map[string]any{"friendly_name": "Hall motion", "device_class": "motion"}},
		{EntityID: "binary_sensor.front_door", State: "off", Attributes: map[string]any{"friendly_name": "Front door", "device_class": "door"}},
		{EntityID: "sensor.temperature", State: "22", Attributes: map[string]any{"friendly_name": "Living room temperature", "unit_of_measurement": "°C"}},
		{EntityID: "sensor.water_total", State: "1000", Attributes: map[string]any{"friendly_name": "Water meter", "unit_of_measurement": "L"}},
		{EntityID: "input_boolean.start", State: "off", Attributes: map[string]any{"friendly_name": "Start boiler timer"}},
		{EntityID: "input_number.minutes", State: "1", Attributes: map[string]any{"friendly_name": "Timer duration", "unit_of_measurement": "min"}},
		seedHebcal(),
	}, append(seedBoilerStates(), seedUXStates()...)...)
}

func seedBoilerStates() []State {
	return []State{
		{EntityID: "sensor.boiler_temperature", State: "35", Attributes: map[string]any{"friendly_name": "Boiler temperature", "unit_of_measurement": "°C"}},
		{EntityID: "sensor.solaredge_current_power", State: "3500", Attributes: map[string]any{"friendly_name": "Solar production", "unit_of_measurement": "W"}},
		{EntityID: "input_boolean.boiler_auto_enable", State: "on", Attributes: map[string]any{"friendly_name": "Boiler automatic control"}},
		{EntityID: "input_number.boiler_temp_min", State: "40", Attributes: map[string]any{"friendly_name": "Boiler minimum temperature", "unit_of_measurement": "°C", "min": 20, "max": 80, "step": 1}},
		{EntityID: "input_number.boiler_temp_max", State: "60", Attributes: map[string]any{"friendly_name": "Boiler maximum temperature", "unit_of_measurement": "°C", "min": 20, "max": 90, "step": 1}},
		{EntityID: "variable.boiler_eff_power0", State: "0.0", Attributes: map[string]any{"friendly_name": "Boiler efficiency", "unit_of_measurement": "°C/h"}},
		{EntityID: "variable.boiler_eff_solar0", State: "0.0", Attributes: map[string]any{"friendly_name": "Boiler solar efficiency"}},
		{EntityID: "sun.sun", State: "above_horizon", Attributes: map[string]any{"friendly_name": "Sun", "next_setting": time.Now().Add(8 * time.Hour).UTC().Format(time.RFC3339)}},
	}
}

func seedHebcal() State {
	return State{EntityID: "hebcal.hebcal", State: "off", Attributes: map[string]any{"friendly_name": "Hebcal", "normal": true, "help": ""}}
}

func seedUXStates() []State {
	return []State{
		{EntityID: "input_boolean.demo_irrigation_enabled", State: "off", Attributes: map[string]any{"friendly_name": "Demo irrigation enabled"}},
		{EntityID: "sensor.demo_water_meter", State: "1000", Attributes: map[string]any{"friendly_name": "Demo water meter", "unit_of_measurement": "L"}},
		{EntityID: "sensor.demo_ev_rate", State: "5.2", Attributes: map[string]any{"friendly_name": "Demo daily evaporation", "unit_of_measurement": "mm/day"}},
		{EntityID: "sensor.demo_rain_total", State: "1.4", Attributes: map[string]any{"friendly_name": "Demo rainfall", "unit_of_measurement": "mm"}},
		{EntityID: "switch.demo_irrigation_front", State: "off", Attributes: map[string]any{"friendly_name": "Demo front garden tap"}},
		{EntityID: "sensor.demo_irrigation_front_queue", State: "-12.5", Attributes: map[string]any{"friendly_name": "Demo front garden water queue", "unit_of_measurement": "mm"}},
		{EntityID: "input_number.demo_irrigation_front_manual", State: "8", Attributes: map[string]any{"friendly_name": "Demo manual irrigation duration", "unit_of_measurement": "min"}},
		{EntityID: "input_number.demo_irrigation_front_weekly", State: "24", Attributes: map[string]any{"friendly_name": "Demo weekly irrigation duration", "unit_of_measurement": "min"}},
		{EntityID: "switch.demo_bathroom_fan", State: "off", Attributes: map[string]any{"friendly_name": "Demo bathroom fan"}},
		{EntityID: "sensor.demo_bathroom_humidity", State: "72", Attributes: map[string]any{"friendly_name": "Demo bathroom humidity", "unit_of_measurement": "%"}},
		{EntityID: "sensor.demo_house_humidity", State: "48", Attributes: map[string]any{"friendly_name": "Demo house humidity", "unit_of_measurement": "%"}},
		{EntityID: "input_boolean.demo_humidity_enabled", State: "on", Attributes: map[string]any{"friendly_name": "Demo humidity control enabled"}},
		{EntityID: "climate.demo_living_room", State: "off", Attributes: map[string]any{"friendly_name": "Demo living room AC", "current_temperature": 24, "temperature": 23, "hvac_modes": []string{"off", "heat", "cool"}}},
		{EntityID: "input_boolean.demo_ac_request", State: "off", Attributes: map[string]any{"friendly_name": "Demo AC request"}},
		{EntityID: "input_boolean.demo_ac_enabled", State: "on", Attributes: map[string]any{"friendly_name": "Demo AC enabled"}},
		{EntityID: "sensor.demo_indoor_heat_index", State: "25.1", Attributes: map[string]any{"friendly_name": "Demo indoor heat index", "unit_of_measurement": "°C"}},
		{EntityID: "sensor.demo_outdoor_heat_index", State: "28.4", Attributes: map[string]any{"friendly_name": "Demo outdoor heat index", "unit_of_measurement": "°C"}},
		{EntityID: "variable.demo_water_leak", State: "0", Attributes: map[string]any{"friendly_name": "Demo leak output"}},
		{EntityID: "variable.demo_water_burst", State: "0", Attributes: map[string]any{"friendly_name": "Demo burst output"}},
		{EntityID: "person.demo_resident", State: "home", Attributes: map[string]any{"friendly_name": "Demo resident"}},
	}
}

// New loads the saved home or seeds a new one. An empty path is in-memory only.
func New(path, token string) (*Server, error) {
	if token == "" {
		return nil, errors.New("a simulator access token is required")
	}
	s := &Server{path: path, token: token, states: map[string]State{}, clients: map[*client]bool{}, watchers: map[chan Event]bool{}, recent: []Event{}}
	var states []State
	if path != "" {
		body, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err == nil {
			if err = json.Unmarshal(body, &states); err != nil {
				return nil, fmt.Errorf("load simulated home: %w", err)
			}
			if states == nil {
				return nil, errors.New("saved simulated home must be an array")
			}
		}
	}
	if states == nil {
		states = SeedStates()
	} else {
		// Add missing demo inputs while preserving saved entity values and attributes.
		for _, seed := range SeedStates() {
			if !slices.ContainsFunc(states, func(state State) bool { return state.EntityID == seed.EntityID }) {
				states = append(states, seed)
			}
		}
	}
	for _, state := range states {
		if !model.ValidEntity(state.EntityID) || len(state.State) > 255 {
			return nil, errors.New("invalid entity in simulated home")
		}
		if state.Attributes == nil {
			state.Attributes = map[string]any{}
		}
		if state.LastChanged.IsZero() {
			state.LastChanged = time.Now().UTC()
			state.LastUpdated = state.LastChanged
		}
		s.states[state.EntityID] = state
	}
	if err := s.persist(s.states); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) persist(states map[string]State) error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	list := sortedStates(states)
	body, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".home-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(body); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), s.path)
}

func sortedStates(states map[string]State) []State {
	list := make([]State, 0, len(states))
	for _, state := range states {
		list = append(list, state)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].EntityID < list[j].EntityID })
	return list
}

func compact(state State) map[string]any {
	return map[string]any{"s": state.State, "a": state.Attributes}
}

// enqueue is called under mu, preserving stream order. Slow clients reconnect
// and receive a fresh baseline rather than silently losing state observations.
func (s *Server) enqueue(c *client, value any) {
	select {
	case c.out <- value:
	default:
		c.conn.Close()
	}
}

func (s *Server) emit(eventType string, data map[string]any) Event {
	e := Event{eventType, data, "LOCAL", time.Now().UTC()}
	s.recent = append(s.recent, e)
	if len(s.recent) > 100 {
		s.recent = s.recent[len(s.recent)-100:]
	}
	for c := range s.clients {
		for id, filter := range c.events {
			if filter == "" || filter == eventType {
				s.enqueue(c, map[string]any{"id": id, "type": "event", "event": e})
			}
		}
	}
	for ch := range s.watchers {
		select {
		case ch <- e:
		default:
			close(ch)
			delete(s.watchers, ch)
		}
	}
	return e
}

func (s *Server) setState(id, value string, attributes map[string]any) (State, error) {
	old, exists := s.states[id]
	if attributes == nil {
		attributes = old.Attributes
	}
	if attributes == nil {
		attributes = map[string]any{}
	}
	now := time.Now().UTC()
	state := State{id, value, attributes, old.LastChanged, now}
	if !exists || old.State != value {
		state.LastChanged = now
	}
	next := make(map[string]State, len(s.states)+1)
	for k, v := range s.states {
		next[k] = v
	}
	next[id] = state
	if err := s.persist(next); err != nil {
		return State{}, err
	}
	s.states = next
	for c := range s.clients {
		for sub, ids := range c.entities {
			if !ids[id] {
				continue
			}
			payload := map[string]any{"a": map[string]any{id: compact(state)}}
			if exists {
				removed := []string{}
				for key := range old.Attributes {
					if _, ok := attributes[key]; !ok {
						removed = append(removed, key)
					}
				}
				payload = map[string]any{"c": map[string]any{id: map[string]any{"+": compact(state), "-": map[string]any{"a": removed}}}}
			}
			s.enqueue(c, map[string]any{"id": sub, "type": "event", "event": payload})
		}
	}
	var previous any
	if exists {
		previous = old
	}
	s.emit("state_changed", map[string]any{"entity_id": id, "old_state": previous, "new_state": state})
	if id == "hebcal.hebcal" && old.State != value && (value == "on" || value == "off") {
		data := map[string]any{}
		if value == "on" {
			for key, attribute := range attributes {
				data[key] = attribute
			}
		}
		data["entity_id"], data["state"] = id, value
		s.emit("hebcal.event", data)
	}
	return state, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
func decode(w http.ResponseWriter, r *http.Request, value any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return errors.New("enter a valid JSON object (maximum 64 KiB)")
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("send one JSON object")
	}
	return nil
}
func sameOrigin(r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host == r.Host
	}
	return true
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /api/websocket", s.websocket)
	mux.HandleFunc("GET /api/states", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, 200, sortedStates(s.states))
	})
	mux.HandleFunc("GET /api/states/{entity}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		state, ok := s.states[r.PathValue("entity")]
		if !ok {
			fail(w, 404, "entity not found")
			return
		}
		writeJSON(w, 200, state)
	})
	mux.HandleFunc("POST /api/states/{entity}", s.writeState)
	mux.HandleFunc("POST /sim/states/{entity}", s.writeState)
	mux.HandleFunc("POST /api/events/{event}", s.fireEvent)
	mux.HandleFunc("POST /sim/events/{event}", s.fireEvent)
	mux.HandleFunc("GET /sim/snapshot", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, 200, map[string]any{"states": sortedStates(s.states), "events": s.recent, "connections": len(s.clients), "appdgo_url": s.AppDGoURL})
	})
	mux.HandleFunc("GET /sim/events", s.eventStream)
	static, _ := fs.Sub(assets, "static")
	mux.Handle("GET /", http.FileServer(http.FS(static)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if !strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/healthz" {
			host := r.Host
			if hostname, _, err := net.SplitHostPort(host); err == nil {
				host = hostname
			}
			ip := net.ParseIP(host)
			if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
				fail(w, 403, "open the simulator UI using localhost or a loopback IP")
				return
			}
		}
		if !sameOrigin(r) {
			fail(w, 403, "same-origin requests only")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/websocket" {
			token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) != 1 {
				fail(w, 401, "invalid access token")
				return
			}
		}
		if strings.HasPrefix(r.URL.Path, "/sim/") && r.Method != "GET" && r.Header.Get("X-Hass-Sim") != "1" {
			fail(w, 403, "missing simulator request header")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) writeState(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("entity")
	var in struct {
		State       *string        `json:"state"`
		Attributes  map[string]any `json:"attributes"`
		ForceUpdate bool           `json:"force_update"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if !model.ValidEntity(id) || in.State == nil || len(*in.State) > 255 {
		fail(w, 400, "valid entity ID and state (maximum 255 bytes) required")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, exists := s.states[id]
	state, err := s.setState(id, *in.State, in.Attributes)
	if err != nil {
		fail(w, 500, "could not save simulated home")
		return
	}
	code := 201
	if exists {
		code = 200
	}
	writeJSON(w, code, state)
}

func (s *Server) fireEvent(w http.ResponseWriter, r *http.Request) {
	var data map[string]any
	if err := decode(w, r, &data); err != nil || data == nil {
		fail(w, 400, "event data must be a JSON object")
		return
	}
	eventType := r.PathValue("event")
	if eventType == "" || len(eventType) > 255 {
		fail(w, 400, "event type must contain 1–255 bytes")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	writeJSON(w, 200, s.emit(eventType, data))
}

func (s *Server) eventStream(w http.ResponseWriter, r *http.Request) {
	ch := make(chan Event, 128)
	s.mu.Lock()
	s.watchers[ch] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.watchers, ch); s.mu.Unlock() }()
	w.Header().Set("Content-Type", "text/event-stream")
	controller := http.NewResponseController(w)
	controller.SetWriteDeadline(time.Time{})
	fmt.Fprint(w, ": connected\n\n")
	controller.Flush()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			body, _ := json.Marshal(e)
			controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprintf(w, "data: %s\n\n", body); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}
		case <-tick.C:
			controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}
		}
	}
}

// Close disconnects websocket clients when the process shuts down.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.clients {
		c.conn.Close()
	}
	for ch := range s.watchers {
		close(ch)
		delete(s.watchers, ch)
	}
}
