package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"appdgo"
	"appdgo/apps/tunableplayground"
	"appdgo/internal/testsupport"
)

func TestInstanceYAMLRoundTrip(t *testing.T) {
	r, err := appdgo.New(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	go r.Run(ctx)
	defer func() { cancel(); <-r.Done() }()
	if err := r.RegisterType(ctx, tunableplayground.Type()); err != nil {
		t.Fatal(err)
	}

	handler := (&Server{Runtime: r}).Handler()
	request := func(method, path, contentType, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost:8080"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("X-AppdGo", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w
	}
	wait := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		var response struct {
			OperationID string `json:"operation_id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.OperationID == "" {
			t.Fatalf("expected operation: %v, %s", err, w.Body)
		}
		for {
			op, err := r.Operation(ctx, response.OperationID)
			if err != nil {
				t.Fatal(err)
			}
			if op.FinishedAt != nil {
				var result struct {
					ID string `json:"instance_id"`
				}
				if err := json.Unmarshal(op.Result, &result); op.Status != "completed" || err != nil || result.ID == "" {
					t.Fatalf("unexpected operation result: %+v, %v", op, err)
				}
				return result.ID
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	const instances = "/api/app-instances"
	original := request(http.MethodPost, instances, "application/json", `{"id":"original","type":"tunable-playground","name":"Original room","room_name":"Hall","tags":["one, two"],"enabled":false,"slider_ranges":{"brightness":{"min":10,"max":90}},"config":{"brightness":60,"message":"2026-11-20"}}`, http.StatusAccepted)
	if got := wait(original); got != "original" {
		t.Fatalf("explicit JSON ID changed to %q", got)
	}
	w := request(http.MethodGet, instances+"/original/export", "", "", http.StatusOK)
	if w.Header().Get("Content-Type") != instanceYAMLType || w.Header().Get("Content-Disposition") != `attachment; filename="original.yaml"` {
		t.Fatalf("unexpected export headers: %v", w.Header())
	}
	doc := strings.Replace(w.Body.String(), "name: Original room", "name: Room copy", 1)
	w = request(http.MethodPost, instances+"/import-preview", instanceYAMLType, doc, http.StatusOK)
	if strings.Contains(w.Body.String(), `"id":`) || strings.Contains(w.Body.String(), `"revision":`) {
		t.Fatalf("preview contains saved identity data: %s", w.Body)
	}
	request(http.MethodGet, instances+"/room-copy/export", "", "", http.StatusNotFound)
	request(http.MethodPost, instances, instanceYAMLType, doc+"id: original\n", http.StatusUnprocessableEntity)
	request(http.MethodPost, instances, instanceYAMLType, doc+"---\n"+doc, http.StatusUnprocessableEntity)

	first := request(http.MethodPost, instances, instanceYAMLType, doc, http.StatusAccepted)
	second := request(http.MethodPost, instances, instanceYAMLType, doc, http.StatusAccepted)
	saved, err := r.SavedInstance(ctx, "original")
	if err != nil {
		t.Fatal(err)
	}
	for i, w := range []*httptest.ResponseRecorder{first, second} {
		id := wait(w)
		if want := []string{"room-copy", "room-copy-2"}[i]; id != want {
			t.Fatalf("instance %d: got ID %q, want %q", i, id, want)
		}
		copy, err := r.SavedInstance(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		want := saved
		want.ID, want.Name = id, "Room copy"
		if !reflect.DeepEqual(copy, want) {
			t.Fatalf("copy changed saved configuration: got %+v, want %+v", copy, want)
		}
	}
}

func TestBulkInstanceYAMLAppends(t *testing.T) {
	r, err := appdgo.New(filepath.Join(t.TempDir(), "bulk.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	go r.Run(ctx)
	defer func() { cancel(); <-r.Done() }()
	if err := r.RegisterType(ctx, tunableplayground.Type()); err != nil {
		t.Fatal(err)
	}

	handler := (&Server{Runtime: r}).Handler()
	const path = "/api/app-instances/import-bulk"
	post := func(route, doc string, status int) appdgo.InstanceImport {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://localhost:8080"+route, strings.NewReader(doc))
		req.Header.Set("Content-Type", instanceYAMLType)
		req.Header.Set("X-AppdGo", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s got %d, want %d: %s", route, w.Code, status, w.Body)
		}
		var value appdgo.InstanceImport
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	type result struct {
		Created []string `json:"created_ids"`
		Skipped []string `json:"skipped_ids"`
	}
	wait := func(admission appdgo.InstanceImport) result {
		t.Helper()
		for {
			op, err := r.Operation(ctx, admission.OperationID)
			if err != nil {
				t.Fatal(err)
			}
			if op.FinishedAt != nil {
				var got result
				if err := json.Unmarshal(op.Result, &got); op.Status != "completed" || err != nil {
					t.Fatalf("unexpected import result: %+v, %v", op, err)
				}
				return got
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	const doc = `instances:
  - id: first
    name: First instance
    type: tunable-playground
    enabled: false
    config: {brightness: 45}
  - id: second
    name: Second instance
    type: tunable-playground
    enabled: true
    config: {brightness: 65}
`
	preview := post(path+"/preview", doc, http.StatusOK)
	if preview.OperationID != "" || len(preview.Entries) != 2 || preview.Entries[0].Action != "create" || !preview.Entries[1].Enabled {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	post(path, strings.Replace(doc, "brightness: 65", "unexpected: 65", 1), http.StatusUnprocessableEntity)
	post(path, strings.Replace(doc, "id: second", "id: first", 1), http.StatusUnprocessableEntity)
	post(path, strings.Replace(doc, "id: first", "revision: 1", 1), http.StatusUnprocessableEntity)
	post(path, doc+"---\n"+doc, http.StatusUnprocessableEntity)
	if saved, err := r.AppInstances(ctx); err != nil || string(saved) != "[]" {
		t.Fatalf("preview or invalid import wrote instances: %s, %v", saved, err)
	}
	if got := wait(post(path, doc, http.StatusAccepted)); !reflect.DeepEqual(got.Created, []string{"first", "second"}) || len(got.Skipped) != 0 {
		t.Fatalf("unexpected append result: %+v", got)
	}
	saved, err := r.SavedInstance(ctx, "second")
	if err != nil || !saved.Enabled || saved.Revision != 1 || !strings.Contains(string(saved.Config), `"brightness":65`) {
		t.Fatalf("unexpected saved instance: %+v, %v", saved, err)
	}
	changed := strings.Replace(doc, "brightness: 65", "brightness: 75", 1)
	changed += "  - id: third\n    name: Third\n    type: tunable-playground\n"
	if got := wait(post(path, changed, http.StatusAccepted)); !reflect.DeepEqual(got.Created, []string{"third"}) || !reflect.DeepEqual(got.Skipped, []string{"first", "second"}) {
		t.Fatalf("unexpected second import result: %+v", got)
	}
	if got := wait(post(path, changed, http.StatusAccepted)); len(got.Created) != 0 || len(got.Skipped) != 3 {
		t.Fatalf("unexpected retry result: %+v", got)
	}
	if unchanged, err := r.SavedInstance(ctx, "second"); err != nil || !reflect.DeepEqual(unchanged, saved) {
		t.Fatalf("reimport changed an existing instance: %+v, %v", unchanged, err)
	}
}

func TestBulkInstanceYAMLExportRoundTrip(t *testing.T) {
	ctx := t.Context()
	newRuntime := func() *appdgo.Runtime {
		t.Helper()
		r, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "instances.sqlite"))
		if err := r.RegisterType(ctx, tunableplayground.Type()); err != nil {
			t.Fatal(err)
		}
		return r
	}
	request := func(handler http.Handler, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost:8080"+path, strings.NewReader(body))
		if method == http.MethodPost {
			req.Header.Set("Content-Type", instanceYAMLType)
			req.Header.Set("X-AppdGo", "1")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}
	importFile := func(r *appdgo.Runtime, handler http.Handler, text string) (created, skipped []string) {
		t.Helper()
		w := request(handler, http.MethodPost, "/api/app-instances/import-bulk", text, http.StatusAccepted)
		var admission appdgo.InstanceImport
		if err := json.Unmarshal(w.Body.Bytes(), &admission); err != nil || admission.OperationID == "" {
			t.Fatalf("invalid import admission: %v, %s", err, w.Body)
		}
		op := testsupport.WaitOperation(t, r, admission.OperationID)
		var result struct {
			Created []string `json:"created_ids"`
			Skipped []string `json:"skipped_ids"`
		}
		if err := json.Unmarshal(op.Result, &result); op.Status != "completed" || err != nil {
			t.Fatalf("unexpected import outcome: %+v, %v", op, err)
		}
		return result.Created, result.Skipped
	}

	source := newRuntime()
	sourceHTTP := (&Server{Runtime: source}).Handler()
	const export = "/api/app-instances/export-bulk"
	if w := request(sourceHTTP, http.MethodGet, export, "", http.StatusOK); w.Body.String() != "instances: []\n" {
		t.Fatalf("unexpected empty export: %s", w.Body)
	}
	for _, input := range []appdgo.InstanceInput{
		{ID: "z-original", Type: "tunable-playground", Name: "An enabled instance", Enabled: true, Config: json.RawMessage(`{}`)},
		{
			ID: "a-original", Type: "tunable-playground", Name: "A disabled instance",
			RoomName: "Living room", Tags: []string{"one, two"},
			SliderRanges: map[string]appdgo.SliderRange{"brightness": {Min: 10, Max: 90}},
			Config:       json.RawMessage(`{"brightness":60,"message":"2026-11-20"}`),
		},
	} {
		id, err := source.SaveInstance(ctx, input, true)
		if err != nil {
			t.Fatal(err)
		}
		if op := testsupport.WaitOperation(t, source, id); op.Status != "completed" {
			t.Fatalf("save failed: %+v", op)
		}
	}
	w := request(sourceHTTP, http.MethodGet, export, "", http.StatusOK)
	if w.Header().Get("Content-Type") != instanceYAMLType || w.Header().Get("Content-Disposition") != `attachment; filename="appdgo-instances.yaml"` {
		t.Fatalf("unexpected bulk export headers: %v", w.Header())
	}
	manifest := w.Body.String()
	ids := []string{"a-original", "z-original"}

	target := newRuntime()
	targetHTTP := (&Server{Runtime: target}).Handler()
	if created, skipped := importFile(target, targetHTTP, manifest); !reflect.DeepEqual(created, ids) || len(skipped) != 0 {
		t.Fatalf("expected sorted original IDs, created %v, skipped %v", created, skipped)
	}
	if created, skipped := importFile(source, sourceHTTP, manifest); len(created) != 0 || !reflect.DeepEqual(skipped, ids) {
		t.Fatalf("expected all saved IDs to be skipped, created %v, skipped %v", created, skipped)
	}
	want, err := source.AppInstances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, err := target.AppInstances(ctx)
	if err != nil || string(got) != string(want) {
		t.Fatalf("round trip changed saved instances: got %s, want %s, err %v", got, want, err)
	}
}
