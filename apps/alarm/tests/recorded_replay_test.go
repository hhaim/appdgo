package alarm_test

import (
	"appdgo"
	"appdgo/apps/alarm"
	"appdgo/internal/testsupport"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

type recordedReplayRequest struct {
	InstanceYAML, InstanceID, Timezone, Output string
	Start, End                                 time.Time
	Samples                                    []struct {
		At            time.Time
		Entity, Value string
	}
}

type recordedFrame struct {
	At          time.Time `json:"at"`
	Mode        string    `json:"mode"`
	DayArmed    bool      `json:"day_armed"`
	NightArmed  bool      `json:"night_armed"`
	Phase       string    `json:"phase"`
	AlertPolicy string    `json:"alert_policy,omitempty"`
	Presence    *struct {
		State  string `json:"state"`
		People []struct {
			Name    string `json:"name"`
			Initial string `json:"initial"`
		} `json:"people,omitempty"`
	} `json:"presence,omitempty"`
	Policies           map[string]json.RawMessage `json:"policies,omitempty"`
	Decision           json.RawMessage            `json:"decision,omitempty"`
	MotionConfirmation json.RawMessage            `json:"motion_confirmation"`
	ZonesOn            []string                   `json:"zones_on"`
	Bell               bool                       `json:"bell"`
	Siren              bool                       `json:"siren"`
}

// TestRecordedAlarmReplay is the local runner used by work/alarm-replay/replay.py.
// A temporary SQLite database and a fake Home Assistant receive every command.
func TestRecordedAlarmReplay(t *testing.T) {
	requestPath := os.Getenv("APPDGO_ALARM_REPLAY_REQUEST")
	if requestPath == "" {
		t.Skip("run through work/alarm-replay/replay.py with an instance YAML")
	}
	var request recordedReplayRequest
	raw, err := os.ReadFile(requestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		t.Fatal(err)
	}
	cfg, input := replayInstance(t, request)
	states := map[string]string{cfg.Policy.Household: "unknown", cfg.Policy.Outputs.Bell: "off", cfg.Policy.Outputs.Siren: "off"}
	if cfg.Policy.SabathAware {
		states[appdgo.HebcalEntity] = "unknown"
	}
	if cfg.Policy.StateEntity != "" {
		states[cfg.Policy.StateEntity] = "{}"
	}
	for _, person := range cfg.Policy.People {
		states[person] = "unknown"
	}
	for _, mask := range cfg.Policy.Masks {
		states[mask.Entity] = "off"
	}
	for _, zone := range cfg.Zones {
		for _, pir := range zone.PIRs {
			states[pir] = "unknown"
		}
	}
	base := request.Start
	for _, sample := range request.Samples {
		if _, watched := states[sample.Entity]; watched && sample.At.Before(base) {
			base = sample.At
		}
	}
	ha := testsupport.NewHA(t, states)
	for _, person := range cfg.Policy.People {
		_, id, _ := strings.Cut(person, ".")
		ha.SetAttributes(person, map[string]any{"friendly_name": strings.ReplaceAll(strings.TrimPrefix(id, "person_"), "_", " ")})
	}
	// Give startup reconciliation virtual time before delivering any recorded observations.
	h, _ := testsupport.StartSystemHarness(t, filepath.Join(t.TempDir(), "alarm-replay.sqlite"), base.Add(-10*time.Second), ha)
	ctx := t.Context()
	if err := h.Runtime.RegisterType(ctx, alarm.Type()); err != nil {
		t.Fatal(err)
	}
	op, err := h.Runtime.SaveInstance(ctx, input, true)
	if err != nil {
		t.Fatal(err)
	}
	waitCompleted(t, h.Runtime, op)
	testsupport.Connect(t, h.Runtime, ha, request.Timezone)
	testsupport.WaitAppReady(t, h.Runtime, input.ID)
	h.SuspendKeepalive()
	var at time.Time
	testsupport.WaitFor(t, func() bool {
		h.Advance(100*time.Millisecond, true)
		status := testsupport.ReadAppStatus[recordedFrame](t, h.Runtime, input.ID)
		at = status.At
		if !at.Before(base) {
			t.Fatal("alarm initialization exceeded the replay startup interval")
		}
		return status.Phase != "waiting_for_inputs"
	})

	var rows []recordedFrame
	capture := func() {
		frame := testsupport.ReadAppStatus[recordedFrame](t, h.Runtime, input.ID)
		if frame.At.Before(request.Start) || frame.At.After(request.End) {
			return
		}
		frame.ZonesOn = []string{}
		for id, zone := range cfg.Zones {
			for _, pir := range zone.PIRs {
				if states[pir] == "on" {
					frame.ZonesOn = append(frame.ZonesOn, id)
					break
				}
			}
		}
		slices.Sort(frame.ZonesOn)
		frame.Bell, frame.Siren = ha.State(cfg.Policy.Outputs.Bell) == "on", ha.State(cfg.Policy.Outputs.Siren) == "on"
		if len(rows) > 0 {
			previous := rows[len(rows)-1]
			previous.At = frame.At
			if reflect.DeepEqual(previous, frame) && !frame.At.Equal(request.End) {
				return
			}
			if reflect.DeepEqual(rows[len(rows)-1], frame) {
				return
			}
		}
		rows = append(rows, frame)
	}
	advance := func(target time.Time) {
		t.Helper()
		if err := h.Clock.Advance(ctx, target.Sub(at), func() {
			testsupport.WaitFor(t, func() bool {
				_, pending, err := h.Clock.Resources(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return pending == 0
			})
			capture()
		}); err != nil {
			t.Fatal(err)
		}
		at = target
	}
	capture()
	for _, sample := range request.Samples {
		if sample.At.After(request.End) {
			break
		}
		if !replayInput(cfg, states, sample.Entity) || states[sample.Entity] == sample.Value {
			continue
		}
		if at.Before(request.Start) && !sample.At.Before(request.Start) {
			advance(request.Start)
		}
		advance(sample.At)
		states[sample.Entity] = sample.Value
		h.SetObservedState(sample.Entity, sample.Value)
		capture()
	}
	if at.Before(request.Start) {
		advance(request.Start)
	}
	advance(request.End)
	capture()
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(request.Output, data, 0600); err != nil {
		t.Fatal(err)
	}
}

type replayAlarmConfig struct {
	Zones  map[string]struct{ PIRs []string }
	Policy struct {
		Household   string
		People      []string
		SabathAware bool   `json:"Sabath_aware"`
		StateEntity string `json:"state_entity"`
		Outputs     struct{ Bell, Siren string }
		Masks       []struct{ Entity string }
	}
}

func replayInput(cfg replayAlarmConfig, states map[string]string, entity string) bool {
	_, watched := states[entity]
	return watched && entity != cfg.Policy.Outputs.Bell && entity != cfg.Policy.Outputs.Siren && entity != cfg.Policy.StateEntity
}

func replayInstance(t *testing.T, request recordedReplayRequest) (replayAlarmConfig, appdgo.InstanceInput) {
	t.Helper()
	var doc struct {
		Instances []struct {
			ID, Name, Type string
			Schema         int `yaml:"schema_version"`
			Config         map[string]any
		}
	}
	raw, err := os.ReadFile(request.InstanceYAML)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, instance := range doc.Instances {
		if instance.ID != request.InstanceID || instance.Type != "alarm" {
			continue
		}
		instance.Config["notifications"] = map[string]bool{}
		data, err := json.Marshal(instance.Config)
		if err != nil {
			t.Fatal(err)
		}
		var cfg replayAlarmConfig
		if err := json.Unmarshal(data, &cfg); err != nil {
			t.Fatal(err)
		}
		return cfg, appdgo.InstanceInput{ID: instance.ID, Name: instance.Name, Type: instance.Type,
			SchemaVersion: instance.Schema, Enabled: true, Config: data}
	}
	t.Fatalf("no alarm instance %q in %s", request.InstanceID, request.InstanceYAML)
	return replayAlarmConfig{}, appdgo.InstanceInput{}
}
