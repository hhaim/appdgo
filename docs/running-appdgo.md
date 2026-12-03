# Running AppDGo

## Run

For the local Docker workflow, matching the dns_monitor wrapper style:

```sh
./b build
./b run
```

`./b run` also builds the current source, starts Docker Compose in the background and waits for the HTTP liveness check. Open [http://127.0.0.1:8080](http://127.0.0.1:8080), then configure HA URL/token/timezone in Settings. Docker and Docker Compose are required; Go is built inside the image, so the host's older Go installation does not matter.

```sh
./b status
./b logs
./b stop
./b kill
```

`./b kill` is an alias for stopping the local Compose service and preserves the SQLite volume.

The port is published only on `127.0.0.1`. Set `APPDGO_PORT=8081 ./b run` to use another local port. The container runs as an unprivileged user and persists SQLite in the Compose named volume `appdgo_appdgo-data`; `./b stop` preserves that volume. This Docker database is separate from the native `./data` directory. Build context excludes databases, `.env` files and other local state. The local Compose file opts into `-local-container` for its localhost-only published listener. Setting `APPDGO_ADMIN_PASSWORD` still enables Basic authentication. `/healthz` is public process liveness; live HA readiness remains in the UI/status API.

The configured HA URL must be reachable from inside Docker. On Docker Desktop, use `host.docker.internal` if HA runs directly on the host computer.

### Deploy from the registry

Run `./b push v1.0` from the checkout to build and publish `frigate:5001/appdgo/appdgo:v1.0` for `linux/amd64`. The command reads `DOCKER_REGISTRY`, `DOCKER_REGISTRY_INSECURE`, and `APPDGO_TAG` from the checkout's `.env`. The tag argument takes precedence over `APPDGO_TAG`.

Copy `compose.deploy.yml` to the Docker host and add these lines to the `.env` beside it. Set a password for the `admin` login.

```dotenv
DOCKER_REGISTRY=frigate:5001
APPDGO_TAG=v1.0
APPDGO_BIND_IP=127.0.0.1
APPDGO_PORT=8080
APPDGO_ADMIN_PASSWORD=
```

The deployment host must resolve `frigate`. For HTTP pulls, add `frigate:5001` to the Docker daemon's `insecure-registries` list if needed. On Linux, merge this setting into `/etc/docker/daemon.json` and restart Docker after changing it.

```json
{"insecure-registries": ["frigate:5001"]}
```

Start AppDGo from the directory containing the deployment files.

```sh
docker compose -p appdgo -f compose.deploy.yml up -d --pull always --wait
```

Open `http://127.0.0.1:8080` on the Docker host. For remote access, use a TLS reverse proxy. In **Settings**, save the Home Assistant URL and token. In **App instances**, create and enable the one automation you want to run. A fresh SQLite volume starts with zero app instances. Use a separate Compose project name if this host already runs another AppDGo stack.

### Simulated home

```sh
./b run_sim
./b kill_sim
```

`run_sim` builds a separate HASS simulator image and runs AppDGo with `-profile sim`. Open [AppDGo simulation](http://127.0.0.1:8081) and the [simulated home UI](http://127.0.0.1:8124). A fresh simulation seeds demo entities and the app UX instances from [the simulator manifest](../internal/simprofile/instances.yaml). Use the **Boiler** tab with a separately configured [Boiler automation instance](boiler-automation.md). Change entity states/attributes, control lights and switches, fire JSON events, and inspect a filtered live event log. Sending `appdgo_activate` turns on the kitchen light through the normal AppDGo event/service flow.

Real (`./b run`, `-profile real`) and sim use separate Compose projects, ports, and persistent data. `kill_sim` stops only the simulation and keeps its saved home/settings. Notifications use the existing PageFire implementation; no fake PageFire is included. See [simulator commands, profiles and examples](simulator.md).

### Native Go run

Requires Go 1.25 or newer. Run from the repository root.

```sh
go run ./cmd/appdgo -listen 127.0.0.1:8080 -db data/appdgo.sqlite
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080). In **Settings**, enter the Home Assistant base URL, a long-lived access token, and an IANA timezone such as `Asia/Jerusalem`. **Test connection** tests the unsaved draft. **Save and connect** persists it and starts the live connection. The header distinguishes connecting, authenticating, synchronizing and ready.

In **Entities**, add an existing HA entity ID such as `light.desk` and an optional display name. This adds it to this service's watch list; it does not create a device in HA. G1 keeps one deduplicated set of watched entities and registered app read dependencies. Only those entities are subscribed to and cached; unrelated updates are discarded before their states are decoded. Removing a watch or stopping an app prunes unused cached states and refreshes the subscription. No entity subscription is sent when the set is empty. Its initial state and subsequent changes arrive over the selected-entity websocket subscription. Use **On**, **Off**, or **Schedule** with a relative delay in minutes. A scheduled off checks the usable cache at expiry: an on entity receives a turn-off command; an already-off entity is skipped; an unusable entity produces a failed timer operation. **Cancel** removes a pending timer.

The UI polls every two seconds. Commands return immediately with an operation ID; activity shows the later result. An HA acknowledgement is displayed separately from the observed entity state. Replacing the watch list currently resubscribes by reconnecting the HA session; all automation execution state is replaced, and stale/missing state is explicit during synchronization.

The URL/token/timezone and entity list survive process restarts in SQLite. The database is created with owner-only permissions and must be placed on a persistent writable volume. Token reads return only `token_configured`; the actual token is never returned to the browser. Timer handles, operation history and compiled app registrations are in memory.

The server binds to loopback by default. To bind on another interface, set `APPDGO_ADMIN_PASSWORD` and use HTTP Basic authentication with username `admin`. The service refuses non-loopback binding without that password. Use TLS termination for network access. Mutating API requests also require the `X-AppdGo: 1` header and reject cross-origin browser requests.

## SQLite disaster recovery

Open **Settings → Backup and restore** to download all committed SQLite state or upload a backup to create a recovery database. Set `APPDGO_BACKUP_DIR` for automatic backups. The files contain the saved HA token and PageFire key. See [the backup and recovery workflow](sqlite-disaster-recovery.md) for API, native, and Docker commands.
