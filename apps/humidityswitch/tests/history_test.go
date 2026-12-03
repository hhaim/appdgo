package humidityswitch_test

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"appdgo"
	"appdgo/apps/humidityswitch"
	"appdgo/internal/storage"
	"appdgo/internal/testsupport"
)

func TestDashboardHistoryCheckpointsAndRecovers(t *testing.T) {
	const id = "bathroom"
	start := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "humidity.sqlite")
	ha := testsupport.NewHA(t, map[string]string{
		"switch.fan": "off", "sensor.humidity": "50", "sensor.baseline": "48", "input_boolean.auto": "on", appdgo.HebcalEntity: "off",
	})
	h, stop := testsupport.StartSystemHarness(t, path, start, ha)
	ctx := t.Context()
	if err := h.Runtime.RegisterType(ctx, humidityswitch.Type()); err != nil {
		t.Fatal(err)
	}
	instance := appdgo.InstanceInput{ID: id, Type: "humidity-switch", Name: "Bathroom", Enabled: true, Config: json.RawMessage(humidityConfig)}
	op, err := h.Runtime.SaveInstance(ctx, instance, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, op); result.Status != "completed" {
		t.Fatal(result)
	}
	testsupport.Connect(t, h.Runtime, ha, "Asia/Jerusalem")
	testsupport.WaitAppReady(t, h.Runtime, id)
	h.SuspendKeepalive()

	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	readHistory := func() map[string]storage.AppHistory {
		t.Helper()
		history, err := db.LoadAppHistory()
		if err != nil {
			t.Fatal(err)
		}
		return history
	}
	requirePoints := func(runtime *appdgo.Runtime, want ...int64) {
		t.Helper()
		resp, err := runtime.RequestApp(ctx, id, appdgo.AppRequest{Method: http.MethodGet, Path: "dashboard-status"})
		var status dashboardStatus
		if err != nil || resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &status) != nil {
			t.Fatalf("dashboard response: %s (%v)", resp.Body, err)
		}
		values := make([]int64, 0, len(status.Humidity.Points))
		for _, point := range status.Humidity.Points {
			values = append(values, point[1])
		}
		if !slices.Equal(values, want) {
			t.Fatalf("humidity history = %v, want %v", values, want)
		}
	}
	h.Advance(time.Hour-time.Minute, true)
	h.SetObservedState("sensor.humidity", "51")
	if history := readHistory(); len(history) != 0 {
		t.Fatalf("unexpected checkpoint before the first hour: %v", history)
	}
	h.Advance(time.Minute, true)
	testsupport.WaitFor(t, func() bool {
		history := readHistory()
		return len(history) == 1 && history[id].CapturedAt.Equal(start.Add(time.Hour))
	})

	h.Advance(time.Minute, true)
	h.SetObservedState("sensor.humidity", "52")
	if _, err := h.Runtime.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	testsupport.WaitAppReady(t, h.Runtime, id)
	requirePoints(h.Runtime, 5000, 5100, 5200)
	if checkpoint := readHistory()[id]; !checkpoint.CapturedAt.Equal(start.Add(time.Hour)) {
		t.Fatalf("reconnect changed the disk checkpoint: %v", checkpoint.CapturedAt)
	}
	instance.Config = json.RawMessage(strings.Replace(humidityConfig, `"input_start":65`, `"input_start":66`, 1))
	instance.ExpectedRevision = 1
	op, err = h.Runtime.SaveInstance(ctx, instance, false)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, op); result.Status != "completed" {
		t.Fatal(result)
	}
	stop()

	ha.SetState("sensor.humidity", "53")
	restarted, _ := testsupport.StartSystemHarness(t, path, start.Add(90*time.Minute), ha)
	if err := restarted.Runtime.RegisterType(ctx, humidityswitch.Type()); err != nil {
		t.Fatal(err)
	}
	testsupport.WaitAppReady(t, restarted.Runtime, id)
	requirePoints(restarted.Runtime, 5000, 5100, -1, 5300)
	restarted.SuspendKeepalive()
	restarted.Advance(time.Hour-time.Minute, true)
	restarted.SetObservedState("sensor.humidity", "54")
	ha.DropPong.Store(true)
	defer ha.DropPong.Store(false)
	if _, err := restarted.Runtime.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	restarted.Advance(time.Minute, false)
	testsupport.WaitFor(t, func() bool {
		history := readHistory()
		return len(history) == 1 && history[id].CapturedAt.Equal(start.Add(149*time.Minute))
	})
	op, err = restarted.Runtime.DeleteInstance(ctx, id, 2)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, restarted.Runtime, op); result.Status != "completed" {
		t.Fatal(result)
	}
	if history := readHistory(); len(history) != 0 {
		t.Fatalf("delete left a dashboard checkpoint: %v", history)
	}
}
