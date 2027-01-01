// Package appdgo implements a single-owner automation runtime. All mutable app,
// cache, operation and timer state is owned by the goroutine running Run.
package appdgo

import (
	"context"
	cryptorand "crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"appdgo/internal/hass"
	"appdgo/internal/model"
	"appdgo/internal/mqttpublish"
	"appdgo/internal/storage"
)

var ErrBusy = errors.New("runtime capacity exhausted; retry later")
var ErrStopped = errors.New("runtime stopped")
var ErrNotReady = errors.New("Home Assistant is not ready")
var ErrNotFound = errors.New("not found")

type SettingsInput = model.SettingsInput
type SettingsView = model.SettingsView
type Entity = model.Entity
type Operation = model.Operation
type StateSnapshot = model.State
type Status = model.Status
type TimerHandle string
type ListenerHandle string
type OperationHandle string

type request struct {
	run   func() (any, error)
	reply chan response
}
type response struct {
	value any
	err   error
}
type pending struct {
	kind      string
	operation string
	timeout   TimerHandle
	cancel    context.CancelFunc
}
type logEntry struct {
	message string
	level   slog.Level
	at      time.Time
}
type TimerInfo struct {
	Handle   TimerHandle `json:"handle"`
	EntityID string      `json:"entity_id,omitempty"`
	Deadline time.Time   `json:"deadline"`
	Waiting  bool        `json:"waiting,omitempty"`
}
type EntityView struct {
	Entity
	State StateSnapshot `json:"state"`
}
type AppEntityOwner struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type AppEntityView struct {
	EntityID string           `json:"entity_id"`
	State    StateSnapshot    `json:"state"`
	Apps     []AppEntityOwner `json:"apps"`
}
type Snapshot struct {
	Status      Status           `json:"status"`
	Settings    SettingsView     `json:"settings"`
	MQTT        MQTTSettingsView `json:"mqtt"`
	Entities    []EntityView     `json:"entities"`
	AppEntities []AppEntityView  `json:"app_entities"`
	Operations  []Operation      `json:"operations"`
	Timers      []TimerInfo      `json:"timers"`
	Apps        []AppInfo        `json:"apps"`
}

type Runtime struct {
	*execution
	supervisor           *timerEngine
	registrations        map[string]appRegistration
	executionLive        bool
	recoveryPending      bool
	recoveryNotification string
	stateWriteEpochs     chan uint64
	notifyEpochs         chan uint64
	serviceNotifyJobs    chan notificationJob
	commandLimits        CommandLimits
	commandLeases        map[string]*commandLease
	timerFactor          float64
	// Clock and tick overrides are internal seams for controlled-time tests.
	now               func() time.Time
	ticks             <-chan struct{}
	store             *storage.Store
	dashboardLayout   []model.DashboardPlacement
	dashboardSaving   bool
	dashboardHistory  map[string]storage.AppHistory
	historyDirty      map[string]bool
	historyDue        time.Time
	historyWriteDue   time.Time
	requests          chan request
	mailbox           chan func()
	dbJobs            chan storage.Job
	dbResults         chan storage.Result
	wsEvents          chan hass.Event
	logs              chan logEntry
	done              chan struct{}
	ctx               context.Context
	settings          model.Settings
	hassReads         chan struct{}
	status            Status
	entities          map[string]Entity
	operations        map[string]Operation
	opOrder           []string
	dbCallbacks       map[string]func(storage.Result)
	pending           map[int]pending
	sequence          uint64
	commandID         int
	generation        uint64
	session           uint64
	targetGeneration  uint64
	connCancel        context.CancelFunc
	wsOut             chan hass.Command
	subscriptionID    int
	subscriptionAck   bool
	initialSeen       bool
	bootstrapTimer    TimerHandle
	retryTimer        TimerHandle
	heartbeatTimer    TimerHandle
	probeRunning      bool
	probeResults      chan probeResult
	appGeneration     uint64
	workerDone        chan struct{}
	bootID            string
	networkWorkers    sync.WaitGroup
	location          *time.Location
	appTypes          map[string]AppType
	instances         map[string]AppConfig
	instanceErrors    map[string]string
	instancePending   map[string]bool
	pagefire          model.PageFireSettings
	frigate           model.FrigateSettings
	frigateJobs       chan frigateNotificationJob
	frigateTesting    bool
	mqttSettings      model.MQTTSettings
	mqttStatus        mqttpublish.Status
	mqttBatchTimer    timerRecord
	mqttUpdates       chan mqttpublish.Snapshot
	mqttStatuses      chan mqttpublish.Status
	mqttCommands      chan mqttpublish.Command
	mqttProbeRunning  bool
	notifyJobs        chan notificationJob
	notifyResults     chan notificationResult
	stateWriteJobs    chan hass.StateWriteJob
	stateWriteResults chan hass.StateWriteResult
	sessionContext    context.Context
}
type probeResult struct {
	id      string
	err     error
	mqtt    bool
	frigate bool
}

func New(databasePath string) (*Runtime, error) {
	return NewWithBackup(databasePath, "", "")
}

// NewWithBackup enables profile-specific SQLite backups when backupDir is set.
func NewWithBackup(databasePath, backupDir, profile string) (*Runtime, error) {
	store, err := storage.OpenWithBackup(databasePath, backupDir, profile)
	if err != nil {
		return nil, err
	}
	s, entities, err := store.Load()
	if err != nil {
		store.Close()
		return nil, err
	}
	if s.Revision > 0 {
		token := s.AccessToken
		if _, err := (SettingsInput{URL: s.URL, AccessToken: &token, Timezone: s.Timezone}).Candidate(s); err != nil {
			store.Close()
			return nil, fmt.Errorf("stored settings are invalid: %w", err)
		}
	}
	r := &Runtime{execution: newExecution(1), supervisor: newTimerEngine(), now: time.Now, store: store, requests: make(chan request, 64), dbJobs: make(chan storage.Job, 32), dbResults: make(chan storage.Result, 32), wsEvents: make(chan hass.Event, 256), logs: make(chan logEntry, 128), done: make(chan struct{}), settings: s, entities: map[string]Entity{}, operations: map[string]Operation{}, dbCallbacks: map[string]func(storage.Result){}, pending: map[int]pending{}, probeResults: make(chan probeResult, 4), targetGeneration: 1,
		registrations: map[string]appRegistration{}, commandLeases: map[string]*commandLease{}, commandLimits: DefaultCommandLimits(), stateWriteEpochs: make(chan uint64, 1), notifyEpochs: make(chan uint64, 1)}
	r.appTypes = map[string]AppType{}
	r.timerFactor = 1
	r.instances = map[string]AppConfig{}
	r.instanceErrors = map[string]string{}
	r.instancePending = map[string]bool{}
	instances, pagefire, err := store.LoadPlatform()
	if err != nil {
		store.Close()
		return nil, err
	}
	for _, a := range instances {
		r.instances[a.ID] = a
	}
	r.dashboardLayout, err = store.LoadDashboardLayout()
	if err != nil {
		store.Close()
		return nil, err
	}
	r.dashboardHistory, err = store.LoadAppHistory()
	if err != nil {
		slog.Warn("could not load dashboard history", "error", err)
		r.dashboardHistory = make(map[string]storage.AppHistory)
	}
	r.historyDirty = make(map[string]bool)
	r.pagefire = pagefire
	r.frigate, err = store.LoadFrigate()
	if err != nil {
		store.Close()
		return nil, err
	}
	r.frigateJobs = make(chan frigateNotificationJob, 4)
	r.mqttSettings, err = store.LoadMQTT()
	if err != nil {
		store.Close()
		return nil, err
	}
	r.mqttStatus.Phase = "disabled"
	if r.mqttSettings.Enabled {
		r.mqttStatus.Phase = "connecting"
	}
	r.mqttBatchTimer = timerRecord{info: TimerInfo{Handle: mqttBatchHandle}, owner: "system", callback: r.sendMQTTSnapshot}
	r.mqttUpdates = make(chan mqttpublish.Snapshot, 1)
	r.mqttStatuses = make(chan mqttpublish.Status, 4)
	r.mqttCommands = make(chan mqttpublish.Command, 64)
	// MQTT and Frigate each admit one connection probe at a time.
	r.mailbox = make(chan func(), 2)
	r.serviceNotifyJobs = make(chan notificationJob, serviceCommandReserve)
	r.notifyJobs = make(chan notificationJob, r.commandLimits.MaxOutstanding)
	r.notifyResults = make(chan notificationResult, r.commandLimits.MaxOutstanding)
	r.stateWriteJobs = make(chan hass.StateWriteJob, r.commandLimits.MaxOutstanding)
	r.stateWriteResults = make(chan hass.StateWriteResult, r.commandLimits.MaxOutstanding)
	r.hassReads = make(chan struct{}, 4)
	r.bootID = cryptorand.Text()
	r.location = time.UTC
	if s.Revision > 0 {
		r.location, err = time.LoadLocation(s.Timezone)
		if err != nil {
			store.Close()
			return nil, errors.New("stored IANA timezone is unavailable")
		}
	}
	for _, e := range entities {
		r.entities[e.ID] = e
	}
	r.refreshTrackedEntities()
	r.status = Status{Phase: "unconfigured", Timezone: s.Timezone, ExecutionEpoch: 1, RecoveryPhase: "suspended"}
	return r, nil
}

// Run may be called once. It owns G1 and shuts down the SQL worker before closing
// the store. Commands in flight are never replayed after a session is replaced.
func (r *Runtime) Run(ctx context.Context) {
	r.ctx = ctx
	r.startMQTTWorker(ctx)
	r.refreshMQTT()
	r.historyDue = r.now().Add(time.Hour)
	r.networkWorkers.Add(1)
	go func() {
		defer r.networkWorkers.Done()
		runNotifications(ctx, r.notifyJobs, r.notifyResults, r.notifyEpochs, r.serviceNotifyJobs)
	}()
	for range 2 {
		r.networkWorkers.Add(1)
		go func() {
			defer r.networkWorkers.Done()
			runFrigateNotifications(ctx, r.frigateJobs, r.notifyResults)
		}()
	}
	r.networkWorkers.Add(1)
	go func() {
		defer r.networkWorkers.Done()
		hass.RunStateWrites(ctx, r.stateWriteJobs, r.stateWriteResults, r.stateWriteEpochs)
	}()
	dbCtx, cancelDB := context.WithCancel(context.Background())
	r.workerDone = make(chan struct{})
	go func() { defer close(r.workerDone); r.store.Run(dbCtx, r.dbJobs, r.dbResults) }()
	logCtx, cancelLog := context.WithCancel(ctx)
	go func() {
		for {
			select {
			case <-logCtx.Done():
				return
			case e := <-r.logs:
				record := slog.NewRecord(e.at, e.level, e.message, 0)
				_ = slog.Default().Handler().Handle(logCtx, record)
			}
		}
	}()
	defer func() {
		if r.connCancel != nil {
			r.connCancel()
		}
		r.networkWorkers.Wait()
		cancelDB()
		<-r.workerDone
		cancelLog()
		r.store.Close()
		close(r.done)
	}()
	if r.settings.Revision > 0 {
		r.restart()
	}
	ticks := r.ticks
	if ticks == nil {
		realTicks := make(chan struct{})
		go tickWorker(ctx, realTicks)
		ticks = realTicks
	}
	for {
		select {
		case <-ctx.Done():
			return
		case q := <-r.requests:
			r.handleRequest(q)
		case complete := <-r.mailbox:
			complete()
		case result := <-r.dbResults:
			r.handleDBResult(result)
		case ev := <-r.wsEvents:
			r.handleWS(ev)
		case result := <-r.probeResults:
			r.handleProbeResult(result)
		case result := <-r.notifyResults:
			r.handleNotificationResult(result)
		case result := <-r.stateWriteResults:
			r.handleStateWrite(result)
		case status := <-r.mqttStatuses:
			r.mqttStatus = status
		case command := <-r.mqttCommands:
			r.handleMQTTCommand(command)
		case <-ticks:
			r.handleTick()
		}
	}
}

// postCompletion is called only by workers, using their shutdown context.
func (r *Runtime) postCompletion(ctx context.Context, complete func()) bool {
	select {
	case r.mailbox <- complete:
		return true
	case <-ctx.Done():
		return false
	}
}

func tickWorker(ctx context.Context, ticks chan<- struct{}) {
	ticker := time.NewTicker(timerTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			select {
			case ticks <- struct{}{}:
			case <-ctx.Done():
				return
			}
		}
	}
}

func (r *Runtime) handleTick() {
	r.supervisor.wheel.OnTick()
	r.dispatchSupervisorDue(64)
	r.wheel.OnTick()
	r.queueCalendarDue(r.now())
	r.dispatchDue(64)
	r.dispatchDeferred(64)
	r.initializeApps()
	r.reportRecovery()
	r.checkpointDashboardHistory(r.now())
}

func (r *Runtime) handleRequest(q request) {
	v, err := q.run()
	q.reply <- response{v, err}
}

func (r *Runtime) handleDBResult(result storage.Result) {
	if cb, ok := r.dbCallbacks[result.ID]; ok {
		delete(r.dbCallbacks, result.ID)
		cb(result)
	}
}

func (r *Runtime) handleProbeResult(result probeResult) {
	switch {
	case result.frigate:
		r.frigateTesting = false
	case result.mqtt:
		r.mqttProbeRunning = false
	default:
		r.probeRunning = false
	}
	if result.err != nil {
		r.finish(result.id, "failed", result.err.Error())
	} else {
		r.finish(result.id, "completed", "")
	}
}
func (r *Runtime) Done() <-chan struct{} { return r.done }
func (r *Runtime) call(ctx context.Context, fn func() (any, error)) (any, error) {
	q := request{fn, make(chan response, 1)}
	select {
	case r.requests <- q:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.done:
		return nil, ErrStopped
	}
	select {
	case result := <-q.reply:
		return result.value, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.done:
		return nil, ErrStopped
	}
}
func (r *Runtime) id(prefix string) string {
	r.sequence++
	return fmt.Sprintf("%s-%s-%d", prefix, r.bootID, r.sequence)
}
func (r *Runtime) redact(s string) string {
	if r.settings.AccessToken != "" {
		s = strings.ReplaceAll(s, r.settings.AccessToken, "[redacted]")
	}
	if r.pagefire.Key != "" {
		s = strings.ReplaceAll(s, r.pagefire.Key, "[redacted]")
	}
	if r.frigate.TelegramToken != "" {
		s = strings.ReplaceAll(s, r.frigate.TelegramToken, "[redacted]")
	}
	if r.mqttSettings.Password != "" {
		s = strings.ReplaceAll(s, r.mqttSettings.Password, "[redacted]")
	}
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}
func (r *Runtime) log(format string, args ...any) {
	r.logLevel(slog.LevelInfo, format, args...)
}

func (r *Runtime) logLevel(level slog.Level, format string, args ...any) {
	message := r.redact(fmt.Sprintf(format, args...))
	select {
	case r.logs <- logEntry{message: message, level: level, at: r.now().In(r.location)}:
	default:
	}
}

func (r *Runtime) newOperation(kind string) (string, error) {
	return r.allocateOperation(kind, 2*r.commandLimits.MaxOutstanding+serviceCommandReserve)
}
func (r *Runtime) allocateOperation(kind string, capacity int) (string, error) {
	for len(r.opOrder) >= capacity {
		index := -1
		for i, id := range r.opOrder {
			if r.operations[id].FinishedAt != nil {
				index = i
				break
			}
		}
		if index < 0 {
			return "", ErrBusy
		}
		delete(r.operations, r.opOrder[index])
		r.opOrder = append(r.opOrder[:index], r.opOrder[index+1:]...)
	}
	id := r.id("op")
	r.operations[id] = Operation{ID: id, Kind: kind, Status: "queued", CreatedAt: r.now().UTC()}
	r.opOrder = append(r.opOrder, id)
	return id, nil
}
func (r *Runtime) finish(id, status, err string) {
	op, ok := r.operations[id]
	if !ok || op.FinishedAt != nil {
		return
	}
	now := r.now().UTC()
	op.Status = status
	op.Error = r.redact(err)
	op.FinishedAt = &now
	r.operations[id] = op
	r.terminalCommand(id)
	if completion, ok := r.completions[id]; ok {
		delete(r.completions, id)
		result := copyOperation(op)
		r.deferred = append(r.deferred, func() {
			r.deliverCompletion(completion, result)
		})
	}
}
func (r *Runtime) progress(id, status string) {
	op, ok := r.operations[id]
	if ok && op.FinishedAt == nil {
		op.Status = status
		r.operations[id] = op
	}
}
func (r *Runtime) persist(kind string, run func(*sql.DB) (any, error), done func(storage.Result)) (string, error) {
	id, err := r.newOperation(kind)
	if err != nil {
		return "", err
	}
	job := storage.Job{ID: id, Run: run}
	select {
	case r.dbJobs <- job:
		r.dbCallbacks[id] = func(result storage.Result) {
			if result.Err != nil {
				if errors.Is(result.Err, storage.ErrConflict) {
					r.finish(id, "conflict", result.Err.Error())
				} else {
					r.status.StorageError = "SQLite write failed"
					r.finish(id, "failed", "SQLite write failed; configuration was not applied")
				}
				return
			}
			r.status.StorageError = ""
			done(result)
			r.finish(id, "completed", "")
		}
		return id, nil
	default:
		delete(r.operations, id)
		r.opOrder = r.opOrder[:len(r.opOrder)-1]
		return "", ErrBusy
	}
}
func (r *Runtime) SaveSettings(ctx context.Context, in SettingsInput) (string, error) {
	in.Timezone = strings.TrimSpace(in.Timezone)
	location, locationErr := loadTimezone(in.Timezone)
	if locationErr != nil {
		return "", locationErr
	}
	v, err := r.call(ctx, func() (any, error) {
		if in.ExpectedRevision != r.settings.Revision {
			return nil, storage.ErrConflict
		}
		s, err := in.Candidate(r.settings)
		if err != nil {
			return nil, err
		}
		expected := in.ExpectedRevision
		return r.persist("save_settings", func(db *sql.DB) (any, error) { return storage.SaveSettings(db, s, expected) }, func(result storage.Result) {
			old := r.settings
			r.settings = result.Value.(model.Settings)
			r.location = location
			if old.Timezone != r.settings.Timezone {
				r.recalculateCalendar(r.now())
			}
			if old.URL != r.settings.URL || old.AccessToken != r.settings.AccessToken || old.Revision == 0 {
				r.restart()
			}
		})
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func loadTimezone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, errors.New("an explicit IANA timezone is required")
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, errors.New("unknown IANA timezone")
	}
	return location, nil
}

func (r *Runtime) TestConnection(ctx context.Context, in SettingsInput) (string, error) {
	in.Timezone = strings.TrimSpace(in.Timezone)
	if _, err := loadTimezone(in.Timezone); err != nil {
		return "", err
	}
	v, err := r.call(ctx, func() (any, error) {
		if r.probeRunning {
			return nil, ErrBusy
		}
		s, err := in.Candidate(r.settings)
		if err != nil {
			return nil, err
		}
		id, err := r.newOperation("test_connection")
		if err != nil {
			return nil, err
		}
		r.probeRunning = true
		r.progress(id, "testing")
		r.networkWorkers.Add(1)
		go func() {
			defer r.networkWorkers.Done()
			ctx, cancel := context.WithTimeout(r.ctx, 15*time.Second)
			defer cancel()
			err := hass.Probe(ctx, s)
			select {
			case r.probeResults <- probeResult{id: id, err: err}:
			case <-r.ctx.Done():
			}
		}()
		return id, nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}
func (r *Runtime) Reconnect(ctx context.Context) (string, error) {
	v, err := r.call(ctx, func() (any, error) {
		if r.settings.Revision == 0 {
			return nil, errors.New("save Home Assistant settings first")
		}
		id, err := r.newOperation("reconnect")
		if err != nil {
			return nil, err
		}
		r.restart()
		r.finish(id, "completed", "")
		return id, nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func (r *Runtime) SaveEntity(ctx context.Context, e Entity) (string, error) {
	v, err := r.call(ctx, func() (any, error) {
		e.ID = strings.TrimSpace(e.ID)
		e.Name = strings.TrimSpace(e.Name)
		if !model.ValidEntity(e.ID) || len(e.Name) > 200 {
			return nil, errors.New("enter a valid domain.entity_id and a name up to 200 characters")
		}
		if _, exists := r.entities[e.ID]; !exists && len(r.entities) >= 256 {
			return nil, ErrBusy
		}
		return r.persist("save_entity", func(db *sql.DB) (any, error) { return nil, storage.SaveEntity(db, e) }, func(storage.Result) {
			_, exists := r.entities[e.ID]
			r.entities[e.ID] = e
			r.refreshTrackedEntities()
			if !exists && r.settings.Revision > 0 {
				r.restart()
			}
		})
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}
func (r *Runtime) RemoveEntity(ctx context.Context, id string) (string, error) {
	v, err := r.call(ctx, func() (any, error) {
		if _, ok := r.entities[id]; !ok {
			return nil, ErrNotFound
		}
		for _, app := range r.apps {
			for _, dep := range app.spec.ReadDependencies {
				if dep == id {
					return nil, errors.New("entity is required by a registered app")
				}
			}
		}
		return r.persist("remove_entity", func(db *sql.DB) (any, error) { return nil, storage.DeleteEntity(db, id) }, func(storage.Result) {
			delete(r.entities, id)
			r.refreshTrackedEntities()
			for h, t := range r.timers {
				if t.info.EntityID == id {
					r.cancelTimer(h)
				}
			}
			if r.settings.Revision > 0 {
				r.restart()
			}
		})
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func (r *Runtime) refreshTrackedEntities() {
	set := map[string]bool{}
	for id := range r.entities {
		set[id] = true
	}
	for _, a := range r.apps {
		for _, id := range a.spec.ReadDependencies {
			set[id] = true
		}
	}
	r.trackedEntities = set
	for id := range r.cache {
		if !set[id] {
			delete(r.cache, id)
		}
	}
}

func (r *Runtime) entityIDs() []string {
	ids := make([]string, 0, len(r.trackedEntities))
	for id := range r.trackedEntities {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
func (r *Runtime) invalidate() {
	wasReady := r.status.Ready
	r.status.Ready = false
	r.status.Authenticated = false
	r.status.TransportConnected = false
	if wasReady && r.mqttSettings.Enabled {
		r.refreshMQTT()
	}
}
func (r *Runtime) clearSession() {
	r.invalidate()
	if r.executionLive {
		r.replaceExecution()
	}
	r.sessionContext = nil
	if r.connCancel != nil {
		r.connCancel()
		r.connCancel = nil
	}
	r.cancelTimer(r.retryTimer)
	r.cancelTimer(r.heartbeatTimer)
	r.cancelTimer(r.bootstrapTimer)
	for id, p := range r.pending {
		if p.cancel != nil {
			p.cancel()
		}
		r.cancelTimer(p.timeout)
		if p.operation != "" {
			r.finish(p.operation, "unknown", "connection interrupted; remote outcome is unknown")
		}
		delete(r.pending, id)
	}
	r.cache = map[string]StateSnapshot{}
	r.wsOut = nil
}
func (r *Runtime) restart() {
	if r.executionLive {
		r.status.RecoveryReason = "Home Assistant session restarted"
	}
	r.clearSession()
	r.generation++
	r.status.ReconnectAttempt = 0
	r.status.LastError = ""
	r.startSession()
}
func (r *Runtime) startSession() {
	if r.ctx.Err() != nil {
		return
	}
	r.session++
	r.commandID = 0
	r.subscriptionID = 0
	r.subscriptionAck = false
	r.initialSeen = false
	r.status.Phase = "connecting"
	r.status.Version = ""
	r.status.ConnectedAt = nil
	r.status.LastHeartbeatAt = nil
	ctx, cancel := context.WithCancel(r.ctx)
	r.sessionContext = ctx
	r.connCancel = cancel
	// Keep command IDs ordered on the wire. Application leases limit app jobs,
	// leaving reserved protocol slots in this single FIFO.
	r.wsOut = make(chan hass.Command, r.commandLimits.MaxOutstanding+serviceCommandReserve)
	s, generation, session, out := r.settings, r.generation, r.session, r.wsOut
	r.networkWorkers.Add(1)
	go func() {
		defer r.networkWorkers.Done()
		hass.Run(ctx, s, generation, session, out, r.wsEvents)
		select {
		case r.wsEvents <- hass.Event{Kind: "session_closed", Session: session, Generation: generation}:
		case <-r.ctx.Done():
		}
	}()
}
func (r *Runtime) disconnect(reason string, auth bool) {
	if r.executionLive {
		r.status.RecoveryReason = r.redact(reason)
	}
	r.clearSession()
	r.status.LastError = r.redact(reason)
	if auth {
		r.status.Phase = "auth_error"
		return
	}
	r.status.Phase = "reconnecting"
	r.status.ReconnectAttempt++
	delay := time.Second * time.Duration(1<<min(r.status.ReconnectAttempt-1, 5))
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	delay += time.Duration(rand.Intn(250)) * time.Millisecond
	r.retryTimer, _ = r.after(delay, "system", 0, func() { r.startSession() })
}

func (r *Runtime) send(kind string, message map[string]any, op string) (int, error) {
	if r.wsOut == nil || !r.status.Authenticated {
		return 0, ErrNotReady
	}
	protocol := op == ""
	protocolCount := 0
	for _, p := range r.pending {
		if p.operation == "" {
			protocolCount++
		}
	}
	if protocol && protocolCount >= serviceCommandReserve {
		return 0, ErrBusy
	}
	r.commandID++
	id, session := r.commandID, r.session
	message["id"] = id
	if !protocol {
		raw, err := json.Marshal(message)
		if err != nil || len(raw) > maxSDKPayload {
			return 0, errors.New("command exceeds 64 KiB")
		}
		if err = r.reserveCommand(op, len(raw)); err != nil {
			return 0, err
		}
		r.commandLeases[op].session = r.session
	}
	ctx, cancel := context.WithCancel(r.sessionContext)
	timer, err := r.after(10*time.Second, "system", 0, func() {
		if r.session != session {
			return
		}
		p, ok := r.pending[id]
		if !ok {
			return
		}
		p.cancel()
		delete(r.pending, id)
		if p.operation != "" {
			r.finish(p.operation, "unknown", "Home Assistant response timed out; remote outcome is unknown")
		}
		if p.operation == "" {
			r.disconnect("Home Assistant heartbeat or subscription timed out", false)
		}
	})
	if err != nil {
		cancel()
		if !protocol {
			delete(r.commandLeases, op)
		}
		return 0, err
	}
	r.pending[id] = pending{kind: kind, operation: op, timeout: timer, cancel: cancel}
	select {
	case r.wsOut <- hass.Command{ID: id, Message: message, Epoch: r.epoch, Operation: op, Context: ctx}:
		return id, nil
	default:
		cancel()
		r.cancelTimer(timer)
		delete(r.pending, id)
		if !protocol {
			delete(r.commandLeases, op)
			r.status.CommandsRejected++
		}
		return 0, ErrBusy
	}
}
func (r *Runtime) ping() {
	if _, err := r.send("ping", map[string]any{"type": "ping"}, ""); err != nil {
		r.disconnect("cannot schedule Home Assistant heartbeat", false)
	}
}
func (r *Runtime) maybeReady() {
	if !r.subscriptionAck || !r.initialSeen || r.status.LastHeartbeatAt == nil {
		return
	}
	r.cancelTimer(r.bootstrapTimer)
	wasReady := r.status.Ready
	r.status.Ready = true
	r.status.Phase = "ready"
	r.status.LastError = ""
	r.status.ReconnectAttempt = 0
	if !wasReady {
		r.executionLive = true
		r.status.RecoveryPhase = "initializing"
		r.initializeApps()
		r.scheduleMQTTBatch()
		r.reportRecovery()
	}
}
func (r *Runtime) handleWS(ev hass.Event) {
	if ev.Kind == "session_closed" {
		for id, lease := range r.commandLeases {
			if lease.session == ev.Session {
				r.releaseCommandTransport(id)
			}
		}
		return
	}
	if ev.Kind == "released" {
		r.releaseCommandTransport(ev.Operation)
		return
	}
	if ev.Generation != r.generation || ev.Session != r.session || r.wsOut == nil {
		return
	}
	now := r.now().UTC()
	switch ev.Kind {
	case "connecting":
		r.status.Phase = "connecting"
	case "authenticating":
		r.status.TransportConnected = true
		r.status.Phase = "authenticating"
	case "authenticated":
		r.status.Authenticated = true
		r.status.TransportConnected = true
		r.status.Version = r.redact(ev.Frame.Version)
		r.status.Phase = "synchronizing"
		r.status.ConnectedAt = &now
		ids := r.entityIDs()
		if len(ids) == 0 {
			r.subscriptionAck = true
			r.initialSeen = true
		} else {
			id, err := r.send("subscribe", map[string]any{"type": "subscribe_entities", "entity_ids": ids}, "")
			if err != nil {
				r.disconnect("cannot subscribe to entity states", false)
				return
			}
			r.subscriptionID = id
			r.bootstrapTimer, _ = r.after(15*time.Second, "system", 0, func() { r.disconnect("initial entity state synchronization timed out", false) })
		}
		if err := r.restoreEventStreams(); err != nil {
			r.disconnect("cannot restore event subscriptions", false)
			return
		}
		r.ping()
	case "disconnected":
		r.disconnect(ev.Error, false)
	case "auth_error":
		r.disconnect(ev.Error, true)
	case "sending":
		if p, ok := r.pending[ev.ID]; ok {
			r.progress(p.operation, "sending")
		}
	case "sent":
		if p, ok := r.pending[ev.ID]; ok {
			r.progress(p.operation, "sent")
		}
	case "frame":
		r.status.LastMessageAt = &now
		f := ev.Frame
		if f.Type == "event" && r.subscriptionID != 0 && f.ID == r.subscriptionID {
			initial := !r.initialSeen
			if err := r.applyDelta(f.Event, initial); err != nil {
				r.disconnect("invalid entity state stream; resynchronizing", false)
				return
			}
			r.initialSeen = true
			r.maybeReady()
			return
		}
		if f.Type == "event" {
			r.handleEventFrame(f)
			return
		}
		p, ok := r.pending[f.ID]
		if !ok {
			return
		}
		if f.Type != "result" && f.Type != "pong" {
			return
		}
		delete(r.pending, f.ID)
		if p.cancel != nil {
			p.cancel()
		}
		r.cancelTimer(p.timeout)
		if p.kind == "ping" {
			if f.Type != "pong" {
				r.disconnect("invalid heartbeat response", false)
				return
			}
			r.status.LastHeartbeatAt = &now
			r.heartbeatTimer, _ = r.after(30*time.Second, "system", 0, func() { r.ping() })
			r.maybeReady()
			return
		}
		if p.kind == "event_subscribe" {
			r.eventSubscriptionResult(f)
			return
		}
		if p.kind == "event_unsubscribe" {
			if !f.Success {
				r.disconnect("event unsubscription rejected; resetting session", false)
			}
			return
		}
		if !f.Success {
			if p.kind == "subscribe" {
				r.disconnect("entity subscription rejected; check token permissions and HA version", false)
			} else {
				r.finish(p.operation, "failed", "Home Assistant rejected the request")
			}
			return
		}
		if p.kind == "subscribe" {
			r.subscriptionAck = true
			r.maybeReady()
		} else {
			if len(f.Result) > maxSDKPayload {
				r.finish(p.operation, "failed", "HA result exceeds SDK payload limit")
				return
			}
			if op, ok := r.operations[p.operation]; ok {
				op.Result = append(json.RawMessage(nil), f.Result...)
				r.operations[p.operation] = op
			}
			r.finish(p.operation, "acknowledged", "")
		}
	}
}

func (r *Runtime) applyDelta(raw json.RawMessage, initial bool) error {
	var delta struct {
		Added   map[string]json.RawMessage `json:"a"`
		Changed map[string]struct {
			Plus  map[string]json.RawMessage `json:"+"`
			Minus struct {
				Attributes []string `json:"a"`
			} `json:"-,"`
		} `json:"c"`
		Removed []string `json:"r"`
	}
	if err := json.Unmarshal(raw, &delta); err != nil {
		return err
	}
	if initial {
		r.cache = map[string]StateSnapshot{}
		r.saturday = false
	}
	apply := func(id string, s StateSnapshot, removed bool) {
		if !r.trackedEntities[id] {
			return
		}
		old := r.cache[id]
		s.EntityID = id
		s.Revision = old.Revision + 1
		s.Session = r.session
		s.ReceivedAt = r.now().UTC()
		s.Usable = !removed && s.Value != "unknown" && s.Value != "unavailable"
		r.cache[id] = s
		if id == HebcalEntity {
			if s.Usable {
				r.saturday = s.Value == "on"
			}
			r.refreshHebcalTimers(r.now())
		}
		if id == "sun.sun" {
			r.refreshSunTimers(r.now())
		}
		if !initial && r.status.Ready {
			if old.Usable && s.Usable && old.Value == "off" && s.Value == "on" {
				r.status.HAOffToOnEvents++
			}
			r.dispatchState(id, old, s)
		}
	}
	for id, raw := range delta.Added {
		if !r.trackedEntities[id] {
			continue
		}
		var s struct {
			Value      string          `json:"s"`
			Attributes map[string]any  `json:"a"`
			Context    json.RawMessage `json:"c"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		apply(id, StateSnapshot{Value: s.Value, Attributes: s.Attributes, HAContextID: haContextID(s.Context)}, false)
	}
	for id, change := range delta.Changed {
		if !r.trackedEntities[id] {
			continue
		}
		previous, exists := r.cache[id]
		if !exists {
			return errors.New("entity delta has no baseline")
		}
		s := previous.Copy()
		if v, ok := change.Plus["s"]; ok {
			if err := json.Unmarshal(v, &s.Value); err != nil {
				return err
			}
			if s.Value != previous.Value {
				// Attribute updates may retain the context, but attribution of a
				// new state requires context supplied with the change.
				s.HAContextID = ""
			}
		}
		if v, ok := change.Plus["c"]; ok {
			s.HAContextID = haContextID(v)
		}
		if v, ok := change.Plus["a"]; ok {
			var attrs map[string]any
			if err := json.Unmarshal(v, &attrs); err != nil {
				return err
			}
			if s.Attributes == nil {
				s.Attributes = map[string]any{}
			}
			for k, v := range attrs {
				s.Attributes[k] = v
			}
		}
		for _, k := range change.Minus.Attributes {
			delete(s.Attributes, k)
		}
		apply(id, s, false)
	}
	for _, id := range delta.Removed {
		apply(id, StateSnapshot{}, true)
	}
	if !initial && r.status.Ready {
		r.initializeApps()
		r.reportRecovery()
	}
	return nil
}

// Compact Home Assistant entity updates encode a context as an ID or object.
func haContextID(raw json.RawMessage) string {
	var id string
	if json.Unmarshal(raw, &id) == nil {
		return id
	}
	var context struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &context) != nil {
		return ""
	}
	return context.ID
}

func (r *Runtime) turnOffOrOn(entity, action string) (string, error) {
	if !r.status.Ready {
		return "", ErrNotReady
	}
	if !model.ValidEntity(entity) || (action != "turn_on" && action != "turn_off") {
		return "", errors.New("only turn_on and turn_off are supported")
	}
	if !r.trackedEntities[entity] {
		return "", ErrNotFound
	}
	return r.callService(ServiceCall{Domain: "homeassistant", Service: action, Target: map[string]any{"entity_id": entity}}, action)
}
func (r *Runtime) Control(ctx context.Context, entity, action string) (string, error) {
	v, err := r.call(ctx, func() (any, error) { return r.turnOffOrOn(entity, action) })
	if err != nil {
		return "", err
	}
	return v.(string), nil
}
func (r *Runtime) Operation(ctx context.Context, id string) (Operation, error) {
	v, err := r.call(ctx, func() (any, error) {
		op, ok := r.operations[id]
		if !ok {
			return nil, ErrNotFound
		}
		return copyOperation(op), nil
	})
	if err != nil {
		return Operation{}, err
	}
	return v.(Operation), nil
}
func copyOperation(op Operation) Operation {
	op.Result = append(json.RawMessage(nil), op.Result...)
	if op.FinishedAt != nil {
		t := *op.FinishedAt
		op.FinishedAt = &t
	}
	return op
}

func (r *Runtime) appEntityViews(apps []AppInfo) []AppEntityView {
	ownersByEntity := make(map[string][]AppEntityOwner)
	for _, info := range apps {
		app := r.apps[info.ID]
		if app == nil {
			continue
		}
		owner := AppEntityOwner{ID: info.ID, Name: info.Title}
		for _, id := range app.spec.ReadDependencies {
			owners := ownersByEntity[id]
			if len(owners) == 0 || owners[len(owners)-1].ID != owner.ID {
				ownersByEntity[id] = append(owners, owner)
			}
		}
	}
	views := make([]AppEntityView, 0, len(ownersByEntity))
	for id, owners := range ownersByEntity {
		state := r.cache[id].Copy()
		state.EntityID = id
		views = append(views, AppEntityView{EntityID: id, State: state, Apps: owners})
	}
	sort.Slice(views, func(i, j int) bool { return views[i].EntityID < views[j].EntityID })
	return views
}

func (r *Runtime) Snapshot(ctx context.Context) (Snapshot, error) {
	v, err := r.call(ctx, func() (any, error) {
		s := r.status
		s.URL = r.settings.URL
		s.Timezone = r.settings.Timezone
		s.SavedRevision = r.settings.Revision
		s.AppliedRevision = r.settings.Revision
		s.LocalTime = r.now().In(r.location).Format(time.RFC3339)
		s.CommandsOutstanding = len(r.commandLeases)
		s.CommandPayloadBytes = r.commandBytes()
		for _, field := range []**time.Time{&s.ConnectedAt, &s.LastMessageAt, &s.LastHeartbeatAt, &s.LastRestartAt} {
			if *field != nil {
				t := **field
				*field = &t
			}
		}
		snap := Snapshot{Status: s, Settings: r.settings.View(), MQTT: r.mqttSettingsView(), Entities: []EntityView{}, Operations: []Operation{}, Timers: []TimerInfo{}, Apps: []AppInfo{}}
		ids := make([]string, 0, len(r.entities))
		for id := range r.entities {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			state := r.cache[id].Copy()
			state.EntityID = id
			snap.Entities = append(snap.Entities, EntityView{r.entities[id], state})
		}
		for i := len(r.opOrder) - 1; i >= 0 && len(snap.Operations) < 30; i-- {
			snap.Operations = append(snap.Operations, copyOperation(r.operations[r.opOrder[i]]))
		}
		activeTimers := 0
		for _, t := range r.timers {
			if !t.info.Waiting {
				activeTimers++
			}
			if t.owner == "ui" {
				snap.Timers = append(snap.Timers, t.info)
			}
		}
		sort.Slice(snap.Timers, func(i, j int) bool { return snap.Timers[i].Deadline.Before(snap.Timers[j].Deadline) })
		snap.Status.ActiveTimers = activeTimers
		for _, app := range r.apps {
			ready, listenerErr := r.appEventReady(app.spec.ID)
			appErr := app.err
			if appErr == "" {
				appErr = listenerErr
			}
			info := AppInfo{Phase: r.appPhase(app), ID: app.spec.ID, Ready: app.initialized && appErr == "" && (app.spec.ObserveUnavailable || r.appReady(app)) && ready, Error: appErr, Title: app.spec.Title, Enabled: true}
			if config, ok := r.instances[app.spec.ID]; ok {
				info.Type = config.Type
				info.Revision = config.Revision
				info.AppliedRevision = app.appliedRevision
				info.RestartRequired = config.Revision != app.appliedRevision
				info.ConfigPending = r.instancePending[config.ID]
			}
			if app.spec.UX != nil {
				info.URL = "/apps/" + app.spec.ID + "/"
			}
			snap.Apps = append(snap.Apps, info)
		}
		for id, config := range r.instances {
			if _, ok := r.apps[id]; !ok {
				err := r.instanceErrors[id]
				if config.Enabled && err == "" {
					err = "app type is not available in this host"
				}
				snap.Apps = append(snap.Apps, AppInfo{ID: id, Title: config.Name, Type: config.Type, Enabled: config.Enabled, Revision: config.Revision, Error: err, ConfigPending: r.instancePending[id]})
			}
		}
		sort.Slice(snap.Apps, func(i, j int) bool { return snap.Apps[i].ID < snap.Apps[j].ID })
		snap.AppEntities = r.appEntityViews(snap.Apps)
		return snap, nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	return v.(Snapshot), nil
}
