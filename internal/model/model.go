package model

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Settings struct {
	Revision    int64  `json:"revision"`
	URL         string `json:"hass_url"`
	AccessToken string `json:"-"`
	Timezone    string `json:"timezone"`
}

type SettingsInput struct {
	ExpectedRevision int64   `json:"expected_revision"`
	URL              string  `json:"hass_url"`
	AccessToken      *string `json:"access_token,omitempty"`
	Timezone         string  `json:"timezone"`
}

type SettingsView struct {
	Revision        int64  `json:"revision"`
	AppliedRevision int64  `json:"applied_revision"`
	URL             string `json:"hass_url"`
	Timezone        string `json:"timezone"`
	TokenConfigured bool   `json:"token_configured"`
}

func (s Settings) View() SettingsView {
	return SettingsView{Revision: s.Revision, AppliedRevision: s.Revision, URL: s.URL, Timezone: s.Timezone, TokenConfigured: s.AccessToken != ""}
}

func (in SettingsInput) Candidate(previous Settings) (Settings, error) {
	s := Settings{Revision: previous.Revision, URL: strings.TrimRight(strings.TrimSpace(in.URL), "/"), Timezone: strings.TrimSpace(in.Timezone), AccessToken: previous.AccessToken}
	if in.AccessToken != nil {
		s.AccessToken = strings.TrimSpace(*in.AccessToken)
	}
	u, err := url.Parse(s.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return Settings{}, errors.New("enter an absolute HTTP(S) Home Assistant base URL without credentials, query or fragment")
	}
	if strings.HasSuffix(u.Path, "/api/websocket") {
		return Settings{}, errors.New("enter the server base URL, without /api/websocket")
	}
	if s.AccessToken == "" || strings.ContainsAny(s.AccessToken, "\r\n\t ") {
		return Settings{}, errors.New("a nonempty Home Assistant access token is required")
	}
	if s.Timezone == "" || s.Timezone == "Local" {
		return Settings{}, errors.New("an IANA timezone is required")
	}
	// The caller loads the IANA location before entering G1, since loading
	// timezone data may read files. Candidate itself only validates local data.
	return s, nil
}

var entityID = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z0-9_]+$`)

func ValidEntity(id string) bool { return len(id) <= 255 && entityID.MatchString(id) }

type Entity struct {
	ID   string `json:"entity_id"`
	Name string `json:"name"`
}

type State struct {
	EntityID   string         `json:"entity_id"`
	Value      string         `json:"value"`
	Attributes map[string]any `json:"attributes"`
	// HAContextID identifies the Home Assistant context of an observed state.
	HAContextID string    `json:"-"`
	Usable      bool      `json:"usable"`
	Revision    uint64    `json:"revision"`
	Session     uint64    `json:"session"`
	ReceivedAt  time.Time `json:"received_at"`
}

func (s State) Copy() State { s.Attributes = copyMap(s.Attributes); return s }
func copyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	r := make(map[string]any, len(m))
	for k, v := range m {
		r[k] = copyValue(v)
	}
	return r
}
func copyValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return copyMap(x)
	case []any:
		r := make([]any, len(x))
		for i, v := range x {
			r[i] = copyValue(v)
		}
		return r
	default:
		return v
	}
}

type Operation struct {
	Epoch      uint64          `json:"epoch,omitempty"`
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	Error      string          `json:"error,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
}

type Status struct {
	ExecutionEpoch            uint64     `json:"execution_epoch"`
	AutomationRestarts        uint64     `json:"automation_restarts_total"`
	RecoveryReason            string     `json:"recovery_reason,omitempty"`
	RecoveryPhase             string     `json:"recovery_phase"`
	LastRestartAt             *time.Time `json:"last_restart_at,omitempty"`
	LastRestartDuration       float64    `json:"last_restart_duration_seconds"`
	AppsRunning               int        `json:"apps_running"`
	AppsWaiting               int        `json:"apps_waiting"`
	AppsFailed                int        `json:"apps_failed"`
	RecoveryNotificationError string     `json:"recovery_notification_error,omitempty"`
	CommandsOutstanding       int        `json:"commands_outstanding"`
	CommandPayloadBytes       int        `json:"command_payload_bytes"`
	CommandsRejected          uint64     `json:"commands_rejected_total"`
	CommandsDiscarded         uint64     `json:"commands_discarded_total"`

	Phase              string     `json:"phase"`
	URL                string     `json:"hass_url"`
	Version            string     `json:"ha_version,omitempty"`
	TransportConnected bool       `json:"transport_connected"`
	Authenticated      bool       `json:"authenticated"`
	Ready              bool       `json:"ready"`
	SavedRevision      int64      `json:"saved_revision"`
	AppliedRevision    int64      `json:"applied_revision"`
	ConnectedAt        *time.Time `json:"connected_at,omitempty"`
	LastMessageAt      *time.Time `json:"last_message_at,omitempty"`
	LastHeartbeatAt    *time.Time `json:"last_heartbeat_at,omitempty"`
	LastError          string     `json:"last_error,omitempty"`
	StorageError       string     `json:"storage_error,omitempty"`
	ReconnectAttempt   int        `json:"reconnect_attempt"`
	Timezone           string     `json:"timezone"`
	LocalTime          string     `json:"local_time"`
	ActiveTimers       int        `json:"active_timers"`
	StateChanges       uint64     `json:"state_changes"`
	HAOffToOnEvents    uint64     `json:"ha_off_to_on_events_total"`
	HAServiceCalls     uint64     `json:"ha_service_calls_total"`
}
