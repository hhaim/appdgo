package appdgo

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"

	"appdgo/internal/model"
	"appdgo/internal/timerwheel"
)

// Execution owns everything discarded by a group restart. It is only accessed
// in G1. Workers retain copied jobs and IDs, never this object or app callbacks.
type execution struct {
	*timerEngine
	epoch           uint64
	trackedEntities map[string]bool
	cache           map[string]StateSnapshot
	saturday        bool
	apps            map[string]*appInstance
	listeners       map[ListenerHandle]listener
	eventListeners  map[ListenerHandle]eventListener
	eventStreams    map[string]*eventStream
	completions     map[string]completionRecord
	deferred        []func()
	stateWrites     map[string]stateWritePending
	schedules       map[ScheduleHandle]*scheduleRegistration
}

type timerEngine struct {
	wheel  *timerwheel.Wheel
	timers map[TimerHandle]*timerRecord
	due    []dueRecord
}

func newTimerEngine() *timerEngine {
	wheel, err := timerwheel.New(timerTick, 1024)
	if err != nil {
		panic(err)
	} // Fixed, package-owned wheel configuration.
	return &timerEngine{wheel: wheel, timers: map[TimerHandle]*timerRecord{}}
}

func newExecution(epoch uint64) *execution {
	return &execution{timerEngine: newTimerEngine(), epoch: epoch,
		trackedEntities: map[string]bool{}, cache: map[string]StateSnapshot{},
		apps: map[string]*appInstance{}, listeners: map[ListenerHandle]listener{},
		eventListeners: map[ListenerHandle]eventListener{}, eventStreams: map[string]*eventStream{},
		completions: map[string]completionRecord{}, stateWrites: map[string]stateWritePending{},
		schedules: map[ScheduleHandle]*scheduleRegistration{}}
}

// AppFactory constructs a new object without I/O or runtime registrations.
type AppFactory func() (AppSpec, error)

type appRegistration struct {
	factory      AppFactory
	config       AppConfig
	id, title    string
	dependencies []string
}

func createSpec(factory AppFactory) (spec AppSpec, err error) {
	defer func() {
		if recover() != nil {
			spec = AppSpec{}
			err = errors.New("app factory panicked")
		}
	}()
	return factory()
}

func publishEpoch(control chan uint64, epoch uint64) {
	// G1 is the only producer. Replace an obsolete queued control without a wait.
	select {
	case control <- epoch:
		return
	default:
	}
	select {
	case <-control:
	default:
	}
	select {
	case control <- epoch:
	default:
	}
}

func (r *Runtime) replaceExecution() {
	r.retainDashboardHistory(r.now().In(r.location))
	oldEpoch := r.epoch
	r.execution = newExecution(oldEpoch + 1)
	r.executionLive = false
	r.targetGeneration++
	publishEpoch(r.stateWriteEpochs, r.epoch)
	publishEpoch(r.notifyEpochs, r.epoch)
	for id, op := range r.operations {
		if op.Epoch != oldEpoch || op.FinishedAt != nil {
			continue
		}
		status, reason := "unknown", "automation execution restarted; remote outcome may be unknown"
		if op.Kind == "relative_timer" {
			status, reason = "cancelled", "automation execution restarted"
		}
		r.finish(id, status, reason)
	}
	now := r.now().UTC()
	r.status.AutomationRestarts++
	r.status.ExecutionEpoch = r.epoch
	r.status.LastRestartAt = &now
	r.status.RecoveryPhase = "suspended"
	r.status.RecoveryNotificationError = ""
	r.recoveryPending = true
	r.rebuildApps()
	r.status.AppsRunning, r.status.AppsWaiting, r.status.AppsFailed = 0, len(r.apps), 0
	r.log("automation execution restarted: epoch=%d reason=%s", r.epoch, r.status.RecoveryReason)
}

func (r *Runtime) rebuildApps() {
	ids := make([]string, 0, len(r.registrations))
	for id := range r.registrations {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		registration := r.registrations[id]
		spec, err := createSpec(registration.factory)
		if err == nil && (spec.ID != id || spec.Initialize == nil) {
			err = errors.New("factory returned an invalid app specification")
		}
		if err == nil {
			err = validateCounters(spec.Counters)
		}
		if err == nil && len(spec.ReadDependencies) > 256 {
			err = ErrBusy
		}
		if err == nil {
			for _, entity := range spec.ReadDependencies {
				if !model.ValidEntity(entity) {
					err = errors.New("invalid read dependency")
					break
				}
			}
		}
		if err == nil {
			spec.ReadDependencies = append([]string(nil), spec.ReadDependencies...)
			spec.AllowUnavailableReadDependencies = slices.Clone(spec.AllowUnavailableReadDependencies)
			err = preparePublished(&spec)
		}
		if err == nil {
			err = r.publishedCapacity(id, spec)
		}
		if err != nil {
			r.instanceErrors[id] = r.redact(err.Error())
			// Preserve immutable UX identity/dependencies without old callbacks.
			spec = AppSpec{ID: id, Title: registration.title, ReadDependencies: registration.dependencies}
		} else {
			delete(r.instanceErrors, id)
		}
		r.appGeneration++
		a := r.newAppInstance(spec, r.appGeneration)
		if err != nil {
			a.err = r.redact(err.Error())
		}
		if registration.config.ID != "" {
			a.appliedConfig = append(json.RawMessage(nil), registration.config.Config...)
			a.appliedRevision = registration.config.Revision
			a.spec.Title = registration.config.Name
		}
		r.apps[id] = a
	}
	r.refreshTrackedEntities()
}

func (r *Runtime) appPhase(a *appInstance) string {
	if a.err != "" {
		return "failed"
	}
	if !r.status.Ready {
		return "suspended"
	}
	if !r.appReady(a) && !(a.initialized && a.spec.ObserveUnavailable) {
		return "waiting_inputs"
	}
	if !a.initialized {
		return "initializing"
	}
	ready, err := r.appEventReady(a.spec.ID)
	if err != "" {
		return "failed"
	}
	if !ready {
		return "waiting_subscriptions"
	}
	return "running"
}

func (r *Runtime) reportRecovery() {
	if !r.status.Ready {
		return
	}
	running, waiting, failed, initializing := 0, 0, 0, false
	for _, a := range r.apps {
		switch r.appPhase(a) {
		case "running":
			running++
		case "failed":
			failed++
		case "initializing", "waiting_subscriptions":
			waiting++
			initializing = true
		default:
			waiting++
		}
	}
	r.status.AppsRunning, r.status.AppsWaiting, r.status.AppsFailed = running, waiting, failed
	if initializing {
		r.status.RecoveryPhase = "initializing"
		return
	}
	r.status.RecoveryPhase = "running"
	if waiting+failed > 0 {
		r.status.RecoveryPhase = "degraded"
	}
	if !r.recoveryPending {
		return
	}
	r.recoveryPending = false
	r.status.LastRestartDuration = r.now().Sub(*r.status.LastRestartAt).Seconds()
	summary := fmt.Sprintf("Automation restart completed: %d running, %d waiting, %d failed (epoch %d). Reason: %s", running, waiting, failed, r.epoch, r.status.RecoveryReason)
	r.log("%s", summary)
	if r.pagefire.Enabled {
		id, err := r.notifyService(PageFireEvent{EventID: r.id("recovery"), IncidentKey: "appdgo/recovery", Event: "info", Severity: "low", Summary: summary})
		if err != nil {
			r.status.RecoveryNotificationError = r.redact(err.Error())
			r.log("restart notification not admitted: %v", err)
		} else {
			r.recoveryNotification = id
		}
	}
}

// timerEngineFor keeps supervisor deadlines out of the replaceable execution.
func (r *Runtime) timerEngineFor(t *timerRecord) *timerEngine {
	if t.owner == "system" {
		return r.supervisor
	}
	return r.timerEngine
}

func (r *Runtime) findTimer(h TimerHandle) (*timerRecord, *timerEngine) {
	if t := r.timers[h]; t != nil {
		return t, r.timerEngine
	}
	return r.supervisor.timers[h], r.supervisor
}

func (r *Runtime) dispatchSupervisorDue(limit int) {
	for i := 0; i < limit && len(r.supervisor.due) > 0; i++ {
		d := r.supervisor.due[0]
		r.supervisor.due = r.supervisor.due[1:]
		t := r.supervisor.timers[d.handle]
		if t == nil || t.version != d.version {
			continue
		}
		if r.now().Before(t.info.Deadline) {
			_ = r.arm(d.handle, t)
			continue
		}
		delete(r.supervisor.timers, d.handle)
		t.callback()
	}
}

func (r *Runtime) ownerDispatchReady(owner string) bool {
	if owner == "system" {
		return true
	}
	if owner == "ui" {
		return r.status.Ready
	}
	a := r.apps[owner]
	if a == nil || !r.status.Ready || !a.initialized || a.err != "" || (!a.spec.ObserveUnavailable && !r.appReady(a)) {
		return false
	}
	if a.initializing {
		return true
	}
	ready, err := r.appEventReady(owner)
	return ready && err == ""
}

func (r *Runtime) deliverCompletion(completion completionRecord, result Operation) {
	if !r.validOwner(completion.owner, completion.generation) {
		return
	}
	if !r.ownerDispatchReady(completion.owner) {
		if len(r.deferred) < 4096 {
			r.deferred = append(r.deferred, func() { r.deliverCompletion(completion, result) })
		}
		return
	}
	r.invoke(completion.owner, completion.generation, func(c *AppContext) { c.count("completion"); completion.callback(c, result) })
}
