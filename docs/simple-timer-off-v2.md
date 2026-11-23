# Simple timer off v2

Create one `simple-timer-off-v2` instance for each switch. The switch starts its own countdown when Home Assistant reports ON. The app reads the selected Home Assistant `input_number` once per countdown and uses the whole minutes, as in the Python automation. Change the helper in Home Assistant to tune the next countdown. Editing either entity binding requires restarting the instance.

| Legacy instance | Switch | Import manifest |
| --- | --- | --- |
| `bath_room1_parent_auto_off` | `switch.example_bathroom_one` | [Parents’ bathroom](examples/bath-room1-parent-auto-off-instance.json) |
| `bath_kids_switch_auto_off` | `switch.example_bathroom_two` | [Kids’ bathroom](examples/bath-kids-switch-auto-off-instance.json) |

Both manifests are disabled and use `input_number.heat_timer_time`, configured in Home Assistant for 5–20 minutes. Import each manifest in App instances and replace the sample switch and timer helper with your own entities. Disable the corresponding Python automation before enabling its Go instance so each switch has one countdown owner.

| State or event | Action |
| --- | --- |
| Startup or reconnect | Wait for both dependencies to hydrate. A usable ON starts a fresh full countdown. OFF stays idle. |
| ON with an unusable or invalid duration | Wait for a valid helper reading while the switch remains ON. |
| Observed OFF | Cancel the active timer and return to idle, even after a period of unavailability. |
| Countdown expiry | Re-read the switch and submit OFF only when its observed state is usable and ON. |
| Shutdown pending | Check the switch every five seconds. There are up to four request opportunities, including the initial check. An unusable reading consumes an opportunity and skips the request. |
| Final check still lacks observed OFF | Log and count the failure, then wait for a confirmed OFF before accepting another ON. Restarting the instance applies the startup policy. |

A helper update during a countdown preserves its deadline. The app owns one timer for countdown and verification and rejects callbacks carrying an obsolete handle. The logs distinguish submitted OFF requests from observed OFF, and instance counters track countdowns, cancellations, requests, confirmations and failures.
