package appdgo

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"

	"appdgo/internal/hass"
	"appdgo/internal/model"
)

func TestGroupRecoveryReplacesExecutionWithoutStoppingTimers(t *testing.T) {
	r, err := New(filepath.Join(t.TempDir(), "recovery.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.store.Close()
	r.ctx = context.Background()
	r.status.Ready = true
	r.executionLive = true
	r.status.RecoveryReason = "test disconnect"
	created := 0
	factory := func() (AppSpec, error) {
		created++
		private := 0
		return AppSpec{ID: "fresh", Initialize: func(*AppContext) error { private++; return nil }, HTTP: func(*AppContext, AppRequest) (AppResponse, error) { return JSONResponse(200, private) }}, nil
	}
	r.registrations["fresh"] = appRegistration{factory: factory, id: "fresh"}
	r.rebuildApps()
	r.initializeApps()
	old := r.execution
	oldContext := &AppContext{runtime: r, owner: "fresh", generation: r.apps["fresh"].generation, active: true, epoch: r.epoch}
	if _, err := r.after(24*time.Hour, "fresh", r.apps["fresh"].generation, func() { t.Error("old callback fired") }); err != nil {
		t.Fatal(err)
	}
	supervisor, err := r.after(time.Hour, "system", 0, func() {})
	if err != nil {
		t.Fatal(err)
	}
	old.deferred = append(old.deferred, func() { t.Error("old deferred callback fired") })
	r.cache["switch.test"] = StateSnapshot{Value: "on", Usable: true}
	operation, err := r.newExecutionOperation("set_state")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.reserveCommand(operation, 100); err != nil {
		t.Fatal(err)
	}
	r.completions[operation] = completionRecord{owner: "fresh", generation: r.apps["fresh"].generation, callback: func(*AppContext, OperationResult) { t.Error("old completion fired") }}
	r.invalidate()
	r.replaceExecution()
	if r.execution == old || r.wheel == old.wheel || r.epoch != 2 {
		t.Fatal("execution was not replaced")
	}
	if old.wheel.ActiveTimers() != 1 {
		t.Fatal("group reset traversed/stopped old app timers")
	}
	if len(r.cache) != 0 || len(r.timers) != 0 || len(r.deferred) != 0 || len(r.completions) != 0 {
		t.Fatal("old execution state retained")
	}
	if r.supervisor.timers[supervisor] == nil {
		t.Fatal("supervisor timer lost")
	}
	if created != 2 || r.apps["fresh"] == old.apps["fresh"] {
		t.Fatal("factory did not construct a fresh object")
	}
	if err := oldContext.check(); err == nil {
		t.Fatal("old context resolved a new execution")
	}
	if r.status.AutomationRestarts != 1 || r.operations[operation].Status != "unknown" {
		t.Fatal("restart diagnostics missing")
	}
	r.handleStateWrite(hass.StateWriteResult{ID: operation, Epoch: 1, Status: "acknowledged", Body: []byte(`{"state":"late"}`)})
	if len(r.commandLeases) != 0 || r.operations[operation].Status != "unknown" || len(r.operations[operation].Result) != 0 {
		t.Fatal("old receipt affected terminal outcome or leaked capacity")
	}
	r.status.Ready = true
	r.initializeApps()
	r.dispatchDeferred(64)
	r.reportRecovery()
	r.reportRecovery()
	if r.status.AutomationRestarts != 1 || r.recoveryPending {
		t.Fatal("recovery counted or reported twice")
	}
}

func TestCommandAdmissionCapacityAndObsoleteAccounting(t *testing.T) {
	r, err := NewWithCommandLimits(filepath.Join(t.TempDir(), "capacity.sqlite"), CommandLimits{MaxOutstanding: 600, MaxPayloadBytes: maxSDKPayload})
	if err != nil {
		t.Fatal(err)
	}
	defer r.store.Close()
	r.sessionContext = context.Background()
	r.status.Ready = true
	r.apps["writer"] = r.newAppInstance(AppSpec{ID: "writer"}, 1)
	r.apps["writer"].initialized = true
	c := &AppContext{runtime: r, owner: "writer", generation: 1, active: true, epoch: r.epoch}
	for i := 0; i < 600; i++ {
		if _, err := c.SetState("sensor.output", StateWrite{State: "value"}, nil); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	before := len(r.operations)
	if id, err := c.SetState("sensor.output", StateWrite{State: "rejected"}, func(*AppContext, OperationResult) { t.Error("rejected callback fired") }); id != "" || !errors.Is(err, ErrBusy) {
		t.Fatal("full queue did not reject immediately")
	}
	if len(r.operations) != before || len(r.completions) != 0 {
		t.Fatal("rejected admission leaked state")
	}
	r.executionLive = true
	r.replaceExecution()
	if len(r.commandLeases) != 600 {
		t.Fatal("restart prematurely released obsolete queued work")
	}
	for len(r.stateWriteJobs) > 0 {
		job := <-r.stateWriteJobs
		r.handleStateWrite(hass.StateWriteResult{ID: job.ID, Epoch: job.Epoch, Status: "cancelled"})
	}
	if len(r.commandLeases) != 0 || r.commandBytes() != 0 {
		t.Fatal("discard receipts did not reclaim capacity")
	}
}

func TestPayloadBudgetAndReservedProtocolAdmission(t *testing.T) {
	r, err := NewWithCommandLimits(filepath.Join(t.TempDir(), "bytes.sqlite"), CommandLimits{MaxOutstanding: 4, MaxPayloadBytes: maxSDKPayload})
	if err != nil {
		t.Fatal(err)
	}
	defer r.store.Close()
	r.sessionContext = context.Background()
	r.status.Ready = true
	r.status.Authenticated = true
	r.wsOut = make(chan hass.Command, 4+serviceCommandReserve)
	first, _ := r.newOperation("set_state")
	if err := r.reserveCommand(first, maxSDKPayload); err != nil {
		t.Fatal(err)
	}
	second, _ := r.newOperation("set_state")
	if err := r.reserveCommand(second, 1); !errors.Is(err, ErrBusy) {
		t.Fatal("byte budget exceeded")
	}
	r.rollbackCommand(second)
	if _, err := r.send("ping", map[string]any{"type": "ping"}, ""); err != nil {
		t.Fatalf("application saturation blocked heartbeat: %v", err)
	}
	if len(r.wsOut) != 1 || len(r.commandLeases) != 1 {
		t.Fatal("protocol traffic consumed application capacity")
	}
}

func TestEpochMailboxAndServiceRestartCounter(t *testing.T) {
	mailbox := make(chan uint64, 1)
	for epoch := uint64(1); epoch <= 1000; epoch++ {
		publishEpoch(mailbox, epoch)
	}
	if got := <-mailbox; got != 1000 {
		t.Fatalf("latest epoch lost: %d", got)
	}
	r, err := New(filepath.Join(t.TempDir(), "metrics.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	defer func() { cancel(); <-r.Done() }()
	_, err = r.call(ctx, func() (any, error) { r.status.AutomationRestarts = 7; r.execution = newExecution(3); return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := r.Metrics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(metrics, "appdgo_automation_restarts_total 7\n") {
		t.Fatal("service counter did not survive execution replacement")
	}
}

func TestRestartNotificationUsesServiceLifetimeAndReportsCounts(t *testing.T) {
	r, err := New(filepath.Join(t.TempDir(), "notice.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.store.Close()
	r.pagefire = model.PageFireSettings{Enabled: true, URL: "http://localhost", Key: "fake"}
	r.executionLive = true
	r.status.Ready = true
	r.invalidate()
	r.replaceExecution()
	r.status.Ready = true
	r.reportRecovery()
	r.reportRecovery()
	if len(r.serviceNotifyJobs) != 1 || len(r.notifyJobs) != 0 {
		t.Fatal("restart summary missing/duplicated or used app queue")
	}
	job := <-r.serviceNotifyJobs
	if job.epoch != 0 || !strings.Contains(job.event.Summary, "0 running, 0 waiting, 0 failed") {
		t.Fatalf("incorrect summary: %+v", job)
	}
	r.handleNotificationResult(notificationResult{id: job.id, status: "failed", error: "fake receiver unavailable"})
	if r.status.RecoveryNotificationError == "" || !r.status.Ready || r.status.AutomationRestarts != 1 {
		t.Fatal("notification failure broke recovery or was hidden")
	}
}

func TestOldExecutionGraphBecomesCollectible(t *testing.T) {
	r, err := New(filepath.Join(t.TempDir(), "gc.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.store.Close()
	old := func() weak.Pointer[execution] {
		previous := r.execution
		previous.deferred = append(previous.deferred, func() { _ = previous.epoch })
		for i := 0; i < 1000; i++ {
			if _, err := r.after(24*time.Hour, "ui", r.targetGeneration, func() {}); err != nil {
				t.Fatal(err)
			}
		}
		pointer := weak.Make(previous)
		r.executionLive = true
		r.replaceExecution()
		return pointer
	}()
	for i := 0; i < 5; i++ {
		runtime.GC()
		if old.Value() == nil {
			runtime.KeepAlive(r)
			return
		}
	}
	runtime.KeepAlive(r)
	t.Fatal("service retained the old execution graph")
}

func TestDirectRegistrationRequiresFreshObjectFactory(t *testing.T) {
	r, err := New(filepath.Join(t.TempDir(), "factory.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.store.Close()
	err = r.RegisterApp(context.Background(), AppSpec{ID: "legacy", Initialize: func(*AppContext) error { return nil }})
	if err == nil || !strings.Contains(err.Error(), "factory") {
		t.Fatal("legacy callback reuse was silently accepted", err)
	}
}

func BenchmarkGroupExecutionReset(b *testing.B) {
	r, err := New(filepath.Join(b.TempDir(), "reset.sqlite"))
	if err != nil {
		b.Fatal(err)
	}
	defer r.store.Close()
	for b.Loop() {
		b.StopTimer()
		for i := 0; i < 1000; i++ {
			if _, err := r.after(24*time.Hour, "ui", r.targetGeneration, func() {}); err != nil {
				b.Fatal(err)
			}
		}
		r.executionLive = true
		b.StartTimer()
		r.replaceExecution()
	}
}
