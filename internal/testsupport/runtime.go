// Package testsupport provides local fixtures for runtime and app tests.
package testsupport

import (
	"appdgo"
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

func StartRuntime(t *testing.T, path string) (*appdgo.Runtime, func()) {
	t.Helper()
	r, err := appdgo.New(path)
	if err != nil {
		t.Fatal(err)
	}
	return r, run(t, r)
}

func run(t *testing.T, r *appdgo.Runtime) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case <-r.Done():
			case <-time.After(10 * time.Second):
				t.Error("runtime shutdown timed out")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}
func WaitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition did not become true")
}
func Snapshot(t *testing.T, r *appdgo.Runtime) appdgo.Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	s, err := r.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func WaitOperation(t *testing.T, r *appdgo.Runtime, id string) appdgo.Operation {
	t.Helper()
	var op appdgo.Operation
	WaitFor(t, func() bool {
		var err error
		op, err = r.Operation(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return op.FinishedAt != nil
	})
	return op
}
func Configure(t *testing.T, r *appdgo.Runtime, h *HA) {
	t.Helper()
	Connect(t, r, h, "Asia/Jerusalem")
}

func Connect(t *testing.T, r *appdgo.Runtime, h *HA, zone string) {
	t.Helper()
	token := HAToken
	id, err := r.SaveSettings(context.Background(), appdgo.SettingsInput{URL: h.URL(), AccessToken: &token, Timezone: zone})
	if err != nil {
		t.Fatal(err)
	}
	if op := WaitOperation(t, r, id); op.Status != "completed" {
		t.Fatalf("save: %+v", op)
	}
	WaitFor(t, func() bool { return Snapshot(t, r).Status.Ready })
}
func WaitAppReady(t *testing.T, r *appdgo.Runtime, id string) {
	t.Helper()
	WaitFor(t, func() bool {
		for _, a := range Snapshot(t, r).Apps {
			if a.ID == id {
				return a.Ready
			}
		}
		return false
	})
}

func ReadAppStatus[T any](t *testing.T, r *appdgo.Runtime, id string) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	response, err := r.RequestApp(ctx, id, appdgo.AppRequest{Method: "GET", Path: "status"})
	if err != nil {
		t.Fatalf("read app %s status: %v", id, err)
	}
	if response.Status != 200 {
		t.Fatalf("read app %s status: HTTP %d", id, response.Status)
	}
	var status T
	if err = json.Unmarshal(response.Body, &status); err != nil {
		t.Fatalf("decode app %s status: %v", id, err)
	}
	return status
}
func RegisterApp(r *appdgo.Runtime, ctx context.Context, spec appdgo.AppSpec) error {
	if spec.Recreate != nil {
		return r.RegisterApp(ctx, spec)
	}
	return r.RegisterAppFactory(ctx, func() (appdgo.AppSpec, error) { return spec, nil })
}
