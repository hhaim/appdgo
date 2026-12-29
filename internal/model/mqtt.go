package model

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type MQTTSettings struct {
	Revision        int64  `json:"revision"`
	PublisherID     string `json:"-"`
	Enabled         bool   `json:"enabled"`
	Host            string `json:"host"`
	Port            int    `json:"port"`
	TLS             bool   `json:"tls"`
	Username        string `json:"username"`
	Password        string `json:"-"`
	DiscoveryPrefix string `json:"discovery_prefix"`
	BirthTopic      string `json:"birth_topic"`
}

type MQTTSettingsInput struct {
	ExpectedRevision int64   `json:"expected_revision"`
	Enabled          bool    `json:"enabled"`
	Host             string  `json:"host"`
	Port             int     `json:"port"`
	TLS              bool    `json:"tls"`
	Username         string  `json:"username"`
	Password         *string `json:"password"`
	DiscoveryPrefix  string  `json:"discovery_prefix"`
	BirthTopic       string  `json:"birth_topic"`
}

var mqttTopic = regexp.MustCompile(`^[a-zA-Z0-9_-]+(?:/[a-zA-Z0-9_-]+)*$`)
var brokerHostname = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*$`)

func DefaultMQTTSettings() MQTTSettings {
	return MQTTSettings{Port: 1883, DiscoveryPrefix: "homeassistant"}
}

func (in MQTTSettingsInput) Candidate(previous MQTTSettings) (MQTTSettings, error) {
	s := MQTTSettings{
		Revision: previous.Revision, PublisherID: previous.PublisherID,
		Enabled: in.Enabled, TLS: in.TLS, Host: strings.TrimSpace(in.Host), Port: in.Port,
		Username: strings.TrimSpace(in.Username), Password: previous.Password,
		DiscoveryPrefix: strings.TrimSpace(in.DiscoveryPrefix), BirthTopic: strings.TrimSpace(in.BirthTopic),
	}
	if in.Password != nil {
		s.Password = *in.Password
	}
	if s.Port == 0 {
		s.Port = 1883
		if s.TLS {
			s.Port = 8883
		}
	}
	if s.DiscoveryPrefix == "" {
		s.DiscoveryPrefix = "homeassistant"
	}
	if len(s.Host) > 253 || (s.Host != "" && net.ParseIP(s.Host) == nil && !brokerHostname.MatchString(s.Host)) {
		return MQTTSettings{}, errors.New("enter a broker hostname or IP address without a scheme or port")
	}
	if s.Port < 1 || s.Port > 65535 || (s.Enabled && s.Host == "") {
		return MQTTSettings{}, errors.New("MQTT publishing requires a broker host and a port from 1 to 65535")
	}
	if len(s.Username) > 256 || len(s.Password) > 4096 || strings.ContainsRune(s.Username, 0) {
		return MQTTSettings{}, errors.New("invalid MQTT credentials")
	}
	if len(s.DiscoveryPrefix) > 128 || !mqttTopic.MatchString(s.DiscoveryPrefix) ||
		len(s.BirthTopic) > 256 || (s.BirthTopic != "" && !mqttTopic.MatchString(s.BirthTopic)) {
		return MQTTSettings{}, errors.New("enter MQTT discovery and birth topics without wildcards or empty segments")
	}
	return s, nil
}

func (s MQTTSettings) BrokerURL() string {
	scheme := "tcp"
	if s.TLS {
		scheme = "ssl"
	}
	return (&url.URL{Scheme: scheme, Host: net.JoinHostPort(s.Host, strconv.Itoa(s.Port))}).String()
}

func (s MQTTSettings) HomeAssistantBirthTopic() string {
	if s.BirthTopic != "" {
		return s.BirthTopic
	}
	return "homeassistant/status"
}
