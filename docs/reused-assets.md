# Reused source files

Copied from the user-owned local `dns_monitor` project on 2026-11-03. The source project is unchanged. Preserve any applicable original licensing when distributing these files.

| Source | Destination | Source SHA-256 |
|---|---|---|
| `internal/timerwheel/timerwheel.go` | `internal/timerwheel/timerwheel.go` | `bb6c5fd240a1d92b2f5ce1bb17d22185fe4bd62b5bbb58e3ea83c2e89a8064f4` |
| `internal/timerwheel/timerwheel_test.go` | `internal/timerwheel/timerwheel_test.go` | `fe1f8f81236e10e6d5423961f8187fb199d4ceb767747633ad611e44fd783ba1` |
| `internal/timerwheel/trex_timerw_test.go` | `internal/timerwheel/trex_timerw_test.go` | `50fd44053305c5d18bb672539a9a3f13479417e2cdd29f48ea659fed284de543` |
| `internal/api/static/styles.css` | `internal/web/static/styles.css` | `74841b7d775bf526a6b5aeac87eabe1b402ad1391a185d6f28f4ed7930eba7f8` |
| `internal/api/static/index.html` | `internal/web/static/index.html` | `200f78e2084f5115b96ca90d9e050d52111bb46767326fef777a3dc1484ffd68` |

The timer wheel and its existing tests and the shared CSS are copied verbatim. The HTML shell is adapted for AppDGo assets and content. No DNS/inventory runtime dependencies are copied.

The copied `trex_timerw_test.go` retains its Cisco copyright and Apache-2.0 header. The referenced upstream [TRex license](https://github.com/cisco-system-traffic-generator/trex-emu/blob/master/LICENSE) is retained as `internal/timerwheel/LICENSE`.

## CDB/CDBV counters — 2026-11-05

- Source: `$HOME/scratch/dns_monitor/internal/counters/counters.go`, SHA-256 `f709a6dbe03c6aff8bc61e4cee6b12320a2c294cf8028aae76e28049ca47c661`.
- Copied into public `counters/` with original Cisco/TRex Apache-2.0 attribution and tests; full Apache license is included from the existing TRex timer-wheel copy. Docker includes both licenses.
- Adaptation adds stable escaped Prometheus labels. G1 serializes metrics/counter snapshots; mutable counter pointers stay app-owned. The runtime de-duplicates HELP/TYPE headers across instance label sets.
