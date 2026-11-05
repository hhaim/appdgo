# Reusable Go automation core: design review and estimate

## Decision

Build a reusable Go library containing the timer wheel, runtime event loop, Home Assistant websocket workers, scheduling API, event callbacks, and service-call API. Compile or copy that library into each service's Docker image. Each service hosts related app objects, connects directly to Home Assistant and serves its own shared UX.

The deployment unit is a service containing a group of related app objects and one shared UX. The object boundary organizes logic inside that service; the Docker boundary controls independent deployment/restart. Each service embeds one core instance, one HA connection, one shared cache and one timer wheel.

The automation and the core run in the same Go process. The core supports registered app objects with declared inputs, one process-local HA state cache, and a dispatcher. One image can contain one complex app or a few related app objects. Updating one automation image updates that image's app objects and its embedded core version independently of other images, without an intermediary runtime service or a new protocol between containers.

Cache, app coordination and the HA connection are shared within each service process. The current design does not require a gateway or shared state between Docker services.

All public runtime calls return without waiting for I/O. App callbacks read the G1-owned state cache immediately and create/cancel/inspect timers locally; remote commands return handles and complete through later G1 callbacks. This 2026-11-03 clarification supersedes the earlier callback-only cached-read proposal. The detailed API conversion is in [the API conversion design](docs/appdaemon-api-conversion-design.md). App code and app-specific UI assets are compiled into the service image. Add or change app code by building and deploying a new image; configuration and configured app-instance changes can be applied through the existing UX.

This document records the original design and estimate. An initial backend/UI slice is now implemented; see [README](README.md) and [implementation phases](docs/implementation-phases.md) for the current working surface and verification.

The more complex alarm use case is reviewed separately in [Alarm automation: SQLite, PIR/person policy and path learning](alarm-automation-review.md). It retains this embedded-library architecture, with an app-owned alarm state machine, asynchronous SQLite storage and a background training worker.

## Deployment and reuse

```mermaid
flowchart TB
    LIB["Reusable Go core source<br/>versioned module, vendored source or pinned copy"]

    subgraph A["Alarm service Docker image"]
        ABIN["One Go binary<br/>embedded core + related alarm app objects"]
        AUI["One shared alarm-service UX<br/>controls the registered apps"]
        AUI --- ABIN
    end

    subgraph B["Another service Docker image"]
        BBIN["One Go binary<br/>embedded core + its related app objects"]
        BUI["That service's shared UX"]
        BUI --- BBIN
    end

    HA["Home Assistant<br/>server-side subscription matching"]
    LIB -. "compile at build time" .-> ABIN
    LIB -. "compile at build time" .-> BBIN
    ABIN <-->|"direct HA WebSocket"| HA
    BBIN <-->|"direct HA WebSocket"| HA
```

Each image carries its own HA connection, subscriptions, timer wheel, configuration, and automation state. It can pin a different core version and be rebuilt/restarted independently. A versioned Go module is the easiest way to propagate fixes deliberately; vendoring or copying the source also works if the source revision is recorded and local changes are kept small.

A core-library fix takes effect in an automation when that image is rebuilt and deployed. There is no runtime dependency on a separately deployed core. The cost is duplicated runtime memory and one HA websocket connection per running image; measure connection/event load against the intended deployment size.

## Goroutines and channels inside each image

```mermaid
flowchart LR
    HA["Home Assistant<br/>WebSocket API"]
    BROWSER["Browser<br/>this service's shared UX"]

    subgraph DOCKER["One automation Docker image / one Go process"]
        direction TB
        subgraph CORE["Reusable Go core library"]
            READ["G2: WS reader<br/>socket reads and frame decoding"]
            WRITE["G3: WS writer<br/>sole socket writer"]
            SUP["G4: connection supervisor<br/>dial, auth, reconnect, session lifecycle"]
            IN{{"haInCh<br/>events and command results"}}
            OUT{{"haOutCh<br/>subscriptions and service commands"}}
            SESSION{{"sessionCh<br/>connected / disconnected"}}
            APIREQ{{"apiReqCh<br/>submit command / read status"}}
            HTTP["HTTP handler goroutines<br/>decode requests / encode replies"]

            subgraph OWNER["G1: main actor goroutine - sole mutable-state owner"]
                LOOP["select loop<br/>dispatch events, replies and UI requests"]
                CACHE[("Shared HA state cache<br/>all declared input/read dependencies")]
                ROUTER["App registry + dispatcher<br/>entity/event to registered apps"]
                APP["Registered app objects<br/>on_event and timer callbacks"]
                STATE[("Private app state<br/>subscription/timer ownership,<br/>pending command results")]
                WHEEL[("Timer wheel<br/>relative deadlines / next run_at occurrence")]
                LOOP -->|"HA state change"| CACHE
                CACHE -->|"update before callback"| ROUTER
                LOOP -->|"app commands / service results"| ROUTER
                ROUTER -->|"matching app callback"| APP
                APP --> STATE
                LOOP --> WHEEL
                WHEEL -->|"owning app callback when due"| ROUTER
            end

            READ --> IN --> LOOP
            LOOP --> OUT --> WRITE
            SUP --> SESSION --> LOOP
            SUP -. "starts / stops connection session" .-> READ
            SUP -. "starts / stops connection session" .-> WRITE
            HTTP --> APIREQ --> LOOP
            LOOP -. "accepted handle / copied status" .-> HTTP
        end
    end

    HA -->|"filtered events and results"| READ
    WRITE -->|"HA commands"| HA
    SUP <-->|"connection and authentication"| HA
    BROWSER <-->|"HTTP"| HTTP

    classDef channel fill:#fff4cc,stroke:#b8860b,color:#222;
    class IN,OUT,SESSION,APIREQ channel;
```

The automation supplies registered app objects and their callbacks shown inside G1; the library invokes them in the main actor's loop. G1 owns the shared HA cache, app registry/router, app state, subscription registrations, command correlation, and the timer wheel. Reader/writer goroutines own transport operations. The supervisor manages connection sessions and reports lifecycle changes; session generations let the actor reject stale results after reconnect.

The wheel is a data structure operated by G1, not a worker goroutine. Timer ticks are another input to G1's `select`. The scheduler should account for elapsed time when the loop is delayed rather than assume every ticker notification was received.

“One thread, no locks” means one goroutine serializes mutable application state; it does not require pinning an OS thread. Network and HTTP goroutines still run concurrently. Callbacks must return promptly: service calls enqueue commands and receive asynchronous results. If an automation needs slow external I/O or expensive work, add a worker with bounded work/result channels and return its result to G1.

## Registered app objects and shared cache

This preserves the useful AppDaemon-style pattern within the embedded library. “Global” means global to one runtime process, not shared across Docker images. Each app object declares its inputs; the runtime updates its shared cache and routes changes only to interested objects.

```mermaid
flowchart TD
    HA["HA selected-entity subscription"] --> READ["WS reader goroutine"]
    READ --> CH{{"haInCh"}}

    subgraph G1["Single main goroutine"]
        NORMALIZE["Normalize event / check current session"]
        CACHE[("Global state cache<br/>entity ID to latest state + validity")]
        ROUTER["Registry / dispatcher<br/>entity ID or event type to listeners"]
        ALARM["AlarmApp object<br/>PIRs + persons + output states"]
        HISTORY["PathHistoryApp object<br/>PIRs + persons"]
        OTHER["Other registered app objects"]
        NORMALIZE -->|"1. apply new HA state"| CACHE
        CACHE -->|"2. find matching listeners"| ROUTER
        ROUTER -->|"3. OnEvent: entity, new, old"| ALARM
        ROUTER -->|"same relevant change"| HISTORY
        ROUTER -->|"only if registered"| OTHER
        ALARM -. "GetState: immediate copied cache read in G1" .-> CACHE
        HISTORY -. "GetState: immediate copied cache read in G1" .-> CACHE
    end

    CH --> NORMALIZE
```

For example, one `pir.hall` change can go to both AlarmApp and PathHistoryApp. A change to an unrelated entity does not call either app. The latter object records sequences and submits background learning jobs; it does not own alarm phase or siren commands. Keep those under one AlarmApp object so there is one authority for disarm/countdown/trigger behavior.

The lifecycle contract should be small:

| App/runtime operation | Responsibility |
|---|---|
| `RegisterApp(appID, object, done)` | Return an operation handle; report ready/failed after initialization and required inputs are available |
| Declare inputs | List entity IDs/attributes, generic event filters, and cache-only read dependencies |
| Ready / initial snapshot | Initialize from a current snapshot when required inputs are available; distinguish this from a live motion event |
| `OnEvent(entityID, new, old)` | Handle a relevant state/attribute change in G1 |
| Generic event callback | Handle event type/payload; it does not imply an entity state change |
| `GetState(entityID)` | Return a copied cache snapshot immediately inside G1, including revision/session/validity |
| Schedule / service call | Bind timer/result completion to the requesting app ID and generation |
| `StopApp(appID, done)` | Return a handle; detach listeners, cancel owned timers, suppress old completions and report stopped |

Cache and dispatch rules:

- Maintain a routing index keyed by entity ID/event type rather than broadcasting every event to every object. For ten sensors, a straightforward map of listeners is sufficient.
- Compute HA subscriptions from the union of all app input and read dependencies. Deduplicate overlapping subscriptions and retain an upstream subscription until its last consumer stops.
- Filter HA traffic by that union of entities, with the state/attribute coverage the cache requires. Keep app-specific from/to/predicate filters in the dispatcher when pushing them upstream would hide updates required by another app or make `GetState` stale.
- Capture the event's old/new values, commit the new cache state, then invoke matching callbacks serially in a defined order. `GetState` reads that actor-owned cache immediately during the callback; no other G1 event interleaves until the callback returns. Include cache revision/time/session/validity in the result. Use the current event's supplied old/new values for decisions about that exact change. The cache is the latest processed observed view, not an atomic snapshot of all physical devices.
- Do not expose mutable cache maps or let app objects change cached HA observations. Return copied/read-only values. Service commands do not optimistically set physical HA state; later observations update it.
- Generic bus events are transient messages, not automatically durable cached entity states. Keep a bounded event history separately if needed for paths or diagnostics.
- Treat startup/reconnect snapshots as initialization/reconciliation, not live motion to replay into the alarm. Track missing/unknown/stale input status per app.
- Use app lifecycle generations on timers, database/model jobs and service completions. A stopped or replaced object must not receive callbacks from its previous instance.

“Input” is a subscription specification; it does not require a Go channel or goroutine for every app. One core `haInCh` feeds G1, which directly calls the matched app objects. This keeps the single-owner/no-application-lock model. A slow callback will delay other objects in that process, so expensive work still belongs in background workers.

Related objects may share one image/cache; separate images have separate caches and restart independently. A container restart affects every object inside that container. In-process stop/reinitialize is useful for a configured app instance; changing its compiled Go logic still requires a new image.

### Example: related alarm apps with one UX

```mermaid
flowchart TB
    UI["Shared alarm-service UX<br/>app status, settings and authorized commands"]

    subgraph SERVICE["One alarm Docker image"]
        CORE["One embedded core instance<br/>HA connection + shared cache + dispatcher<br/>timer wheel + SQLite worker"]
        ALARM["AlarmApp<br/>alarm phase, countdown, disarm and siren"]
        PRESENCE["PresencePolicyApp<br/>home/away normalization and qualification"]
        SCHEDULE["ScheduleApp<br/>time-window policy"]
        PATH["PathLearningApp<br/>history, training worker and anomaly reports"]
        NOTIFY["NotificationApp<br/>incident notifications"]

        CORE -->|"matched inputs and owned callbacks"| ALARM
        CORE --> PRESENCE
        CORE --> SCHEDULE
        CORE --> PATH
        CORE --> NOTIFY
        PRESENCE -. "mode proposal through local dispatcher" .-> ALARM
        SCHEDULE -. "mode proposal through local dispatcher" .-> ALARM
        PATH -. "anomaly evidence through local dispatcher" .-> ALARM
        ALARM -. "incident events" .-> NOTIFY
    end

    UI <-->|"app ID: status / settings / command"| CORE
```

All objects above share G1 for their live callbacks and state mutations. Internal app messages are process-local dispatch events, not another network protocol; queue them after the current callback/dispatch cycle to avoid reentrant transitions. Background training/storage workers keep their I/O outside G1.

AlarmApp remains the single authority for alarm phase and buzzer/siren intent. Presence, schedule and learning objects submit policy/evidence events rather than independently arming/disarming outputs. This prevents conflicting owners when several apps react to the same sensor change.

The shared UX can provide app-specific tabs and start/stop/status controls. Route commands to a named app object; namespace its configuration, timer handles and jobs by app ID and revision. Stopping an app cancels its owned resources and must expose effects on dependent apps. For example, stopping the path learner can leave deterministic alarm rules running, while stopping a required presence policy must show that automatic Away arming is unavailable. A process-local app restart does not replace compiled Go code.

This registry/cache/dispatch model is part of the actor/event API work already estimated. The selected distribution model is static Go app packages and bundled UI assets, updated through Docker image releases. Native dynamic plugins were considered and set aside at the user's request.

## Library scope and public API

| Library component | Reusable responsibility |
|---|---|
| Runtime | Own the actor loop, process-local state cache, app registry, channels, lifecycle and health counters |
| HA client | Authentication, reconnect/backoff, subscriptions, reader/writer workers, service commands and result handling |
| Event API | Register app inputs, deduplicate HA subscriptions, translate payloads, and dispatch matching callbacks in G1 |
| Scheduler | `RunAt`, `RunIn`, fixed-interval repeats, calendar repeats, cancellation, and next-run status |
| Timer wheel | Maintain relative deadlines; G1 advances the wheel |
| UX helpers | HTTP command admission, operation status/events, per-app tabs and reusable status widgets |
| Storage/worker helpers | Required SQLite runtime/app settings with acknowledged writes; optional copied-value background job helpers; app-specific training logic remains with the application |

Service setup now requires SQLite-backed runtime/app configuration and a settings/status UX; see [the settings design](docs/runtime-settings-design.md) for the required URL/token/timezone fields, save/apply behavior and connection readiness.

These can be packages behind a small public facade. Applications should use the event/scheduling/service API without manipulating transport workers or timer-wheel internals.

The desired `on_event(entity_id, new, old)` callback can be provided as a convenience API. Here `entity_id` identifies the HA entity; registration returns a separate cancelable subscription handle. Generic HA bus events need an event type and payload callback because they do not necessarily contain old/new states. AppDaemon's comparable state operation is `listen_state`, and its bus-event operation is `listen_event` ([AppDaemon callback guide](https://appdaemon.readthedocs.io/en/dev/APPGUIDE.html)).

Illustrative API names, not an implementation:

| Operation | Behavior |
|---|---|
| `RegisterApp(appID, object, done)` / `StopApp(appID, done)` | Return operation handles; report lifecycle completion later |
| `GetState(entityID)` | Return a copied cache snapshot immediately in G1, with revision/session/validity |
| `OnEvent(entityID, options, onChange, onStatus)` | Return a subscription handle; report installation/health separately from entity/new/old callbacks |
| `OnHAEvent(eventType, filter, onEvent, onStatus)` | Return a subscription handle; report generic event payloads and subscription status separately |
| `RunIn(delay, onFire, onStatus)` | Return a timer handle; report registration and one later firing |
| `RunAt(timestamp, onFire, onStatus)` | Return a timer handle; absolute date/time, one occurrence |
| `RunEvery(interval, onFire, onStatus)` | Return a schedule handle; multiple fixed-duration firings |
| `RunDaily(localTime, timezone, onFire, onStatus)` | Return a schedule handle; multiple calendar firings |
| `CancelTimer(timerHandle)` / `CancelListener(listenerHandle)` | In G1, suppress future local delivery immediately and invalidate queued stale callbacks; remote unsubscribe proceeds separately |
| `CancelOperation(operationHandle, done)` | Return a cancellation request handle; report whether the core prevented sending or transport handoff made the outcome uncertain |
| `CallService(domain, service, target, data, done)` | Return an operation handle immediately; report correlated HA outcome later in G1 |
| `SaveConfig(candidate, expectedRevision, done)` | Return a handle; report durable commit or error through the storage worker |
| `SubmitJob(workerID, immutableInput, done)` | Return a job handle; report copied worker output or error later in G1 |
| `GetOperation(handle)` | Return a copied owner-held operation-status record immediately in G1 |

Remote operations return a handle plus an immediate admission error if the arguments are invalid or capacity is exhausted. Local cache/status reads return copied values; timer/listener registration returns a resource handle and local error immediately. Timers are installed locally before return, and any optional local installation notification is deferred. A listener can be locally installed while an upstream subscription is still activating. No call waits for network, disk or worker completion. The core stores mutable status records in G1; handles are immutable identifiers, not pointers to those records.

`RunAt` is one-off; repeating schedules are explicit modes. The library converts the next date/time occurrence into a wheel deadline. Calendar repeats compute the next occurrence in the selected timezone; fixed-duration repeats follow elapsed time. Define daylight-saving and missed-run behavior before implementing the calendar mode ([AppDaemon scheduler reference](https://appdaemon.readthedocs.io/en/latest/internals/scheduler.html)).

## Fully asynchronous operation contract

The app state machine submits remote work and returns. The core invokes completion, timer and event callbacks later in G1. `GetState`, status inspection and timer bookkeeping execute immediately against G1-owned memory. There are no public `Await` or blocking remote-result calls. Network, database and HTTP worker goroutines can perform blocking I/O outside G1. External callers such as HTTP handlers enter through request/reply channels; the direct app API is restricted to G1 callbacks.

```mermaid
sequenceDiagram
    participant App as App state machine in G1
    participant Core as Core in G1
    participant W as G3 WS writer
    participant HA as Home Assistant
    participant R as G2 WS reader

    App->>Core: CallService(light.turn_on, completion)
    Core-->>App: handle + admission result immediately
    Note over App,Core: App records CommandPending and returns
    Core->>W: haOutCh: command with correlation ID
    W->>HA: send command
    Note over Core: G1 continues events, timers and UI commands
    HA-->>R: correlated result
    R->>Core: haInCh: command result
    Core->>Core: update operation state
    Core-->>App: deferred completion(handle, outcome)
    Note over App: Transition state; no waiting or extra app goroutine
```

### Handles, state and completion

For a service call, use these operation states:

| State | Meaning |
|---|---|
| Queued | Admitted locally; command has not been handed to transport |
| Sending | Transport owns the command; remote execution may become possible |
| Sent | Writer reported successful frame write; HA outcome is pending |
| Acknowledged | HA returned a successful service result |
| Failed | Known local failure before sending, or explicit HA error |
| Cancelled | Core prevented the command from being sent |
| Unknown | Send/outcome was uncertain due to disconnect, write error or timeout |

HA results carry command IDs, allowing the actor to resolve the requesting operation without blocking. A successful service result is distinct from the target entity subsequently reporting the requested state ([HA command protocol](https://developers.home-assistant.io/docs/api/websocket/)).

- Each accepted finite operation settles once. Deliver one terminal completion while its owner remains active; optional progress notifications are separate. If the app stops first, settle/retain core status and suppress callbacks into the old app generation.
- Install/activation status and resource lifetime are different: subscriptions and repeating schedules keep producing events/firings until cancelled. They do not have one completion per entire lifetime disguised as a service result.
- Cancellation succeeds only while the core can prevent the effect. After handing work to transport, it cannot promise to undo a HA action. Report too-late/uncertain cancellation explicitly, and keep tracking the original command outcome.
- Set deadlines and disconnected-admission policy. Avoid automatic replay of uncertain service commands; operations such as toggles or notifications can execute twice. Preserve late results as diagnostics without invoking the terminal callback again.
- Keep operation records bounded by retention/expiry. Handles are scoped to a runtime boot and app generation; durable operation recovery would require additional persistence design.

User callbacks are never invoked inline during API submission or on I/O workers. G1-local reads and timer/listener bookkeeping execute directly and return without callbacks. Remote submissions use bounded actor-owned outboxes or nonblocking channel admission; they must not block G1 or send work back into a channel only G1 can drain. Process deferred completions and internal events with a per-turn budget so chained callbacks cannot starve sensor events or timers.

For `light.turn_on`, track command outcome and observed light state independently. Register the light input before sending; the state observation may arrive before the service result. The app can combine both flags in its state machine, and use a separate timer to report an unconfirmed device state. An observation does not by itself prove which actor caused that change.

### HTTP and UX

For a valid command admitted by the actor, the HTTP layer returns `202 Accepted` with an operation ID. The page displays pending state and receives progress/result snapshots through SSE or polls an operation-status endpoint. HTTP handlers may wait briefly for bounded local admission, but never hold a request open until HA, SQLite or training finishes. Validation or capacity failures return an immediate error instead.

Configuration save reports committed only after the SQLite worker confirms its transaction. Saved and active revisions remain separate. The alarm UX similarly distinguishes a local disarm transition, durable override storage, HA siren-stop acknowledgement and observed siren state.

## Static apps and per-app UI tabs

Compile each selected app package against the shared core API, register its factory at service startup, and bundle its UI page/assets into the same image. A descriptor supplies app ID, display name, configuration schema/version, permitted command types and UI entry path. A configured instance has its own identity and lifecycle generation even when several instances use one compiled app type.

```mermaid
flowchart TB
    CORE["Pinned reusable Go core"]
    APPS["Static app packages<br/>Alarm / Presence / Schedule / Learning"]
    ASSETS["UI shell + per-app pages/assets"]
    BUILD["Build service binary and Docker image"]
    REG["Startup registry<br/>compiled factories + app descriptors"]
    G1["G1<br/>app instances + async dispatcher + wheel"]
    HTTP["HTTP workers<br/>static assets / command admission / status"]
    TABS["Shared UX<br/>one tab per exposed app"]
    CORE --> BUILD
    APPS --> BUILD
    ASSETS --> BUILD
    BUILD --> REG
    REG --> G1
    REG --> HTTP
    HTTP <-->|"pages and operation updates"| TABS
    HTTP -->|"apiReqCh: named app command"| G1
    G1 -->|"copied admission/status messages"| HTTP
```

Go's `embed` package can include app HTML/JS/CSS assets in the service binary ([Go embed documentation](https://pkg.go.dev/embed)). A shared shell reads the registered app descriptors and shows their tabs. Tab generation can happen at runtime even though the available code/pages were selected at build time.

Route backend commands through one stable pattern, such as `/api/apps/{instanceID}/commands`, into the actor dispatcher; serve views under `/apps/{appType}/ui/`. HTTP handlers do not call mutable app methods directly. App command decoding/validation and lifecycle checks occur in G1; expensive work uses declared worker jobs. Return copied status to handlers and slow browser streams through bounded queues.

The release flow is: change an app and its page, build/tag the affected service image, pull/deploy that image, and restore configuration/alarm intent from the persistent volume. Other services, HA and AppDaemon keep running. All app objects in the replaced service restart together. Include app schema migrations and restore deadlines in that service's startup logic.

This avoids an extra plugin loader/compatibility lifecycle in the selected design. Native `.so` plugins are technically available in Go, but API-version matching alone is insufficient and loaded libraries cannot be closed; they would impose a separate distribution constraint ([Go plugin documentation](https://pkg.go.dev/plugin)). Static app packages remain the selected approach.

### Native plugin option versus a Docker image per app group

Both options can use exactly the same asynchronous app-facing API. Docker packages and supervises a process; a native plugin adds code to an existing process. They address different boundaries, and a plugin host could itself run in Docker.

The proposed plugin would export a factory and an app descriptor, built with `go build -buildmode=plugin`. Host and plugin must match the Go toolchain, relevant build settings, and shared dependency source. Matching the service API version alone does not establish binary compatibility. Go supports native plugins on Linux, FreeBSD and macOS. Loaded plugins cannot be closed, and reopening the same path returns the existing plugin ([Go plugin contract](https://pkg.go.dev/plugin)).

#### What would connect the plugin to the host?

The host still implements the core. The plugin supplies an app object and metadata; it does not bring another HA connection or timer wheel.

| Plugin contribution | Proposed host integration |
|---|---|
| Factory and descriptor | Validate app identity/build contract; instantiate with an app-scoped API context |
| Input declarations | Merge dependencies into the HA subscription union and dispatcher |
| Event callbacks | Run matching callbacks serially in G1 |
| Timers and service calls | Return handles immediately; deliver later callbacks in G1 |
| Backend HTTP commands | Register command names/schema; HTTP workers submit commands to G1 |
| UI page/assets | Publish a versioned asset path and add descriptor to the tab catalogue |
| Configuration schema | Apply app-owned migration before activation; keep instance settings in SQLite |

UI files can be embedded in the app artifact with Go `embed`, or distributed beside it ([Go embedded filesystem](https://pkg.go.dev/embed)). The proposed shell loads each page through a documented frontend contract: app identity, API paths, authentication and status format. Arbitrary pages do not automatically become compatible with an existing frontend bundle. An iframe or separately built page makes independent assets simpler than importing arbitrary components into one prebuilt SPA.

The loader performs file I/O/loading outside G1, then submits activation metadata to G1. Plugin initialization must not start uncontrolled goroutines or mutate live runtime state. The actor activates an instance after its configuration and required inputs are ready. Logical stop removes its dispatch/timer ownership and UI entry, suppresses old-generation callbacks and tracks any outstanding remote service outcomes.

**Adding a new compatible module and replacing a loaded module need different deployment policies.** Logical stop does not unload its library. Overwriting an already loaded file is not a supported replacement workflow; the baseline policy for plugin code upgrades should be to restart the host service. That restart affects every app in that host. Repeated side-by-side versions would require additional identity, retained-code and lifecycle design rather than just renaming files.

#### Operational comparison

| Concern | Native plugins in one host | Static app/core in a Docker image |
|---|---|---|
| New code artifact | App shared library plus compatible metadata/assets | Tagged image containing matching app, core and assets |
| Core API reuse | Shared app API implemented by host | Same Go library linked into each service |
| Release compatibility | Host build constrains plugin build | Each image chooses its own compatible source/dependencies |
| Add new app while running | Possible with designed loader/activation | Deploy a new service; existing services keep running |
| Replace existing app code | Plan a host restart | Replace the affected service container |
| Callback stall or process crash | Can affect every app in that host | Confined to apps sharing that service process |
| Cache, HA connection and wheel | Shared among loaded apps | One set per service; related app objects can still share it |
| UI | Host tab catalogue plus separately supplied pages | Bundled tab shell and app pages |
| Rollback | Restore artifacts and usually restart host; reconcile config | Redeploy previous image; reconcile config |
| Additional framework work | Loader, build preflight, installation/activation and retained-library lifecycle | App template, image build/release and startup registration |

Image rollback does not reverse SQLite migrations automatically. Keep migration compatibility/backups explicit in either option. Compose supports updating an individual service without restarting dependencies ([Docker service update](https://docs.docker.com/compose/how-tos/production/#deploying-changes)).

#### Coding complexity, debugging and UX

Ratings are design judgments for this project's Go actor/callback model, not measured effort. Low means straightforward integration with existing tooling; medium means a defined framework contract; high means several lifecycle/failure cases; very high means a difficult requirement with native-plugin limitations. The comparison assumes one cohesive app group per image, and the same core API and UX capabilities in both options.

| Work area | Static app group in its own Docker image | Native plugins in a shared host | Reason for the difference |
|---|---|---|---|
| HA websocket, reconnect, cache and timer wheel | High | High | Same reusable core work; neither packaging choice removes it |
| Async handles, operation states and callbacks | Medium–high | Medium–high | Same scheduling/cancellation/backpressure semantics |
| App factory and input registration | Low–medium | Medium | Plugins additionally need symbol discovery, compatibility metadata and activation |
| Build and release pipeline | Low–medium | High | Images carry a matched app/core build; plugins depend on the running host build contract |
| Add a new app | Low | Medium–high | Template plus image deployment versus artifact admission, loading and live activation |
| Upgrade/rollback existing code | Low–medium | High | Image replacement is standard; plugin code residency and host restart must be managed |
| Replace code without restarting its host | Not provided; replace the service container | Very high; no clean native unload/replacement baseline | This is an additional requirement, not a normal plugin capability |
| App stop, timer cleanup and stale callbacks | Medium | High | Both need generations; plugin stop additionally leaves loaded code resident |
| Debug ordinary app logic | Medium | Medium–high | Static executable has one build; loaded modules add initialization and symbol/build context |
| Diagnose compatibility/startup failures | Low–medium | High | Plugin failures can depend on toolchain/settings/shared-source mismatch |
| Trace events, service handles and worker jobs | Medium | Medium–high | Both need correlation IDs; plugins add loaded module/build identity to diagnostics |
| Contain callback stalls or process crashes | Low–medium | High | Separate services isolate unrelated apps; a shared plugin host needs to cope with shared failure exposure |
| App-specific page and backend commands | Medium | Medium | Each app still supplies its own UX, validation, command/status contract and logic |
| Tab shell and page routing | Low–medium | Medium–high | Static descriptors/assets versus installing/removing catalogue entries and versioned assets live |
| UI/backend version consistency | Low | Medium–high | One image bundles matching versions; independent plugin/page releases need explicit pairing |
| UX-only page update without backend restart | Medium; optional external asset delivery | Medium; optional external asset delivery | Can be designed independently of native Go loading; needs API-version/cache policy |
| SQLite configuration/migrations/recovery | Medium–high | Medium–high | Data compatibility and alarm deadline recovery are required either way |
| One UI spanning separate services | Medium, if required | Low–medium within one host | Separate services need normal web routing/auth; a shared host already owns its tab catalogue |
| Overall added distribution/framework code, after the core exists | Low–medium | High | Plugins add custom runtime installation and compatibility lifecycle |

For debugging, log app instance ID/generation, operation handle, HA session/command ID and config/model revision in either design. A plugin host also needs plugin version/build fingerprint and activation history. These are proposed diagnostic fields; standard container logs do not automatically explain app state-machine transitions.

For UX, use the same app descriptor, command/status API and common components in both designs. Static packaging does not require duplicating the UI shell in source: reuse the shell/library and bundle each app's assets. Independent pages served from mounted files could support UX-only deployment later, but that would add asset/API compatibility work and is not needed for the baseline.

The core and first-app estimate remains 22–37 engineer-days for static packaging. A native-plugin variant needs separate loader/build/deployment scope before assigning a defensible day estimate. The extra work is mainly lifecycle and release compatibility, not writing the alarm rules or rendering a tab.

#### Reuse without rebuilding deployment machinery

Use a versioned core module, a small app SDK, common UI widgets and a service template/Dockerfile. Each app repository supplies its logic, configuration and pages, and its pipeline publishes a tagged image. Standard Docker tooling handles image storage, deployment, restart and container logs. Our core still supplies the HA/cache/timer/callback behavior; Docker does not replace that library.

For the alarm, keep AlarmApp, presence, schedule and learning objects in one cohesive image so they share state and coordinate locally. Put an unrelated complex automation in another image. A shared landing page can link to those services' UIs; tabs spanning several services would additionally need ordinary HTTP routing/authentication, without routing their HA traffic through a new core service.

Recommendation: retain static images for this project. Native plugins are useful if loading additional trusted apps into the same running host is itself a strong requirement. They offer less benefit when normal code upgrades already require a host restart. The user is comparing this option; the selected baseline remains unchanged.

## Server-side filters

HA's `subscribe_trigger` supports automation-trigger syntax, including entity and from/to state matching. A plain `subscribe_events` subscription filters by event type; it is not an entity filter. Normalize trigger `from_state`/`to_state` payloads into the library's state callback. Restore subscriptions after reconnect ([HA WebSocket API](https://developers.home-assistant.io/docs/api/websocket/#subscribe-to-trigger)).

For a 30-minute duration owned by the local wheel, subscribe to all relevant transitions of the selected entity. Do not subscribe only to “becomes on”: that would hide “becomes off” and prevent cancellation. For state-only callbacks, a state trigger with `from: null` excludes attribute-only updates while retaining state transitions ([HA state trigger](https://www.home-assistant.io/triggers/state/)).

Example HA subscription, using the documented websocket command shape:

```json
{
  "id": 2,
  "type": "subscribe_trigger",
  "trigger": {
    "platform": "state",
    "entity_id": "binary_sensor.office",
    "from": null
  }
}
```

HA filters by entity and state changes. The Go core applies the target-state condition and manages the 30-minute timer. More selective HA from/to filters are appropriate only when no registered app or cached read dependency needs the excluded transitions. Attribute subscriptions and arbitrary predicates need explicit callback semantics.

HA can also own a trigger's `for` duration. That is an alternative timing mode, but the requested framework should default to the local wheel for its timers and `run_at` API. Pick one owner for a duration so it is not scheduled twice.

## Example: sensor stable for 30 minutes -> light on

```mermaid
sequenceDiagram
    participant HA as Home Assistant
    participant R as WS reader
    participant A as Main actor + automation callback
    participant TW as Timer wheel inside actor
    participant W as WS writer

    A->>W: haOutCh: subscribe_trigger for selected sensor
    W->>HA: install server-side entity filter
    HA->>R: selected sensor changes to on
    R->>A: haInCh: normalized state change
    A->>TW: start 30-minute timer
    opt Sensor leaves on before expiry
        HA->>R: selected sensor changes to off
        R->>A: haInCh: normalized state change
        A->>TW: cancel timer
    end
    opt Sensor remains on until timer expires
        A->>TW: advance wheel from main loop
        TW-->>A: execute due callback in same goroutine
        A->>W: haOutCh: call_service light.turn_on
        W->>HA: send service command
        HA->>R: command result
        R->>A: haInCh: result and completion callback
    end
```

A new matching transition starts a new timer. Attribute-only changes do not reset a state-only duration. On expiry, the G1 callback reads the cache immediately and checks input validity, target state, current session and the app's duration generation before submitting the service call. Generation checks also invalidate a firing queued before cancellation or reset. A successful HA acknowledgement should be shown separately from observed light state.

After a connection gap, rebuild the selected entity snapshot and re-establish subscriptions before enabling callbacks. The proposed v1 policy resets stable-for timers after disconnect/restart because continuous observation was interrupted. Command timeouts may have an unknown outcome; automatically retrying a service action can execute it twice. These are library policies shared by every image.

## What remains application-specific

Each automation provides its domain logic, entity selection, configuration, and UX. The example UI should let the user create/edit/enable a sensor rule, choose a target state, set the duration and target light, and see pending timers and the latest service outcome. Config changes enter the actor through `apiReqCh`; handlers receive an admitted operation ID, and the UI obtains copied status/results through polling or SSE.

Persist runtime settings and automation definitions in SQLite through acknowledged async writer transactions. The 2026-11-03 settings requirement replaces the earlier optional file-based configuration baseline. Provide a service settings page for HA URL, token and timezone, plus live connection status; see [the settings design](docs/runtime-settings-design.md). Durable run history and recovery of pending timers are additional scope. The library can provide HTTP helpers and common status widgets while each automation owns its routes and views.

## What to reuse from dns_monitor

Reuse the state-ownership rule, bounded channel request/reply pattern, service startup/shutdown approach, and selected UI conventions. The local design explicitly keeps mutable state and the wheel in one processing goroutine ([single-GR design]($HOME/scratch/dns_monitor/docs/inventory-service-single-gr-processing-design.md)). Reusing the existing wheel implementation is required; it exposes `Start`, `Stop`, and `OnTick` ([timerwheel.go]($HOME/scratch/dns_monitor/internal/timerwheel/timerwheel.go)). The SDK adapter and source-copy boundary are defined in [the settings/wheel requirements](docs/runtime-settings-design.md#required-reuse-of-the-dns_monitor-timer-wheel).

Extract those generic pieces into a clean library. DNS, inventory, collector, and ClickHouse concerns should not become dependencies of the new core. Use AppDaemon's HA plugin as a behavioral reference for connection and API handling ([plugin source](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassplugin.py)).

## Revised estimate

Assumptions: one experienced Go engineer; one HA instance; a reusable core and one representative automation image with a small responsive UX; trusted statically compiled Go callbacks and bundled pages; nonblocking public APIs with immediate G1 memory operations and asynchronous remote results; one-off scheduling plus fixed interval and daily repeats; persisted definitions and in-memory run status. Effort includes normal developer verification and integration. It excludes a general workflow editor, native plugin loading, production deployment, extended soak work, and durable recovery of pending runs. These ranges cover the scoped core, not every extension in the later API inventory.

| Work package | Engineer-days | Complexity | Output |
|---|---:|---|---|
| Clean baseline and extraction | 2–3 | Low-medium | Empty actor, copied/adapted wheel, config, shutdown, Docker skeleton |
| HA websocket client and server-side subscriptions | 5–8 | High | Direct connection, auth, reader/writer workers, reconnect, subscription restoration, command results |
| Actor and public event/service API | 3–5 | Medium-high | App registry/input routing, shared selected-state cache, operation handles/states, deferred callbacks, cancellation, service results and bounded admission |
| Scheduling facade | 3–5 | Medium-high | `RunAt`, delay/interval/daily modes, cancellation and next-run status |
| Reusable library packaging/versioning | 1–2 | Low-medium | Go module or pinned source copy, documented API and example entrypoint |
| Sensor/light automation | 1–2 | Low-medium | Local 30-minute rule and service outcome |
| Application UX/config persistence | 4–7 | Medium | Bundled pages/per-app tab shell, rule creation/editing, enable/disable, config persistence, operation/timer status view |
| Packaging, documentation and integrated hardening | 3–5 | Medium | Standalone image, Compose example, restart/error handling and update instructions |
| **Total: core + first automation and UX** | **22–37** | | |

The reusable runtime/library portion is approximately **14–23 engineer-days** before the sample app, UX, and final integration. A bare Docker baseline remains **2–3 days**; a narrow proof of concept is around **8–12 days**. Plan **25–40 days** for the first usable library-backed application with a delivery buffer. Additional automations reuse the core; their effort depends on their own logic and UX, rather than repeating the runtime work.

This replaces the earlier 30–51-day estimate for a shared runtime service. The reduction removes the external worker protocol, bridge/lifecycle layer, and cross-service catalog/router UI. The small tab shell within each service remains included.

The async handle/callback contract and a small in-process app-tab shell are included in these ranges. This is not an estimate for a general SDK marketplace or a plugin loader. A persistent operation log, independently replaceable native modules, or a visual logic editor would require a separate estimate.

## Decisions before implementation

| Decision | Proposed baseline |
|---|---|
| Distribution | Pin a Go module version or source-copy revision per image |
| App/page updates | Compile Go app packages and UI assets into the image; deploy the affected service image |
| Public API | Immediate G1 cache/status reads and timer bookkeeping; remote operation handles and later G1 callbacks, no I/O waits |
| State ownership | One actor per application process; callback mutations run there |
| HA filtering | Prefer entity-scoped `subscribe_trigger`; retain transitions needed by local timers |
| Timer ownership | Local wheel for core timers; HA `for` only as an explicitly selected alternative |
| Reconnect/restart | Restore subscriptions, resync selected state, reset stable-for timers |
| Persistence | Definitions persisted; pending timers and run status in memory |
| UX | Shared tab shell with bundled app views; commands return operation IDs and results arrive through status updates |
| Scaling | Each image owns a direct HA connection; measure expected connection/event volume |

Deliver the empty library/template first, then the HA/event/service APIs and scheduler, then the sensor/light example with its own UI. A second small application should demonstrate that the core can be reused unchanged in an independently built image.
