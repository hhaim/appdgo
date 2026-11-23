# AppDaemon API conversion to the Go actor runtime

Date: 2026-11-03. Status: architecture/design with an implemented initial slice, described below.

The newer [HA reconnect recovery and command queue capacity design](ha-recovery-and-command-capacity-design.md) specifies fresh automation objects, timer-wheel replacement and epoch-based queue invalidation after connection loss. It is implemented; reconnect-survival statements below describe the earlier contract and are superseded.

## Implementation status — first slice

**2026-11-04 extension:** `GetState` remains an immediate copied G1 cache read. The SDK now includes owner-scoped HA event listeners with shared subscription lifecycle, generic `CallService` with later completion/result callbacks, one-shot local-time `RunAt` and daily `RunIt`. App packages live in `apps/<name>/main.go` with optional helpers, and a host registers independent app objects on one runtime. Private Go fields hold each app's state; no app-state persistence is requested. See the updated [SDK contracts and multi-app example](runtime-reference.md#separate-app-packages-sharing-one-runtime). Daily/time-of-day schedules are now requested and implemented; astronomy remains deferred. The illustrative API tables below describe the wider design and are not an assertion that all listed helpers exist.

See the [startup guide](running-appdgo.md), the [runtime reference](runtime-reference.md) for Go SDK and HTTP contracts, and the [implementation phases](implementation-phases.md) for progress and verification. The following design sections retain the broader proposed API and illustrative types.

The initial slice implements SQLite runtime settings/entity registrations, settings/test/status UX, entity on/off controls, selected-entity websocket I/O, owner-local cached reads/state callbacks, relative timers/reset/cancel, and asynchronous on/off completion callbacks. The compiling [SimpleTimerOff example](../apps/simpletimeroff/main.go) uses the actual SDK. `ListenState` uses `ListenState(spec, callback)`; subscription readiness is exposed through runtime/app health and listener inspection. Duration/oneshot filters and the broader adapter API remain later work. The extension above adds time-of-day schedules and event/service APIs.

## Feasibility and execution contract

The light automation and the core AppDaemon state, event, service, and scheduling APIs can be expressed in this architecture. G1 owns the cache, timers, registrations, pending operations, and application objects. Automation callbacks execute serially in G1. Workers perform websocket, HTTP, storage, or expensive computation and return messages through channels.

“Async” means an application call never waits for remote work. Reading already available cache data and changing local timer bookkeeping return immediately. A timer callback or remote result runs later. This preserves the user's simple `if get_state(light) == on` expression inside a handler. Requiring a callback just to read G1's own cache would add an unnecessary dispatch step.

This document supersedes the earlier callback-only `GetState(entity, done)` proposal in the estimate and skill. It defines a Go SDK inspired by AppDaemon's behavior. Python thread controls, coroutine objects, dynamic module loading, and unrestricted shared app references require explicit replacements.

## Ownership and message flow

```text
Home Assistant websocket
        | states / events / correlated command results
        v
WS reader worker -- immutable messages --> haInCh
                                             |
                                             v
                     G1: one owner goroutine
                     - apply cache updates
                     - dispatch app callbacks
                     - read cached values directly
                     - own / advance timer wheel
                     - correlate pending operations
                     - queue commands without waiting
                                             |
                                 bounded command outbox
                                             |
                                             v
WS writer worker <------------------------ haOutCh
        | command frame
        v
Home Assistant

HTTP / SQLite / job workers <--> bounded job/result channels <--> G1
```

The reader may decode transport frames and normalize immutable envelopes; G1 alone applies state or attribute deltas to the cache. User callbacks never run on transport or storage workers. “Main thread” refers to G1, not a pinned operating-system thread. Application state and timer operations need no locks under this ownership contract. Network libraries and independent worker internals may use their own synchronization.

An SDK context is valid only during a G1 callback. Workers receive copied job input and a restricted result sender, not the app object, cache map, timer wheel, or live SDK context. An HTTP handler enters through a separate channel-based client even for a read. It cannot call the direct G1 SDK from its own goroutine.

## The requested ten-minute light automation

The intended behavior is:

```text
TurnOn(light.light1)                   // enqueue remote command; return
RunIn(10 minutes, handler)             // install local timer; return

handler():                            // invoked later in G1
    state = GetState(light.light1)     // read current processed cache immediately
    if state is valid and state.value == "on":
        TurnOff(light.light1)          // enqueue remote command; return
```

The app declares `light.light1` as a read dependency before it becomes ready. Its state subscription remains active even when the app has no state-change listener, because the timer handler needs an updated cache entry.

An illustrative Go shape, with local timer capacity reserved before submitting the device action:

```go
// SDK and type names are proposals, not existing implementation.
type LightApp struct {
    timer TimerHandle // accessed only in G1
}

func (a *LightApp) Start(ctx *AppContext) error {
    timer, err := ctx.RunIn(10*time.Minute, a.afterTenMinutes)
    if err != nil {
        return err
    }
    if _, err := ctx.TurnOn("light.light1", nil); err != nil {
        ctx.CancelTimer(timer)
        return err
    }
    a.timer = timer
    return nil
}

func (a *LightApp) afterTenMinutes(ctx *AppContext, event TimerEvent) {
    state, err := ctx.GetState("light.light1")
    if err != nil || !state.Usable || state.Value != "on" {
        return
    }
    if _, err := ctx.TurnOff("light.light1", nil); err != nil {
        ctx.LogError("turn-off not admitted", err)
    }
}
```

Both setup calls execute in the same G1 callback; no timer callback interleaves with setup. Reserving the timer first avoids successfully admitting turn-on and then discovering there is no capacity for the off timer. This is local admission handling, not a transaction over the physical device. If HA later rejects turn-on, the app can inspect the operation result and optionally cancel the timer. A nil result callback leaves the operation observable through status/error reporting.

The simple sample is appropriate for an app's one-time startup. If a trigger repeatedly starts this behavior, the app must choose whether to replace its existing timer or allow multiple timers. The default reusable helper should replace the app's previous named timer and invalidate its old firing generation.

### What the ten minutes measures

| Start point | Meaning | Expression |
|---|---|---|
| Local registration, as in the sample | Ten minutes after requesting the behavior | Install the timer during the initiating callback |
| Successful service result | Ten minutes after HA acknowledges the call | Install it in the operation completion callback |
| Observed transition to on | Ten minutes after G1 processes an on observation | Install it in the state-change handler |
| Continuously on for ten minutes | Cancel/reset when observation leaves on or continuity is interrupted | Use `ListenState` with a duration or an app-owned qualification timer |

The sample checks only the state at expiry. If the light went off and back on during the interval, it still requests off at expiry. It does not prove the light was continuously on. A successful service response and the device reporting on are separate signals; either may reach G1 first.

## Example: converting `SimpleTimerOff`

This translates the supplied Python automation into a Go app object. All methods and callbacks run in G1. `GetState` reads the existing cache; `RunIn` and `CancelTimer` change the owner-local wheel; `TurnOff` returns after admitting a websocket service command.

The sketch uses the proposed SDK types. `StateChange.New` is a copied state snapshot with `Value` and `Usable`; `TimerEvent.Handle` identifies the firing timer. `StateSpec` selects an entity and attribute. The host registers `ReadDependencies()` before making the app ready, and associates listeners and timers with its app generation for automatic cleanup on stop. These are API design examples, not an implemented SDK package.

```go
import (
    "fmt"
    "math"
    "strconv"
    "time"
)

type SimpleTimerOffConfig struct {
    InputStart EntityID   `json:"input_start"`
    InputTime  EntityID   `json:"input_time"`
    Switches   []EntityID `json:"switchs"` // Keep the original config key.
}

type SimpleTimerOff struct {
    Config SimpleTimerOffConfig
    handle *TimerHandle // nil means no active timer; only G1 accesses it.
}

func (a *SimpleTimerOff) ReadDependencies() []EntityID {
    return append([]EntityID{a.Config.InputStart, a.Config.InputTime}, a.Config.Switches...)
}

func (a *SimpleTimerOff) Initialize(ctx *AppContext) error {
    ctx.Log("SimpleTimerOff")
    a.handle = nil
    _, err := ctx.ListenState(
        StateSpec{Entity: a.Config.InputStart, Attribute: "state"},
        a.doButtonChange,
        nil, // Subscription status remains visible in the runtime.
    )
    return err
}

func (a *SimpleTimerOff) getTimerTime(ctx *AppContext) (time.Duration, error) {
    state, err := ctx.GetState(a.Config.InputTime)
    if err != nil {
        return 0, err
    }
    if !state.Usable {
        return 0, fmt.Errorf("timer input %s is unavailable or stale", a.Config.InputTime)
    }
    minutes, err := strconv.ParseFloat(state.Value, 64)
    if err != nil {
        return 0, fmt.Errorf("invalid timer input %q: %w", state.Value, err)
    }
    // Preserve int(float(value)): truncate to whole minutes before scaling.
    const maxMinutes = int64((1<<63 - 1) / time.Minute)
    if math.IsNaN(minutes) || math.IsInf(minutes, 0) || minutes < 0 || math.Trunc(minutes) > float64(maxMinutes) {
        return 0, fmt.Errorf("timer minutes out of range: %q", state.Value)
    }
    return time.Duration(math.Trunc(minutes)) * time.Minute, nil
}

func (a *SimpleTimerOff) doButtonChange(ctx *AppContext, change StateChange) {
    if !change.New.Usable {
        return
    }
    switch change.New.Value {
    case "on":
        if a.handle != nil {
            return // An existing countdown is not extended.
        }
        delay, err := a.getTimerTime(ctx)
        if err != nil {
            ctx.LogError("cannot start timer", err)
            return
        }
        ctx.Log("start timer for %d minutes for %v switches", delay/time.Minute, a.Config.Switches)
        handle, err := ctx.RunIn(delay, a.onTimer)
        if err != nil {
            ctx.LogError("cannot register timer", err)
            return
        }
        a.handle = &handle
    case "off":
        if a.handle == nil {
            return
        }
        ctx.Log("stop timer")
        if _, err := ctx.CancelTimer(*a.handle); err != nil {
            ctx.LogError("cannot cancel timer", err)
        }
        a.handle = nil
    }
}

func (a *SimpleTimerOff) onTimer(ctx *AppContext, event TimerEvent) {
    if a.handle == nil || event.Handle != *a.handle {
        return // Suppress a stale firing after cancellation or replacement.
    }
    a.doTurnOff(ctx)
}

func (a *SimpleTimerOff) doTurnOff(ctx *AppContext) {
    a.handle = nil
    a.requestTurnOff(ctx, a.Config.InputStart)
    for _, sw := range a.Config.Switches {
        ctx.Log("try to turn off %s", sw)
        state, err := ctx.GetState(sw)
        if err != nil || !state.Usable {
            ctx.Log("skip %s: cached state missing or unusable", sw)
            continue
        }
        if state.Value == "on" {
            ctx.Log("state was on, turn off %s", sw)
            a.requestTurnOff(ctx, sw)
        }
    }
}

func (a *SimpleTimerOff) requestTurnOff(ctx *AppContext, entity EntityID) {
    if _, err := ctx.TurnOff(entity, nil); err != nil {
        ctx.LogError("turn-off command not admitted for "+string(entity), err)
    }
}
```

| Python behavior | Go behavior |
|---|---|
| `self.args` | Typed `SimpleTimerOffConfig`, preserving `input_start`, `input_time`, and `switchs` |
| `self.handle = None` | `handle == nil`; G1 owns the handle field |
| Input changes to on with no timer | Read the duration once from cache, truncate to whole minutes, and install one timer |
| Another on event while running | Keep the existing deadline |
| Input changes to off while running | Cancel locally and clear the handle; leave the other switches unchanged |
| Timer expires | Clear the handle, request input off, then request off for each switch whose usable cached value is on |
| `self.turn_off(...)` | Submit an operation immediately; inspect runtime status or supply a completion callback for the eventual HA outcome |

The listener defaults to `immediate=false`, matching the supplied initialization: a currently-on input does not by itself start a countdown at app startup. Changes to `input_time` affect the next countdown, not an already running one. Zero minutes queues a callback for a later dispatch turn. Invalid, negative, nonfinite, overflowing, or unusable duration values are logged instead of scheduling a timer; unusable switch values are skipped. These explicit validation cases supplement the Python example's unhandled conversion errors.

Submitting input-off does not immediately change its observed cache value or invoke its listener. G1 processes that later HA observation separately. The handle is cleared before submission, so that observation cannot cancel the already expired countdown. If a newer countdown has started meanwhile, an off observation cancels it under the same input-state rule. Other switch-off operations are independent submissions; completion order is not used as control flow, and there are no application goroutines, locks, sleeps, or network waits in this app.

## API contracts

### Immediate operations in G1

| API proposal | Return and guarantee |
|---|---|
| `GetState(entity)` | Copied cached snapshot plus lookup error; no request, channel send, or I/O |
| `GetAttribute(entity, name)` / `EntityExists(entity)` | G1 cache lookup; preserve missing versus unavailable versus an actual value |
| `GetOperation(handle)` / `InfoTimer(handle)` | Copied current status from owner-held records |
| `RunIn(delay, callback)` / `RunAt(time, callback)` | Install a timer and return `TimerHandle, error`; no handler runs before the current callback returns |
| `CancelTimer(handle)` / `ResetTimer(handle, delay)` | Apply the local change immediately; return found/cancelled/error information |
| `ListenState(spec, onChange, onStatus)` / `ListenEvent(spec, onEvent, onStatus)` | Install a local registration and return a handle/error; upstream activation can still be pending |
| `CancelListener(handle)` | Suppress future local delivery immediately; release the upstream subscription only when its last consumer is removed |
| Local time/parsing helpers | Return computed values; use configured timezone and deterministic runtime clock |

Immediate here does not mean unbounded work is acceptable. Keep the basic getter to one entity. Whole-cache exports, huge attribute copies, or scans over history need explicit size limits, paging, or a worker operating on an admitted snapshot. All nested maps/slices returned by getters are independent copies or genuinely immutable values; a shallow struct copy is insufficient.

### Operations completed later

```go
type Completion func(*AppContext, OperationResult)
type TimerCallback func(*AppContext, TimerEvent)

// Called only while executing in G1:
type AsyncAPI interface {
    CallService(call ServiceCall, done Completion) (OperationHandle, error)
    TurnOn(entity EntityID, done Completion) (OperationHandle, error)
    TurnOff(entity EntityID, done Completion) (OperationHandle, error)
    SetState(entity EntityID, patch StatePatch, done Completion) (OperationHandle, error)
    RefreshState(entity EntityID, done Completion) (OperationHandle, error)
    SubmitJob(job JobInput, done Completion) (OperationHandle, error)
    SaveConfig(candidate Config, expectedRevision Revision, done Completion) (OperationHandle, error)
}
```

Argument/capacity/disconnected admission errors return immediately with no accepted operation. Accepted operations have a bounded status record and optional later completion. Allocate the pending-operation correlation record in G1 before exposing the command to transport; a fast HA response must never beat correlation registration. Correlate websocket messages by session generation and command ID. HTTP jobs carry their operation ID and session/request metadata too.

Copy or transfer ownership of command payloads at admission. The caller must not be able to change a map after submission while a worker is encoding it. Preserve command handoff order within a session; FIFO transmission does not imply every physical action completes in that order.

Progress may include queued, handed-to-transport, and sent. Terminal outcomes are acknowledged, known failure, prevented cancellation, or unknown remote outcome. Each accepted finite operation settles once in G1. Completion callbacks are deferred, including locally detected completion/failure after admission, to prevent nested app-state transitions. If an app stops, retain bounded core status but suppress callbacks into its old generation.

There is no SDK `Await`, blocking `Future.Result`, or channel receive for app code. If a second action depends on a result, put that step in the result callback or an explicit app state machine. Independent actions can be submitted back-to-back.

## Service settings and connection UX

Each service requires a Home Assistant base URL, long-lived access token and IANA timezone. Save runtime settings and per-app configuration in SQLite through acknowledged async writer transactions. Provide a settings page with draft connection testing, Save and connect/apply, and Reconnect. Show live authentication, subscription/cache synchronization and readiness separately; a saved configuration or open socket alone does not mean the runtime is ready.

The [settings requirements and UX design](runtime-settings-design.md) defines the fields, redacted token handling, SQLite schema, save/apply revisions, status states, HTTP endpoints and restart/update behavior. It also records the required reuse of the existing `dns_monitor` timer-wheel source and its SDK adapter.

## State and device control have different meanings

AppDaemon's `get_state` reads its internal state store. Its current HA `set_state` path calls the plugin's `set_plugin_state`, which posts to `/api/states/<entity_id>`. `turn_on` and `turn_off` are service conveniences whose HA implementation sends a websocket `call_service` command. These are separate behaviors in the reviewed [state manager](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/state.py#L799), [HA state writer](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassplugin.py#L878), and [HA service implementation](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassplugin.py#L720).

| Operation | Effect | Worker transport |
|---|---|---|
| `GetState(light)` | Read the latest cache entry processed by G1 | None |
| `TurnOn(light)` / `TurnOff(light)` | Request a physical action through HA's service layer | Websocket `call_service` |
| AppDaemon-compatible `SetState(entity, patch)` | Write HA's state representation; this does not itself operate the physical device | HTTP state-write job in the inspected API |
| `SetLocalState(namespace, entity, patch)` | Change an explicitly local namespace owned by this runtime | G1 action, with deferred local event dispatch |

The HA [REST state-write documentation](https://contributors.home-assistant.io/core/internals/rest-api/#post-apistatesentity_id) explicitly distinguishes state representation from device actions. The [websocket action protocol](https://contributors.home-assistant.io/core/internals/websocket-api/#call-an-action) carries service, target, arguments, and an optional response request. Therefore a blanket “all writes are websocket state setters” would lose AppDaemon/HA semantics. Both remote transports still obey the same nonblocking app-facing operation contract.

Do not optimistically write an on value into the observed cache when `TurnOn` is admitted or acknowledged. Only G1's observation pipeline changes the observed HA view. Record desired output and command status separately. A direct state-write response is an operation result; use the subscribed stream to advance the observation cache, avoiding out-of-order HTTP responses overwriting newer websocket observations. A later explicit refresh/resync may reconcile missing observations.

`RefreshState` returns a remote query result to its completion callback. It must not silently overwrite a newer observation-cache entry when its response arrives. Applying fetched state to the shared cache requires the same fenced reconciliation used during resync; session identity alone does not order a REST response against websocket changes.

## Cache subscription and reconnect correctness

`GetState` can only be useful if all declared read dependencies are tracked. Build the union of read dependencies and listener inputs across apps, keep reference counts, and subscribe with enough state/attribute coverage for that union. Local listener predicates must not hide transitions needed by the shared cache or a duration timer.

The existing design uses entity-scoped `subscribe_trigger` plus initialization/resync. It can remain an adapter option when all needed transitions and full state/attribute coverage are retained. A recommended alternative to evaluate for the primary cache adapter is HA's documented `subscribe_entities` with `entity_ids`: it delivers initial state followed by compact changes. That reduces the need to merge an unrelated `get_states` response with a separate event stream. Its compressed add/change/remove payloads must be applied in G1, including removed attributes/entities. Verify support against the selected HA version before selecting this adapter. Both alternatives keep the same app SDK. See the [HA subscription protocol](https://contributors.home-assistant.io/core/internals/websocket-api/#subscribe-to-entities).

For a separate snapshot-plus-events adapter, buffer the subscribed stream during snapshot initialization and define a reconciliation fence that prevents an older snapshot overwriting newer events. HA command acknowledgement by itself is not an atomic snapshot/event barrier. Treat this as a protocol verification gate rather than assuming timestamps across separate requests establish a total order.

A snapshot exposes entity ID, value, copied attributes, cache revision, HA session generation, receipt time, and validity. Distinguish missing/untracked, unknown, unavailable, resyncing, and usable observed values. A quiet sensor is not stale solely because its last value-change timestamp is old; continuity and input coverage determine whether the view is usable.

On disconnect, mark the observation view stale and reject new remote mutations by default. On reconnect, authenticate, restore subscriptions, reconcile current state, then mark affected apps ready. Do not replay initial snapshots as historical motion/change events. Reject late messages from prior sessions. If G1 has not processed a disconnect yet, it cannot know about it: validity is the runtime's latest processed knowledge, not a guarantee of physical connectivity.

State updates are ordered with other messages in G1. A timer sees the latest cache version already applied when its callback starts. It does not see an event still waiting in a channel, and checking the cache cannot make a later remote action atomic with the physical device. Use event old/new values for decisions about one specific transition.

## Timer and callback behavior

Reuse the existing `dns_monitor/internal/timerwheel/timerwheel.go` implementation behind the SDK, initially as a pinned source copy with provenance and applicable licensing. This is a required reuse decision. G1 creates, advances, cancels, and resets all timers. Do not introduce one goroutine or `time.AfterFunc` application callback per timer. The [wheel adapter requirements](runtime-settings-design.md#required-reuse-of-the-dns_monitor-timer-wheel) cover its current Start/Stop/OnTick API, horizon/overflow limits and callback ownership.

Per the 2026-11-04 decision, a worker sends plain tick events every 100 milliseconds. G1 advances the wheel once per received tick and dispatches bounded batches of due and deferred callbacks from the tick handler. Ordinary events do not advance time, and there is no elapsed-time catch-up. Timers can run late if G1 falls behind. Preserve exact monotonic deadlines so timers do not fire early. Queue due handles before calling apps so callback cancellation/reset cannot corrupt wheel iteration.

Due callbacks carry app generation and timer generation. Recheck both immediately before dispatch. Cancelling/resetting a timer suppresses an already queued old firing; cancellation cannot undo a handler that has already run. A zero-delay timer runs on a subsequent dispatch turn. Bound callbacks per turn to avoid starving state input, operation results, or other timers. Callback code must return promptly; recover/log a panic at the dispatch boundary and stop/quarantine the failing app, while recognizing that Go cannot safely preempt an infinite user callback.

`RunAt` takes an explicit absolute time in the Go facade. A time-of-day convenience schedules the next occurrence separately. `RunEvery` uses elapsed time and a defined fixed-rate policy; v1 coalesces missed firings to one notification with a missed count rather than replaying an unbounded burst. Calendar helpers recompute wall-clock occurrences in the configured timezone. Proposed policy: skip a nonexistent local time, run once at the first occurrence of an ambiguous repeated local time, and skip already missed calendar occurrences. Confirm these behavior choices during SDK review rather than claiming full AppDaemon scheduler parity.

Stable-for timers reset when continuous observation is interrupted. Ordinary application delay timers continue during a temporary HA disconnect; their callbacks must check input validity/admission at expiry. Process restarts discard v1 in-memory timers. Persisted alarm deadlines and recovery remain the explicit alarm-app design, not an accidental promise of the base timer API.

## AppDaemon API conversion map

The reviewed public surface contains 109 distinct names/properties in `ADAPI`, 68 in `Hass`, and 23 in `Entity`, with overloads collapsed within each file. Names overlap through inheritance; 200 is not a count of independent Go features. The [API inventory](appdaemon-api-inventory.md) records each inspected name and its conversion category. This review covers those three public facades and selected underlying code, not every AppDaemon plugin or subsystem.

| AppDaemon API family / examples | Proposed Go behavior | Assessment |
|---|---|---|
| `get_state`, `entity_exists`, `friendly_name`, `get_entity`, entity properties | Immediate copied cache reads; entity handle is an identifier plus namespace, not a mutable store pointer | Direct fit |
| Domain/all-state `get_state`, `copy` | Explicit bounded snapshot/list API; avoid exporting the mutable cache | Fit with size limits |
| `set_state` | Async HA state-write operation; keep physical service commands separate | Fit; requires HTTP worker for inspected transport |
| `add_entity`, `remove_entity`, namespace APIs | Explicit local namespaces initially; persistent namespace save is a storage job; HA entity lifecycle is a separate adapter action | Additional semantics; later scope |
| `listen_state`, cancellation and info | Local registration/lookup/cancellation; async upstream readiness; callbacks in G1 | Core fit |
| State listener `new`, `old`, `attribute`, predicates | Match in G1 after cache update; keep predicates short and nonblocking | Core fit |
| State listener `duration`, `immediate`, `oneshot`, `timeout` | G1-owned qualification/expiry timers; define install-time matching and callback suppression precisely | Core fit; requires boundary-case checks |
| `listen_event`, info/cancel | Local event index; HA subscription activation separate from recurring event delivery | Core fit |
| `fire_event` | Distinct `EmitLocal` and async `FireHAEvent`; defer local dispatch to prevent reentrancy | Core fit |
| `call_service`, `call_ws`, `ping` | Immutable operation handle, immediate admission error, correlated later result | Core fit; raw websocket calls cannot override IDs/session plumbing |
| `turn_on`, `turn_off`, `toggle` | Thin service-call wrappers; no optimistic observed-state changes | Core fit; uncertain toggle is not auto-retried |
| `set_value`, text/select/button helpers, media helpers | Typed service wrappers with the same result contract | Incremental wrappers |
| `notify`, persistent/mobile notification helpers, TTS | Service wrappers; notification action listener is an event wrapper | Feasible; mobile payload conveniences later |
| `run_in`, `run_once`, `run_at`, timer info/cancel/reset | Immediate owner-local scheduler operations; later G1 callbacks | Core fit |
| `run_every`, daily/hourly/minutely helpers | Same local wheel with explicit repeat and missed-run policies | Fit; define calendar/DST behavior |
| Sunrise/sunset scheduling and queries | Configured location/timezone plus an astronomy adapter, or an explicitly specified HA-derived schedule | Feasible additional module, beyond first milestone |
| Time parsing, current time and timezone helpers | Local pure calculations/runtime clock; typed Go duration/time arguments | Direct fit; strings are convenience adapters |
| `wait_state` | Register an owner-local waiter and timeout; deliver matched/timeout/cancelled result later; never block G1 | Behavioral rewrite |
| `run_sequence`, `cancel_sequence`, `sleep` | Explicit resumable step state machine and timer continuations; define whether next step follows acknowledgement or observed state | Behavioral rewrite |
| `run_in_executor`, `submit_to_executor` | Bounded job pool with copied input, cancellation context, later G1 result callback | Core extension |
| `create_task`, `run_in_thread`, pin/thread controls | Replace with registered jobs or continuations; application state remains G1-owned | No literal thread/coroutine equivalent |
| `get_history`, `get_logbook`, `render_template` | Async HTTP/HA query jobs with bounded result sizes and later typed result callbacks | Feasible; transport may differ by HA capability |
| Presence/tracker and constraint helpers | Immediate computation over declared cached inputs; preserve unknown/unavailable instead of treating them as away | Cache adapter fit |
| Device/area/integration/label helpers | Current wrappers can render remote templates; use async queries initially, or a separately hydrated registry cache later | Cannot assume they are basic entity-cache reads |
| `get_calendar_events`, `run_script`, conversation APIs | Async service/query wrappers; preserve response and script-finished versus script-started distinction | Feasible extension |
| `get_service_info`, `list_services`, plugin config | G1-owned metadata snapshots only when initialized; explicit refresh is async | Fit with readiness metadata |
| `register_service`, deregistration | Process-local service/message registry initially; exposing a new native HA service needs an HA integration | Scope boundary |
| `register_endpoint`, `register_route`, deregistration | Register routes; HTTP goroutines decode requests and forward immutable commands/queries to G1; copied response or operation ID | Fit with HTTP bridge |
| `start_app`, `stop_app`, `restart_app`, `get_app` | Deferred lifecycle messages and `AppRef` addressing; no arbitrary worker access to another app object | Fit with lifecycle redesign |
| `reload_apps`, Python dependencies, production-mode reload controls | Static Go app packages and image releases; configured-instance restart remains supported | Dynamic Python behavior not carried over |
| Logging, log listeners and level controls | Nonblocking bounded log sink; listener callbacks routed through G1 | Feasible; avoid synchronous disk/console writes in G1 |
| Scheduler/callback diagnostics | Bounded copied G1 status snapshots; thread diagnostics replaced by owner/worker health | Fit with different diagnostics |
| `global_vars` and direct shared-object access | Typed messages or explicitly G1-owned shared services; immutable config snapshots | Redesign ownership |
| Dashboard, Alexa/Dialogflow formatting | Optional UI events or pure compatibility helpers | Later scope; not required for light/timer runtime |
| HA backup/restore helpers | Async adapter calls whose transport/permissions must be verified separately; restoring HA can disconnect the runtime | Feasible extension, outside v1 |

### Listener semantics that need explicit Go contracts

Register a listener before optionally evaluating `immediate` against the usable cache. Defer the resulting callback until after registration returns. A duration qualifies the selected state/attribute continuously; leaving the target invalidates its pending timer. With `immediate + duration`, the initial qualifying state starts a new local interval; the cache alone does not establish earlier continuous observation.

For `oneshot`, consume the listener before entering its first callback so a later queued match cannot dispatch again. Define listener lifetime timeout separately from duration qualification. Cancelling a local listener suppresses pending app delivery immediately even if the shared HA subscription remains needed by another app. If startup activation fails, report status and keep affected readiness explicit.

For `WaitState`, install the waiter and inspect the current cache in the same G1 action; match once or arm its deadline. A current match still completes through the deferred callback queue. Match, timeout and cancellation race through one owner and settle once.

## Runtime failure and capacity policy

- G1 never blocks sending to a queue it must later drain. Use bounded outboxes/nonblocking admission, with capacity reserved for operation completion and lifecycle control. Bound pending operations, timers, listeners, job inputs/results and retained diagnostics.
- Preserve incoming stream order. Apply backpressure instead of silently dropping cache deltas. If a transport cannot preserve the stream, invalidate the affected cache/session and resync before resuming app readiness. A separate control path must still be able to report disconnect and shutdown.
- Admit remote mutations only while ready in v1. A disconnect after transport handoff, a write error that may have sent bytes, or a response timeout yields unknown outcome when execution cannot be ruled out. Do not replay uncertain actions automatically.
- Stopping an app invalidates local timer/listener/callback generations and stops new submissions. Already handed-off HA actions can still execute. Stopping G1/transport uses a bounded drain/cancel deadline; results cannot be delivered after the owner has exited.
- Service acknowledgement is distinct from desired-state confirmation. Provide `ListenState`/`WaitState` for confirmation instead of making `TurnOn` secretly block until a state transition.
- Persisted config requires SQLite commit acknowledgement before reporting saved. Remote operations, local timer changes and database writes are separate effects; the SDK must not imply an atomic cross-system transaction.

## Delivery slices and review gates

| Slice | Deliverable | Acceptance scenario for a future implementation |
|---|---|---|
| 1. Owner and clock | G1 loop, app lifecycle, copied cache getters, wheel facade, bounded outbox | Light example runs using a fake HA adapter/clock; cache access never crosses ownership |
| 2. HA observation | Auth, selected-entity stream, bootstrap/reconnect, session validity | A state update changes the cache before app dispatch; removal/attribute changes and reconnect cannot leave a usable stale view |
| 3. Commands and results | Service wrappers, pre-registered correlation, deadlines and terminal states | Result may arrive before/after state observation; full queues fail immediately; uncertain commands are not replayed |
| 4. Listeners and schedules | Filters, duration/oneshot/timeout, cancellation and repeat policies | Stop/reset/cancel suppress queued stale firings; plain 100 ms tick events advance once per received tick; exact deadlines prevent early callbacks |
| 5. Worker and HTTP bridge | Job callbacks, config saves, app/operation status endpoints | Slow I/O leaves G1 responsive; config displays saved only after commit; stopped apps reject old results |
| 6. Wider API adapters | History/templates/entity facade, sequence continuations, selected service helpers | Each wrapper is classified as local, remote or continuation and preserves its documented result semantics |

These are proposed implementation acceptance checks, not tests run during this design task. No runtime code or HA deployment was changed. The architecture is feasible for the selected core. Full AppDaemon feature parity would add substantial adapters and Python-specific behavior replacements; feasibility here is a design assessment, pending the protocol/bootstrap and ownership checks above.

The immediate API decisions to review are the `AppContext`/result shapes, whether v1 exposes both physical commands and representation-only `SetState`, the cache subscription adapter for the target HA version, and the proposed repeating/calendar policies. The user has already selected G1 ownership, direct cached reads, asynchronous worker commands and owner-local timers.

## Sources inspected

Source review used the repository's default `dev` branch through the GitHub connector on 2026-11-03. File blob hashes identify the exact content returned; the links below follow the branch and can move. This was a public-surface inventory plus focused implementation review, not a line-by-line audit of all upstream subsystems.

| File | Returned Git blob hash | Review use |
|---|---|---|
| [adapi.py](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py) | `2b0efe766ed437a61051a2cbaba45977fbfcdc77` | Base API surface; state/service/listener/scheduler/executor contracts |
| [hassapi.py](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py) | `d6d55cdff99e509ca83072ecb9d5bcfd2849c798` | HA service and query conveniences |
| [entity.py](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py) | `dfced73b41f49557caa5635753623866f01c6be1` | Entity facade and wait-state behavior |
| [state.py](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/state.py) | `137638c2879c54e107ec7adcfedec2b9396f326f` | Cached reads, namespace/plugin state writes |
| [hassplugin.py](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassplugin.py) | `d495b4d2f570ba331a5f37db13a038e8ae56eee5` | Websocket request/result and REST state-write paths |
| [utils/threading.py](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/utils/threading.py) | `35c9205a25d83d9b0e6f033247b36f0c07aa19f2` | Coroutine/synchronous facade and executor bridging |

Local architectural references: `dns_monitor/docs/inventory-service-single-gr-processing-design.md` and `dns_monitor/internal/timerwheel/timerwheel.go` under `$HOME/scratch/dns_monitor`. Existing project decisions: [runtime design/estimate](../appdaemon-go-runtime-estimate.md), [notes](../notes.md), and [alarm design](../alarm-automation-review.md).
