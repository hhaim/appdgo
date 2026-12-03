# App dashboards

An app dashboard exposes the dynamic state that explains what an automation is doing. The alarm is the first example. Its current policy step, zone history, severity, and deadline are useful together, and their presentation belongs to the alarm app. Home Assistant entities still provide values for automations and native cards. App Instances handles configuration and tunables, and debug counters answer diagnostic questions about event and operation totals.

## App opt-in and layout

An app type opts in by providing immutable `AppType.Dashboard` assets rooted at `index.html`. Managed instances of that type appear in **Dashboards**, the first and default tab. Existing app types can opt in individually. Search matches the instance name, ID, type, room, and tags. Each visible dashboard occupies a panel in a responsive grid, ordered from left to right and top to bottom. Narrow screens use a single column.

**Edit layout** lets an administrator move panels by dragging or using the arrow buttons, and show or hide each instance. **Save layout** commits the order and visibility to SQLite in a single transaction. The layout is shared by administrators of the same AppDGo service. Concurrent edits against an older layout conflict. Removing an instance also removes its layout preference. Visibility controls presentation. An enabled instance's standalone dashboard URL is still available to AppDGo administrators when its panel is hidden.

The dashboard uses a same-origin frame on the protected AppDGo UI. Dashboard assets have a frame policy allowing that origin. External Home Assistant Webpage card sharing is a separate feature. It will require explicit per-instance opt-in, an allowed Home Assistant origin list, and a credential scoped to the read-only snapshot.

## Alarm preview and runtime state

The **Alarm (mock)** app has a sample snapshot with separate armed and day/night indicators, a named policy step, the current L0–L5 level, a deadline, and the current trigger path and decision. Each zone gets a full-width bar with 1h, 2h, 6h, and 24h views. The settings gear opens that instance's configuration editor. The preview sends no commands.

### From the page to app state

1. AppDGo serves the app's `index.html`, CSS, and JavaScript under `/dashboards/{id}/`. The JavaScript loads the JSON snapshot for that instance.
2. The app registers an `AppSpec.HTTP` handler and handles the relative endpoint name. For the alarm, `GET /api/apps/{id}/dashboard-status` routes to that handler through AppDGo's existing `/api/apps/{app}/{path...}` route. The runtime invokes the handler in G1, where the same app object handles events and timers. It returns a bounded JSON response to the browser.
3. The alarm handler returns the embedded sample snapshot for this phase. When the runtime reports `503` before Home Assistant is ready, the page uses that same bundled fixture and labels it **Offline sample**. The Simple Timer Off app already uses this bridge for live state. Its JavaScript fetches `/api/apps/{id}/status`, and its Go handler reads the active timer and cached entity states.

The live Alarm dashboard shows up to 24 hours of observed zone transitions. Its trigger path and decision come from the current alarm state.

## Dashboard history recovery

Alarm, Humidity Switch, Inverter AC, Weather-based Irrigation, and Water Monitor checkpoint their dashboard history hourly. AppDGo stores one versioned JSON row per opted-in instance in SQLite, capped at 256 KiB. Each batch replaces the previous snapshots in one transaction. Deleting an instance deletes its row.

After AppDGo restarts, the dashboard resumes from the latest compatible committed snapshot. A Home Assistant reconnect within the same process uses the newer history already in memory. Charts and observation totals account for the gap until fresh observations resume. Automation startup uses fresh Home Assistant state and each app's startup policy. A crash can lose up to an hour of history when checkpoints are succeeding.

## Verify the dashboard phase

1. In **App instances**, create two enabled **Alarm (mock)** instances. Give them different names, rooms or tags. Then open **Dashboards**. You can try this with a new database before connecting Home Assistant.
2. Search for one instance by its room or tag, then clear the search. Switch one panel from **Last 2 hours** to **Last 24 hours** and check the full-width zone histories and the hatched unobserved periods. Use the gear to open that instance's editor.
3. In **Edit layout**, move the second panel ahead of the first, turn off **Visible** for the first, and save. Reload AppDGo and confirm only the second is shown. Open **Edit layout** again to confirm the saved order and turn the first panel back on.
4. Restart AppDGo using the same SQLite file and confirm the saved layout still applies. The built-in apps without dashboard assets are absent from the tab.
