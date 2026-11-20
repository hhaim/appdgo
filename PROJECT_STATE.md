# AppDGo project handoff

Updated 2026-11-20. The canonical checkout is `/Users/hhaim/scratch/appdgo`. Start new Codex tasks from the local project attached to that folder. Check `pwd` on the first task. The old Documents project contains task snapshots. The attempt to change its folder failed, so this handoff does not assume its desktop settings were saved.

## Where to start

| Work | Source of truth |
| --- | --- |
| App coding conventions | [AGENTS.md](AGENTS.md) and [$app-instance-automation](.agents/skills/app-instance-automation/SKILL.md) |
| Runtime and SDK conventions | [$appdaemon-go-design](.agents/skills/appdaemon-go-design/SKILL.md) and [SDK API reference](docs/sdk-api-reference.md) |
| Decisions and implementation history | [Notes](notes.md) and [implementation phases](docs/implementation-phases.md) |
| Legacy migration inventory | [Python app conversion review](docs/heat-app-conversion-review.md) |
| App configuration and simulation | [Boiler automation](docs/boiler-automation.md), [PIR timer off](docs/pir-timer-off.md), and [HASS simulator](docs/simulator.md) |

## PIR timer off

- The reference package is [apps/pirtimeroff](apps/pirtimeroff). It controls one light, switch, or climate output. On initialization, an already active output starts a fresh countdown. A usable OFF-to-active transition starts a countdown. An observed active-to-OFF transition cancels it. Recovery from an unusable state does not count as a transition.
- An individual PIR OFF-to-ON edge during an allowed weekly window sets an activity bit. The countdown keeps running. At expiry, accepted activity starts another full interval. The app uses one timer for both countdown and OFF verification, with a bounded retry budget of three retries.
- At expiry and on retries, `IsSaturday()` reads the SDK's cached Hebcal state. While Shabbat is active, the app skips OFF and stops the cycle. Earlier designs proposed forced OFF during Shabbat and automatic resumption at the end. The current PIR implementation supersedes those designs.
- The canonical checkout has the later PIR diagnostic logging changes. Logs include the app instance ID and distinguish PIR activity, actual timer restart, OFF request, observed OFF, and errors. The PIR app itself was not retrofitted with new counters. The new skill asks future app implementations to add a small set of meaningful per-instance counters.
- Earlier simulation work verified the PIR countdown, motion extension, observed OFF, and Hebcal ON/OFF behavior. Those checks predate the Boiler tab integration.

## Boiler automation

- The Go app lives under [apps/bolier](apps/bolier). The directory spelling is intentional. The Go package is `boilerautomation` and the app type is `boiler-automation`. The catalogue is [apps/register.go](apps/register.go).
- The Python reference is `CBoilerAutomation` in `heat_app.py`. Preserve the existing Home Assistant switch, temperature, automatic enable, minimum and maximum temperatures, solar power, and efficiency entity settings. The unused legacy solar-efficiency entity stays optional for import compatibility.
- Keep the existing hysteresis. Below the minimum temperature, the legacy comparator permits an ON request when the selected solar reading is below the threshold. Above the maximum, request OFF. Between the limits, hold. The `input_min` app slider defaults to 3000 W with a 1000–4000 W default range. HA remains the source of the two temperature thresholds.
- The confirmed boot/crash policy for the Boiler switch is to request OFF in `Initialize` every time. AppDGo first waits for the declared read dependencies to hydrate. A submitted OFF request is not an observed OFF.
- The app evaluates every minute. Overtemperature above 100°C and the 240-tick watchdog request OFF in the check that detects the condition. The watchdog enters its legacy cooldown. Auto enable gates normal heating, and Hebcal `pre`/`on` blocks normal heating and requests OFF. The SDK also supplies retained Shabbat state. Read [the behavior and instance configuration](docs/boiler-automation.md) before changing these decisions.

## Boiler simulation

- The Boiler tab and simulated entities from the old work snapshot are integrated in [internal/hasssim](internal/hasssim). The tab controls temperature, solar production, HA temperature limits, automatic enable, the simulated switch, and Hebcal. It displays the observed switch state and efficiency. Simulated notifications appear in the event feed.
- New homes seed the demo inputs. Older homes receive missing Boiler and Hebcal inputs without replacing saved entity values or attributes. The Home tab retains the PIR-compatible Hebcal controls and event behavior. The Boiler tab can send `pre` separately from changing retained Shabbat state.
- Start the local simulator with `./b run_sim` when ready. Create a **Boiler automation** instance in AppDGo's simulation profile using the [simulated entity IDs](docs/boiler-automation.md#existing-instance-values). The automatically seeded **Sim boiler timer** is a separate demo. Leave its start trigger off while exercising the Boiler app. Use the [simulation guide](docs/simulator.md#simulate-boiler-automation) for the input and expected output sequence.
- The merged Boiler flow has not been exercised end to end in a running simulator. Before enabling a real instance, verify startup OFF, threshold transitions, overtemperature, the watchdog, and Shabbat handling with simulated entities. Startup OFF also needs review when required inputs are unavailable, because runtime hydration can delay initialization.

## Guidance for future apps

- Create compiled app packages under `apps/<app-name>/` and register them in `apps/register.go`. Keep behavior in `main.go`, definition and validation in `type.go`, and form metadata in `config.meta.yaml`.
- Apply the [app-instance skill](.agents/skills/app-instance-automation/SKILL.md) for app work. Use a small state machine, keep logic at app scope, add logs that explain decisions and observed outcomes, and count events that help diagnose the behavior.
- If the spec leaves startup recovery open, ask for the behavior of each affected entity when it is already on, off, unknown, or unavailable. For Shabbat-aware apps, read the cached SDK state during initialization and again at later decisions that depend on it. Preserve each app's separately confirmed policy.

## Earlier open work

An earlier task drafted a local SQLite disaster recovery workflow. The design calls for a consistent SQLite snapshot in a versioned JSON envelope with profile and checksum, owner-only permissions, and atomic restore to a new database path. Manual export and restore, recovery from a populated copy including committed WAL changes, and automatic backup after committed configuration updates were still open. This is separate from the existing Home Assistant connection recovery described in [the HA recovery design](docs/ha-recovery-and-command-capacity-design.md).

## Build and verification

The AppDGo and HASS simulator command packages build with `/opt/homebrew/bin/go` (Go 1.26.2). The `go` first on PATH during the handoff was Go 1.18.3, which cannot read the project's Go 1.25 module declaration. The simulator JavaScript syntax and Git diff whitespace checks passed.
