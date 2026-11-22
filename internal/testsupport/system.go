package testsupport

import (
	"appdgo"
	"appdgo/internal/simclock"
	"context"
	"path/filepath"
	"testing"
	"time"
)

// SystemHarness pairs a manually advanced runtime with a local WebSocket peer.
type SystemHarness struct {
	t       *testing.T
	Runtime *appdgo.Runtime
	Clock   simclock.Controller
	HA      *HA
}

// StartSystemHarness boots against an existing HA peer and database. Use it to
// model a full runtime restart while retaining both persisted app and HA state.
func StartSystemHarness(t *testing.T, path string, start time.Time, ha *HA) (*SystemHarness, func()) {
	t.Helper()
	r, clock, err := appdgo.NewWithSimulationClock(path, simclock.StartAt(start))
	if err != nil {
		t.Fatal(err)
	}
	return &SystemHarness{t: t, Runtime: r, Clock: clock, HA: ha}, run(t, r)
}

func NewSystemHarness(t *testing.T, start time.Time, zone string, states map[string]string, specs ...appdgo.AppSpec) *SystemHarness {
	t.Helper()
	ha := NewHA(t, states)
	h, _ := StartSystemHarness(t, filepath.Join(t.TempDir(), "system.sqlite"), start, ha)
	for _, spec := range specs {
		if err := RegisterApp(h.Runtime, context.Background(), spec); err != nil {
			t.Fatal(err)
		}
	}
	Connect(t, h.Runtime, ha, zone)
	for _, spec := range specs {
		WaitAppReady(t, h.Runtime, spec.ID)
	}
	return h
}

func (h *SystemHarness) Advance(d time.Duration, settle bool) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var after func()
	if settle {
		after = func() {
			WaitFor(h.t, func() bool {
				_, pending, err := h.Clock.Resources(ctx)
				if err != nil {
					h.t.Fatal(err)
				}
				return pending == 0
			})
		}
	}
	if err := h.Clock.Advance(ctx, d, after); err != nil {
		h.t.Fatal(err)
	}
}

func (h *SystemHarness) SuspendKeepalive() {
	h.t.Helper()
	if err := h.Clock.SuspendKeepalive(context.Background()); err != nil {
		h.t.Fatal(err)
	}
}

// SetObservedState sends a fake HA update and waits for the requested value at
// a newer cache revision in the same HA session. Seed the entity before use.
func (h *SystemHarness) SetObservedState(entity, value string) {
	t := h.t
	t.Helper()
	before := h.cachedState(entity)
	if before.Revision == 0 {
		t.Fatalf("seed %s and wait for HA readiness before setting its state", entity)
	}
	h.HA.SetState(entity, value)
	WaitFor(t, func() bool {
		state := h.cachedState(entity)
		return state.Session == before.Session && state.Revision > before.Revision && state.Value == value
	})
}

// WaitForState observes an entity changed by the app or another HA actor.
func (h *SystemHarness) WaitForState(entity, value string) {
	h.t.Helper()
	WaitFor(h.t, func() bool {
		state := h.cachedState(entity)
		return state.Revision > 0 && state.Value == value
	})
}

func (h *SystemHarness) cachedState(entity string) appdgo.StateSnapshot {
	t := h.t
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	state, err := h.Clock.CachedState(ctx, entity)
	if err != nil {
		t.Fatalf("read simulated HA state for %s: %v", entity, err)
	}
	return state
}
