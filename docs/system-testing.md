# Controlled-clock system tests

Run from the project directory:

```sh
go test -run '^TestSystem' -count=1 -v .
go test -v ./apps/pirtimeroff/tests
go test ./apps/...
go test -race ./...
go test -race -shuffle=on -run '^TestSystem' -count=20 .
```

The tests register small automation apps through `Runtime.RegisterApp`. Their
initializers and callbacks use public SDK methods (`RunIn`, `ResetTimer`,
`CancelTimer`, `RunDaily`, `RunAtTime`, `RegisterSchedule`, `TurnOn`, `TurnOff`,
`Now`). G1 runs normally with real SQLite workers and a local `httptest` HA
WebSocket peer. No credentials or connection to a real home are needed.

## Scenarios

| Test | Assertions |
| --- | --- |
| `TestSystemSimulatedWeekAndYear` | Three apps over 7, 365 and 366 civil days in Asia/Jerusalem; every local date, selected weekday, UTC offset and firing count; leap day, both DST transitions, year rollover, three surviving timers. |
| `TestSystemDSTGapAndFold` | Jerusalem and New York: nonexistent local times are skipped; ambiguous local times fire once at the first occurrence. Exact RFC3339 traces. |
| `TestSystemDelayAcrossDST` | A ten-minute elapsed delay crosses each Jerusalem DST transition without firing early, losing an hour, adding an hour, or repeating. |
| `TestSystemWeekWithDeviceCommands` | A Monday/Wednesday/Friday app turns a switch on and schedules an off command ten minutes later; six ordered WebSocket commands and acknowledged completions. |
| `TestSystemWeeklyWindow` | A Monday-night/Tuesday-morning window opens/closes correctly over two weeks. |
| `TestSystemDelayResetCancelAndStop` | Cancelled timers never run; reset replaces the old deadline; stopping an app removes its timers even after a further simulated year. |
| `TestSystemAbsoluteAndSimultaneousTimers` | A dated timer and 130 simultaneous delay timers cross New Year; bounded dispatch loses/duplicates no callbacks; one-shots are removed. |
| `TestSystemWebSocketCommandFailures` | Rejection, connection loss after receipt, missing acknowledgement, late acknowledgement; terminal result/completion exactly once and no automatic command replay. |
| `TestSystemWebSocketHeartbeatTimeout` | A dropped pong causes timeout and reconnect; the app's daily timer survives once. |
| `TestSystemWebSocketInvalidEntityStream` | A malformed entity delta clears readiness, reconnects, and rehydrates app dependencies without device commands. |

The full year asserts 730 exact callbacks; the leap year asserts 732. Ordinary
runs spend roughly 10 ms in the year advancement loop on the development host;
HA/database setup and race instrumentation add overhead. Timings are logged,
not asserted against a fragile machine-speed threshold.

## Time model and boundaries

App and system tests share the manual clock through `internal/testsupport`.
The clock constructor requires an in-repository `internal/simclock` option.
Normal runtime startup uses `time.Now` and its 100 ms ticker.

All engine timestamps and scheduling use the runtime's internal clock seam.
Clock changes and wheel advancement run in G1 through the normal request
channel. `Advance` visits intermediate timer deadlines, including timers
created by callbacks, instead of jumping directly to the final date. It also
drains bounded due/deferred queues on subsequent ticks. Elapsed time only moves
forward; civil time moves forward/backward naturally using real IANA zones.

The timer wheel's `Advance` skips empty buckets while retaining the existing
`OnTick` behavior. `TestAdvanceMatchesTicks` checks matching callback traces,
wheel positions and active counts against repeated `OnTick`, including multiple
levels, cancellation and callback rearming. A separate test skips an empty leap
year before starting another timer. Relative timers retain tick granularity;
tests assert no early firing and allow up to two ticks for dispatch.

Local socket I/O, socket deadlines and test watchdogs use real time. Most tests
settle pending protocol responses between simulated steps. Fault tests instead
advance without settling when deliberately withholding a response.

Long calendar simulations explicitly suspend **only** the periodic transport
keepalive after the initial HA handshake. They do not send a year's worth of
pings; command timeouts and real WebSocket command/result traffic remain active.
The heartbeat failure test leaves keepalives enabled. These calendar runs are
not year-long network or device endurance tests.

## Adding an automation scenario

Put the scenario in `apps/<app-name>/tests/` and import the app and
`appdgo/internal/testsupport`. Pass the app's `AppSpec` and initial entity
states to `testsupport.NewSystemHarness`. Record times with `c.Now()` inside app
callbacks. Inspect results after `Advance` or another runtime request has
synchronized G1.

```go
h := testsupport.NewSystemHarness(t, start, "Asia/Jerusalem", initialStates, spec)
h.SuspendKeepalive() // Long healthy-calendar scenario only.
h.SetObservedState(inputEntity, "on")
h.Advance(end.Sub(start), true)
```

Seed `inputEntity` in `initialStates`. `SetObservedState` sends the fake HA
update and waits for the runtime to observe the entity's new revision and
requested value. `Advance` then runs the scheduler through the simulated time.
Use `ReadAppStatus[T]` to decode an app's status response into its status type.
For tests that exercise the standalone simulator's HTTP API, use
`testsupport.NewSimulator(t)` and its `SetState` and `Post` methods.

Use `h.Advance(duration, false)` when intentionally withholding a response.
Wait for the fake peer to receive a command before advancing its timeout; real
socket delivery must not be inferred from virtual time. The fake HA's fault
switches are atomic so tests can change them while the connection is running.
See [the PIR timer scenarios](../apps/pirtimeroff/tests/scenario_test.go) for
auto-off, motion extension and a restart with Home Assistant still online.

Use `testsupport.RunHebcalScenarios` to run a configured app twice, with
retained Hebcal OFF and ON. Each subtest starts at noon UTC on a fixed Sunday.
It loads the app through the catalogue configuration path and waits for the
simulated HA state before running the scenario. For an example with a Shabbat
guard and a timed output, see the [humidity switch tests](../apps/humidityswitch/tests/scenario_test.go).

This first harness covers scripted examples. Random action-sequence generation,
record/replay, process-kill recovery, real-HA compatibility, and broad fault
matrices remain future work. Timers are still in memory across process restart.


## HA group recovery checks

`recovery_test.go` checks whole-execution replacement without stopping old wheel entries, service-timer survival, old callback/receipt suppression, count/byte admission limits, 600 queued writes, protocol reserve and the service restart counter/notification. A test-only weak reference and explicit GC verify that the old execution graph can become unreachable. Production recovery never forces GC.

`recovery_integration_test.go` uses real local WebSocket reconnection and a fake PageFire HTTP receiver to assert fresh private app state, one restart summary and a persistent service counter. `TestConfigCommitDuringRecoveryResolvesFreshInstance` blocks the storage worker using the test-only barrier and verifies that a later commit targets the reconstructed app while structural edits remain pending.

The existing browser smoke test also checks the persistent recovery banner and Prometheus counter after an explicit reconnect. All fixtures use synthetic credentials and local servers.
