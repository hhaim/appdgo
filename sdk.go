package appdgo

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"slices"
	"sort"
	"time"

	"appdgo/counters"
	"appdgo/internal/model"
	"appdgo/internal/mqttpublish"
	"appdgo/internal/timerwheel"
)

const timerTick = 100 * time.Millisecond
const maxTimerDelay = time.Duration(1<<32-2) * timerTick

type TimerEvent struct{ Handle TimerHandle }
type StateChange struct {
	EntityID string
	Old, New StateSnapshot
}
type StateSpec struct {
	Entity    string
	Attribute string
	New       string
	Old       string
	// UsableOnly requires both snapshots to be usable.
	UsableOnly bool
}
type TimerCallback func(*AppContext, TimerEvent)
type StateCallback func(*AppContext, StateChange)
type Completion func(*AppContext, OperationResult)
type OperationResult = Operation
type AppSpec struct {
	// Recreate constructs a fresh object on HA recovery. It must not capture this app.
	Recreate          AppFactory
	ID                string
	Title             string
	ReadDependencies  []string
	PublishedEntities []PublishedEntitySpec
	published         []publishedDefinition
	// AllowUnavailableReadDependencies names tracked ReadDependencies that do
	// not gate readiness when missing or unusable.
	AllowUnavailableReadDependencies []string
	// ObserveUnavailable keeps callbacks/HTTP active after initialization when
	// a dependency becomes unusable. The app must check StateSnapshot.Usable.
	// Initial startup still waits for required inputs.
	ObserveUnavailable bool
	// AllowUnavailableInputs starts and dispatches after HA synchronization
	// even when a tracked dependency is missing or unavailable. The app must
	// check input validity before acting on it.
	AllowUnavailableInputs bool
	Initialize             func(*AppContext) error
	// PrepareConfig runs in G1 without mutation or I/O. Its returned function
	// installs an independent typed config after commit, without failure or I/O.
	PrepareConfig    func(json.RawMessage) (func(), error)
	HTTP             AppHTTPHandler
	UX               fs.FS // Immutable embedded files, rooted at index.html.
	Counters         *counters.CounterDbVec
	DashboardHistory *DashboardHistory
}
type AppInfo struct {
	Phase           string `json:"phase"`
	ID              string `json:"id"`
	Ready           bool   `json:"ready"`
	Error           string `json:"error,omitempty"`
	Title           string `json:"title,omitempty"`
	URL             string `json:"url,omitempty"`
	Type            string `json:"type,omitempty"`
	Enabled         bool   `json:"enabled"`
	Revision        int64  `json:"revision,omitempty"`
	AppliedRevision int64  `json:"applied_revision"`
	RestartRequired bool   `json:"restart_required"`
	ConfigPending   bool   `json:"config_pending"`
}
type appInstance struct {
	appliedConfig     json.RawMessage
	appliedRevision   int64
	historySource     string
	checkpointHistory bool
	spec              AppSpec
	generation        uint64
	initializing      bool
	initialized       bool
	startupBlocker    string
	err               string
	stats             appStats
	counters          *counters.CounterDbVec
	dynamicCounters   *counters.CounterDb
	counts            map[string]*counters.CounterRec
	published         map[string]*mqttpublish.Entity
	frigateContext    context.Context
	cancelFrigate     context.CancelFunc
}
type listener struct {
	spec       StateSpec
	powerEdge  PowerEdge
	owner      string
	generation uint64
	callback   StateCallback
}
type timerRecord struct {
	info                TimerInfo
	wheel               timerwheel.Timer
	owner               string
	generation, version uint64
	callback            func()
	operation           string
	calendar            *calendarSchedule
	calendarQueued      bool
	wallClock           bool
	solar               *solarSchedule
	hebcal              *hebcalSchedule
}

func (t *timerRecord) usesWallTime() bool {
	return t.calendar != nil || t.wallClock || t.solar != nil || t.hebcal != nil
}

type dueRecord struct {
	handle  TimerHandle
	version uint64
}
type completionRecord struct {
	owner      string
	generation uint64
	callback   Completion
}

// AppContext is a callback-scoped capability. It must not be retained or used
// from a goroutine. Workers receive copied inputs rather than this context.
type AppContext struct {
	runtime    *Runtime
	owner      string
	generation uint64
	active     bool
	epoch      uint64
}

func (c *AppContext) check() error {
	if c == nil || !c.active || c.epoch != c.runtime.epoch || !c.runtime.validOwner(c.owner, c.generation) {
		return errors.New("SDK calls must run inside their active G1 callback")
	}
	return nil
}

// GetState reads only the latest G1-owned cache entry. It performs no I/O or
// channel round trip, and returns a deep copy with usability/session metadata.
func (c *AppContext) GetState(entity string) (StateSnapshot, error) {
	if err := c.check(); err != nil {
		return StateSnapshot{}, err
	}
	c.count("read")
	s, ok := c.runtime.cache[entity]
	if !ok {
		return StateSnapshot{}, ErrNotFound
	}
	return s.Copy(), nil
}
func (c *AppContext) Log(format string, args ...any) {
	if c.check() == nil {
		c.runtime.log("app=%s "+format, append([]any{c.owner}, args...)...)
	}
}
func (c *AppContext) LogError(message string, err error) {
	if c.check() == nil {
		c.runtime.logLevel(slog.LevelError, "app=%s %s: %v", c.owner, message, err)
	}
}
func (c *AppContext) ListenState(spec StateSpec, callback StateCallback) (ListenerHandle, error) {
	return c.listenState(spec, 0, callback)
}

func (c *AppContext) listenState(spec StateSpec, edge PowerEdge, callback StateCallback) (ListenerHandle, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	if callback == nil || !model.ValidEntity(spec.Entity) {
		return "", errors.New("valid entity and callback required")
	}
	if spec.Attribute != "" && spec.Attribute != "state" && spec.Attribute != "all" {
		return "", errors.New("this initial API supports state or all attributes")
	}
	if !c.runtime.trackedEntities[spec.Entity] {
		return "", errors.New("declare entity in ReadDependencies before listening")
	}
	if app := c.runtime.apps[c.owner]; app != nil && !slices.Contains(app.spec.ReadDependencies, spec.Entity) {
		return "", errors.New("declare entity in this app's ReadDependencies before listening")
	}
	if len(c.runtime.listeners)+len(c.runtime.eventListeners) >= 1024 {
		return "", ErrBusy
	}
	h := ListenerHandle(c.runtime.id("listener"))
	c.runtime.listeners[h] = listener{spec, edge, c.owner, c.generation, callback}
	return h, nil
}
func (c *AppContext) CancelListener(h ListenerHandle) (bool, error) {
	if err := c.check(); err != nil {
		return false, err
	}
	l, ok := c.runtime.listeners[h]
	if !ok {
		return c.cancelEventListener(h)
	}
	if l.owner != c.owner || l.generation != c.generation {
		return false, errors.New("listener belongs to another app")
	}
	delete(c.runtime.listeners, h)
	return true, nil
}
func (c *AppContext) RunIn(delay time.Duration, callback TimerCallback) (TimerHandle, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	if callback == nil {
		return "", errors.New("timer callback required")
	}
	r, owner, generation := c.runtime, c.owner, c.generation
	delay, err := r.appTimerDelay(delay)
	if err != nil {
		return "", err
	}
	var h TimerHandle
	h, err = r.after(delay, owner, generation, func() {
		r.invoke(owner, generation, func(ctx *AppContext) { ctx.count("timer"); callback(ctx, TimerEvent{h}) })
	})
	return h, err
}
func (c *AppContext) CancelTimer(h TimerHandle) (bool, error) {
	if err := c.check(); err != nil {
		return false, err
	}
	t, ok := c.runtime.timers[h]
	if !ok {
		return false, nil
	}
	if t.owner != c.owner || t.generation != c.generation {
		return false, errors.New("timer belongs to another app")
	}
	return c.runtime.cancelTimer(h), nil
}
func (c *AppContext) ResetTimer(h TimerHandle, delay time.Duration) error {
	if err := c.check(); err != nil {
		return err
	}
	delay, err := c.runtime.appTimerDelay(delay)
	if err != nil {
		return err
	}
	t, ok := c.runtime.timers[h]
	if !ok {
		return ErrNotFound
	}
	if t.owner != c.owner || t.generation != c.generation {
		return errors.New("timer belongs to another app")
	}
	if t.usesWallTime() {
		return errors.New("cancel and recreate a time-of-day schedule instead of resetting it")
	}
	c.runtime.wheel.Stop(&t.wheel)
	t.version++
	t.info.Deadline = c.runtime.now().Add(delay)
	return c.runtime.arm(h, t)
}
func (c *AppContext) TurnOn(entity string, done Completion) (OperationHandle, error) {
	return c.control(entity, "turn_on", done)
}
func (c *AppContext) TurnOff(entity string, done Completion) (OperationHandle, error) {
	return c.control(entity, "turn_off", done)
}
func (c *AppContext) control(entity, action string, done Completion) (OperationHandle, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	id, err := c.runtime.turnOffOrOn(entity, action)
	if err == nil {
		c.count("service")
	}
	if err == nil && done != nil {
		c.runtime.completions[id] = completionRecord{c.owner, c.generation, done}
	}
	return OperationHandle(id), err
}
func (c *AppContext) GetOperation(h OperationHandle) (Operation, error) {
	if err := c.check(); err != nil {
		return Operation{}, err
	}
	op, ok := c.runtime.operations[string(h)]
	if !ok {
		return Operation{}, ErrNotFound
	}
	return copyOperation(op), nil
}

// RegisterAppFactory constructs and registers an app with a retained recovery factory.
func (r *Runtime) RegisterAppFactory(ctx context.Context, factory AppFactory) error {
	if factory == nil {
		return errors.New("app factory is required")
	}
	spec, err := createSpec(factory)
	if err != nil {
		return err
	}
	spec.Recreate = factory
	return r.RegisterApp(ctx, spec)
}

func (r *Runtime) RegisterApp(ctx context.Context, spec AppSpec) error {
	if spec.Recreate == nil {
		return errors.New("a fresh-object factory is required; use RegisterAppFactory or AppSpec.Recreate")
	}
	spec.ReadDependencies = append([]string(nil), spec.ReadDependencies...)
	spec.AllowUnavailableReadDependencies = slices.Clone(spec.AllowUnavailableReadDependencies)
	if err := preparePublished(&spec); err != nil {
		return err
	}
	_, err := r.call(ctx, func() (any, error) {
		if err := validateCounters(spec.Counters); err != nil {
			return nil, err
		}
		if !appID.MatchString(spec.ID) || spec.ID == "system" || spec.ID == "ui" || spec.Initialize == nil {
			return nil, errors.New("app ID must start with a lowercase letter and contain up to 64 lowercase letters, digits, underscores or hyphens; an initialize callback is required")
		}
		if _, ok := r.apps[spec.ID]; ok {
			return nil, errors.New("app is already registered")
		}
		if _, ok := r.instances[spec.ID]; ok {
			return nil, errors.New("ID belongs to a saved app instance")
		}
		if r.instancePending[spec.ID] {
			return nil, ErrBusy
		}
		if len(r.apps) >= 256 || len(spec.ReadDependencies) > 256 {
			return nil, ErrBusy
		}
		for _, id := range spec.ReadDependencies {
			if !model.ValidEntity(id) {
				return nil, errors.New("invalid app read dependency")
			}
		}
		if err := r.publishedCapacity(spec.ID, spec); err != nil {
			return nil, err
		}
		before := r.entityIDs()
		r.appGeneration++
		r.apps[spec.ID] = r.newAppInstance(spec, r.appGeneration)
		r.registrations[spec.ID] = appRegistration{factory: spec.Recreate, id: spec.ID, title: spec.Title, dependencies: append([]string(nil), spec.ReadDependencies...)}
		r.refreshTrackedEntities()
		if len(r.trackedEntities) > 512 {
			delete(r.apps, spec.ID)
			delete(r.registrations, spec.ID)
			r.refreshTrackedEntities()
			return nil, ErrBusy
		}
		if r.settings.Revision > 0 && !slices.Equal(before, r.entityIDs()) {
			r.restart()
		} else {
			r.initializeApps()
		}
		return nil, nil
	})
	return err
}
func (r *Runtime) StopApp(ctx context.Context, id string) error {
	_, err := r.call(ctx, func() (any, error) {
		if r.instancePending[id] {
			return nil, ErrBusy
		}
		if _, ok := r.apps[id]; !ok {
			return nil, ErrNotFound
		}
		before := r.entityIDs()
		r.removeOwned(id)
		delete(r.apps, id)
		delete(r.registrations, id)
		r.refreshTrackedEntities()
		if r.settings.Revision > 0 && !slices.Equal(before, r.entityIDs()) {
			r.restart()
		}
		return nil, nil
	})
	return err
}
func (r *Runtime) initializeApps() {
	ids := make([]string, 0, len(r.apps))
	for id := range r.apps {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	budget := 16
	for _, id := range ids {
		if budget == 0 {
			break
		}
		a := r.apps[id]
		if a.initialized || a.err != "" {
			continue
		}
		name := a.spec.Title
		if name == "" {
			name = id
		}
		blocker := "Home Assistant"
		if r.status.Ready {
			blocker = r.firstUnavailableReadDependency(a)
		}
		if blocker != "" {
			if blocker != a.startupBlocker {
				r.log("app=%s waiting to start app instance name=%q waiting_for=%q", id, name, blocker)
				a.startupBlocker = blocker
			}
			continue
		}
		budget--
		a.initialized = true
		a.initializing = true
		r.log("app=%s starting app instance name=%q", id, name)
		r.restoreDashboardHistory(id, a)
		r.invoke(id, a.generation, func(c *AppContext) {
			if err := a.spec.Initialize(c); err != nil {
				r.removeOwned(id)
				a.initialized = false
				a.err = r.redact(err.Error())
				r.logLevel(slog.LevelError, "app=%s app instance initialization failed name=%q: %s", id, name, a.err)
			}
		})
		a.initializing = false
		if len(a.spec.published) != 0 {
			r.scheduleMQTTBatch()
		}
	}
}
func (r *Runtime) appReady(a *appInstance) bool {
	return r.status.Ready && r.firstUnavailableReadDependency(a) == ""
}

func (r *Runtime) firstUnavailableReadDependency(a *appInstance) string {
	if a.spec.AllowUnavailableInputs {
		return ""
	}
	for _, id := range a.spec.ReadDependencies {
		if state := r.cache[id]; !state.Usable && !slices.Contains(a.spec.AllowUnavailableReadDependencies, id) {
			return id
		}
	}
	return ""
}
func (r *Runtime) removeOwned(owner string) {
	if a := r.apps[owner]; a != nil {
		if len(a.spec.published) != 0 {
			a.published = nil
			r.scheduleMQTTBatch()
		}
		if a.cancelFrigate != nil {
			a.cancelFrigate()
		}
	}
	for handle, registration := range r.schedules {
		if registration.owner == owner {
			r.removeSchedule(handle)
		}
	}
	for h, t := range r.timers {
		if t.owner == owner {
			r.cancelTimer(h)
		}
	}
	for h, l := range r.listeners {
		if l.owner == owner {
			delete(r.listeners, h)
		}
	}
	for h, l := range r.eventListeners {
		if l.owner == owner {
			delete(r.eventListeners, h)
		}
	}
	r.pruneEventStreams()
	for id, c := range r.completions {
		if c.owner == owner {
			delete(r.completions, id)
		}
	}
	r.cancelStateWrites(owner)
}
func (r *Runtime) validOwner(owner string, generation uint64) bool {
	if owner == "system" {
		return true
	}
	if owner == "ui" {
		return generation == r.targetGeneration
	}
	a, ok := r.apps[owner]
	return ok && a.generation == generation && a.initialized && a.err == ""
}
func (r *Runtime) invoke(owner string, generation uint64, fn func(*AppContext)) {
	if !r.validOwner(owner, generation) {
		return
	}
	c := &AppContext{runtime: r, owner: owner, generation: generation, active: true, epoch: r.epoch}
	defer func() {
		c.active = false
		if p := recover(); p != nil {
			r.log("app %s callback panicked; app stopped", owner)
			r.removeOwned(owner)
			if a := r.apps[owner]; a != nil {
				a.initialized = false
				a.err = "callback panicked; re-register the app to restart"
			}
		}
	}()
	fn(c)
	if a := r.apps[owner]; a != nil && a.checkpointHistory && r.validOwner(owner, generation) {
		a.checkpointHistory = false
		now := r.now().In(r.location)
		if r.retainAppDashboardHistory(owner, a, now) {
			r.requestDashboardHistoryWrite(now)
			r.flushDashboardHistory(now)
		}
	}
}
func (r *Runtime) dispatchState(entity string, old, new StateSnapshot) {
	r.status.StateChanges++
	handles := make([]string, 0, len(r.listeners))
	for h := range r.listeners {
		handles = append(handles, string(h))
	}
	sort.Strings(handles)
	for _, s := range handles {
		l, ok := r.listeners[ListenerHandle(s)]
		if !ok || l.spec.Entity != entity {
			continue
		}
		if l.spec.Attribute != "all" && old.Value == new.Value {
			continue
		}
		if l.spec.New != "" && l.spec.New != new.Value {
			continue
		}
		if l.spec.Old != "" && l.spec.Old != old.Value {
			continue
		}
		if l.spec.UsableOnly && (!old.Usable || !new.Usable) {
			continue
		}
		if l.powerEdge != 0 && l.powerEdge&powerTransition(old, new) == 0 {
			continue
		}
		if !r.ownerDispatchReady(l.owner) {
			continue
		}
		r.invoke(l.owner, l.generation, func(c *AppContext) { c.count("state"); l.callback(c, StateChange{entity, old.Copy(), new.Copy()}) })
	}
}
func (r *Runtime) dispatchDeferred(limit int) {
	for i := 0; i < limit && len(r.deferred) > 0; i++ {
		fn := r.deferred[0]
		r.deferred[0] = nil
		r.deferred = r.deferred[1:]
		fn()
	}
}

func (r *Runtime) after(delay time.Duration, owner string, generation uint64, fn func()) (TimerHandle, error) {
	if delay < 0 || delay > maxTimerDelay {
		return "", errors.New("relative timer delay out of range")
	}
	if (owner != "system" && len(r.timers) >= 1792) || (owner == "system" && len(r.supervisor.timers) >= r.commandLimits.MaxOutstanding+serviceCommandReserve+16) {
		return "", ErrBusy
	}
	h := TimerHandle(r.id("timer"))
	t := &timerRecord{info: TimerInfo{Handle: h, Deadline: r.now().Add(delay)}, owner: owner, generation: generation, version: 1, callback: fn}
	if err := r.arm(h, t); err != nil {
		return "", err
	}
	r.timerEngineFor(t).timers[h] = t
	return h, nil
}
func (r *Runtime) arm(h TimerHandle, t *timerRecord) error {
	if t.info.Waiting {
		return nil
	}
	delay := t.info.Deadline.Sub(r.now())
	if delay < timerTick {
		delay = timerTick
	}
	if delay > maxTimerDelay {
		delay = maxTimerDelay
	}
	version := t.version
	engine := r.timerEngineFor(t)
	return engine.wheel.Start(&t.wheel, delay, timerwheel.Event{Callback: func(any, any) {
		if t.usesWallTime() {
			if t.calendarQueued {
				return
			}
			t.calendarQueued = true
		}
		engine.due = append(engine.due, dueRecord{h, version})
	}})
}
func (r *Runtime) cancelTimer(h TimerHandle) bool {
	t, engine := r.findTimer(h)
	if t == nil {
		return false
	}
	engine.wheel.Stop(&t.wheel)
	delete(engine.timers, h)
	if t.operation != "" {
		r.finish(t.operation, "cancelled", "")
	}
	return true
}
func (r *Runtime) dispatchDue(limit int) {
	for i, budget := 0, min(limit, len(r.due)); i < budget && len(r.due) > 0; i++ {
		d := r.due[0]
		r.due = r.due[1:]
		t, ok := r.timers[d.handle]
		if !ok || t.version != d.version {
			continue
		}
		if !r.validOwner(t.owner, t.generation) {
			r.cancelTimer(d.handle)
			continue
		}
		if t.info.Waiting {
			continue
		}
		if !r.ownerDispatchReady(t.owner) {
			r.due = append(r.due, d)
			continue
		}
		if r.now().Before(t.info.Deadline) {
			t.calendarQueued = false
			t.version++
			if err := r.arm(d.handle, t); err != nil {
				r.cancelTimer(d.handle)
			}
			continue
		}
		if t.calendar != nil && t.calendar.daily {
			t.calendar.lastDate = t.info.Deadline.In(r.location).Format("2006-01-02")
			if err := r.rescheduleCalendar(d.handle, t, r.now()); err != nil {
				r.log("cannot reschedule calendar timer: %v", err)
				r.cancelTimer(d.handle)
				continue
			}
		} else if t.solar != nil {
			t.solar.lastBase = t.solar.base
			r.waitForEventTimer(t)
			r.refreshSunTimer(d.handle, t, r.now())
		} else if t.hebcal != nil {
			t.hebcal.lastStart = t.hebcal.start
			r.waitForEventTimer(t)
			if t.hebcal.offset < 0 && !r.now().Before(t.hebcal.start) {
				continue
			}
		} else {
			delete(r.timers, d.handle)
		}
		t.callback()
	}
}

func (r *Runtime) ScheduleOff(ctx context.Context, entity string, delay time.Duration) (TimerInfo, error) {
	v, err := r.call(ctx, func() (any, error) {
		if _, ok := r.entities[entity]; !ok {
			return nil, ErrNotFound
		}
		if !r.status.Ready {
			return nil, ErrNotReady
		}
		if delay < 0 || delay > maxTimerDelay {
			return nil, errors.New("relative timer delay out of range")
		}
		id, err := r.newExecutionOperation("relative_timer")
		if err != nil {
			return nil, err
		}
		h, err := r.after(delay, "ui", r.targetGeneration, func() {
			s, ok := r.cache[entity]
			if !ok || !s.Usable {
				r.finish(id, "failed", "timer expired but the entity has no usable state")
				return
			}
			if s.Value != "on" {
				r.finish(id, "skipped", "")
				return
			}
			if _, err := r.turnOffOrOn(entity, "turn_off"); err != nil {
				r.finish(id, "failed", err.Error())
			} else {
				r.finish(id, "completed", "")
			}
		})
		if err != nil {
			r.finish(id, "failed", err.Error())
			return nil, err
		}
		r.timers[h].info.EntityID = entity
		r.timers[h].operation = id
		r.progress(id, "scheduled")
		return r.timers[h].info, nil
	})
	if err != nil {
		return TimerInfo{}, err
	}
	return v.(TimerInfo), nil
}
func (r *Runtime) CancelRelativeTimer(ctx context.Context, h TimerHandle) error {
	_, err := r.call(ctx, func() (any, error) {
		t, ok := r.timers[h]
		if !ok || t.owner != "ui" {
			return nil, ErrNotFound
		}
		r.cancelTimer(h)
		return nil, nil
	})
	return err
}
