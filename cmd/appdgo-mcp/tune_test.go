package main

import (
	"appdgo"
	"appdgo/apps/eventservice"
	"appdgo/apps/heatapp"
	"appdgo/apps/inverteracapp"
	"appdgo/apps/tunableplayground"
	"appdgo/internal/testsupport"
	"appdgo/internal/web"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type handlerTransport struct{ handler http.Handler }

func (transport handlerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Body == nil {
		request = request.Clone(request.Context())
		request.Body = http.NoBody
	}
	response := httptest.NewRecorder()
	transport.handler.ServeHTTP(response, request)
	return response.Result(), nil
}

func TestMCPTuning(t *testing.T) {
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "appdgo.sqlite")
	runtime, _ := testsupport.StartRuntime(t, db)
	for _, typ := range []appdgo.AppType{heatapp.Type(), inverteracapp.Type(), tunableplayground.Type(), eventservice.Type()} {
		if err := runtime.RegisterType(ctx, typ); err != nil {
			t.Fatal(err)
		}
	}
	create := func(id, name, typ, config string, ranges map[string]appdgo.SliderRange) {
		t.Helper()
		op, err := runtime.SaveInstance(ctx, appdgo.InstanceInput{
			ID: id, Name: name, Type: typ, RoomName: name, Tags: []string{"test"},
			Enabled: true, SliderRanges: ranges, Config: json.RawMessage(config),
		}, true)
		if err != nil {
			t.Fatal(err)
		}
		if result := testsupport.WaitOperation(t, runtime, op); result.Status != "completed" {
			t.Fatalf("create instance: %+v", result)
		}
	}
	create("hall-ac", "Hall AC", "heat-app", `{
		"switch":"switch.ac","input":"input_boolean.manual","enable":"input_boolean.enable","sensor_inside":"sensor.indoor",
		"default":"a","mode":"cool","half_band":1,"cool_a":24,"cool_b":25,"cool_c":26,"heat_a":22,"heat_b":21,"heat_c":20
	}`, map[string]appdgo.SliderRange{"cool_a": {Min: 20, Max: 25}})
	create("guest-ac", "Guest AC", "inverter-ac-app", `{
		"climate_entity":"climate.ac","input":"input_boolean.guest","enable":"input_boolean.guest_enable",
		"sensor_inside":"sensor.guest","sensor_outside":"sensor.outdoor","default":"comfort",
		"profiles":[{"name":"comfort","cool":{"midpoint":25,"half_band":1,"setpoint":24},
			"heat":{"midpoint":20,"half_band":1,"setpoint":21}}]
	}`, nil)
	create("demo-controls", "Guest Room Controls", "tunable-playground", `{}`, map[string]appdgo.SliderRange{"brightness": {Min: 50, Max: 80}})
	create("demo-events", "Demo Event Service", "event-service", `{"event_type":"demo_event","entity_id":"light.demo"}`, nil)

	handler := (&web.Server{Runtime: runtime, DatabasePath: db, AdminPassword: "test-password"}).Handler()
	connect := func(allowed ...string) *mcp.ClientSession {
		t.Helper()
		b := bridge{
			base: "http://127.0.0.1:8080", password: "test-password", allowed: allowed,
			http: &http.Client{Transport: handlerTransport{handler}},
		}
		clientTransport, serverTransport := mcp.NewInMemoryTransports()
		server, err := b.server().Connect(ctx, serverTransport, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { server.Close() })
		client, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, clientTransport, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.Close() })
		return client
	}
	readOnly := connect()
	tools, err := readOnly.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "apply_tune" || tool.Name == "apply_tunable" {
			t.Fatalf("%s is exposed without an allowlist", tool.Name)
		}
	}

	client := connect("hall-ac", "guest-ac", "demo-controls", "demo-events")
	call := func(tool string, args any, wantError string) *mcp.CallToolResult {
		t.Helper()
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if wantError == "" && result.IsError {
			t.Fatalf("%s failed: %+v", tool, result.Content)
		}
		if wantError != "" {
			body, _ := json.Marshal(result.Content)
			if !result.IsError || !strings.Contains(string(body), wantError) {
				t.Fatalf("%s: expected %q in error, got %s", tool, wantError, body)
			}
		}
		return result
	}

	call("preview_tune", previewInput{App: "AC automation", Direction: "warmer"}, "multiple AC automations")
	call("preview_tune", previewInput{App: "Guest AC", Direction: "warmer"}, "cooling or heating")
	tune := func(args previewInput) appliedTune {
		t.Helper()
		var preview tunePlan
		decodeResult(t, call("preview_tune", args, ""), &preview)
		if preview.Before != 24 || preview.After != 25 || preview.Unit != "°C" {
			t.Fatalf("unexpected preview: %+v", preview)
		}
		app, err := runtime.SavedInstance(ctx, preview.AppID)
		if err != nil || app.Revision != preview.Revision {
			t.Fatalf("preview changed the saved revision: %+v, %v", app, err)
		}
		input := applyInput{
			AppID: preview.AppID, Direction: preview.Direction, Revision: preview.Revision,
			Mode: preview.Mode, Profile: preview.Profile,
		}
		var applied appliedTune
		decodeResult(t, call("apply_tune", input, ""), &applied)
		if applied.Status != "saved" || applied.SavedRevision != preview.Revision+1 ||
			applied.AppliedRevision != applied.SavedRevision ||
			!strings.Contains(applied.Message, "24°C to 25°C") {
			t.Fatalf("unexpected result: %+v", applied)
		}
		call("apply_tune", input, "changed after the preview")
		return applied
	}
	hall := tune(previewInput{App: "Hall AC", Direction: "warmer"})
	if hall.Mode != "cool" || hall.Profile != "a" {
		t.Fatalf("unexpected Hall AC target: %+v", hall)
	}
	call("preview_tune", previewInput{App: "Hall AC", Direction: "warmer"}, "outside the slider range")
	guest := tune(previewInput{App: "Guest AC", Direction: "warmer", Mode: "cool"})
	if guest.Profile != "comfort" || !strings.Contains(guest.Message, "next time it starts") {
		t.Fatalf("unexpected Guest AC target: %+v", guest)
	}

	hallSaved, err := runtime.SavedInstance(ctx, "hall-ac")
	if err != nil {
		t.Fatal(err)
	}
	var hallConfig heatapp.Config
	if err := json.Unmarshal(hallSaved.Config, &hallConfig); err != nil {
		t.Fatal(err)
	}
	if hallConfig.CoolA != 25 || hallConfig.CoolB != 25 || hallConfig.CoolC != 26 ||
		hallConfig.HeatA != 22 || hallSaved.RoomName != "Hall AC" || len(hallSaved.Tags) != 1 ||
		hallSaved.SliderRanges["cool_a"].Max != 25 {
		t.Fatalf("unrelated configuration or settings changed: %+v, %+v", hallConfig, hallSaved)
	}

	t.Run("generic metadata search and tuning", func(t *testing.T) {
		var found appSearchResult
		decodeResult(t, call("list_apps", appSearch{Query: "guest room", Tag: "CONTROLS"}, ""), &found)
		if len(found.Apps) != 1 || found.Apps[0].ID != "demo-controls" || !found.Apps[0].CanTune {
			t.Fatalf("unexpected name and app type tag search: %+v", found)
		}
		decodeResult(t, call("list_apps", appSearch{Query: "hall", Tag: "test"}, ""), &found)
		if len(found.Apps) != 1 || found.Apps[0].ID != "hall-ac" {
			t.Fatalf("unexpected instance tag search: %+v", found)
		}
		call("list_tunables", tunableSearch{App: "test"}, "multiple apps match")
		var fields tunableList
		decodeResult(t, call("list_tunables", tunableSearch{App: "controls", Query: "brightness"}, ""), &fields)
		if len(fields.Tunables) != 1 {
			t.Fatalf("unexpected tunables: %+v", fields)
		}
		brightness := fields.Tunables[0]
		if brightness.Path != "/brightness" || brightness.Value != float64(60) || brightness.Unit != "%" ||
			brightness.Min == nil || *brightness.Min != 50 || brightness.Max == nil || *brightness.Max != 80 {
			t.Fatalf("unexpected brightness descriptor: %+v", brightness)
		}
		call("preview_tunable", previewTunableInput{App: "controls", Field: "/demo_entity", Value: "light.other"}, "no tunable matches")
		call("preview_tunable", previewTunableInput{App: "controls", Field: "Brightness", Value: 85}, "outside its configured range")
		call("preview_tunable", previewTunableInput{App: "controls", Field: "Brightness", Value: "70"}, "requires a value of type integer")
		call("preview_tunable", previewTunableInput{App: "controls", Field: "Preview mode", Value: "fast"}, "must be one of")
		call("preview_tunable", previewTunableInput{App: "guest-ac", Field: "AC setpoint", Value: 26}, "multiple tunables match")
		call("apply_tunable", applyTunableInput{AppID: "other-app", Path: "/brightness", Value: 70, Revision: 1}, "tuning is disabled")

		genericTune := func(app, field string, before, after any) {
			t.Helper()
			var preview tunablePlan
			decodeResult(t, call("preview_tunable", previewTunableInput{App: app, Field: field, Value: after}, ""), &preview)
			if preview.Before != before || preview.After != after || !preview.CanTune {
				t.Fatalf("unexpected generic preview: %+v", preview)
			}
			input := applyTunableInput{AppID: preview.AppID, Path: preview.Field, Value: preview.After, Revision: preview.Revision}
			var saved savedTunable
			decodeResult(t, call("apply_tunable", input, ""), &saved)
			if saved.Status != "saved" || saved.SavedRevision != preview.Revision+1 || saved.AppliedRevision != saved.SavedRevision {
				t.Fatalf("unexpected generic save: %+v", saved)
			}
			call("apply_tunable", input, "changed after the preview")
			input.Revision = saved.SavedRevision
			decodeResult(t, call("apply_tunable", input, ""), &saved)
			if saved.Status != "unchanged" || saved.SavedRevision != input.Revision {
				t.Fatalf("unexpected no-op save: %+v", saved)
			}
		}
		genericTune("controls", "Brightness", float64(60), float64(70))
		genericTune("controls", "Verbose preview", false, true)
		genericTune("controls", "Preview mode", "balanced", "eco")
		genericTune("guest-ac", "/profiles/0/cool/setpoint", float64(25), float64(26))

		var schedulePreview tunablePlan
		schedule := json.RawMessage(`{"rules":[{"start":{"d":1,"t":"18:00"},"end":{"d":1,"t":"20:00"},"mode":"evening"}]}`)
		decodeResult(t, call("preview_tunable", previewTunableInput{App: "demo-events", Field: "Additional schedule", Value: schedule}, ""), &schedulePreview)
		if schedulePreview.Apply != "restart" || schedulePreview.Before != nil {
			t.Fatalf("unexpected schedule preview: %+v", schedulePreview)
		}
		var scheduleSave savedTunable
		decodeResult(t, call("apply_tunable", applyTunableInput{
			AppID: schedulePreview.AppID, Path: schedulePreview.Field, Value: schedulePreview.After, Revision: schedulePreview.Revision,
		}, ""), &scheduleSave)
		if scheduleSave.Status != "restart_required" || scheduleSave.SavedRevision != schedulePreview.Revision+1 ||
			scheduleSave.AppliedRevision != schedulePreview.Revision {
			t.Fatalf("unexpected schedule save: %+v", scheduleSave)
		}

		demo, err := runtime.SavedInstance(ctx, "demo-controls")
		if err != nil {
			t.Fatal(err)
		}
		var config tunableplayground.Config
		if err := json.Unmarshal(demo.Config, &config); err != nil {
			t.Fatal(err)
		}
		if config.Brightness != 70 || config.Mode != "eco" || !config.Advanced.Verbose || config.Advanced.Retries != 2 || config.DemoEntity != "light.playground" {
			t.Fatalf("unexpected generic saved values: %+v", config)
		}
	})
}

func decodeResult(t *testing.T, result *mcp.CallToolResult, out any) {
	t.Helper()
	body, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, out); err != nil {
		t.Fatal(err)
	}
}
