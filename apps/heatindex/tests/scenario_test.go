package heatindex_test

import (
	"appdgo"
	"appdgo/apps/heatindex"
	"appdgo/internal/testsupport"
	"path/filepath"
	"testing"
	"time"
)

func TestRecoveryPublishesFreshTimestampForUnchangedIndex(t *testing.T) {
	ctx := t.Context()
	const out = "sensor.demo_indoor_heat_index"
	sim := testsupport.NewSimulator(t)
	sim.SetState(ctx, "sensor.temperature", "unknown")
	sim.SetState(ctx, "sensor.demo_house_humidity", "50")
	sim.SetState(ctx, out, "unknown")
	runtime, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "heat-index.sqlite"))
	spec, err := heatindex.Type().New("heat-index", []byte(`{"temp":"sensor.temperature","hum":"sensor.demo_house_humidity","out":"`+out+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := testsupport.RegisterApp(runtime, ctx, spec); err != nil {
		t.Fatal(err)
	}
	op, err := runtime.SaveSettings(ctx, appdgo.SettingsInput{URL: sim.URL, AccessToken: &sim.Token, Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, runtime, op); result.Status != "completed" {
		t.Fatal(result)
	}
	testsupport.WaitAppReady(t, runtime, spec.ID)
	read := func(wantFresh bool) appdgo.StateSnapshot {
		t.Helper()
		var found appdgo.StateSnapshot
		testsupport.WaitFor(t, func() bool {
			snapshot, err := runtime.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, entity := range snapshot.AppEntities {
				if entity.EntityID == out && entity.State.Usable {
					stamp, ok := entity.State.Attributes["sampled_at"].(string)
					_, parseErr := time.Parse(time.RFC3339Nano, stamp)
					if ok && (wantFresh && parseErr == nil || !wantFresh && stamp == "") {
						found = entity.State
						return true
					}
				}
			}
			return false
		})
		return found
	}
	fallback := read(false)
	sim.SetState(ctx, "sensor.temperature", "25") // Same temperature as the fallback.
	valid := read(true)
	if valid.Value != fallback.Value {
		t.Fatalf("expected the same rounded heat index, got fallback %q and valid %q", fallback.Value, valid.Value)
	}
	sim.SetState(ctx, "sensor.demo_house_humidity", "unavailable")
	read(false)
}
