#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT"

usage() {
  cat <<'EOF'
Usage: ./b build|run|stop|kill|logs|status|test_all|build_sim|run_sim|kill_sim|logs_sim|status_sim

  build    Build the local AppDGo Docker image.
  run      Build and run in Docker Compose; wait for the HTTP service.
  stop     Stop the local container; preserve its SQLite volume.
  kill     Alias for stop; shut down the running local service.
  logs     Follow the local service logs.
  status   Show the local service status.
  test_all Run all app test suites with verbose output.
  build_sim  Build AppDGo and the HASS simulator images.
  run_sim    Build/start the simulated home and AppDGo's sim profile.
  kill_sim   Stop only simulation containers; preserve both data volumes.
  logs_sim   Follow simulation logs.
  status_sim Show simulation container status.

UI: http://127.0.0.1:8080 (override APPDGO_PORT).
Home Assistant URL, token and timezone are configured in the UI.
Optional APPDGO_ADMIN_PASSWORD enables HTTP Basic login (username: admin).

Simulation: AppDGo http://127.0.0.1:8081 (APPDGO_SIM_PORT),
            HASS UI http://127.0.0.1:8124 (HASS_SIM_PORT).
Real and sim use separate Compose projects and persistent data.
EOF
}

case "${1:---help}" in
  --help|-h|help) usage; exit 0 ;;
  build|run|stop|kill|down|logs|status|test_all|build_sim|run_sim|kill_sim|logs_sim|status_sim) action="$1" ;;
  *) usage >&2; exit 2 ;;
esac
if (( $# != 1 )); then usage >&2; exit 2; fi
if [[ "$action" == test_all ]]; then
  exec go test -v ./apps/...
fi

if [[ -f "$ROOT/.env" ]]; then
  set -a
  source "$ROOT/.env"
  set +a
fi

command -v docker >/dev/null 2>&1 || { echo "Docker is required." >&2; exit 1; }
docker compose version >/dev/null
compose=(docker compose -p appdgo -f "$ROOT/compose.yml" --profile real)
if [[ "$action" == *_sim ]]; then
  compose=(docker compose -p appdgo-sim -f "$ROOT/compose.sim.yml" --profile sim)
fi
case "$action" in
  build) "${compose[@]}" build appdgo ;;
  run)
    "${compose[@]}" up --build --detach --wait appdgo
    address="$("${compose[@]}" port appdgo 8080)"
    printf 'AppDGo: http://%s\n' "$address"
    ;;
  stop|kill|down) "${compose[@]}" down ;;
  logs) "${compose[@]}" logs --follow --tail=100 appdgo ;;
  status) "${compose[@]}" ps appdgo ;;
  build_sim) "${compose[@]}" build ;;
  run_sim)
    "${compose[@]}" up --build --detach --wait
    app_address="$("${compose[@]}" port appdgo 8080)"
    sim_address="$("${compose[@]}" port hass-sim 8123)"
    printf 'AppDGo (sim): http://%s\nHASS simulator: http://%s\n' "$app_address" "$sim_address"
    ;;
  kill_sim) "${compose[@]}" down ;;
  logs_sim) "${compose[@]}" logs --follow --tail=100 ;;
  status_sim) "${compose[@]}" ps ;;
esac
