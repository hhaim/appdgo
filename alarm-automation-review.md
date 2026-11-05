# Alarm automation review: reusable Go core, SQLite and path learning

## Verdict and scope

The embedded-core design makes sense for this alarm. One Docker image can contain the reusable Go runtime, alarm logic, SQLite storage and its own UX, and connect directly to Home Assistant. Ten PIRs and a few person entities are a small event-processing workload; handling conflicting inputs, stale observations and false alarms is the main complexity.

The service has its own deployment lifecycle: restart or replace this alarm container while HA, AppDaemon and other automations continue running. HA supplies selected sensor/person events and executes device commands; the alarm service owns its complex policy, countdown and disarm interface.

This container may register several related app objects: AlarmApp, PresencePolicyApp, ScheduleApp, PathLearningApp and NotificationApp. They share one embedded core, HA connection, selected-entity state cache, dispatcher, timer wheel, SQLite worker and service UX. AlarmApp owns alarm phase and buzzer/siren decisions; the other apps provide policy, evidence or notifications through local dispatcher events. Core callbacks still run in one main goroutine. The [registered-app design](appdaemon-go-runtime-estimate.md) shows this grouping and its lifecycle rules.

All core operations use immediate handles and later callbacks in G1, including state reads, service commands, configuration saves and worker jobs. App state machines never wait for a result. Compile the app packages and per-app UX pages into the Docker image; update this service through image releases. The shared UI can expose a tab for each app without loading native plugins.

The user confirmed that the app owns the alarm state machine and calls HA services for sirens, lights or notifications. This review also includes historical PIR/presence learning and the desired immediate response to an unexpected entry/path. I interpret “sqll” as SQLite and assume the person data currently available is home/away rather than reliable room-level tracking.

The recommendation is to proceed with an explicit state machine and configurable mode policy. Add path scoring as a separate subsystem, then commission an immediate-trigger policy against recorded events. A rarely observed path and a physically impossible path are different claims. With PIR-only observations, missed reports or multiple people can produce an apparently impossible sequence.

This is a design review, not an implementation or evidence that the resulting alarm will achieve a particular detection or false-alarm rate.

## Ownership and worker architecture

```mermaid
flowchart LR
    HA["Home Assistant<br/>selected PIRs, persons and optional window contacts"]
    UI["Alarm UX<br/>configuration, arm/disarm, incident status"]

    subgraph APP["Alarm Docker image: one Go process + embedded core"]
        WS["HA reader/writer goroutines<br/>direct HA websocket"]
        HTTP["HTTP handler goroutines"]
        IN{{"haInCh"}}
        REQ{{"apiReqCh"}}

        subgraph OWNER["G1: single state owner"]
            ACTOR["Event loop + alarm state machine<br/>mode policy, presence, selected sensor states"]
            WHEEL[("Timer wheel<br/>schedule boundaries, entry/exit delays,<br/>presence qualification and siren cutoff")]
            MODEL["Immutable active path model<br/>bounded scoring per event"]
            ACTOR --> WHEEL
            WHEEL -->|"due callback"| ACTOR
            ACTOR --> MODEL
        end

        SAVE{{"dbWriteCh"}}
        RESULT{{"dbResultCh"}}
        DBW["SQLite writer goroutine<br/>transactions + acknowledgements"]
        DB[("SQLite on persistent local volume")]
        JOB{{"trainJobCh"}}
        CANDIDATE{{"modelResultCh"}}
        TRAIN["Training worker goroutine<br/>history read, fit, replay evaluation"]

        WS --> IN --> ACTOR
        ACTOR -->|"haOutCh: service commands"| WS
        HTTP --> REQ --> ACTOR
        ACTOR --> SAVE --> DBW
        DBW --> DB
        DBW --> RESULT --> ACTOR
        ACTOR --> JOB --> TRAIN
        DB -->|"history snapshot through read connection"| TRAIN
        TRAIN --> CANDIDATE --> ACTOR
    end

    HA <--> WS
    UI <--> HTTP
```

Callbacks, mode selection, timer operations and alarm transitions execute in G1. The database and training workers receive copied values or immutable snapshots; they never mutate live alarm state. Training does not invoke HA services. There is no need for one goroutine per PIR.

Every admitted finite operation has an ID, actor-owned status and one terminal completion for an active owner. App generations suppress callbacks after stop/reinitialize; the core still records uncertain remote outcomes. Long-lived subscriptions and schedules have separate activation/status and occurrence callbacks. HTTP commands return an operation ID after admission; the UX follows later status through polling or SSE.

Scanning ten sensor records on an event is simple enough. Keep path scoring bounded: look up recent transitions/features in an immutable model. Database queries, model fitting and historical replay happen outside G1. “No locks” applies to application state ownership; SQLite and the Go/network runtime still have their own internal synchronization.

## Separate policy, alarm phase and system health

Track these independently:

| Dimension | Example values | Purpose |
|---|---|---|
| Control policy | Auto, ManualArm, ManualDisarm, Disabled | Determines whether schedule/presence may change the requested mode |
| Monitoring mode | Away, Home/Night, Disarmed | Selects protected sensors and permitted entry behavior |
| Alarm phase | Disarmed, ExitDelay, Armed, EntryDelay, Triggered | Handles entry/exit and incident transitions |
| Health | Starting, Ready, Degraded | Indicates HA, sensor, database and model readiness |
| Output state | Requested on/off, acknowledged, observed, unknown | Separates siren intent from confirmed output |

Use distinct controls: **Arm**, **Disarm**, **Silence**, **Resume automatic policy**, and **Enable/disable automatic monitoring**. Disarm cancels relevant timers, requests siren stop, and creates a manual override that a later schedule/PIR event cannot undo. Silence stops the siren while keeping the incident latched. A siren duration limit is also different from clearing the incident.

```mermaid
stateDiagram-v2
    [*] --> Disarmed
    Disarmed --> ExitDelay: arm request and inputs ready
    ExitDelay --> Armed: exit delay expires and conditions still valid
    ExitDelay --> Disarmed: disarm or arm condition withdrawn
    Armed --> EntryDelay: normal protected entry or motion
    EntryDelay --> Triggered: entry delay expires
    Armed --> Triggered: qualified immediate intrusion rule
    EntryDelay --> Triggered: qualified immediate intrusion rule
    EntryDelay --> Disarmed: authorized disarm
    Armed --> Disarmed: authorized disarm or permitted automatic mode exit
    Triggered --> Disarmed: authorized disarm and clear incident
    Triggered --> Triggered: silence or siren cutoff; incident stays latched
```

Once entry delay has started, a PIR returning to clear must not cancel it: the motion event already occurred. Use timer handles plus a generation number so old callbacks cannot re-trigger after disarm or a mode change. Prevent duplicate siren/notification starts for the same incident.

The immediate intrusion branch bypasses the entry delay; it still needs an explicit policy defining which modes permit it. The proposed baseline enables it in armed modes. If a window should be protected continuously even while disarmed, make that a separate always-on perimeter rule in the UX.

## Buzzer countdown and disarm code in this service's UX

The disarm page can be served entirely by this container. Its Go backend verifies the code and submits an authorized disarm request to G1; verification must not exist only in browser JavaScript. Store a salted password hash in SQLite, not the raw code, and enforce failed-attempt limits. Password hashing belongs outside the actor so a slow verification cannot stall alarm events ([OWASP password storage](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html)).

```mermaid
sequenceDiagram
    participant HA as HA sensor/device API
    participant A as Alarm actor in this service
    participant T as Local timer wheel
    participant UI as This service's disarm UX
    participant AUTH as Go backend code verification

    HA->>A: selected protected sensor event
    A->>A: enter EntryDelay; record incident and deadline
    A->>HA: start countdown buzzer
    A->>T: schedule deadline
    A-->>UI: phase and server-owned deadline
    alt Valid disarm before deadline
        UI->>AUTH: submitted disarm code
        AUTH->>A: authorized disarm request
        A->>T: cancel countdown and invalidate old callbacks
        A->>HA: stop buzzer and any active siren
        A->>A: Disarmed; latch manual override
        A-->>UI: logical disarm result and output status
    else Deadline expires without valid disarm
        T-->>A: expiry callback
        A->>A: Triggered; retain incident
        A->>HA: stop countdown buzzer; start alarm outputs
        A-->>UI: triggered reason and action status
    end
```

The backend deadline is authoritative; the browser displays remaining time. Closing, refreshing or losing the browser cannot cancel the timer. The buzzer/siren commands remain asynchronous, with requested and confirmed status tracked separately. A qualified immediate intrusion bypasses this countdown path.

Keep this flow in the application code and expose configuration in its own UX. SQLite persistence and training are background workers within the same container; adding them does not introduce another deployed service.

## PIR, person and time-window handling

HA motion sensors use stored states `on`/`off`, with `unknown`/`unavailable` also possible; use those values rather than the UI's “motion detected” labels. A PIR reports motion, not a person's identity or an opened window ([HA binary sensors](https://www.home-assistant.io/integrations/binary_sensor/)).

Person states can be `home`, `not_home`, or a named zone such as work. Their source can also change according to tracker precedence. Normalize these to Home/Away/Unknown under a documented mapping; unknown is not evidence that the person left ([HA person integration](https://www.home-assistant.io/integrations/person/)).

Suggested initial policy, to be made configurable:

| Input condition | Proposed behavior |
|---|---|
| All selected persons reliably away for the configured qualification interval | Request Away mode if its time window permits it |
| Someone home during the night window | Request Home/Night mode with a restricted sensor set |
| Unknown person state | Block a new automatic Away arm; show the unresolved person |
| Required PIR unavailable or already active when arming | Show the condition and block automatic arming unless the user explicitly bypasses it |
| Person returns while Armed | Re-evaluate allowed mode/entry policy; presence alone must not clear a triggered incident |
| Schedule ends during EntryDelay or Triggered | Keep the incident; apply an explicit end-of-window policy rather than silently clearing it |
| Manual disarm override active | Remain disarmed until the user resumes Auto or explicitly arms |

Home/Night mode should exclude rooms where people are expected to move. If all ten indoor PIRs remain active while someone is home, normal activity will trigger the alarm. Optional corroboration by two distinct sensors can be a configurable detection rule, but its effect on detection must be evaluated rather than assumed.

Subscribe to selected entities on the HA server, while retaining both motion and clear transitions and all relevant person transitions. Do not filter only `to: on` if local logic needs to cancel an arm qualification or maintain sensor availability. Preserve structured metadata beneath the convenient `on_event(id,new,old)` facade: entity ID, HA event time, receive time/order, connection generation and validity.

Time windows need timezone, weekday and midnight-crossing semantics. For example, Monday 23:00–Tuesday 06:00 belongs to the Monday window. Use half-open intervals and compute the desired policy from the current local time whenever a boundary fires, on startup, on configuration change and after clock/timezone changes. This recovers correctly if the process missed a boundary while down; simply toggling start/stop flags does not.

## SQLite configuration from the UX

SQLite is appropriate for this scale. Reuse the async-write boundary from `dns_monitor`, but control/configuration writes require a commit acknowledgement rather than the coalescing behavior used for reconstructable snapshots ([local SQL worker design]($HOME/scratch/dns_monitor/docs/async-sql-write-design.md)).

Keep the database on a persistent local Docker volume. One writer performs transactions; optional read connections serve history/training. WAL can allow readers and a writer to progress concurrently, but still has one writer at a time and requires suitable local file sharing ([SQLite WAL](https://sqlite.org/wal.html)).

Suggested logical records; this is not a migration/schema implementation:

| Record | Contents |
|---|---|
| Versioned alarm configuration | Sensor/room mapping, persons, mode sensor sets, time windows, delays, output actions and anomaly policy |
| Control state | Manual override, desired mode and minimal incident recovery state |
| Countdown recovery | Incident ID, alarm phase, absolute entry deadline, timer generation and desired buzzer/siren state |
| Audit events | Arm/disarm requests, phase changes, incidents, rule/model reason and service outcomes |
| Input history | Selected motion/person/contact transitions, timestamps, source, quality/gap markers and retention metadata |
| Model versions | Training interval, room/topology revision, feature settings, coverage, evaluation summary and activation status |

One versioned configuration document is enough initially; use separate indexed tables for history, audit and model records where querying matters. Do not save every repeated sensor attribute update. Record relevant transitions and bounded audit data with a retention policy.

```mermaid
sequenceDiagram
    participant UI as UX / HTTP handler
    participant A as Main actor
    participant DB as SQLite writer
    participant HA as HA subscription worker

    UI->>A: apiReqCh: save config with expected revision
    A->>A: validate; stage copied candidate
    A-->>UI: 202 Accepted + operation ID
    A->>DB: dbWriteCh: transactional save request
    Note over A: continues processing motion and control events
    DB-->>A: dbResultCh: committed revision or error
    alt Commit succeeds
        A->>HA: reconcile required subscriptions
        A-->>UI: status update: saved revision; applying or active
        HA-->>A: subscriptions ready for current session
        A->>A: activate revision and rebuild schedule timers
    else Commit fails
        A-->>UI: status update: save failed; previous config remains active
    end
```

Serialize configuration saves and check the expected revision to prevent two browser edits from overwriting each other. Show both saved and active revision; while HA is offline, saved configuration can be durable but not yet active. The actor must not synchronously wait for SQLite.

The HTTP acknowledgement means admitted, not saved. Configuration status updates reflect the transaction and later activation; they are separate from HTTP response completion. For disarm, show local phase/override, persistence status and siren-stop operation separately. A sent siren command cannot be cancelled by simply discarding its handle, and uncertain commands must not be blindly replayed after reconnect.

For v1, restrict changes to protected sensors, output actions or arming policy while the alarm is armed/triggered; allow drafts for later application. Manual disarm should execute promptly and persist its override asynchronously, with persistence errors visible. Authenticate alarm-control endpoints. Keep credentials and any disarm secret out of ordinary history/configuration exports.

## Historical path learning

Start with an interpretable model: a room topology plus counts/probabilities and timing distributions for recent motion transitions, conditioned on time and occupancy context. With ten sensors, a directed room-transition graph and a bounded recent sequence are sufficient for a first experiment. A large neural model is not required to evaluate the idea.

An observation vector can include recent activated rooms, time gaps, protected mode, home-person set, contact events and data-quality flags. It should not claim a named person's path unless reliable identity/location evidence is available. “One known resident home” improves context but does not rule out guests, pets or missed presence updates.

HA's history REST endpoint can supply retained entity state history. Check that the selected PIRs/persons were recorded; retention and recorder exclusions determine the training interval available. Use the API rather than depending on HA's internal database layout ([HA history API](https://developers.home-assistant.io/docs/api/rest/), [Recorder](https://www.home-assistant.io/integrations/recorder/)). Store new selected events locally so the training window can extend independently of HA's retention.

Training stages:

1. Map PIR coverage to rooms and define physical room/floor connections in the UX. Overlapping coverage is part of the model.
2. Normalize relevant transitions and separate live edges from initial snapshots; preserve unknown/unavailable periods and connection gaps.
3. Build short candidate sequences without bridging gaps. Multiple simultaneous occupants may produce overlapping sequences rather than one path.
4. Fit transition counts/timing/context statistics using normal, reviewed data. Do not automatically learn triggered incidents as normal behavior.
5. Evaluate on a later held-out interval; show alert counts, ambiguous cases and coverage. Without labeled incidents, do not claim an intrusion detection rate.
6. Publish a versioned immutable candidate through `modelResultCh`; activate only when it matches the current sensor/topology/configuration revision.

The online actor scores events using the active model; the training worker fits models and replays records without producing real HA actions. Heavy training cannot stall alarm handling. Keep the existing active model if a new training job fails or its result is stale.

## Immediate alarm for an unexpected second-floor entry

The desired rule makes sense when its evidence and operating mode are explicit. A second-floor window opening can be detected directly with a window contact sensor. PIR activity appearing upstairs without a stair/corridor observation is an unusual sequence; it does not prove that a window opened, because a PIR may miss an observation or another person may already be upstairs.

Example evidence-to-action policy:

| Observation | Interpretation | Proposed action |
|---|---|---|
| Protected second-floor window contact opens while the perimeter rule is enabled | Direct configured intrusion condition | Trigger immediately; skip normal entry delay |
| Healthy contacts/PIRs corroborate unauthorized exterior entry into a protected room | Qualified intrusion condition | Trigger immediately under the configured rule |
| Healthy PIR sequence exceeds a calibrated anomaly threshold, with ambiguity/occupancy gates satisfied | Learned suspicious movement | Immediate trigger can be an explicit enabled policy after replay/observation evaluation |
| New/rare PIR sequence with multiple occupants or missing reports | Insufficient evidence to claim an impossible path | Show/notify the anomaly; do not label it confirmed window entry |
| Sensor/HA outage | Missing observations | Mark Degraded; do not manufacture a path through the gap |

Server-side filters reduce event traffic. They do not solve identity attribution, missing reports or timestamp ordering. Use HA timestamps and a bounded lateness policy for path reconstruction. A direct contact rule can trigger as soon as its event arrives; reconstructing a PIR sequence may require a small settling interval and cannot promise zero-latency certainty.

The UX should explain an immediate trigger with the sensor sequence, event times, mode, rule, model version and confidence/quality context. Make the distinction between a deterministic perimeter rule and a learned anomaly visible. Provide an observation-only mode for commissioning learned rules, with the user's requested immediate escalation as a separately enabled policy.

## Recovery and actuator behavior

On startup, load durable configuration/control intent, establish subscriptions and reconcile a fresh selected-entity snapshot before enabling automatic arming. Do not replay historical motion as live alarm events. Persisted desired mode is not proof that HA inputs or the siren are currently valid.

Independent restart must not silently disarm the alarm or grant a fresh countdown. Persist the phase, incident and absolute countdown deadline through acknowledged control-state writes, and report persistence failure. On recovery, continue with the remaining time; if the deadline has passed, apply the defined expiry/reconciliation policy. Reconcile current desired buzzer/siren state rather than replaying every historical command. The UI distinguishes restored logical state from unconfirmed physical outputs. A crash before a pending write commits remains a recovery case to define explicitly.

On HA disconnect, retain the logical armed/incident state and report Degraded. This app cannot detect new motion through HA until connectivity returns. Reconnect resynchronizes inputs and desired outputs; do not blindly replay an old siren-start command. A disarm while disconnected can record stop intent, but the UX must show that physical siren stop is unconfirmed.

Use bounded siren duration at the device/HA integration when supported as well as the local wheel cutoff; the wheel alone cannot stop an actuator across an outage. Keep output-command acknowledgement separate from observed output state. Prioritize control handling and bound queues so motion storms, history writes and training jobs do not indefinitely delay disarm.

## Complexity and effort

Assumptions: the reusable runtime described in the main document is available; ten PIRs, selected person entities, fixed room topology, optional contact inputs, one alarm controller, a focused UX, basic local SQLite history/configuration and deterministic rules. Estimates are focused engineer-days for an experienced Go engineer, with normal integration verification included.

| Alarm work after the reusable core | Days |
|---|---:|
| State machine, modes, manual overrides and action policy | 3–5 |
| PIR/person input normalization and readiness | 2–3 |
| Time windows and domain timer/reconciliation behavior | 1–2 |
| SQLite persistence, acknowledged saves and audit | 2–3 |
| Alarm UX: configuration, control, explanation and status | 4–6 |
| HA actuator results, outage/restart recovery | 2–4 |
| Scenario/replay verification | 2–3 |
| Application image and deployment documentation | 1 |
| **Alarm app subtotal** | **17–27** |

| Additional path-learning scope | Days |
|---|---:|
| Retained history import and quality normalization | 2–4 |
| Room mapping, transition features and topology | 2–4 |
| Training worker and bounded online scoring | 2–3 |
| Path/anomaly explanation and model controls in UX | 2–3 |
| Held-out replay and ambiguity/false-alarm evaluation | 2–4 |
| **Exploratory learning subtotal** | **10–18** |
| Commission immediate learned-anomaly policy and regression scenarios | **2–4** |

Reusable core: **14–23 days**. Core plus alarm, SQLite and UX: **31–50 days**. Including the scoped path learner and commissioning immediate anomaly rules: **43–72 days**. These replace the small sensor/light app within the earlier estimate; do not add the earlier full sample-app total again.

The learning estimate covers an interpretable sequence scorer with measured limitations. Reliable named-person indoor tracking, added sensor hardware, a guaranteed detection/false-alarm target, or learned behavior robust to arbitrary visitors is separate work and cannot be promised from home/away plus PIR history alone.

## Delivery recommendation

Deliver deterministic alarm control and SQLite UX first. Record selected events from day one. Add an offline path learner and explanatory observation mode, evaluate it against later data, then enable immediate escalation for qualified rules. Keep direct perimeter rules available from the start when contact sensors are present. This gives useful alarm behavior before the training data and model are mature, while preserving the independent Docker image/library architecture.
