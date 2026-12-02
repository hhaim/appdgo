#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT"

usage() {
  cat <<'EOF'
Usage: ./b build|run|stop|kill|logs|status|test_all|build_sim|run_sim|kill_sim|logs_sim|status_sim
       ./b push [tag]

  build    Build the local AppDGo Docker image.
  push     Build for linux/amd64 and push to DOCKER_REGISTRY (default tag: APPDGO_TAG).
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
  push) action="$1"; if (( $# > 2 )); then usage >&2; exit 2; fi ;;
  build|run|stop|kill|down|logs|status|test_all|build_sim|run_sim|kill_sim|logs_sim|status_sim) action="$1" ;;
  *) usage >&2; exit 2 ;;
esac
if [[ "$action" != push ]] && (( $# != 1 )); then usage >&2; exit 2; fi
if [[ "$action" == test_all ]]; then
  exec go test -v ./apps/...
fi

if [[ -f "$ROOT/.env" ]]; then
  set -a
  source "$ROOT/.env"
  set +a
fi

command -v docker >/dev/null 2>&1 || { echo "Docker is required." >&2; exit 1; }
if [[ "$action" == push ]]; then
  registry="${DOCKER_REGISTRY:?Set DOCKER_REGISTRY in .env}"
  tag="${2:-${APPDGO_TAG:-v1.0}}"
  image="$registry/appdgo/appdgo:$tag"
  buildx=(docker buildx build)

  if [[ "${DOCKER_REGISTRY_INSECURE:-false}" == true ]]; then
    case "$registry" in
      *$'\n'*|*\"*|*\\*) echo "Invalid DOCKER_REGISTRY: $registry" >&2; exit 2 ;;
    esac
    builder="${BUILDX_BUILDER:-appdgo-${registry//[^A-Za-z0-9_.-]/-}}"
    if ! docker buildx inspect "$builder" >/dev/null 2>&1; then
      config="$(mktemp)"
      trap 'rm -f "$config"' EXIT
      cat >"$config" <<EOF
[registry."$registry"]
  http = true
  insecure = true
EOF
      docker buildx create --name "$builder" --driver docker-container --buildkitd-config "$config" >/dev/null
    fi
    buildx+=(--builder "$builder")
  fi

  printf 'Building and pushing %s for linux/amd64\n' "$image"
  "${buildx[@]}" --platform linux/amd64 --tag "$image" --push "$ROOT"
  exit
fi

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
