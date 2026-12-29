package appdgo

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"appdgo/internal/model"
	"appdgo/internal/mqttpublish"
)

const maxPublishedEntities = 256
const maxPublishedAttributes = 16 << 10

var publishedKey = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// PublishedEntitySpec declares a Home Assistant MQTT discovery component owned
// by one app instance. Topics maps additional discovery topic fields to local
// topic names. OnCommand runs in the owning app's context.
type PublishedEntitySpec struct {
	Key       string
	Component string
	EntityID  string
	Name      string
	Discovery map[string]any
	Topics    map[string]string
	OnCommand func(c *AppContext, role, payload string)
}

type publishedDefinition struct {
	mqttpublish.Definition
	onCommand func(c *AppContext, role, payload string)
}

func preparePublished(spec *AppSpec) error {
	if spec.published != nil {
		return nil
	}
	if len(spec.PublishedEntities) > 32 {
		return errors.New("an app may declare at most 32 published entities")
	}
	spec.published = make([]publishedDefinition, 0, len(spec.PublishedEntities))
	keys := map[string]bool{}
	for _, entity := range spec.PublishedEntities {
		if !publishedKey.MatchString(entity.Key) || keys[entity.Key] {
			return fmt.Errorf("invalid or duplicate published entity key %q", entity.Key)
		}
		keys[entity.Key] = true
		id := entity.EntityID
		if id == "" {
			id = entity.Component + ".appd_" + strings.ReplaceAll(spec.ID, "-", "_") + "_" + entity.Key
		}
		if !model.ValidEntity(id) || !strings.HasPrefix(id, entity.Component+".") {
			return fmt.Errorf("invalid published entity ID or component for %q", entity.Key)
		}
		name := strings.TrimSpace(entity.Name)
		if name == "" || len(name) > 200 {
			return fmt.Errorf("a display name of 1–200 bytes is required for %q", entity.Key)
		}
		if entity.Component == "switch" && entity.OnCommand == nil {
			return fmt.Errorf("published switch %q requires an OnCommand callback", entity.Key)
		}
		if err := validatePublishedTopics(entity); err != nil {
			return err
		}
		discovery, err := json.Marshal(entity.Discovery)
		if err != nil || len(discovery) > maxPublishedAttributes {
			return fmt.Errorf("published entity %q discovery must be a JSON object up to 16 KiB", entity.Key)
		}
		spec.published = append(spec.published, publishedDefinition{Definition: mqttpublish.Definition{
			Owner: spec.ID, Key: entity.Key, EntityID: id, Component: entity.Component, Name: name,
			Discovery: discovery, Topics: maps.Clone(entity.Topics), Command: entity.OnCommand != nil,
		}, onCommand: entity.OnCommand})
	}
	// Prepared copies are all the runtime needs. The original maps belong to the factory.
	spec.PublishedEntities = nil
	return nil
}

func validatePublishedTopics(entity PublishedEntitySpec) error {
	if len(entity.Topics) > 16 {
		return fmt.Errorf("published entity %q has too many additional topics", entity.Key)
	}
	for field := range entity.Discovery {
		switch field {
		case "unique_id", "default_entity_id", "name", "availability", "availability_mode", "qos", "~":
			return fmt.Errorf("discovery field %q is managed by AppDGo", field)
		}
		if strings.HasSuffix(field, "_topic") {
			return fmt.Errorf("declare discovery topic %q through Topics", field)
		}
	}
	roles := map[string]bool{"state": true, "attributes": true, "status": true, "command": true}
	for field, role := range entity.Topics {
		if !publishedKey.MatchString(field) || !strings.HasSuffix(field, "_topic") ||
			!publishedKey.MatchString(role) || roles[role] {
			return fmt.Errorf("invalid or duplicate topic mapping %q for %q", field, entity.Key)
		}
		switch field {
		case "state_topic", "json_attributes_topic", "command_topic", "availability_topic":
			return fmt.Errorf("topic %q is managed by AppDGo", field)
		}
		if strings.HasSuffix(field, "_command_topic") && entity.OnCommand == nil {
			return fmt.Errorf("topic %q requires an OnCommand callback", field)
		}
		roles[role] = true
	}
	return nil
}

func (r *Runtime) publishedCapacity(replaceID string, additions ...AppSpec) error {
	ids := map[string]bool{}
	for id, app := range r.apps {
		if id != replaceID {
			for _, d := range app.spec.published {
				ids[d.EntityID] = true
			}
		}
	}
	for _, app := range additions {
		for _, d := range app.published {
			if ids[d.EntityID] {
				return fmt.Errorf("published entity ID %q is already registered", d.EntityID)
			}
			ids[d.EntityID] = true
		}
	}
	if len(ids) > maxPublishedEntities {
		return ErrBusy
	}
	return nil
}

func (a *appInstance) publishedValue(key string) (*mqttpublish.Entity, error) {
	if value := a.published[key]; value != nil {
		return value, nil
	}
	for _, d := range a.spec.published {
		if d.Key == key {
			if a.published == nil {
				a.published = map[string]*mqttpublish.Entity{}
			}
			value := &mqttpublish.Entity{Definition: d.Definition, Attributes: map[string]json.RawMessage{}}
			a.published[key] = value
			return value, nil
		}
	}
	return nil, fmt.Errorf("published entity %q is not declared by this app", key)
}

func (c *AppContext) publishedValue(key string) (*mqttpublish.Entity, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	a := c.runtime.apps[c.owner]
	if a == nil {
		return nil, errors.New("published entities require an app context")
	}
	return a.publishedValue(key)
}

// SetPublishedState changes the app's desired state. The MQTT worker sends the
// latest value at the end of the pending batch.
func (c *AppContext) SetPublishedState(key, state string) error {
	e, err := c.publishedValue(key)
	if err != nil {
		return err
	}
	if state == "" || utf8.RuneCountInString(state) > 255 || !utf8.ValidString(state) {
		return errors.New("published state must contain 1–255 characters")
	}
	if (e.Component == "binary_sensor" || e.Component == "switch") && state != "on" && state != "off" && state != "unknown" {
		return errors.New("published binary state must be on, off or unknown")
	}
	if !e.HasState || e.State != state {
		e.State, e.HasState = state, true
		c.runtime.scheduleMQTTBatch()
	}
	return nil
}

// SetPublishedAttribute sets a JSON attribute without changing the state.
func (c *AppContext) SetPublishedAttribute(key, name string, value any) error {
	e, err := c.publishedValue(key)
	if err != nil {
		return err
	}
	if name == "" || len(name) > 128 || !utf8.ValidString(name) {
		return errors.New("published attribute name must contain 1–128 bytes of UTF-8")
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return errors.New("published attribute must be a JSON value")
	}
	if string(e.Attributes[name]) == string(encoded) {
		return nil
	}
	attributes := maps.Clone(e.Attributes)
	attributes[name] = encoded
	if all, _ := json.Marshal(attributes); len(all) > maxPublishedAttributes {
		return errors.New("published attributes exceed 16 KiB")
	}
	e.Attributes = attributes
	c.runtime.scheduleMQTTBatch()
	return nil
}

// DeletePublishedAttribute removes one key from the next attributes snapshot.
func (c *AppContext) DeletePublishedAttribute(key, name string) error {
	e, err := c.publishedValue(key)
	if err != nil {
		return err
	}
	if _, ok := e.Attributes[name]; ok {
		delete(e.Attributes, name)
		c.runtime.scheduleMQTTBatch()
	}
	return nil
}

// SetPublishedTopic sets the payload for an additional declared state topic.
func (c *AppContext) SetPublishedTopic(key, role, payload string) error {
	e, err := c.publishedValue(key)
	if err != nil {
		return err
	}
	if len(payload) > 4096 {
		return errors.New("published topic payload exceeds 4 KiB")
	}
	for field, name := range e.Topics {
		if name == role && !strings.HasSuffix(field, "_command_topic") {
			if e.Extra == nil {
				e.Extra = map[string]string{}
			}
			if previous, exists := e.Extra[role]; !exists || previous != payload {
				e.Extra[role] = payload
				c.runtime.scheduleMQTTBatch()
			}
			return nil
		}
	}
	return fmt.Errorf("published state topic %q is not declared for %q", role, key)
}

const mqttBatchHandle TimerHandle = "mqtt-batch"
const mqttBatchWindow = 2 * time.Second

func (r *Runtime) scheduleMQTTBatch() {
	if !r.mqttSettings.Enabled || !r.status.Ready || r.supervisor.timers[mqttBatchHandle] != nil {
		return
	}
	// This single reserved supervisor timer shares the existing wheel without
	// competing with Home Assistant command timers for admission.
	timer := &r.mqttBatchTimer
	timer.info.Deadline = r.now().Add(mqttBatchWindow)
	timer.version++
	if err := r.arm(mqttBatchHandle, timer); err != nil {
		r.logLevel(slog.LevelError, "schedule MQTT batch: %v", err)
		return
	}
	r.supervisor.timers[mqttBatchHandle] = timer
}

func (r *Runtime) refreshMQTT() {
	r.cancelTimer(mqttBatchHandle)
	r.sendMQTTSnapshot()
}

func (r *Runtime) sendMQTTSnapshot() {
	snap := mqttpublish.Snapshot{Settings: r.mqttSettings, Ready: r.status.Ready}
	if snap.Settings.Enabled && snap.Ready {
		for _, a := range r.apps {
			for _, d := range a.spec.published {
				e := mqttpublish.Entity{Definition: d.Definition, Generation: a.generation, Active: a.initialized && a.err == ""}
				if value := a.published[d.Key]; value != nil && e.Active {
					e.State, e.HasState = value.State, value.HasState
					e.Attributes, e.Extra = maps.Clone(value.Attributes), maps.Clone(value.Extra)
				}
				snap.Entities = append(snap.Entities, e)
			}
		}
		sort.Slice(snap.Entities, func(i, j int) bool { return snap.Entities[i].EntityID < snap.Entities[j].EntityID })
	}
	// G1 is the only sender. Replace an unread batch if the broker is slow.
	select {
	case <-r.mqttUpdates:
	default:
	}
	r.mqttUpdates <- snap
}

func (r *Runtime) handleMQTTCommand(command mqttpublish.Command) {
	if !r.mqttSettings.Enabled || r.mqttSettings.Revision != command.SettingsRevision || !r.status.Ready ||
		!r.validOwner(command.Owner, command.Generation) || !r.ownerDispatchReady(command.Owner) {
		return
	}
	a := r.apps[command.Owner]
	for _, d := range a.spec.published {
		if d.Key == command.Key && d.onCommand != nil {
			r.invoke(command.Owner, command.Generation, func(c *AppContext) { d.onCommand(c, command.Role, command.Payload) })
			return
		}
	}
}
