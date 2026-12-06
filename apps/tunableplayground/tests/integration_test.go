package tunableplayground_test

import (
	"appdgo"
	"appdgo/apps/tunableplayground"
	"appdgo/internal/testsupport"
	"appdgo/internal/web"
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlaygroundDefaultsLiveValuesAndImmutableDefinition(t *testing.T) {
	ctx := context.Background()
	h := testsupport.NewHA(t, map[string]string{})
	r, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "playground.sqlite"))
	typ := tunableplayground.Type()
	if err := r.RegisterType(ctx, typ); err != nil {
		t.Fatal(err)
	}
	definition, err := r.AppTypes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	typ.Tags[0] = "caller mutation"
	typ.Fields[0].Default = 999
	in := appdgo.InstanceInput{ID: "playground", Type: "tunable-playground", Name: "Playground", Enabled: true, Config: json.RawMessage(`{}`)}
	save := func(create bool) {
		t.Helper()
		op, err := r.SaveInstance(ctx, in, create)
		if err != nil {
			t.Fatal(err)
		}
		if result := testsupport.WaitOperation(t, r, op); result.Status != "completed" {
			t.Fatal(result)
		}
	}
	save(true)
	testsupport.Configure(t, r, h)
	testsupport.WaitFor(t, func() bool {
		return len(testsupport.Snapshot(t, r).Apps) == 1 && testsupport.Snapshot(t, r).Apps[0].Ready
	})
	status := testsupport.ReadAppStatus[map[string]any](t, r, in.ID)
	if status["brightness"] != float64(60) || status["active"] != true || status["quiet"] != false || status["temperature"] != 22.5 {
		t.Fatal("typed defaults were not materialized", status)
	}
	status["brightness"], status["active"], status["temperature"] = 0, false, 18.5
	status["mode"], status["message"], status["repeats"] = "eco", "Local demo", 7
	status["weekly_schedule"] = map[string]any{"rules": []any{map[string]any{"start": map[string]any{"d": 7, "t": "23:30"}, "end": map[string]any{"d": 1, "t": "01:00"}, "mode": "night value"}}}
	in.Config, _ = json.Marshal(status)
	in.ExpectedRevision = 1
	save(false)
	current := testsupport.ReadAppStatus[map[string]any](t, r, in.ID)
	if current["brightness"] != float64(0) || current["active"] != false || current["repeats"] != float64(7) || testsupport.Snapshot(t, r).Apps[0].RestartRequired {
		t.Fatal("live values were not applied", current)
	}
	rules := current["weekly_schedule"].(map[string]any)["rules"].([]any)
	if rules[0].(map[string]any)["mode"] != "night value" {
		t.Fatal("schedule string value was lost", rules)
	}
	for _, invalid := range []struct {
		field string
		value any
	}{
		{"brightness", 1.5}, {"repeats", 11}, {"active", "yes"}, {"repeats", 2.5}, {"mode", "unknown"}, {"description", "mutate the type"},
	} {
		candidate := map[string]any{}
		for key, value := range status {
			candidate[key] = value
		}
		candidate[invalid.field] = invalid.value
		in.Config, _ = json.Marshal(candidate)
		in.ExpectedRevision = 2
		if _, err := r.SaveInstance(ctx, in, false); err == nil {
			t.Fatal("invalid instance value accepted", invalid.field)
		}
	}
	if h.ServiceCount.Load() != 0 || h.FireCount.Load() != 0 || len(testsupport.Snapshot(t, r).Entities) != 0 {
		t.Fatal("playground generated external work or entity observations")
	}
	metrics, err := r.Metrics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(metrics, "appdgo_app_playground_live_config_updates_total{app=\"playground\",app_type=\"tunable-playground\"} 1\n") {
		t.Fatalf("expected one applied configuration update, got:\n%s", metrics)
	}
	req := httptest.NewRequest("PUT", "http://127.0.0.1:8080/api/app-types", strings.NewReader(`{"description":"changed"}`))
	req.Header.Set("X-AppdGo", "1")
	w := httptest.NewRecorder()
	(&web.Server{Runtime: r}).Handler().ServeHTTP(w, req)
	if w.Code != 405 {
		t.Fatal("type definitions accepted a mutation", w.Code)
	}
	after, err := r.AppTypes(ctx)
	if err != nil || string(after) != string(definition) {
		t.Fatal("instance edits changed the type definition", err)
	}
}
