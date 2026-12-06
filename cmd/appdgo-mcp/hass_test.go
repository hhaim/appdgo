package main

import (
	"appdgo"
	"appdgo/internal/hass"
	"appdgo/internal/testsupport"
	"appdgo/internal/web"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	solarDomain  = "solaredge_modbus_multi"
	solarPower   = "sensor.solaredge_i1_ac_power"
	solarProblem = "binary_sensor.solaredge_i1_problem"
	solarStart   = "2026-12-05T05:00:00+02:00"
	solarEnd     = "2026-12-05T11:00:00+02:00"
)

func TestMCPHomeAssistantReadsSolarEdge(t *testing.T) {
	for _, variant := range []struct {
		name   string
		legacy bool
	}{{"websocket config entries", false}, {"REST config entries fallback", true}} {
		t.Run(variant.name, func(t *testing.T) {
			ha, restEntries := solarFixture(t, variant.legacy)
			handler := solarAppDGo(t, ha.URL)
			b := bridge{base: "http://127.0.0.1:8080", password: "fixture-admin", http: &http.Client{Transport: handlerTransport{handler}}}
			clientTransport, serverTransport := mcp.NewInMemoryTransports()
			ctx := t.Context()
			server, err := b.server().Connect(ctx, serverTransport, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			client, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, clientTransport, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			call := func(name string, args any, out any) {
				t.Helper()
				result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
				if err != nil || result.IsError {
					t.Fatalf("%s: %v, %+v", name, err, result)
				}
				data, _ := json.Marshal(result)
				if strings.Contains(string(data), testsupport.HAToken) {
					t.Fatal("MCP returned the HA token")
				}
				decodeResult(t, result, out)
			}

			var integrations hass.IntegrationsResult
			call("list_integrations", integrationInput{Query: "solaredge"}, &integrations)
			if len(integrations.Entries) != 1 || integrations.Entries[0].Domain != solarDomain {
				t.Fatalf("unexpected integration entries: %+v", integrations)
			}
			var inventory hass.InspectionResult
			call("inspect_integration", entityInput{Integration: solarDomain, Domains: []string{"sensor", "binary_sensor"}}, &inventory)
			if inventory.Total != 29 || len(inventory.Entities) != 29 || inventory.Enabled != 24 || inventory.Disabled != 5 || len(inventory.Devices) != 1 {
				t.Fatalf("unexpected SolarEdge inventory counts: %+v", inventory)
			}
			var matches hass.EntitiesResult
			call("search_entities", entityInput{EntryID: "solar-entry", Query: "apparent"}, &matches)
			if len(matches.Entities) != 1 || matches.Entities[0].Availability != "disabled" {
				t.Fatalf("disabled registry entry was lost: %+v", matches)
			}
			var states hass.StatesResult
			call("get_states", statesInput{EntityIDs: []string{solarPower, "sensor.missing"}}, &states)
			if len(states.States) != 2 || states.States[0].Availability != "no_live_state" || states.States[1].Value == nil || *states.States[1].Value != "0" || states.States[1].Unit != "W" {
				t.Fatalf("zero power or missing state was mishandled: %+v", states)
			}
			var history hass.HistoryResult
			args := historyInput{EntityIDs: []string{solarProblem, solarPower}, Start: solarStart, End: solarEnd, hassPage: hassPage{Limit: 2}}
			call("get_history", args, &history)
			if history.Total != 3 || !history.Truncated || history.NextOffset == nil || *history.NextOffset != 2 ||
				len(history.Items) != 2 || len(history.Items[0].Rows) != 2 || history.Items[0].Rows[0].Value != "on" || history.Items[0].Rows[1].Value != "off" {
				t.Fatalf("expected two binary state transitions and a next page: %+v", history)
			}
			args.Offset = *history.NextOffset
			history = hass.HistoryResult{}
			call("get_history", args, &history)
			if history.Truncated || history.NextOffset != nil || len(history.Items[1].Rows) != 1 || history.Items[1].Rows[0].Value != "1200" {
				t.Fatalf("expected the recorded power value on page two: %+v", history)
			}
			ids := make([]string, 0, len(inventory.Entities))
			enabled := make(map[string]bool, len(inventory.Entities))
			for _, entity := range inventory.Entities {
				ids = append(ids, entity.ID)
				enabled[entity.ID] = entity.Enabled
			}
			for batch := range slices.Chunk(ids, 16) {
				var all hass.HistoryResult
				call("get_history", historyInput{EntityIDs: batch, Start: solarStart, End: solarEnd}, &all)
				if all.Truncated || len(all.Items) != len(batch) {
					t.Fatalf("incomplete history batch: %+v", all)
				}
				for _, series := range all.Items {
					wantRows, found := enabled[series.ID]
					if !found || (len(series.Rows) > 0) != wantRows {
						t.Fatalf("unexpected history coverage for %s: %+v", series.ID, series.Rows)
					}
				}
			}
			if variant.legacy != (restEntries.Load() > 0) {
				t.Fatal("config entry fallback did not follow the HA command capability")
			}
		})
	}
}

func solarAppDGo(t *testing.T, haURL string) http.Handler {
	t.Helper()
	db := filepath.Join(t.TempDir(), "appdgo.sqlite")
	runtime, stop := testsupport.StartRuntime(t, db)
	token := testsupport.HAToken
	id, err := runtime.SaveSettings(t.Context(), appdgo.SettingsInput{URL: haURL, AccessToken: &token, Timezone: "Asia/Jerusalem"})
	if err != nil {
		t.Fatal(err)
	}
	if op := testsupport.WaitOperation(t, runtime, id); op.Status != "completed" {
		t.Fatalf("save HA settings: %+v", op)
	}
	stop()
	runtime, _ = testsupport.StartRuntime(t, db)
	return (&web.Server{Runtime: runtime, DatabasePath: db, AdminPassword: "fixture-admin"}).Handler()
}

func solarFixture(t *testing.T, legacy bool) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	entries := json.RawMessage(`[{"entry_id":"solar-entry","domain":"solaredge_modbus_multi","title":"SolarEdge","state":"loaded"},{"entry_id":"other","domain":"other","title":"Other","state":"loaded"}]`)
	devices := json.RawMessage(`[{"id":"inverter","name":"Solaredge I1","model":"SE15K","config_entries":["solar-entry"]}]`)
	states := json.RawMessage(`[
		{"entity_id":"sensor.solaredge_i1_ac_power","state":"0","attributes":{"unit_of_measurement":"W","private":"fake-ha-private-test-token"}},
		{"entity_id":"sensor.solaredge_i1_temperature","state":"unavailable"},
		{"entity_id":"binary_sensor.solaredge_i1_problem","state":"off"},
		{"entity_id":"sensor.live_only","state":"19"}]`)
	registry := []map[string]string{{"entity_id": "sensor.other", "platform": "other", "config_entry_id": "other"}}
	for _, name := range strings.Fields("ac_apparent_power ac_current ac_current_a ac_current_b ac_current_c ac_energy ac_frequency ac_power ac_power_factor ac_reactive_power ac_voltage_ab ac_voltage_an ac_voltage_bc ac_voltage_bn ac_voltage_ca ac_voltage_cn dc_current dc_power dc_voltage device last_update status status_vendor status_vendor_4 temperature version write_count") {
		entity := map[string]string{"entity_id": "sensor.solaredge_i1_" + name, "platform": solarDomain, "config_entry_id": "solar-entry", "device_id": "inverter"}
		switch name {
		case "ac_apparent_power", "ac_power_factor", "ac_reactive_power", "last_update", "status_vendor":
			entity["disabled_by"] = "integration"
		}
		registry = append(registry, entity)
	}
	for _, id := range []string{solarProblem, "binary_sensor.solaredge_i1_grid_status"} {
		registry = append(registry, map[string]string{"entity_id": id, "platform": solarDomain, "config_entry_id": "solar-entry", "device_id": "inverter"})
	}

	var restEntries atomic.Int64
	ha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/websocket" {
			upgrader := websocket.Upgrader{}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			conn.WriteJSON(map[string]string{"type": "auth_required", "ha_version": "2025.12.1"})
			var auth map[string]string
			if conn.ReadJSON(&auth) != nil || auth["access_token"] != testsupport.HAToken {
				conn.WriteJSON(map[string]string{"type": "auth_invalid"})
				return
			}
			conn.WriteJSON(map[string]string{"type": "auth_ok"})
			for {
				var request struct {
					ID   int    `json:"id"`
					Type string `json:"type"`
				}
				if conn.ReadJSON(&request) != nil {
					return
				}
				response := map[string]any{"id": request.ID, "type": "result", "success": true}
				switch request.Type {
				case "config_entries/get":
					if legacy {
						response["success"] = false
						response["error"] = map[string]string{"code": "unknown_command"}
					} else {
						response["result"] = entries
					}
				case "config/entity_registry/list":
					response["result"] = registry
				case "config/device_registry/list":
					response["result"] = devices
				case "get_states":
					response["result"] = states
				case "ping":
					response["type"] = "pong"
				}
				if conn.WriteJSON(response) != nil {
					return
				}
			}
		}
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+testsupport.HAToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/api/config/config_entries/entry":
			restEntries.Add(1)
			w.Write(entries)
		case r.URL.Path == "/api/states/"+solarPower:
			w.Write([]byte(`{"entity_id":"sensor.solaredge_i1_ac_power","state":"0","attributes":{"unit_of_measurement":"W"}}`))
		case strings.HasPrefix(r.URL.Path, "/api/history/period/"):
			query := r.URL.Query()
			if query.Get("filter_entity_id") == "" || query.Get("end_time") != solarEnd ||
				query.Get("significant_changes_only") != "0" || !query.Has("skip_initial_state") || !query.Has("minimal_response") {
				http.Error(w, "incorrect history query", http.StatusBadRequest)
				return
			}
			var groups = make([][]map[string]string, 0)
			for _, id := range strings.Split(query.Get("filter_entity_id"), ",") {
				for _, entity := range registry {
					if entity["entity_id"] != id || entity["disabled_by"] != "" {
						continue
					}
					rows := []map[string]string{{"entity_id": id, "state": "1200", "last_changed": "2026-12-05T09:00:00+02:00"}}
					if id == solarProblem {
						rows = []map[string]string{
							{"entity_id": id, "state": "on", "last_changed": "2026-12-05T06:10:00+02:00"},
							{"state": "off", "last_updated": "2026-12-05T06:14:00+02:00"},
						}
					}
					groups = append(groups, rows)
				}
			}
			json.NewEncoder(w).Encode(groups)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ha.Close)
	return ha, &restEntries
}
