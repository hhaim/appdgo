package appdgo_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"appdgo"
	"appdgo/internal/testsupport"
)

func TestMQTTHeatIndexThroughHomeAssistant(t *testing.T) {
	hassURL, tokenFile, mqttAddress := os.Getenv("APPDGO_TEST_MQTT_HASS_URL"), os.Getenv("APPDGO_TEST_MQTT_HASS_TOKEN_FILE"), os.Getenv("APPDGO_TEST_MQTT_BROKER")
	if hassURL == "" || tokenFile == "" || mqttAddress == "" {
		t.Skip("requires a disposable Home Assistant instance with MQTT and Recorder")
	}
	secret, err := os.ReadFile(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(secret))
	host, portText, err := net.SplitHostPort(mqttAddress)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	r, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "appdgo.sqlite"))
	const heatID = "sensor.appd_heat_index_neta"
	const switchID = "switch.appd_heat_flag"
	const binaryID = "binary_sensor.appd_heat_active"
	const trackerID = "device_tracker.appd_heat_tracker"
	changes := make(chan appdgo.StateSnapshot, 128)
	if err := testsupport.RegisterApp(r, ctx, appdgo.AppSpec{
		ID:                               "app2",
		ReadDependencies:                 []string{heatID, switchID, binaryID, trackerID},
		AllowUnavailableReadDependencies: []string{heatID, switchID, binaryID, trackerID},
		Initialize: func(c *appdgo.AppContext) error {
			for _, id := range []string{heatID, switchID, binaryID, trackerID} {
				if _, err := c.ListenState(appdgo.StateSpec{Entity: id, Attribute: "all"}, func(_ *appdgo.AppContext, change appdgo.StateChange) {
					if change.New.Usable {
						changes <- change.New
					}
				}); err != nil {
					return err
				}
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := testsupport.RegisterApp(r, ctx, appdgo.AppSpec{
		ID: "heat",
		PublishedEntities: []appdgo.PublishedEntitySpec{
			{Key: "index_neta", Component: "sensor", Name: "Heat Index Neta", Discovery: map[string]any{"device_class": "temperature", "unit_of_measurement": "°C"}},
			{Key: "active", Component: "binary_sensor", Name: "Heat Active"},
			{Key: "tracker", Component: "device_tracker", Name: "Heat Tracker", Discovery: map[string]any{"source_type": "router"}},
			{Key: "flag", Component: "switch", Name: "Heat Flag", OnCommand: func(c *appdgo.AppContext, role, payload string) {
				if role == "command" {
					if err := c.SetPublishedState("flag", payload); err != nil {
						c.LogError("publish switch confirmation", err)
					}
				}
			}},
		},
		Initialize: func(c *appdgo.AppContext) error {
			for _, v := range [][2]string{{"flag", "off"}, {"active", "on"}, {"tracker", "home"}} {
				if err := c.SetPublishedState(v[0], v[1]); err != nil {
					return err
				}
			}
			return nil
		},
		HTTP: func(c *appdgo.AppContext, req appdgo.AppRequest) (appdgo.AppResponse, error) {
			var sample struct{ Value, SampledAt string }
			if err := json.Unmarshal(req.Body, &sample); err != nil {
				return appdgo.AppResponse{}, err
			}
			if sample.Value != "" {
				if err := c.SetPublishedState("index_neta", sample.Value); err != nil {
					return appdgo.AppResponse{}, err
				}
			}
			if err := c.SetPublishedAttribute("index_neta", "sampled_at", sample.SampledAt); err != nil {
				return appdgo.AppResponse{}, err
			}
			return appdgo.AppResponse{Status: 200, Body: json.RawMessage(`{}`)}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if r.StopApp(ctx, "heat") != nil {
			return
		}
		for ctx.Err() == nil {
			if code, _ := hassRequest(t, ctx, hassURL, token, http.MethodGet, "/api/states/"+heatID, ""); code == 404 {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	id, err := r.SaveSettings(ctx, appdgo.SettingsInput{URL: hassURL, AccessToken: &token, Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if op := testsupport.WaitOperation(t, r, id); op.Status != "completed" {
		t.Fatalf("save HA settings: %+v", op)
	}
	testsupport.WaitAppReady(t, r, "app2")
	testsupport.WaitAppReady(t, r, "heat")
	id, err = r.SaveMQTTSettings(ctx, appdgo.MQTTSettingsInput{Enabled: true, Host: host, Port: port})
	if err != nil {
		t.Fatal(err)
	}
	if op := testsupport.WaitOperation(t, r, id); op.Status != "completed" {
		t.Fatalf("save MQTT settings: %+v", op)
	}
	testsupport.WaitFor(t, func() bool {
		settings, err := r.MQTTSettings(ctx)
		return err == nil && settings.Status.Phase == "connected" && settings.Status.AppliedRevision == settings.Revision
	})
	seen := map[string]string{}
	for seen[binaryID] != "on" || seen[trackerID] != "home" || seen[switchID] != "off" {
		select {
		case state := <-changes:
			seen[state.EntityID] = state.Value
		case <-ctx.Done():
			t.Fatalf("app2 did not receive the initial Home Assistant state changes: %v", seen)
		}
	}
	sample := func(value, at string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"Value": value, "SampledAt": at})
		if _, err := r.RequestApp(ctx, "heat", appdgo.AppRequest{Method: http.MethodPost, Path: "sample", Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	const sampledAt = "2026-12-29T05:43:40.629866067Z"
	const nextSample = "2026-12-29T05:43:43.629866067Z"
	started := time.Now()
	sample("26.1", "previous-sample")
	time.Sleep(300 * time.Millisecond)
	sample("26.5", sampledAt)
	heatSeen := false
	for !heatSeen {
		select {
		case state := <-changes:
			if state.EntityID != heatID {
				continue
			}
			if state.Value != "26.5" || state.Attributes["sampled_at"] != sampledAt {
				t.Fatalf("app2 received an intermediate or incomplete sample: %+v", state)
			}
			if time.Since(started) < 1900*time.Millisecond {
				t.Fatal("sample reached app2 before the batch window elapsed")
			}
			if state.Attributes["friendly_name"] != "Heat Index Neta" || state.Attributes["unit_of_measurement"] != "°C" {
				t.Fatalf("unexpected sensor metadata: %+v", state.Attributes)
			}
			heatSeen = true
		case <-ctx.Done():
			t.Fatal("app2 did not receive the Heat Index change from Home Assistant")
		}
	}
	t.Log("app2 received the batched 26.5 °C sample with its timestamp over the Home Assistant WebSocket")
	sample("", nextSample)
	code, body := hassRequest(t, ctx, hassURL, token, http.MethodPost, "/api/services/switch/turn_on", `{"entity_id":"`+switchID+`"}`)
	if code != http.StatusOK {
		t.Fatalf("switch turn_on response %d: %s", code, body)
	}
	attributeSeen, commandSeen := false, false
	for !attributeSeen || !commandSeen {
		select {
		case state := <-changes:
			attributeSeen = attributeSeen || (state.EntityID == heatID && state.Value == "26.5" && state.Attributes["sampled_at"] == nextSample)
			commandSeen = commandSeen || (state.EntityID == switchID && state.Value == "on")
		case <-ctx.Done():
			t.Fatalf("missing attribute-only update or switch confirmation: attribute=%t switch=%t", attributeSeen, commandSeen)
		}
	}
	path := "/api/history/period/" + started.Add(-time.Second).UTC().Format(time.RFC3339) + "?filter_entity_id=" + heatID
	for {
		code, body := hassRequest(t, ctx, hassURL, token, http.MethodGet, path, "")
		var series [][]struct{ State string }
		found := false
		if code == http.StatusOK && json.Unmarshal(body, &series) == nil {
			for _, rows := range series {
				for _, row := range rows {
					if row.State == "26.1" {
						t.Fatal("Recorder contains an intermediate, unflushed value")
					}
					found = found || row.State == "26.5"
				}
			}
		}
		if found {
			t.Log("Home Assistant Recorder returned the final 26.5 value")
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("missing Recorder sample, last response %d: %s", code, body)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func hassRequest(t *testing.T, ctx context.Context, base, token, method, path, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, data
}
