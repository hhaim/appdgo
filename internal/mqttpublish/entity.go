package mqttpublish

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"appdgo/internal/model"
)

type Definition struct {
	Owner, Key, Component, EntityID, Name string
	Discovery                             json.RawMessage
	Topics                                map[string]string
	Command                               bool
}

type Entity struct {
	Definition
	Generation uint64
	Active     bool
	HasState   bool
	State      string
	Attributes map[string]json.RawMessage
	Extra      map[string]string
}

type Snapshot struct {
	Settings model.MQTTSettings
	Ready    bool
	Entities []Entity
}

type Command struct {
	SettingsRevision int64
	Owner, Key, Role string
	Generation       uint64
	Payload          string
}

type message struct{ topic, payload string }

func publisherTopic(s model.MQTTSettings) string { return "appdgo/" + s.PublisherID }

func (d Definition) base(s model.MQTTSettings) string {
	return publisherTopic(s) + "/" + d.Owner + "/" + d.Key
}

func (d Definition) uniqueID(s model.MQTTSettings) string {
	return s.PublisherID + "_" + strconv.Itoa(len(d.Owner)) + "_" + d.Owner + "_" + d.Key
}

func (d Definition) discoveryTopic(s model.MQTTSettings) string {
	return s.DiscoveryPrefix + "/" + d.Component + "/" + d.uniqueID(s) + "/config"
}

func (d Definition) commandRoles() []string {
	if !d.Command {
		return nil
	}
	roles := []string{"command"}
	for field, role := range d.Topics {
		if strings.HasSuffix(field, "_command_topic") {
			roles = append(roles, role)
		}
	}
	sort.Strings(roles)
	return roles
}

func (d Definition) messages(s model.MQTTSettings, e Entity) []message {
	base := d.base(s)
	var config map[string]any
	_ = json.Unmarshal(d.Discovery, &config) // validated before registration
	if config == nil {
		config = map[string]any{}
	}
	config["unique_id"] = d.uniqueID(s)
	config["default_entity_id"] = d.EntityID
	config["name"] = d.Name
	config["qos"] = 1
	config["availability_mode"] = "all"
	config["availability"] = []map[string]string{{"topic": publisherTopic(s) + "/status"}, {"topic": base + "/status"}}
	config["state_topic"] = base + "/state"
	config["json_attributes_topic"] = base + "/attributes"
	if d.Command {
		config["command_topic"] = base + "/command"
		config["retain"] = false
	}
	if d.Component == "switch" {
		config["optimistic"] = false
	}
	state := e.State
	if d.Component == "binary_sensor" || d.Component == "switch" {
		for _, v := range []string{"on", "off"} {
			field := "payload_" + v
			payload, ok := config[field].(string)
			if !ok || payload == "" {
				payload, config[field] = v, v
			}
			if e.State == v {
				state = payload
			}
		}
	}
	combined := d.Component == "sensor" || d.Component == "binary_sensor" || d.Component == "switch"
	if d.Component == "device_tracker" {
		if payload, ok := config["payload_"+state].(string); ok && (state == "home" || state == "not_home") {
			state = payload
		}
	}
	if !e.HasState {
		state = ""
	}
	attributes := e.Attributes
	if attributes == nil {
		attributes = map[string]json.RawMessage{}
	}
	var values []message
	if combined {
		config["json_attributes_topic"] = base + "/state"
		config["json_attributes_template"] = "{{ value_json.attributes | tojson }}"
		if _, ok := config["value_template"]; !ok {
			config["value_template"] = "{{ value_json.state }}"
		}
		if !e.HasState || e.State == "unknown" {
			state = "None"
		}
		payload, _ := json.Marshal(map[string]any{"state": state, "attributes": attributes})
		values = []message{{base + "/state", string(payload)}}
	} else {
		attr, _ := json.Marshal(attributes)
		values = []message{{base + "/state", state}, {base + "/attributes", string(attr)}}
	}
	var extra []message
	for field, role := range d.Topics {
		config[field] = base + "/" + role
		if value, ok := e.Extra[role]; ok {
			extra = append(extra, message{base + "/" + role, value})
		}
	}
	availability := "offline"
	if e.Active && (e.HasState || len(e.Extra) > 0 || d.Component == "button") {
		availability = "online"
	}
	encoded, _ := json.Marshal(config)
	msg := []message{{d.discoveryTopic(s), string(encoded)}}
	if availability == "offline" {
		msg = append(msg, message{base + "/status", availability})
	}
	msg = append(msg, values...)
	msg = append(msg, extra...)
	if availability == "online" {
		msg = append(msg, message{base + "/status", availability})
	}
	return msg
}
