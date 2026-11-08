package appdgo

import (
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"time"

	"appdgo/internal/hass"
)

// EventSpec selects one HA event type and optional exact top-level data matches.
type EventSpec struct {
	Type string
	Data map[string]any
}

type Event struct {
	Type      string         `json:"event_type"`
	Data      map[string]any `json:"data"`
	Origin    string         `json:"origin"`
	TimeFired time.Time      `json:"time_fired"`
}

type EventCallback func(*AppContext, Event)

type ListenerInfo struct {
	Ready bool
	Error string
}

type eventListener struct {
	spec       EventSpec
	owner      string
	generation uint64
	callback   EventCallback
}

type eventStream struct {
	id    int
	ready bool
	err   string
}

// FireHAEvent publishes through HA's event bus. The operation acknowledgement
// and received event callbacks are separate, and no local event is fabricated.
func (c *AppContext) FireHAEvent(eventType string, data map[string]any, done Completion) (OperationHandle, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	if eventType == "" || len(eventType) > 255 {
		return "", errors.New("an explicit event type is required")
	}
	if !c.runtime.status.Ready {
		return "", ErrNotReady
	}
	if data == nil {
		data = map[string]any{}
	}
	message, err := copySDKMap(map[string]any{"type": "fire_event", "event_type": eventType, "event_data": data})
	if err != nil {
		return "", err
	}
	r := c.runtime
	id, err := r.newExecutionOperation("fire_event")
	if err != nil {
		return "", err
	}
	if _, err = r.send("event_publish", message, id); err != nil {
		delete(r.operations, id)
		r.opOrder = r.opOrder[:len(r.opOrder)-1]
		return "", err
	}
	c.count("publish")
	if done != nil {
		r.completions[id] = completionRecord{c.owner, c.generation, done}
	}
	return OperationHandle(id), nil
}

// FireEvent has the same HA-bus scope as FireHAEvent.
func (c *AppContext) FireEvent(eventType string, data map[string]any, done Completion) (OperationHandle, error) {
	return c.FireHAEvent(eventType, data, done)
}

// ListenEvent registers locally now; InfoListener reports the later HA
// subscription acknowledgement. Event payloads are copied for each callback.
func (c *AppContext) ListenEvent(spec EventSpec, callback EventCallback) (ListenerHandle, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	if spec.Type == "" || len(spec.Type) > 255 || callback == nil {
		return "", errors.New("an explicit event type and callback are required")
	}
	data, err := copySDKMap(spec.Data)
	if err != nil {
		return "", err
	}
	spec.Data = data
	r := c.runtime
	if len(r.listeners)+len(r.eventListeners) >= 1024 {
		return "", ErrBusy
	}
	if _, ok := r.eventStreams[spec.Type]; !ok {
		if len(r.eventStreams) >= 64 {
			return "", ErrBusy
		}
		id, err := r.send("event_subscribe", map[string]any{"type": "subscribe_events", "event_type": spec.Type}, "")
		if err != nil {
			return "", err
		}
		r.eventStreams[spec.Type] = &eventStream{id: id}
	}
	h := ListenerHandle(r.id("listener"))
	r.eventListeners[h] = eventListener{spec, c.owner, c.generation, callback}
	return h, nil
}

// InfoListener inspects an owned state or event listener without I/O.
func (c *AppContext) InfoListener(h ListenerHandle) (ListenerInfo, error) {
	if err := c.check(); err != nil {
		return ListenerInfo{}, err
	}
	if l, ok := c.runtime.listeners[h]; ok {
		if l.owner != c.owner || l.generation != c.generation {
			return ListenerInfo{}, errors.New("listener belongs to another app")
		}
		return ListenerInfo{Ready: c.runtime.status.Ready}, nil
	}
	if l, ok := c.runtime.eventListeners[h]; ok {
		if l.owner != c.owner || l.generation != c.generation {
			return ListenerInfo{}, errors.New("listener belongs to another app")
		}
		s := c.runtime.eventStreams[l.spec.Type]
		return ListenerInfo{Ready: s.ready, Error: s.err}, nil
	}
	return ListenerInfo{}, ErrNotFound
}

func (c *AppContext) cancelEventListener(h ListenerHandle) (bool, error) {
	l, ok := c.runtime.eventListeners[h]
	if !ok {
		return false, nil
	}
	if l.owner != c.owner || l.generation != c.generation {
		return false, errors.New("listener belongs to another app")
	}
	delete(c.runtime.eventListeners, h)
	c.runtime.pruneEventStreams()
	return true, nil
}

func (r *Runtime) pruneEventStreams() {
	used := map[string]bool{}
	for _, l := range r.eventListeners {
		used[l.spec.Type] = true
	}
	for eventType, stream := range r.eventStreams {
		if used[eventType] {
			continue
		}
		delete(r.eventStreams, eventType)
		if stream.id != 0 && stream.err == "" && r.status.Authenticated {
			if _, err := r.send("event_unsubscribe", map[string]any{"type": "unsubscribe_events", "subscription": stream.id}, ""); err != nil {
				r.disconnect("cannot release event subscription; resetting session", false)
			}
		}
	}
}

func (r *Runtime) restoreEventStreams() error {
	types := make([]string, 0, len(r.eventStreams))
	for eventType := range r.eventStreams {
		types = append(types, eventType)
	}
	sort.Strings(types)
	for _, eventType := range types {
		id, err := r.send("event_subscribe", map[string]any{"type": "subscribe_events", "event_type": eventType}, "")
		if err != nil {
			return err
		}
		r.eventStreams[eventType] = &eventStream{id: id}
	}
	return nil
}

func (r *Runtime) eventSubscriptionResult(frame hass.Frame) {
	for eventType, stream := range r.eventStreams {
		if stream.id != frame.ID {
			continue
		}
		stream.ready = frame.Success
		if !frame.Success {
			stream.err = "Home Assistant rejected the event subscription; check token permissions and event type"
			r.log("event subscription %s rejected", eventType)
			owners := map[string]bool{}
			for _, listener := range r.eventListeners {
				if listener.spec.Type == eventType {
					owners[listener.owner] = true
				}
			}
			for owner := range owners {
				if app := r.apps[owner]; app != nil {
					app.err = stream.err
					app.initialized = false
					r.removeOwned(owner)
				}
			}
		}
		r.reportRecovery()
		return
	}
}

func (r *Runtime) appEventReady(owner string) (bool, string) {
	ready := true
	for _, l := range r.eventListeners {
		if l.owner != owner {
			continue
		}
		stream := r.eventStreams[l.spec.Type]
		if stream == nil {
			return false, ""
		}
		if stream.err != "" {
			return false, stream.err
		}
		ready = ready && stream.ready
	}
	return ready, ""
}

func (r *Runtime) handleEventFrame(frame hass.Frame) {
	for eventType, stream := range r.eventStreams {
		if stream.id != frame.ID || !stream.ready {
			continue
		}
		var event Event
		if len(frame.Event) > maxSDKPayload || json.Unmarshal(frame.Event, &event) != nil || event.Type != eventType {
			r.disconnect("invalid HA event payload; resetting session", false)
			return
		}
		if r.status.Ready {
			r.dispatchEvent(event)
		}
		return
	}
}

func (r *Runtime) dispatchEvent(event Event) {
	handles := make([]string, 0, len(r.eventListeners))
	for h := range r.eventListeners {
		handles = append(handles, string(h))
	}
	sort.Strings(handles)
	for _, handle := range handles {
		l, exists := r.eventListeners[ListenerHandle(handle)]
		if !exists || l.spec.Type != event.Type {
			continue
		}
		matched := true
		for key, want := range l.spec.Data {
			got, present := event.Data[key]
			if !present || !reflect.DeepEqual(want, got) {
				matched = false
				break
			}
		}
		if matched && r.ownerDispatchReady(l.owner) {
			// Received JSON already consists of maps, slices and scalar values.
			copy := StateSnapshot{Attributes: event.Data}.Copy()
			ownedEvent := event
			ownedEvent.Data = copy.Attributes
			r.invoke(l.owner, l.generation, func(c *AppContext) { c.count("event"); l.callback(c, ownedEvent) })
		}
	}
}
