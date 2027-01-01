# HA reconnect recovery and command queue capacity

Date: 2026-11-08. Status: implemented; validation and concrete API details below.

## Purpose and decisions

Connection loss ends the current automation execution. Recovery creates fresh automation instances from their applied configuration after Home Assistant authentication, heartbeat and state synchronization succeed. Every execution has a monotonically increasing epoch. Workers discard obsolete queued commands after learning the new epoch; G1 rejects obsolete callbacks and results immediately.

Workers remain alive where their existing lifetime permits. Epoch updates use separate control channels without acknowledgements or a transmission barrier. Some old commands can execute before a worker processes the update. Fresh startup reconciles current HA state and submits current tasks. Previously transmitted actions are not automatically replayed.

All disposable automation state belongs to one Execution object. Group recovery replaces that object, including its timer wheel, cache, app instances, registries and callback queues. No app termination hook or per-timer cancellation pass is required for a group restart. Old objects become collectible when all retaining references are removed. Supervisor timers and service state survive.

Command admission remains bounded and nonblocking. Increase the small command limits together with operation-record and timeout capacity. The initial capacity defaults below are configurable at bootstrap.

This specification supersedes the earlier timer-survival/private-object-survival policy. The implementation uses an internal execution container embedded in Runtime, separate execution/supervisor timer engines, `AppSpec.Recreate` and `RegisterAppFactory`. It does not restart the process, unrelated services or HA, and does not add durable automation state.

## Baseline before this change

| Area | Current implementation | Required change |
|---|---|---|
| State writes | 32 outstanding writes, 32-slot job/result channels, one ordered HTTP worker | Larger bounded admission; execution epoch on jobs/results |
| Websocket commands | 128 pending commands and 128-slot session output channel | Larger application budget; independent room for protocol control |
| Operation records | 512 records; evict completed records to admit new work | Capacity consistent with larger outstanding work |
| App notifications | 32-slot job/result channels; persistent HTTP worker | Execution lifetime and epoch handling; consistent command budget |
| Reconnect | Cache invalidated and resynchronized; initialized app objects and ordinary timers survive | Discard execution state and reconstruct apps |
| Scheduling | One wheel shared by application timers and system/operation deadlines | Separate supervisor scheduling from resettable execution scheduling |
| Deferred callbacks | Anonymous functions in a shared queue | Separate execution closures from service work or add explicit lifetime metadata |
| App creation | Configured AppType has a factory; directly registered AppSpec captures an existing object | Retain a fresh-object factory for every restartable app |

Source references: [runtime state and channels](../runtime.go), [state writes](../state_write.go), [SDK lifecycle and timers](../sdk.go), [websocket worker](../internal/hass/worker.go), [HTTP state worker](../internal/hass/http.go), [notification worker](../pagefire.go), [app factories](../app_types.go), and [configuration lifecycle](../config_lifecycle.go).

## Ownership and lifetimes

G1 remains the sole owner of mutable runtime and automation state. Workers perform I/O and return immutable messages. Timer wheels advance only in G1; no callback goroutine is added.

```text
Service lifetime
  configuration and SQLite transactions
  app factories and applied configuration manifests
  HTTP/UI, diagnostics, unique ID sequence
  connection supervision and its timer wheel
  worker channels and bounded transport accounting
      |
      +-- Execution epoch E
           fresh app objects and app counters
           HA observation cache
           application timer wheel and timer records
           calendar/solar/schedule controllers
           listeners, completions, due and deferred callbacks
           commands and results tagged E
```

All enabled automation instances sharing this HA connection participate in a full recovery. Disabled instances stay disabled. UI-originated device commands and UI countdowns belong to the execution too. Read-only status, settings and diagnostics remain available while execution is suspended.

### Execution is the replacement boundary

The ownership rule is: anything that must disappear on a group restart belongs inside Execution. Its constructor creates a fresh wheel and empty mutable registries. G1 replaces the entire object rather than maintaining an expanding cleanup checklist across Runtime fields.

```go
// Illustrative grouping; names describe the intended ownership.
type Execution struct {
    Epoch Epoch

    Wheel     *timerwheel.Wheel
    Timers    map[TimerHandle]*timerRecord
    Schedules map[ScheduleHandle]*scheduleRegistration

    Cache           map[string]StateSnapshot
    TrackedEntities map[string]bool
    Apps            map[string]*appInstance

    StateListeners map[ListenerHandle]listener
    EventListeners map[ListenerHandle]eventListener
    EventStreams   map[string]*eventStream
    Completions    map[OperationID]completionRecord
    Pending        map[OperationID]executionPending
    Due            []dueRecord
    Deferred       []executionCallback
}

// After closing admission, advance the epoch and replace the whole execution.
r.execution = newExecution(nextEpoch)
```

Calendar and solar records are owned through Timers; schedule windows, event-template metadata and controller callbacks are owned through Schedules. App-private handles and counters are owned through Apps. Pending contains execution-only correlation/callback metadata; persistent operation diagnostics and transport accounting live outside this object. TrackedEntities is rebuilt from the fresh app specifications plus the service-owned UI watch-list definition.

Runtime retains the execution pointer and service-owned recovery/admission state. AppContext is callback-scoped and resolves the current execution only after checking its captured epoch and app generation. Old contexts and handles cannot bind to fresh objects with the same app ID.

Physical worker channels survive; they do not belong to Execution. Jobs contain copied payloads and scalar identities, not an Execution pointer, app pointer or app callback. Results resolve the current execution by epoch. Service-owned operation history, worker accounting, supervisor deadline records, HTTP handlers and configuration completions must not retain the old execution or its app closures. Deadline closures capture stable IDs/epochs and resolve current state when dispatched. Prepared configuration installers require the re-resolution described below.

This distinction keeps normal timer bookkeeping without requiring app cleanup on reconnect: Timers still supports CancelTimer, ResetTimer and InfoTimer during ordinary execution, but group restart never walks it to call Stop on every timer. Individual app stop/replacement still uses owner-scoped cleanup within the current execution. An app termination hook is not required to release framework-owned resources during group recovery; independently spawned app goroutines or unmanaged external resources are outside this callback-only execution contract.

Adding a new disposable feature should require adding its ownership to Execution and initializing it in newExecution. Recovery must not gain a new per-app cleanup loop for that feature. Service-level transaction and operation settlement may still require bounded bookkeeping; grouping removes the timer/listener/app teardown traversal, not all lifecycle work.

### Identity rules

- ExecutionEpoch changes when an existing execution is invalidated. One outage/recovery episode normally has one new epoch, even if many connection attempts fail.
- HASession changes for each connection attempt. Frames must match the selected session as well as the intended target/settings generation.
- AppGeneration still changes on per-app replacement and protects an app ID reused within the same epoch.
- TimerVersion still changes on an individual timer reset/cancellation.
- Operation IDs, timer/listener handle IDs and the process sequence are never reset during recovery.

Execution epoch complements these identities; it does not replace session or per-app checks. Workers cannot select arbitrary future epochs: only G1 creates commands and controls carrying an epoch.

## Recovery state machine

```text
RUNNING
  | detected disconnect, heartbeat timeout, invalid stream or explicit reconnect
  v
SUSPENDED / invalidate execution once
  |
  v
CONNECTING -> AUTHENTICATING -> SYNCHRONIZING
  ^               |                  |
  +--- retry -----+------------------+  network/protocol failure
                  |
                  +-> AUTH ERROR / wait for corrected credentials or retry

SYNCHRONIZING -> INITIALIZING -> RUNNING or DEGRADED
                    |
                    +-> individual apps WAITING INPUTS or FAILED
```

Recovery starts on G1's detection of failure, not at the unknowable instant the physical connection disappeared. G1 cannot preempt an already running application callback; the existing requirement that callbacks return promptly still applies.

### Invalidate the old execution

In one G1 transition:

1. Close application dispatch and mutation admission. Mark HA unready and the cache unusable through the readiness gate immediately; no per-entry cache invalidation traversal is needed before replacing Execution.
2. Allocate the next execution epoch and replace the entire Execution with newExecution(nextEpoch). Its cache starts empty and unusable, its wheel is fresh, and no old app registration or callback is reachable through the current execution. Advance the service-owned UI target generation; fresh app generations are allocated during construction.
3. Publish the new epoch independently to each execution worker's control channel. Do not wait for acknowledgements.
4. Settle interrupted operations using service-owned operation IDs and epoch metadata, with execution callbacks suppressed. Do not look up or iterate the old completion registrations; they were discarded with Execution.
5. Settle unfinished remote execution operations as unknown when transmission cannot be ruled out. Settle purely local countdown operations as cancelled. Preserve terminal operation history and worker budget leases until transport ownership is released.
6. Cancel the old HA session through its existing context/socket lifecycle. Retain existing cancellation support for in-flight HA REST requests; it is best effort, not a worker restart barrier.
7. Release any temporary G1 references to the old Execution. The service-reference rules above are structural ownership requirements, not a runtime graph scan or per-restart cleanup checklist. Do not invoke per-app terminate, removeOwned, CancelTimer or timerwheel.Stop to clean up the replaced group. GC reclaims the old graph once it is unreachable.
8. Record recovery reason/epoch/time and schedule reconnect using supervisor resources.

Further failed connection attempts while applications remain suspended update the session and diagnostic reason. They do not repeatedly recreate objects or increment the execution epoch. If a connection is lost after fresh initialization has begun, that partial execution is invalidated and the epoch advances again.

### Construct and synchronize

Construct fresh app specifications from immutable applied-configuration manifests before calculating the new dependency union. Constructors perform no I/O, timer/listener registration or output commands. They may run while disconnected so the selected-state subscription is known before synchronization. Initialize runs only after the readiness gate.

Install the complete manifest and dependency union as one lifecycle operation. Do not call the ordinary per-app subscription refresh path for every reconstructed app: that could repeatedly reconnect the shared session. Adding/removing dependencies or editing the UI watch list currently forces a session replacement; under this design that intentionally causes one group recovery. Same-union app edits remain instance-scoped.

Every synchronization attempt uses a fresh cache. A partial or malformed snapshot cannot be reused by the next attempt. Ignore frames from old sessions. Initial hydration updates observations without fabricating state transitions or replaying events missed during the outage.

### HA sanity gate and app readiness

Core readiness requires all of the following on the selected live session:

1. Authentication succeeds.
2. A current-session ping/pong completes within its deadline.
3. The selected-entity subscription is acknowledged and its initial state payload is fully processed. An empty dependency union is a valid special case.
4. The connection has not been invalidated during those checks.

Reuse the existing heartbeat, synchronization deadlines and reconnect backoff. There is no additional draft probe connection, arbitrary sleep or requirement to observe a state change from every sensor. A known but unavailable input is different from a broken HA connection.

After core readiness, initialize apps in bounded G1 batches, checking the session/epoch again between batches. Use each app's declared inputs to decide whether it can initialize. Missing, unknown and unavailable inputs leave that app waiting; other apps may start.

App event types are currently registered inside Initialize. Their fresh subscriptions therefore cannot all be a prerequisite to calling Initialize. Mark each app running only after its initialization succeeds and its event subscriptions are acknowledged. Reject/surface subscription errors for that app. Hold its ordinary state, event, timer and completion dispatch until this readiness condition is met; preserve current-epoch queued finite completions within the bounded execution queue. Resume by reconciling current observations, not replaying missed events. Constructors and Initialize must not depend on receiving an event callback before Initialize returns.

An initialization error or panic fails that app and removes its new registrations. Do not report it as running. If session loss occurs during initialization, discard every partial new instance before the next recovery.

## Fresh objects and configuration consistency

Calling Initialize again on an old AppSpec is insufficient: bound methods and closures retain the previous Go object. Retain a constructor/factory plus immutable configuration for every app.

Configured AppType instances already have this construction path. Direct RegisterApp callers need a factory-based registration form; the existing AppSpec-only form cannot promise fresh-object recovery. The implementation must migrate existing host/examples to the factory form and must not silently fall back to reusing the old object. The implemented public signature is given in the concrete implementation section.

Recovery reconstructs the last applied configuration and revision. It does not silently apply saved edits marked restart-required. Preserve pending saved revisions and the UI distinction between saved and applied. A newly disabled/deleted instance must not be resurrected.

Configuration transactions accepted before disconnect still finish durably. Their completion resolves the current instance identity and revision. A prepared installer closure that captured an old app object must be discarded and prepared again for the current instance, or the committed change must remain visibly pending under the existing policy. Do not discard the SQLite acknowledgement or invoke a stale installer.

Fresh app counters start at zero with the new object. Preserve service-level recovery counts, queue metrics, logs and terminal operation history.

## Timer wheel and calendar reset

Use two wheels owned by G1 and driven by the existing tick source:

| Wheel | Contents | Recovery behavior |
|---|---|---|
| Supervisor | Reconnect, heartbeat, bootstrap, operation deadlines and service lifecycle timers | Survives; obsolete session/operation deadlines are cancelled or invalidated individually |
| Execution | App and UI relative timers, daily/absolute/solar timers and schedule boundaries | Replace wheel and all associated registries |

The new execution wheel is constructed by newExecution using the existing timerwheel package and existing resolution/slot settings. No epoch field is required inside the vendored timerwheel.Timer. Store epoch in adapter records and queued dispatch records. Check it before invoking or rearming a timer, together with app generation and timer version. Group recovery replaces the owning Execution; it does not call terminate on each app or enumerate active timers to cancel them.

Resetting the wheel alone is insufficient. Execution structurally owns and releases all of these references together:

- The old wheel and timer-handle registry.
- Due records already emitted by the old wheel.
- Execution deferred closures, including queued completion and schedule callbacks.
- Daily calendar metadata: next deadline, last-fired date, weekdays and queued flags.
- Solar metadata: prediction, pending offset, last-fired occurrence and waiting state.
- Schedule controllers: weekly/dated timer handles, event-listener handles, active mode, windows, period keys and callback closures.
- App objects and their stored timer/listener handles and counters bound to those objects.

The intrusive wheel lists contain internal cycles. Go can collect unreachable cycles, but an old timer record or closure rooted by a live service map can retain the graph. Replace Execution with newly allocated maps/slices rather than reusing its backing arrays or merely setting slice lengths to zero. Do not pool old Execution objects or timer records without clearing their references. No production forced GC is required; the reachability boundary is the cleanup mechanism.

Wheel construction costs depend on wheel bucket count, not active timer count. Garbage collection later traverses unreachable objects; this design defers that work rather than eliminating it. There is no forced runtime.GC on recovery. Cleanup of operation bookkeeping and construction of fresh apps still scales with those object counts; the entire restart is not claimed to be constant time.

After initialization, ordinary calendar rules compute the next future occurrence in the configured timezone using existing DST behavior. No backlog of missed daily callbacks is replayed. Schedule controllers reconcile their current phase using available configuration and observations. Previous relative countdowns and UI countdowns are cancelled, not resumed. An app that needs a deadline must obtain it from an authoritative input or explicitly persisted app data.

Event-derived dated windows are lost with the old controller. They remain inactive/waiting until the producer supplies a fresh template or authoritative retained state. Fresh initialization cannot reconstruct a transient event that was missed. Startup output reconciliation must be explicit for each app; for example, SimpleTimerOff must define what to do if its start input is already on.

## Workers and epoch controls

Persistent state-write and notification HTTP workers keep their goroutines, clients and channels. Each has its own capacity-one control channel containing the latest epoch. G1 is the sole producer; the worker is the sole consumer. An update to one shared channel is not a broadcast.

The existing websocket worker is session-scoped and exits when its socket/context ends. Replacing that worker on a new socket remains normal transport lifecycle, not an additional poison-and-restart protocol. No conversion to a permanent websocket worker is required. Its commands and events retain session identity; app commands additionally carry execution epoch. Protocol control messages belong to the supervisor lifetime.

### Control and command ordering

- Epoch updates only advance the worker's local epoch; old controls cannot move it backwards.
- G1 offers the latest control without blocking. If the one-slot mailbox is full, replace its queued value with the newer epoch. This helper relies on the single-producer rule.
- A worker may select an old job before its epoch control; executing it is explicitly allowed.
- A new-epoch job also advances the worker's local epoch before validation. Otherwise a fresh job arriving ahead of its control could be discarded incorrectly.
- After applying an epoch, the worker skips lower-epoch jobs without network I/O. It releases their bounded accounting through a discard receipt and does not call app code.
- A request already executing may finish or be cancelled by an existing context. No worker shutdown acknowledgement, queue-drain barrier or remote cancellation guarantee is added.

### Results and obsolete work

Jobs and results carry operation ID, execution epoch, app identity/generation where applicable, and session/target identity for HA work. G1 rejects obsolete progress, receipts and callback delivery even if a terminal operation record still exists. In particular, an old result must not overwrite a terminal unknown status or replace its stored result body.

Transport accounting is an exception to silent discard: an obsolete result/discard receipt may release its own unique budget lease exactly once. It cannot release a new command's lease, modify current app state or invoke a callback. Late and duplicate receipts must be harmless.

Do not close or physically drain shared channels from G1 while producers are live. Workers consume obsolete jobs normally. When a session-scoped websocket queue is abandoned, its session-termination path releases its remaining queue/accounting ownership once the writer has stopped; fresh apps do not wait for that event. All result sends select against service/session cancellation so shutdown cannot strand a worker on a full result queue.

### Illustrative worker loop

```go
// Sketch only: validation, accounting and error handling are abbreviated.
func runWorker(ctx context.Context, control <-chan Epoch,
    jobs <-chan Job, results chan<- Result) {
    var current Epoch
    for {
        select {
        case <-ctx.Done():
            return
        case next := <-control:
            current = max(current, next)
        case job := <-jobs:
            current = max(current, job.Epoch)
            if job.Epoch < current {
                sendDiscardReceipt(ctx, results, job)
                continue
            }
            result := executeWithExistingTimeout(job)
            result.Epoch = job.Epoch
            sendResultOrStop(ctx, results, result)
        }
    }
}
```

## Command queue admission and capacity

### Public contract

SetState, CallService, TurnOn/TurnOff, FireHAEvent and app notifications continue returning an operation handle plus an immediate admission error. They never wait for queue space in G1.

| Return/outcome | Meaning |
|---|---|
| Empty handle + ErrNotReady | Execution suspended, or HA-dependent admission lacks core readiness |
| Empty handle + ErrBusy | Count/byte/transport/operation capacity unavailable; command not accepted or transmitted; no completion callback |
| Handle + nil | Command copied and admitted locally; later result is authoritative for operation completion |
| acknowledged | Valid remote receipt; not proof of observed physical state |
| unknown | Delivery/execution cannot be determined; no automatic replay |

During recovery, block all app-originated mutations, including app notifications, rather than permitting output from a partially discarded instance. Service diagnostics and optional recovery notifications use the service lifetime and remain available. Outside recovery, preserve notification enablement/validation behavior.

App code must check admission errors and must not advance private state as though a rejected command executed. If the app requires an output for successful initialization, it must handle ErrBusy or fail visibly; the runtime must not silently mark it healthy or automatically replay an Initialize that may already have produced side effects. Read-only status remains available.

### Initial limits

These defaults are used by the initial implementation and can be tuned against representative bursts:

| Setting | Proposed default | Scope |
|---|---|---|
| MaxOutstandingAppCommands | 1,024 | Shared across HA REST, HA websocket and app notification work; queued, executing or awaiting terminal processing |
| MaxAppCommandPayloadBytes | 16 MiB | Aggregate retained serialized command payloads, including obsolete jobs not yet released |
| Application job queue slots | 1,024 per transport | Physical lane capacity; shared count/byte budgets still apply |
| Application result queue slots | 1,024 per transport | Bounded results; worker blocks outside G1, with cancellation |
| MaxCommandPayload | Existing 64 KiB maximum | Preserve existing tighter field/notification limits |
| Operation record capacity | 2,048 application records | Holds active records plus bounded completed history; evict completed records first |
| Service operation/control reserve | 64 records/slots | Independent of application saturation |
| HTTP request timeout | Existing 10 seconds | Per actual request, not queue residence |

Make the main count and byte limits host/bootstrap options with validated defaults. Do not add a settings UI or SQLite migration just for these options. Lane sizes and record/deadline budgets derive from the chosen count limit. Reject inconsistent startup configuration; do not silently leave a smaller hard-coded pending map/channel/record cap in the admission path.

No per-app quota or new worker pool is required in this change. A single app can consume the shared budget. Expose its ownership in diagnostics; add fairness only if measured contention warrants it. The larger capacity absorbs bursts and does not increase the ordered HTTP worker's throughput.

The byte budget bounds copied request payloads, not total process RSS. Receipt bodies remain bounded by the existing response limits. At 1,024 live commands, one 64 KiB receipt per command alone could occupy roughly 64 MiB; operation-history bodies, temporary copies, channels and maps add more. Include that envelope in measurement rather than describing the 16 MiB request budget as total memory usage.

### Admission transaction in G1

1. Validate active callback/owner, execution readiness and request fields; make the bounded immutable payload copy.
2. Check shared count/bytes, lane capacity, operation-record availability and any required deadline capacity. Allocate unique operation/lease identities and register correlation/completion metadata.
3. Attempt a nonblocking send to the appropriate lane.
4. On success, retain the reservation until its transport ownership is released. On failure, roll back all reservations, deadline records and callback references and return ErrBusy with an empty handle.

No rejected command may appear later as accepted or receive a completion callback. Request copying and encoding remain bounded; no network or disk I/O occurs inside admission.

### Saturation and recovery

Queue-full is an overload condition, not proof of a broken HA connection. It does not trigger an automation restart. Do not drop an accepted current-epoch command to admit a newer one, and do not automatically coalesce writes to the same entity: ordering and force-update semantics may matter.

Keep protocol heartbeat/subscription work outside the application budget. Reserve protocol capacity in the websocket FIFO and use separate protocol correlation/deadline capacity. Application admission cannot consume the reserved slots. Preserve ascending command-ID order across all messages; protocol traffic must not jump ahead of older application IDs. This uses the existing connection. It prevents application saturation alone from causing failed heartbeat admission and a false reconnect. Batch large subscription sets through the reserved capacity as acknowledgements arrive; a full control lane defers additional subscription work instead of disconnecting a healthy session.

Operation timeouts move to the supervisor wheel. Its configured deadline capacity must cover the outstanding command limit plus service control reserve; the current 256-slot system headroom must not become the replacement bottleneck. Application timer quotas stay independent.

Old jobs still occupy physical slots and request bytes until consumed or released by session termination. Epoch invalidation does not reset those counters to zero. A fresh initialization may temporarily see ErrBusy during cleanup; there is deliberately no drain barrier. Preserve bounded accounting across repeated reconnects so memory cannot grow without limit. Expose cleanup backlog separately from current-epoch backlog.

Keep the existing bounded per-request timeout and finite G1-owned operation deadlines. A websocket command deadline can expire while queued; prevent a known-expired queued job from later being transmitted using a worker-visible deadline/cancellation token. HTTP queue residence is visible in oldest-age metrics; a new queue-age rejection policy or automatic retry scheduler is outside this change. Old work is skipped without waiting for its network timeout once its epoch is recognized.

## Service state and channels that survive

Preserve SQLite connection/worker, accepted DB jobs/results and transaction callbacks, settings and saved/applied revisions, factory catalogue, configuration manifests, HTTP/admin request handling, log sink, service metrics and unique ID sequence. Execution cleanup must not clear the whole operation map or the whole deferred/service callback queue.

Classify each async message as service-owned or execution-owned. Admin mutations queued before recovery are revalidated when executed in G1. A device action rejected during recovery returns an error to its caller; a configuration save still completes under the existing revision rules. Status reads do not hold references to old mutable app objects.

## Status and restart reporting

Expose the execution epoch, recovery reason, start time, current HA session, recovery phase and per-app status: suspended, waiting_inputs, initializing, waiting_subscriptions, running or failed. Report counts and errors; HA core ready is separate from all-apps-running.

Emit a local log/status event immediately when an execution is invalidated. After the initialization pass, emit a recovery summary containing epoch, duration and running/waiting/failed counts. Update status as waiting apps become ready. Never claim all apps restarted successfully while some remain waiting or failed.

When the existing notification integration is enabled, send one service-owned recovery summary per epoch using its reserved service capacity. Local status/log reporting is mandatory and independent of external delivery. Notification failure is visible but never blocks recovery or recursively triggers it. Do not repeatedly notify on every failed reconnect attempt.

Expose admitted/rejected command counts with reasons, queue depth/capacity, retained request bytes, oldest queued age, current/obsolete outstanding counts, obsolete jobs/results discarded, transport latency, recovery count and last recovery duration. Queue diagnostics use bounded labels such as transport and configured app ID; never operation IDs as metric labels.

## High level runtime outline

```go
// Illustrative types and methods, not compiling implementation.
func (r *Runtime) beginRecovery(reason string) {
    if r.executionLive { // Includes partially initialized fresh executions.
        r.closeExecutionAdmission()

        oldEpoch := r.execution.Epoch
        nextEpoch := r.allocateExecutionEpoch() // Service-owned monotonic counter.
        r.execution = newExecution(nextEpoch)   // Fresh wheel and empty registries.
        r.executionLive = false

        r.targetGeneration++
        r.broadcastLatestEpoch(nextEpoch) // Separate mailboxes, no waits.
        r.settleInterruptedExecutionOperations(oldEpoch, suppressCallbacks)
        r.recordRecoveryStarted(reason)
    }
    r.closeOldHASession()
    r.scheduleReconnectOnSupervisorWheel()
}

func (r *Runtime) onSessionSynchronized(session SessionID) {
    if session != r.session || !r.coreSanityGatePassed() ||
        r.initializationAlreadyStarted(session, r.execution.Epoch) {
        return
    }
    r.executionLive = true
    r.beginBoundedInitializationOfFreshObjects()
    // Per-app input/subscription checks determine running vs waiting/failed.
}

func (r *Runtime) onResult(result Result) {
    r.releaseTransportLeaseOnce(result.LeaseID) // Including obsolete receipts.
    if result.Epoch != r.execution.Epoch || !r.ownerStillValid(result) {
        return
    }
    r.completeCurrentOperation(result)
}
```

Fresh specifications and their dependency union are prepared before dialing, as described above. Runtime admission distinguishes suspension, initialization capability and ordinary running callbacks; Initialize can submit current-epoch commands once the core sanity gate and its required inputs pass. Late readiness events and deferred initialization batches recheck session and epoch before acting.

## Validation required during implementation

Use the existing local HA/WebSocket fixtures and controlled-clock system harness. Do not use live devices to validate recovery. The following scenarios define acceptance:

| Scenario | Required observation |
|---|---|
| More than 32 apps submit a burst | Admission succeeds up to configured count/byte/lane limits; G1 remains responsive |
| Count or byte limit reached | Immediate ErrBusy, empty handle, no transmission/callback, no leaked operation/deadline/lease |
| Transport send fails after reservation | All admission reservations roll back exactly once |
| App saturation during heartbeat | Reserved protocol work is admitted and processed; no reconnect solely from app queue exhaustion |
| Capacity raised above 512 | Operation storage and supervisor deadline capacity do not retain hidden old caps |
| Network disconnect / missing pong / malformed delta | Cache immediately unusable; execution invalidated; fresh objects after a valid new snapshot/heartbeat |
| Repeated failed connection attempts | One suspended epoch, new session per attempt, no repeated app initialization |
| Failure during fresh initialization | Partial objects/callbacks removed; another epoch before retry |
| Old job beats epoch control | May execute; old result never changes fresh app state |
| Fresh job beats epoch control | Advances worker epoch and is not discarded |
| Delayed lower control / repeated epoch updates | Worker epoch never decreases; latest control publication never blocks G1 |
| Old jobs/results queued across reset | No old callback/cache/terminal-result mutation; discard and lease release exactly once |
| Full result queue and shutdown | Workers unblock on cancellation; no goroutine leak |
| Old due timer and repeating calendar timer queued | Neither dispatches nor rearms; fresh timer fires once under normal rules |
| Many far-future timers and repeated resets | Old references become unreachable; active counts reset; retained memory remains bounded after GC |
| Group reset with app terminate hooks instrumented | No per-app terminate hook or per-timer Stop/cancellation traversal; current Execution is replaced once |
| New disposable registry added to Execution | Constructor initializes it; group replacement discards it without adding a custom teardown loop |
| Old context or callback retained temporarily | Epoch/generation checks prevent it resolving a fresh app; no service registry permanently retains the old execution graph |
| Individual app stop without HA recovery | Existing owner-scoped cleanup removes only that app's resources; other apps and the current wheel remain active |
| Unavailable input / rejected event subscription | App waits or fails visibly; no false all-apps-running report |
| Direct registration and saved-but-unapplied config | Fresh constructor invoked; applied revision preserved; old closure never reused |
| Slow config save completes during recovery | Commit acknowledgement retained; no installer mutates a discarded object |
| SimpleTimerOff expires during outage | Old countdown cancelled; documented fresh-start reconciliation handles current on state |
| Dated template lost during outage | No fabricated period; controller waits for authoritative input |
| Dependency union changes | Exactly one intended group recovery, no per-app reconnect loop |
| Queue full without disconnect | No group restart or hidden automatic replay |
| Recovery reporting | One summary per epoch with accurate running/waiting/failed counts; external notification failure does not block recovery |

Run focused lifecycle/transport tests, the full race suite and vet after implementation. Benchmark reset latency and retained memory with representative timer/app populations, plus burst admission and slow HTTP workers. No benchmark target is claimed before measurement. GC reachability checks are test-only and must not become production forced collections.

## Implementation sequence and review points

1. Group all disposable automation state inside Execution and retain only its current pointer in Runtime. Introduce epoch-checked access, fresh-object factories and service-versus-execution bookkeeping. Migrate all registration sites.
2. Separate supervisor and execution scheduling; make group reset replace Execution through newExecution, without per-app termination or per-timer cancellation. Fence stale callbacks and preserve individual-app owner cleanup.
3. Add worker epoch mailboxes and job/result metadata, obsolete receipts and bounded accounting. Keep normal websocket session replacement.
4. Add core/app readiness stages, batch initialization, configuration completion reconciliation and recovery reporting.
5. Increase command capacities and derive operation/protocol/deadline budgets together. Add limits and metrics.
6. Add acceptance scenarios, race/vet checks and measurements; update user-facing lifecycle documentation when behavior actually changes.

The initial implementation selects the 1,024-command/16 MiB defaults and the factory registration API and startup policy documented below. The recovery mechanism does not depend on those exact capacity numbers. The architecture change is moderate: epoch comparison and wheel replacement are small; complete lifetime separation, app reconstruction, configuration races and consistent capacity accounting are the main work.

Related contracts: [README](../README.md), [API conversion design](appdaemon-api-conversion-design.md), [runtime settings design](runtime-settings-design.md), [schedule SDK](schedule-sdk.md), [SDK API reference](sdk-api-reference.md), [app platform](app-platform.md), and [system testing](system-testing.md).


## Concrete implementation

The runtime retains one internal `execution` pointer and replaces it through `newExecution(nextEpoch)`. Embedded selectors keep existing G1 code local while all disposable maps, callbacks and the app timer engine share that ownership boundary. Service operation records and worker capacity leases survive outside it. Old wheel entries are left untouched for GC; group recovery does not invoke app termination or timer Stop loops.

The direct-registration API is `RegisterAppFactory(ctx context.Context, factory AppFactory) error`, where `AppFactory` is `func() (AppSpec, error)`. `RegisterApp(ctx, spec)` requires `spec.Recreate`; shipped app constructors supply it. AppType factories retain the applied configuration manifest. These are mandatory fresh-object contracts, rather than a fallback that reuses bound callbacks.

`NewWithCommandLimits(path, CommandLimits{MaxOutstanding: ..., MaxPayloadBytes: ...})` sets bootstrap limits. Defaults are 1,024 commands and 16 MiB serialized request bytes. Application operation records reserve space for service operations; supervisor deadline capacity derives from the command limit. HTTP workers have one-slot epoch mailboxes; a fresh job can advance the worker epoch before its control arrives. The websocket worker remains session-scoped and reserves protocol slots in its single command FIFO to preserve HA command-ID order.

Restart observability uses the process-lifetime counter `appdgo_automation_restarts_total` and snapshot fields for epoch, recovery phase/reason, last restart time/duration, running/waiting/failed counts and notification error. PageFire receives one service-owned info summary per completed recovery initialization pass when enabled. Notification failure never restarts apps or blocks readiness.

The shipped SimpleTimerOff startup policy starts a fresh full configured countdown when its synchronized start input is already on. Old deadlines are not resumed. Tests cover real local WebSocket reconnects, fresh private objects, old callback/receipt fencing, queue count/byte limits, reserved heartbeat admission and fake notification delivery/failure.

## Completion Mailbox follow-up

The Completion Mailbox gives integration workers one way to return a result to G1. Home Assistant and SQLite are core runtime paths and keep their dedicated channels and lifecycles. The mailbox covers connection tests for MQTT and Frigate, plus PageFire and Frigate notification results.

| Use case | G1 result path | Behavior to preserve |
|---|---|---|
| MQTT and Frigate connection probes | Completion Mailbox | One outstanding probe per integration. Clear its busy flag and finish the operation even if the HA session changed. |
| App PageFire notifications | Completion Mailbox | Release the command lease before checking the execution epoch. Record the receipt or failure and finish through the existing deferred callback path. |
| PageFire connection test and recovery notifications | Completion Mailbox | Keep the reserved service queue, its priority in the worker, and epoch `0` so results survive execution replacement. |
| Frigate snapshot notifications | Completion Mailbox | Preserve the early PageFire receipt and later photo diagnostic as separate posts. The diagnostic has its own epoch check. Only the terminal result releases the lease. |
| HA WebSocket events and command acknowledgements | `wsEvents` | Preserve session correlation, cache updates and reconnect handling. |
| HA connection probe and REST `SetState` | `probeResults` for the HA probe, `stateWriteResults` for `SetState` | Keep the existing HA probe path and the single ordered state-write worker. |
| SQLite reads and writes | `dbJobs`, `dbResults` and `dbCallbacks` | Keep transaction acknowledgement, reconnect-independent writes, and the existing `dbCtx` and `workerDone` shutdown path. |

The live MQTT update, status and command channels, runtime requests and ticks keep their current paths.

### Posting and capacity

- Allocate one runtime-owned `r.mailbox = make(chan func(), N)`. One case in the G1 select receives and runs one closure at a time. Workers capture owned result data and call `Post(ctx, fn)`. G1 owns result handling, and app operation callbacks still follow `finish` → `r.deferred` → `deliverCompletion`. Give any worker in `internal/` a sink function supplied by the runtime so the package has no dependency on the root package.
- G1 keeps the existing nonblocking job admission, rejection and fallback behavior. `Post` waits for space or returns on worker shutdown. A full buffer alone never discards a completion. Use the runtime worker context for posting so an individual job timeout or execution replacement can still return a result and release its lease.
- Size `N` using the final configured admission limits. Allow two probe results, one shared `MaxOutstanding` command budget, headroom for service notifications based on their reserved queue and worker, and extra space for Frigate diagnostics based on its queue and active worker count. Queue depths size the burst buffer. G1 can refill a job queue while completions are pending, so saturation remains a supported case.
- Preserve the order in which closures enter the mailbox. Independent workers can finish in either order. Epoch checks stay with the result handlers, and G1 releases a command lease before discarding a stale result.

### Implementation order and verification

1. Add the mailbox and migrate the MQTT and Frigate producers off `probeResults`. Keep the HA producer on its current path.
2. Migrate PageFire app and service notifications and Frigate snapshot notifications, then remove `notifyResults`.

Use one commit per step. Verify posting order, a full mailbox with nonblocking G1 admission, shutdown with a blocked poster, and a timed-out probe clearing its busy flag. In the notification step, exercise stale-epoch lease release, service results across execution replacement, and the Frigate receipt preceding its diagnostic. Run `go test -race ./...` and `go vet ./...` after each commit. Stop and report if a step requires changing existing behavior.
