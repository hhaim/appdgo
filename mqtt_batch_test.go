package appdgo

import (
	"path/filepath"
	"testing"
	"time"
)

func TestMQTTBatchUsesSupervisorDeadline(t *testing.T) {
	r, err := New(filepath.Join(t.TempDir(), "mqtt.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.store.Close()
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	r.mqttSettings.Enabled = true
	r.status.Ready = true
	spec := AppSpec{ID: "heat", PublishedEntities: []PublishedEntitySpec{{Key: "index_neta", Component: "sensor", Name: "Heat Index Neta"}}}
	if err := preparePublished(&spec); err != nil {
		t.Fatal(err)
	}
	a := r.newAppInstance(spec, 1)
	a.initialized = true
	r.apps[spec.ID] = a
	c := &AppContext{runtime: r, owner: spec.ID, generation: a.generation, active: true, epoch: r.epoch}
	advance := func(ticks uint64) {
		now = now.Add(time.Duration(ticks) * timerTick)
		r.supervisor.wheel.Advance(ticks)
		r.dispatchSupervisorDue(64)
	}
	if err := c.SetPublishedState("index_neta", "26.1"); err != nil {
		t.Fatal(err)
	}
	deadline := now.Add(2 * time.Second)
	if timer := r.supervisor.timers[mqttBatchHandle]; timer == nil || !timer.info.Deadline.Equal(deadline) {
		t.Fatalf("expected a supervisor deadline of %s, got %v", deadline, timer)
	}
	advance(3)
	if err := c.SetPublishedState("index_neta", "26.5"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPublishedAttribute("index_neta", "sampled_at", "sample"); err != nil {
		t.Fatal(err)
	}
	if timer := r.supervisor.timers[mqttBatchHandle]; len(r.supervisor.timers) != 1 || timer == nil || !timer.info.Deadline.Equal(deadline) {
		t.Fatal("an update added a timer or moved the batch deadline")
	}
	advance(16)
	if len(r.mqttUpdates) != 0 {
		t.Fatal("a batch reached the worker before its deadline")
	}
	advance(2)
	select {
	case batch := <-r.mqttUpdates:
		if len(batch.Entities) != 1 || batch.Entities[0].State != "26.5" || string(batch.Entities[0].Attributes["sampled_at"]) != `"sample"` {
			t.Fatalf("worker received an unexpected batch: %+v", batch.Entities)
		}
		if err := c.DeletePublishedAttribute("index_neta", "sampled_at"); err != nil {
			t.Fatal(err)
		}
		if string(batch.Entities[0].Attributes["sampled_at"]) != `"sample"` {
			t.Fatal("a later app mutation changed the worker snapshot")
		}
	default:
		t.Fatal("supervisor did not send the batch when the timer fired")
	}
	r.invalidate()
	if r.supervisor.timers[mqttBatchHandle] != nil {
		t.Fatal("a batch from the invalidated execution stayed pending")
	}
	select {
	case batch := <-r.mqttUpdates:
		if batch.Ready || len(batch.Entities) != 0 {
			t.Fatal("the worker received stale available entities after Home Assistant disconnected")
		}
	default:
		t.Fatal("the worker did not receive the availability update")
	}
}
