package appdgo_test

import (
	"appdgo"
	"appdgo/apps/tunableplayground"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstanceSliderRangesPersistAndDoNotChangeTypeOrRuntimeValues(t *testing.T) {
	ctx := context.Background()
	h := newHA(t, map[string]string{})
	path := filepath.Join(t.TempDir(), "ranges.sqlite")
	r, stop := startRuntime(t, path)
	if err := r.RegisterType(ctx, tunableplayground.Type()); err != nil {
		t.Fatal(err)
	}
	before, _ := r.AppTypes(ctx)
	in := appdgo.InstanceInput{ID: "ranges", Type: "tunable-playground", Name: "Ranges", Enabled: true, Config: json.RawMessage(`{}`), SliderRanges: map[string]appdgo.SliderRange{"brightness": {Min: 10, Max: 90}}}
	in.SliderRanges["brightness"] = appdgo.SliderRange{Min: 0, Max: 200}
	if _, err := r.SaveInstance(ctx, in, true); err == nil || !strings.Contains(err.Error(), "maximum cannot exceed 100") {
		t.Fatal("brightness maximum error did not identify the maximum or its limit", err)
	}
	in.SliderRanges["brightness"] = appdgo.SliderRange{Min: 10, Max: 90}
	op, err := r.SaveInstance(ctx, in, true)
	if err != nil {
		t.Fatal(err)
	}
	in.SliderRanges["brightness"] = appdgo.SliderRange{Min: 30, Max: 80}
	waitOp(t, r, op)
	read := func(runtime *appdgo.Runtime) appdgo.AppConfig {
		t.Helper()
		raw, err := runtime.AppInstances(ctx)
		var apps []appdgo.AppConfig
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &apps); err != nil || len(apps) != 1 {
			t.Fatal(string(raw), err)
		}
		return apps[0]
	}
	if got := read(r).SliderRanges["brightness"]; got != (appdgo.SliderRange{Min: 10, Max: 90}) {
		t.Fatal("caller mutation changed saved ranges", got)
	}
	configure(t, r, h)
	waitFor(t, func() bool { return snap(t, r).Apps[0].Ready })
	in.ExpectedRevision, in.SliderRanges = 1, map[string]appdgo.SliderRange{"brightness": {Min: 20, Max: 80}}
	op, err = r.SaveInstance(ctx, in, false)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, r, op)
	if status := tuningStatus(t, r, in.ID); status["brightness"] != float64(60) || snap(t, r).Apps[0].RestartRequired || snap(t, r).Apps[0].AppliedRevision != 2 {
		t.Fatal("presentation preference changed the app value or required restart", status)
	}
	after, _ := r.AppTypes(ctx)
	if string(before) != string(after) {
		t.Fatal("instance ranges mutated the immutable type")
	}
	in.ExpectedRevision = 2
	in.SliderRanges["brightness"] = appdgo.SliderRange{Min: 70, Max: 90}
	if _, err := r.SaveInstance(ctx, in, false); err == nil || read(r).Revision != 2 {
		t.Fatal("range excluding the current value was saved", err)
	}
	stop()
	restored, _ := startRuntime(t, path)
	if err := restored.RegisterType(ctx, tunableplayground.Type()); err != nil {
		t.Fatal(err)
	}
	if got := read(restored); got.Revision != 2 || got.SliderRanges["brightness"] != (appdgo.SliderRange{Min: 20, Max: 80}) {
		t.Fatal("slider preferences were lost after restart", got)
	}
	in.SliderRanges = nil
	op, err = restored.SaveInstance(ctx, in, false)
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, restored, op)
	if len(read(restored).SliderRanges) != 0 {
		t.Fatal("clearing custom ranges did not restore app defaults")
	}
}
