package counters

import (
	"strings"
	"testing"
)

type testPreUpdater struct {
	value *uint64
}

func (p testPreUpdater) PreUpdate() {
	*p.value = 7
}

func TestCounterDbValuesAndPreUpdate(t *testing.T) {
	var total uint64
	var zero uint64
	db := NewCounterDb("collector")
	db.IOpt = testPreUpdater{value: &total}
	db.Add(NewRec("chunks_total", "Total chunks.", "events", &total))
	db.Add(NewRec("errors_total", "Total errors.", "events", &zero))

	values := db.MarshalValues(false)
	if got := values["chunks_total"]; got != uint64(7) {
		t.Fatalf("chunks_total = %v, want 7", got)
	}
	if _, ok := values["errors_total"]; ok {
		t.Fatalf("zero counter was dumped without DumpZero")
	}

	values = db.MarshalValues(true)
	if got := values["errors_total"]; got != uint64(0) {
		t.Fatalf("errors_total = %v, want 0", got)
	}
}

func TestCounterDbVecRejectsDuplicateDb(t *testing.T) {
	vec := NewCounterDbVec("inventory_service")
	vec.Add(NewCounterDb("collector"))
	defer func() {
		if recover() == nil {
			t.Fatalf("expected duplicate db panic")
		}
	}()
	vec.Add(NewCounterDb("collector"))
}

func TestPrometheusRendering(t *testing.T) {
	var total uint64 = 3
	vec := NewCounterDbVec("inventory-service")
	db := NewCounterDb("collector")
	db.Add(NewRec("chunks_total", "Total collector chunks.", "events", &total))
	vec.Add(db)

	text := vec.Prometheus(false)
	if !strings.Contains(text, "# TYPE inventory_service_collector_chunks_total counter") {
		t.Fatalf("missing prometheus type:\n%s", text)
	}
	if !strings.Contains(text, "inventory_service_collector_chunks_total 3") {
		t.Fatalf("missing prometheus value:\n%s", text)
	}
}

func TestPrometheusLabelsDoNotChangeMetadata(t *testing.T) {
	var total uint64 = 2
	vec := NewCounterDbVec("appdgo_app")
	db := NewCounterDb("runtime")
	db.Add(NewRec("calls_total", "Calls.", "events", &total))
	vec.Add(db)
	text := vec.PrometheusLabels(true, map[string]string{"app": "a\"b\n", "app_type": "test"})
	if !strings.Contains(text, "# TYPE appdgo_app_runtime_calls_total counter\n") {
		t.Fatal(text)
	}
	if !strings.Contains(text, `appdgo_app_runtime_calls_total{app="a\"b\n",app_type="test"} 2`) {
		t.Fatal(text)
	}
}
