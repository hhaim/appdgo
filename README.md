# AppDGo

AppDGo is a Go automation runtime and web UI for Home Assistant.

## Why rewrite AppDaemon?

With AI helping write the code, I can spend more time describing what I want an automation to do. The hard part is making sure it behaves as intended before it controls my home.

That’s the workflow I missed when I used AppDaemon. I used to write automations by hand and try them out on my live Home Assistant setup. That worked for simple automations, but it made more complex scenarios impractical to test.

The goal of AppDGo is to **simulate home automation scenarios and verify their behavior before deploying them**. I started by porting simple AppDaemon automations to see whether the workflow held up. From there, I could tackle more complex scenarios by describing the intended behavior, having AI help implement it, and testing what the automation does under simulated conditions. AppDGo runs the automation logic separately, so I can deploy changes without restarting Home Assistant.

### Additional benefits

- Lower runtime overhead with Go, with potential energy savings.
- Adjustable settings in the UI through controls like sliders and dropdowns.
- Database-backed configuration.
- Notifications sent directly from automations.
- Per-automation metrics for Grafana dashboards.
- A UI for adding new automation instances.
- Future integrations include an MCP interface for AI tools to update automations and MQTT support for devices and services.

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

## Run

With Docker and Docker Compose, start the simulated home with `./b run_sim`. Open [AppDGo](http://127.0.0.1:8081) and the [simulated home controls](http://127.0.0.1:8124).

To connect to your own Home Assistant, run `./b run`, open [AppDGo](http://127.0.0.1:8080), and enter your server URL, access token, and timezone under **Settings**.

## Documentation

- [Running AppDGo](docs/running-appdgo.md) covers Docker, native Go, and SQLite backups.
- [Simulator guide](docs/simulator.md) shows how to change entity states and fire events.
- [Go SDK reference](docs/sdk-api-reference.md) covers callbacks, timers, and services.
- [Runtime reference](docs/runtime-reference.md) covers multi-app hosting, the HTTP API, recovery, and test commands.

## Codex skills

- [$appdaemon-to-appdgo](.agents/skills/appdaemon-to-appdgo/SKILL.md) ports AppDaemon Python automations and `apps.yaml` configuration, with guidance on tunables, counters, and startup recovery.
- [$app-instance-automation](.agents/skills/app-instance-automation/SKILL.md) builds, simplifies, or reviews a single AppDGo automation using the existing SDK.
- [$appdaemon-go-design](.agents/skills/appdaemon-go-design/SKILL.md) covers automation design and runtime architecture.
