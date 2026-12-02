# AppDGo

AppDGo is a Go automation runtime and web UI for Home Assistant.

## Why rewrite AppDaemon?

With AI helping write the code, I can spend more time describing what I want an automation to do. The hard part is making sure it behaves as intended before it controls my home.

That’s the workflow I missed when I used AppDaemon. I used to write automations by hand and try them out on my live Home Assistant setup. That worked for simple automations, but it made more complex scenarios impractical to test.

The goal of AppDGo is to **simulate home automation scenarios and verify their behavior before deploying them**. I started by porting simple AppDaemon automations to see whether the workflow held up. From there, I could tackle more complex scenarios by describing the intended behavior, having AI help implement it, and testing what the automation does under simulated conditions. AppDGo runs the automation logic separately, so I can deploy changes without restarting Home Assistant.

### What you can do

- **Try automations in a simulated home.** Change sensor values, fire Home Assistant events, and watch the resulting service calls and state changes. Speed up relative app timers to try longer countdowns. [Simulator guide](docs/simulator.md)
- **Test schedules and failures with a controlled clock.** Run scenarios covering weeks or years of automation, daylight saving transitions, and Home Assistant connection failures. [System tests](docs/system-testing.md)
- **Configure and tune individual apps.** Create instances in the UI and adjust settings with sliders or dropdowns. Supported changes apply live. Changes that need a restart are saved as pending so you can restart the affected app when ready. [Configuration lifecycle](docs/configuration-metadata.md#save-and-live-apply)
- **Tune apps through MCP.** Ask an AI tool to find an app and preview a change, such as setting the hallway lights’ turn-on threshold to 600 lux. The local MCP bridge can apply changes to explicitly allowed instances. [MCP setup](docs/app-platform.md#tuning-apps-through-mcp)
- **Stage a migration with YAML.** Export individual instances or preview a bulk import of converted AppDaemon configurations. Stage the imported instances disabled and enable them one at a time. [Conversion workflow](docs/heat-app-conversion-review.md#import-the-converted-instances)
- **Recover after a disconnect or restore from backup.** On reconnect, AppDGo resynchronizes with Home Assistant and starts fresh app instances using their startup policies. Back up and restore saved SQLite configuration from Settings or the CLI. [Runtime recovery](docs/runtime-reference.md#ha-recovery-and-command-admission) · [Backup and restore](docs/sqlite-disaster-recovery.md)
- **Monitor automations.** Send notifications and incident updates directly to PageFire. Inspect per-app counters in the UI or scrape them with Prometheus for Grafana dashboards. [Notifications](docs/app-platform.md#pagefire-delivery) · [Counters](docs/app-platform.md#dynamic-sdk-counters)

Lower runtime overhead and potential energy savings are goals for the Go implementation. MQTT integration is a future goal.

## UI snapshots

**App instances** shows each automation’s type, room, tags, and enabled state. Use **New instance** to add an automation or select an existing one to tune it. These screenshots use the simulated home and example configuration.

![AppDGo App instances showing three example automations with room and tag columns, restart buttons, and enabled switches](docs/screenshots/app-instances.png)

See the [app type catalogue, instance search, and tunable sliders](docs/configuration-metadata.md#app-type-inventory-and-instance-navigation) and the [Home Assistant and PageFire settings](docs/app-platform.md#settings-screens).

## PIR timer off in Go

Every time the hallway motion sensor goes from off to on, start a fresh five-minute timer. When the timer expires, ask Home Assistant to turn off the hallway light.

```go
package example

import (
	"appdgo"
	"time"
)

const (
	motionSensor = "binary_sensor.hallway_motion"
	hallwayLight = "light.hallway"
)

type pirTimerOff struct {
	timer appdgo.OneShotTimer
}

func (a *pirTimerOff) initialize(c *appdgo.AppContext) error {
	_, err := c.ListenState(appdgo.StateSpec{
		Entity: motionSensor, Old: "off", New: "on", UsableOnly: true,
	}, a.onMotion)
	return err
}

func (a *pirTimerOff) onMotion(c *appdgo.AppContext, _ appdgo.StateChange) {
	if err := a.timer.Start(c, 5*time.Minute, a.turnOff); err != nil {
		c.LogError("Start hallway off timer", err)
	}
}

func (a *pirTimerOff) turnOff(c *appdgo.AppContext) {
	if _, err := c.TurnOff(hallwayLight, nil); err != nil {
		c.LogError("Turn off "+hallwayLight, err)
	}
}

func newPIRTimerOff() (appdgo.AppSpec, error) {
	a := &pirTimerOff{}
	return appdgo.AppSpec{
		ID:               "hallway-pir-timer",
		ReadDependencies: []string{motionSensor, hallwayLight},
		Initialize:       a.initialize,
	}, nil
}
```

`ListenState` watches for motion, `OneShotTimer.Start` replaces the previous deadline, and `TurnOff` queues the Home Assistant command. Register the factory with `runtime.RegisterAppFactory(ctx, newPIRTimerOff)`. See the [full PIR timer off app](docs/pir-timer-off.md) for configurable intervals, schedules, and shutdown verification.

## Alarm in Go

The Alarm app shows how AppDGo handles a more complex automation. It uses household presence, motion zones, and a night schedule to arm and disarm. While armed, it follows different zone paths for Day and Night, handles manual masks, and can escalate from a bell to a siren and a PageFire incident. [Alarm policy and state machine](docs/alarm-policy-design.md)

Each dashboard-enabled app instance can expose its own JSON snapshot. The Alarm serves its mode, current policy step, alert level, deadline, trigger path, and recent zone activity at `/api/apps/{id}/dashboard-status`. AppDGo renders that state in its own dashboard. The example below uses a simulated snapshot and can be viewed without a Home Assistant connection. In live operation, Home Assistant supplies the sensor states and handles device commands. [Per-instance dashboards](docs/app-dashboards.md)

![Alarm dashboard showing armed Day mode, an L3 countdown, zone history, and the trigger path that caused the current alert](docs/screenshots/alarm-dashboard.png)

Each app instance also exposes its own debug counters. The Alarm counts arms, disarms, masks, escalations, output verification failures, and PageFire events and failures. Inspect them under **App instances** or scrape them through `/metrics` with Prometheus. [Per-app counters](docs/app-platform.md#dynamic-sdk-counters)

## Run

On a fresh checkout, copy `.env.example` to `.env` and set a local `HASS_SIM_TOKEN`. [Simulator setup](docs/simulator.md#profiles-and-persistence)

With Docker and Docker Compose, start the simulated home with `./b run_sim`. Open [AppDGo](http://127.0.0.1:8081) and the [simulated home controls](http://127.0.0.1:8124).

To connect to your own Home Assistant, run `./b run`, open [AppDGo](http://127.0.0.1:8080), and enter your server URL, access token, and timezone under **Settings**.

## Built-in apps

Choose a type under **App instances → New instance** to configure it for your home.

| App | What it does |
| --- | --- |
| [Alarm](docs/alarm-policy-design.md) | Applies Day and Night presence and zone policies, escalates alerts, and exposes an instance dashboard. |
| [Basement button](apps/basebuttonlistener) | Controls basement lights, an AC helper, and a TV from a button sensor or on/off helper. |
| [Boiler automation](docs/boiler-automation.md) | Controls a boiler using temperature thresholds, solar production, and a runtime watchdog. |
| [Event action](docs/event-action.md) | Runs an ordered list of Home Assistant service calls when an event or entity state matches. |
| [Event service](apps/eventservice) | Calls a Home Assistant service on an event and optionally at a daily time. |
| [HeatApp](docs/heat-app.md) | Controls an AC switch using indoor heat index and manual or scheduled profiles. |
| [Humidity switch](docs/humidity-switch.md) | Controls a switch based on humidity, with separate on and off thresholds, quiet hours, and Shabbat protection. |
| [Inverter AC](docs/inverter-ac-app.md) | Runs a climate entity in timed heating or cooling cycles based on indoor and outdoor heat indexes. |
| [Outdoor lamp with PIR](docs/outdoor-lamp-with-pir.md) | Controls an output on a schedule and lets motion override it after dark. |
| [PIR timer off](docs/pir-timer-off.md) | Turns off a light, switch, or climate entity after a countdown that motion can extend. |
| [Scheduled light control](docs/light-app.md) | Turns a light, switch, or group on or off based on measured illuminance during scheduled windows. |
| [Shabbat notices](apps/shabbatnotice) | Sends notifications when the retained Hebcal Shabbat or holiday state changes. |
| [Shutter auto off](apps/shutterautooff/docs/shutter-auto-off.md) | Opens a shutter group during scheduled windows and closes it if the app opened it. |
| [Simple timer off](apps/simpletimeroff) | Starts a countdown from a separate input, then turns off the selected switches. |
| [Simple timer off v2](docs/simple-timer-off-v2.md) | Turns off a switch after it has been on for a configured duration. |
| [Tunable playground](docs/configuration-metadata.md#inert-tunable-playground-app) | Demonstrates sliders, dropdowns, and other controls without operating devices. |
| [Water monitor](docs/water-monitor.md) | Measures water usage and reports high or sustained flow to PageFire. |
| [Weather-based irrigation](docs/cwb-irrigation.md) | Runs irrigation taps based on a weather-derived water deficit or a manual switch activation. |

## Documentation

- [Running AppDGo](docs/running-appdgo.md) covers Docker, native Go, and SQLite backups.
- [Simulator guide](docs/simulator.md) shows how to change entity states and fire events.
- [App dashboard design](docs/app-dashboards.md) explains per-instance state snapshots and dashboard layout.
- [Go SDK reference](docs/sdk-api-reference.md) covers callbacks, timers, and services.
- [Runtime reference](docs/runtime-reference.md) covers multi-app hosting, the HTTP API, recovery, and test commands.

## Codex skills

- [$appdaemon-to-appdgo](.agents/skills/appdaemon-to-appdgo/SKILL.md) ports AppDaemon Python automations and `apps.yaml` configuration, with guidance on tunables, counters, and startup recovery.
- [$app-instance-automation](.agents/skills/app-instance-automation/SKILL.md) builds, simplifies, or reviews a single AppDGo automation using the existing SDK.
- [$appdaemon-go-design](.agents/skills/appdaemon-go-design/SKILL.md) covers automation design and runtime architecture.
