package appdgo_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"appdgo"
	"appdgo/internal/storage"
	"appdgo/internal/web"
)

// A stateful app exercises the same typed-config assignment as a water monitor.
func tuningType(t *testing.T, factories *atomic.Int64) appdgo.AppType {
	t.Helper()
	typ, err := appdgo.LoadAppType([]byte(`
id: tuning
schema_version: 1
label: Tuning
description: Stateful configuration lifecycle test.
config_description: Tune a threshold without losing state.
fields:
  max_day: {type: integer, label: Daily limit, help: Water limit., required: true, default: 2000, minimum: 100, maximum: 3000, apply: live, ui: {widget: slider, step: 1}}
  input: {type: entity, label: Input, help: Observed input., required: true, apply: restart}
`), func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		var cfg struct {
			MaxDay int    `json:"max_day"`
			Input  string `json:"input"`
		}
		if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
			return appdgo.AppSpec{}, err
		}
		factories.Add(1)
		count := 0
		initializations := 0
		return appdgo.AppSpec{ID: id, ReadDependencies: []string{cfg.Input}, Initialize: func(c *appdgo.AppContext) error {
			initializations++
			_, err := c.ListenState(appdgo.StateSpec{Entity: cfg.Input}, func(*appdgo.AppContext, appdgo.StateChange) { count++ })
			return err
		}, PrepareConfig: func(raw json.RawMessage) (func(), error) {
			next := cfg
			if err := appdgo.DecodeConfig(raw, &next); err != nil {
				return nil, err
			}
			if next.MaxDay == 666 {
				return nil, errors.New("app rejected this value")
			}
			return func() { cfg = next }, nil
		}, HTTP: func(c *appdgo.AppContext, req appdgo.AppRequest) (appdgo.AppResponse, error) {
			if req.Method == "POST" && req.Path == "increment" {
				count++
			}
			return appdgo.JSONResponse(200, map[string]any{"count": count, "max_day": cfg.MaxDay, "input": cfg.Input, "initializations": initializations})
		}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return typ
}
func tuningStatus(t *testing.T, r *appdgo.Runtime, id string) map[string]any {
	t.Helper()
	response, err := r.RequestApp(context.Background(), id, appdgo.AppRequest{Method: "GET", Path: "status"})
	if err != nil {
		t.Fatal(err)
	}
	var status map[string]any
	if err = json.Unmarshal(response.Body, &status); err != nil {
		t.Fatal(err)
	}
	return status
}
func TestLiveConfigPendingRestartAndServiceRestore(t *testing.T) {
	ctx := context.Background()
	h := newHA(t, map[string]string{"sensor.first": "0", "sensor.second": "0"})
	path := filepath.Join(t.TempDir(), "config.sqlite")
	r, stop := startRuntime(t, path)
	var factories atomic.Int64
	if err := r.RegisterType(ctx, tuningType(t, &factories)); err != nil {
		t.Fatal(err)
	}
	save := func(id string, revision int64, max int, input string) {
		t.Helper()
		op, err := r.SaveInstance(ctx, appdgo.InstanceInput{ID: id, Type: "tuning", Name: id, Enabled: true, ExpectedRevision: revision, Config: json.RawMessage(`{"max_day":` + jsonNumber(max) + `,"input":"` + input + `"}`)}, revision == 0)
		if err != nil {
			t.Fatal(err)
		}
		if result := waitOp(t, r, op); result.Status != "completed" {
			t.Fatal(result)
		}
	}
	save("first", 0, 2000, "sensor.first")
	save("second", 0, 2000, "sensor.first")
	configure(t, r, h)
	waitFor(t, func() bool { s := snap(t, r); return len(s.Apps) == 2 && s.Apps[0].Ready && s.Apps[1].Ready })
	for _, id := range []string{"first", "second"} {
		if _, err := r.RequestApp(ctx, id, appdgo.AppRequest{Method: "POST", Path: "increment"}); err != nil {
			t.Fatal(err)
		}
	}
	save("first", 1, 1800, "sensor.first")
	status := tuningStatus(t, r, "first")
	if status["count"] != float64(1) || status["max_day"] != float64(1800) || status["initializations"] != float64(1) {
		t.Fatalf("live save replaced/reset app: %v", status)
	}
	if app := snap(t, r).Apps[0]; app.AppliedRevision != 2 || app.RestartRequired {
		t.Fatal(app)
	}
	// Both the restart field and threshold stay pending as one complete candidate.
	save("first", 2, 1700, "sensor.second")
	save("first", 3, 1600, "sensor.second")
	status = tuningStatus(t, r, "first")
	if status["max_day"] != float64(1800) || status["input"] != "sensor.first" {
		t.Fatalf("partial pending config applied: %v", status)
	}
	if app := snap(t, r).Apps[0]; !app.RestartRequired || app.AppliedRevision != 2 || app.Revision != 4 {
		t.Fatal(app)
	}
	if _, err := r.RestartInstance(ctx, "first", 3); !errors.Is(err, storage.ErrConflict) {
		t.Fatalf("stale restart accepted: %v", err)
	}
	// Exercise the HTTP endpoint, including its mutation protection.
	handler := (&web.Server{Runtime: r, ListenPort: "8080"}).Handler()
	req := httptest.NewRequest("POST", "http://localhost:8080/api/app-instances/first/restart", strings.NewReader(`{"expected_revision":4}`))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatal("restart bypassed mutation protection", w.Code)
	}
	req = httptest.NewRequest("POST", "http://localhost:8080/api/app-instances/first/restart", strings.NewReader(`{"expected_revision":4}`))
	req.Header.Set("X-AppdGo", "1")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	waitFor(t, func() bool { return snap(t, r).Apps[0].Ready })
	status = tuningStatus(t, r, "first")
	if status["count"] != float64(0) || status["max_day"] != float64(1600) || status["input"] != "sensor.second" {
		t.Fatal(status)
	}
	status = tuningStatus(t, r, "second")
	// Changing the dependency union replaces the HA session and restarts the group.
	if status["count"] != float64(0) || status["initializations"] != float64(1) {
		t.Fatalf("group recovery did not recreate the other app: %v", status)
	}
	// An extra edit pending restart is applied on full service restart.
	save("first", 4, 1500, "sensor.first")
	stop()
	restored, _ := startRuntime(t, path)
	if err := restored.RegisterType(ctx, tuningType(t, &factories)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { s := snap(t, restored); return len(s.Apps) == 2 && s.Apps[0].Ready })
	status = tuningStatus(t, restored, "first")
	if status["max_day"] != float64(1500) || status["input"] != "sensor.first" {
		t.Fatal(status)
	}
	if app := snap(t, restored).Apps[0]; app.RestartRequired || app.AppliedRevision != 5 {
		t.Fatal(app)
	}
}
func jsonNumber(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestConfigSaveFailureNeverAppliesAndSerializesLifecycle(t *testing.T) {
	ctx := context.Background()
	h := newHA(t, map[string]string{"sensor.first": "0"})
	path := filepath.Join(t.TempDir(), "failure.sqlite")
	r, _ := startRuntime(t, path)
	var factories atomic.Int64
	if err := r.RegisterType(ctx, tuningType(t, &factories)); err != nil {
		t.Fatal(err)
	}
	in := appdgo.InstanceInput{ID: "first", Type: "tuning", Name: "First", Enabled: true, Config: []byte(`{"input":"sensor.first"}`)}
	op, err := r.SaveInstance(ctx, in, true)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, op)
	configure(t, r, h)
	waitFor(t, func() bool { return snap(t, r).Apps[0].Ready })
	in.ExpectedRevision = 1
	in.Config = []byte(`{"input":"sensor.first","max_day":666}`)
	if _, err = r.SaveInstance(ctx, in, false); err == nil {
		t.Fatal("prepare error ignored")
	}
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Hold SQLite's write lock: admission must return while its worker is blocked.
	if _, err = db.DB.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	in.Config = []byte(`{"input":"sensor.first","max_day":1800}`)
	op, err = r.SaveInstance(ctx, in, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.RestartInstance(ctx, "first", 1); !errors.Is(err, appdgo.ErrBusy) {
		t.Fatal("restart raced a pending save", err)
	}
	if _, err = r.SaveInstance(ctx, in, false); !errors.Is(err, appdgo.ErrBusy) {
		t.Fatal("two simultaneous saves accepted", err)
	}
	if status := tuningStatus(t, r, "first"); status["max_day"] != float64(2000) {
		t.Fatal("applied before commit", status)
	}
	if _, err = db.DB.Exec(`CREATE TRIGGER reject_config BEFORE UPDATE ON app_instances BEGIN SELECT RAISE(ABORT,'test write failure'); END; COMMIT;`); err != nil {
		t.Fatal(err)
	}
	if result := waitOp(t, r, op); result.Status != "failed" {
		t.Fatal(result)
	}
	if status := tuningStatus(t, r, "first"); status["max_day"] != float64(2000) {
		t.Fatal("failed write applied", status)
	}
	if app := snap(t, r).Apps[0]; app.Revision != 1 || app.AppliedRevision != 1 || app.ConfigPending {
		t.Fatal(app)
	}
}

func TestConfigSchemaVersionMismatchDoesNotStartApp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "future.sqlite")
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = storage.SaveApp(db.DB, appdgo.AppConfig{ID: "future", Type: "tuning", Name: "Future", Enabled: true, SchemaVersion: 9, Config: []byte(`{"input":"sensor.first","max_day":2000}`)}, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	r, _ := startRuntime(t, path)
	var factories atomic.Int64
	if err = r.RegisterType(context.Background(), tuningType(t, &factories)); err != nil {
		t.Fatal(err)
	}
	app := snap(t, r).Apps[0]
	if app.Ready || !strings.Contains(app.Error, "schema version") || factories.Load() != 0 {
		t.Fatal(app)
	}
}

func TestRestartFencesOnlyItsOwnedTimer(t *testing.T) {
	ctx := context.Background()
	h := newHA(t, map[string]string{})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "timers.sqlite"))
	configure(t, r, h)
	fired := make(chan string, 4)
	typ := appdgo.AppType{ID: "timer-test", Name: "Timer", Description: "Timer ownership", ConfigDescription: "No configuration", New: func(id string, _ json.RawMessage) (appdgo.AppSpec, error) {
		return appdgo.AppSpec{ID: id, Initialize: func(c *appdgo.AppContext) error {
			_, err := c.RunIn(500*time.Millisecond, func(*appdgo.AppContext, appdgo.TimerEvent) { fired <- id })
			return err
		}}, nil
	}}
	if err := r.RegisterType(ctx, typ); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		op, err := r.SaveInstance(ctx, appdgo.InstanceInput{ID: id, Type: typ.ID, Name: id, Enabled: true, Config: []byte(`{}`)}, true)
		if err != nil {
			t.Fatal(err)
		}
		waitOp(t, r, op)
	}
	op, err := r.RestartInstance(ctx, "first", 1)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, op)
	counts := map[string]int{}
	waitFor(t, func() bool {
		for {
			select {
			case id := <-fired:
				counts[id]++
			default:
				return counts["first"] >= 1 && counts["second"] >= 1
			}
		}
	})
	time.Sleep(150 * time.Millisecond)
	select {
	case id := <-fired:
		t.Fatal("stale timer fired", id)
	default:
	}
	if counts["first"] != 1 || counts["second"] != 1 {
		t.Fatal(counts)
	}
}

func TestConfigCommitDuringRecoveryResolvesFreshInstance(t *testing.T) {
	ctx := context.Background()
	h := newHA(t, map[string]string{"sensor.first": "0", "sensor.second": "0"})
	path := filepath.Join(t.TempDir(), "commit-recovery.sqlite")
	r, _ := startRuntime(t, path)
	var factories atomic.Int64
	if err := r.RegisterType(ctx, tuningType(t, &factories)); err != nil {
		t.Fatal(err)
	}
	input := appdgo.InstanceInput{ID: "first", Type: "tuning", Name: "First", Enabled: true, Config: []byte(`{"input":"sensor.first","max_day":2000}`)}
	operation, err := r.SaveInstance(ctx, input, true)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, operation)
	configure(t, r, h)
	waitAppReady(t, r, "first")
	release, err := r.BlockSystemTestStorage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	input.ExpectedRevision = 1
	input.Config = []byte(`{"input":"sensor.first","max_day":1800}`)
	operation, err = r.SaveInstance(ctx, input, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	waitAppReady(t, r, "first")
	if got := tuningStatus(t, r, "first"); got["max_day"] != float64(2000) {
		t.Fatal("uncommitted change applied", got)
	}
	release()
	if result := waitOp(t, r, operation); result.Status != "completed" {
		t.Fatal(result)
	}
	if got := tuningStatus(t, r, "first"); got["max_day"] != float64(1800) {
		t.Fatal("commit targeted the discarded object", got)
	}
	input.ExpectedRevision = 2
	input.Config = []byte(`{"input":"sensor.second","max_day":1700}`)
	operation, err = r.SaveInstance(ctx, input, false)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, operation)
	if _, err = r.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	waitAppReady(t, r, "first")
	if got := tuningStatus(t, r, "first"); got["input"] != "sensor.first" || got["max_day"] != float64(1800) {
		t.Fatal("reconnect applied a pending structural edit", got)
	}
	app := snap(t, r).Apps[0]
	if app.AppliedRevision != 2 || app.Revision != 3 || !app.RestartRequired {
		t.Fatal("saved/applied revisions lost", app)
	}
}
