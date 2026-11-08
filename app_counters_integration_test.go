package appdgo_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"appdgo"
	"appdgo/internal/web"
)

func TestDynamicCountersExportIsolationAndLifecycle(t *testing.T) {
	h := newHA(t, map[string]string{})
	r, _ := startRuntime(t, filepath.Join(t.TempDir(), "counts.sqlite"))
	configure(t, r, h)
	var initialized atomic.Int32
	makeSpec := func(id string) appdgo.AppSpec {
		return appdgo.AppSpec{ID: id, Initialize: func(c *appdgo.AppContext) error {
			if err := c.AddCount("cache_reads_total", "App cache reads."); err != nil {
				return err
			}
			initialized.Add(1)
			return nil
		}, HTTP: func(c *appdgo.AppContext, req appdgo.AppRequest) (appdgo.AppResponse, error) {
			if err := c.Inc("cache_reads_total", 2); err != nil {
				return appdgo.AppResponse{}, err
			}
			return appdgo.JSONResponse(200, true)
		}}
	}
	for _, id := range []string{"first-app", "second-app"} {
		if err := registerFixtureApp(r, context.Background(), makeSpec(id)); err != nil {
			t.Fatal(err)
		}
		waitAppReady(t, r, id)
	}
	handler := (&web.Server{Runtime: r, AdminPassword: "test-secret"}).Handler()
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://localhost:8080"+path, nil)
		req.SetBasicAuth("admin", "test-secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
		}
		return w
	}
	assertCount := func(id string, expected uint64) {
		t.Helper()
		raw := get("/api/apps/" + id + "/counters?meta=1&zero=1").Body.Bytes()
		var payload map[string]struct {
			Values map[string]map[string]uint64 `json:"values"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatal(err)
		}
		if len(payload) != 1 || payload[id].Values["dynamic"]["cache_reads_total"] != expected {
			t.Fatalf("counter snapshot: %s", raw)
		}
		if !strings.Contains(string(raw), `"help":"App cache reads."`) {
			t.Fatal("dynamic metadata missing")
		}
	}
	assertCount("first-app", 0)
	appRequest(t, r, "first-app", "increment", "")
	assertCount("first-app", 2)
	assertCount("second-app", 0)
	metrics := get("/metrics").Body.String()
	if strings.Count(metrics, "# TYPE appdgo_app_dynamic_cache_reads_total counter") != 1 ||
		!strings.Contains(metrics, `appdgo_app_dynamic_cache_reads_total{app="first-app",app_type="compiled"} 2`) ||
		!strings.Contains(metrics, `appdgo_app_dynamic_cache_reads_total{app="second-app",app_type="compiled"} 0`) ||
		!strings.Contains(metrics, "appdgo_app_runtime_cache_reads_total") {
		t.Fatalf("invalid metrics: %s", metrics)
	}
	if _, err := r.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return h.authCount.Load() >= 2 && snap(t, r).Status.Ready })
	waitAppReady(t, r, "first-app")
	assertCount("first-app", 0)
	appRequest(t, r, "first-app", "increment", "")
	assertCount("first-app", 2)
	// Changing the HA target constructs fresh app objects.
	otherHA := newHA(t, map[string]string{})
	op, err := r.SaveSettings(context.Background(), appdgo.SettingsInput{URL: otherHA.server.URL, Timezone: "Asia/Jerusalem", ExpectedRevision: snap(t, r).Settings.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitOp(t, r, op); result.Status != "completed" {
		t.Fatal(result)
	}
	waitFor(t, func() bool { return initialized.Load() >= 4 && snap(t, r).Status.Ready })
	assertCount("first-app", 0)
	if err := r.StopApp(context.Background(), "first-app"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(get("/metrics").Body.String(), `app="first-app"`) {
		t.Fatal("stopped app retained exported series")
	}
	if err := registerFixtureApp(r, context.Background(), makeSpec("first-app")); err != nil {
		t.Fatal(err)
	}
	waitAppReady(t, r, "first-app")
	assertCount("first-app", 0)
	assertCount("second-app", 0)
}
