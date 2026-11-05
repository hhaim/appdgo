# App backend, HTTP API and UX

Each app is an imported Go package in `apps/<name>/`. A `main.go` filename is the app's entry source, while the package name remains the app's name. The executable host is a separate `package main` that creates one `appdgo.Runtime` and registers constructors from the app packages.

```text
apps/simpletimeroff/
  main.go        private app struct, typed config, New, callbacks and behavior
  api.go         status/start/cancel HTTP API, executed in G1
  ux/
    index.html   app screen
    app.js       calls only its instance's API and shared runtime status
    app.css      app screen styles
```

`New(id, config)` creates a new private app object and returns `AppSpec{ID, Title, ReadDependencies, Initialize, HTTP, UX}`. The embedded UX filesystem is immutable and safe to read concurrently. Registering the same package under several instance IDs creates separate fields, handles, APIs and screens. `examples/multiapp/main.go` hosts SimpleTimerOff and EventService together with the existing settings/entity UI.

```text
Browser /api/apps/{id}/status or /start
    -> HTTP authentication, same-origin guard, body limit
    -> Runtime.RequestApp: copied method/path/JSON through the owner channel
    -> G1: app.api.go handler with active AppContext
    -> private app fields, cached GetState, timers, listeners, CallService
    -> JSONResponse: copied JSON back to the HTTP goroutine

Browser /apps/{id}/
    -> authentication
    -> resolve this registered app's immutable embedded UX filesystem
    -> serve ux/index.html, app.js and app.css
```

The HTTP handler never receives `http.ResponseWriter` or a mutable app object. It follows the same ownership and responsiveness rules as event and timer callbacks. Service calls return operation handles immediately; completion callbacks update the app's fields in G1. Polling status reads the updated fields in G1. Only registered initialized apps can receive app JSON callbacks. The shared app list and embedded UX remain available during initial HA setup.

SimpleTimerOff `POST start` requests the configured input on and waits for its observed state callback to install the timer; if the input is already on, it installs the timer directly. `POST cancel` clears only its owned timer and leaves the entities unchanged. A later observed on transition can start a new timer. An expired timer retains the original automation behavior: request input off, then request off for each usable on switch. The other app's private counter and command status are unaffected.

The generic app catalogue/editor now saves typed JSON configurations and instance identity in SQLite; see [app-platform.md](app-platform.md). Compiled constructors remain supported for programmatic instances. Private Go fields last for the process lifetime. Adding/removing dependencies updates the shared HA filter dynamically; unchanged unions keep the session, while changed entity filters currently reconnect and hydrate. HA event-type subscriptions are updated incrementally and shared across apps.

All app callbacks and app API handlers can also use the shared [schedule/HA SDK](schedule-sdk.md): weekly/Hebcal controllers, weekday/absolute timers, cached sun queries/offset timers, event publication and asynchronous representation-state writes. These capabilities use the same owner and lifecycle rules; they do not require an app-specific runtime or goroutines around SDK calls.
