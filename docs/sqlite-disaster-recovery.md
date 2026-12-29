# SQLite disaster recovery

AppDGo exports all committed SQLite state to one backup file. The file includes the Home Assistant URL, token and timezone, the watched entities, the MQTT broker credentials and publisher identity, the PageFire settings and key, the Frigate URL and Telegram photo credentials, all app-instance configuration, metadata and revisions, and the latest committed dashboard-history checkpoints. It also captures committed changes still in SQLite's write-ahead log. Running timers, cached HA entity states, in-memory counters and operation history are transient. Deployment settings such as `APPDGO_ADMIN_PASSWORD` and the simulator's separate home data are stored outside AppDGo's SQLite database.

The JSON file contains a format version, a `real` or `sim` profile, a SHA-256 checksum, and a base64-encoded SQLite snapshot. The credentials are recoverable from the file. Keep copies private and store at least one copy off the machine or volume being backed up. AppDGo creates backup and restored database files with owner-only permissions.

## Settings

Open **Settings → Backup and restore**. **Download backup** saves a JSON file for the current profile. Choose a file and select **Restore to new database** to validate the backup and create a separate SQLite database beside the live one. The page shows the server path of the new file. Stop AppDGo and start it with that path as `-db` when you are ready to switch over. For Docker, use that container path in the Compose service command.

## HTTP API

Both endpoints use the normal AppDGo authentication and require `X-AppdGo: 1`. Use the local listener or HTTPS when transferring a backup.

| Endpoint | Request and response |
| --- | --- |
| `POST /api/state/export` | No request body. Returns `200` with the JSON backup as an attachment and `Cache-Control: no-store`. |
| `POST /api/state/import` | Send the file as the raw request body with `Content-Type: application/json` or `application/octet-stream`. Returns `201` with `{"database_path":"..."}` for the new file. Invalid or wrong-profile files return `422`. Uploads over 32 MiB return `413`. |

```sh
(umask 077; set -C; curl --fail --user admin -H 'X-AppdGo: 1' \
  http://127.0.0.1:8080/api/state/export -X POST > appdgo-manual.backup.json)

curl --fail-with-body --user admin -H 'X-AppdGo: 1' -H 'Content-Type: application/json' \
  --data-binary @appdgo-manual.backup.json http://127.0.0.1:8080/api/state/import
```

The examples prompt for the configured administrator password. For a localhost deployment using AppDGo's local access mode, omit `--user admin`. Use the CLI for larger restores or when the service cannot start.

## CLI export and restore

Run these commands from the project root with the supported Go toolchain, or use the built `appdgo` binary with the same flags.

```sh
# The source database can be in use.
go run ./cmd/appdgo -profile real -db data/appdgo.sqlite \
  -export-state data/appdgo-manual.backup.json

# Restore to a fresh path.
go run ./cmd/appdgo -profile real -db data/appdgo-recovered.sqlite \
  -import-state data/appdgo-manual.backup.json
```

Export requires a new backup filename. Import checks the profile, checksum, supported SQLite schema version and SQLite integrity before publishing the restored database. It refuses existing database paths and paths with leftover SQLite journal or WAL files. Use `-profile sim` for simulation backups and restore them to a separate path. The profile in an export comes from the CLI flag, so use the profile that owns the source database.

When ready to switch over, stop the original AppDGo process and start AppDGo with the recovered path as `-db` and your usual deployment flags. Enabled apps resume through their normal startup behavior. Keep the original database available until you verify the recovered settings and instances.

## Automatic backups

Pass `-backup-dir /path/to/backups` or set `APPDGO_BACKUP_DIR` to enable automatic backups. After each successful SQLite write, including configuration deletions, AppDGo atomically updates `appdgo-real.backup.json` or `appdgo-sim.backup.json`. Use manual export for an immediate snapshot. Each profile keeps its latest automatic snapshot. A backup error is logged and the committed save still succeeds. Choose a directory writable by the service user.

If the database is missing or empty and a backup for its profile exists, startup stops before creating a fresh database that could replace that backup. Import the backup to a new path and start AppDGo with that path, or choose a different backup directory to start fresh.

For the Docker setups, set `APPDGO_BACKUP_DIR=/data/backups` in `.env` before starting AppDGo. This keeps the automatic backup on the named volume. Copy it off that volume for disaster recovery.

## Docker Compose recovery

To export from the running real profile, write a fresh backup in the volume and copy it to a private host file. Choose a new filename for each export.

```sh
live() { docker compose -p appdgo -f compose.yml --profile real "$@"; }

live exec -T appdgo /usr/local/bin/appdgo -profile real -db /data/appdgo.sqlite \
  -export-state /data/manual.backup.json &&
  (umask 077; set -C; live exec -T appdgo cat /data/manual.backup.json > appdgo-manual.backup.json)
```

If automatic backups are enabled, the same copy command can read `/data/backups/appdgo-real.backup.json`. For recovery, use a fresh Compose project name to create a separate named volume while retaining the original one. The image used for recovery must include these CLI flags.

```sh
recovered() { docker compose -p appdgo-recovered -f compose.yml --profile real "$@"; }

recovered run --rm --no-deps -T appdgo -profile real -db /data/appdgo.sqlite \
  -import-state /dev/stdin < appdgo-manual.backup.json
```

Once import succeeds, stop the original service with `live stop appdgo` if it is still running, then start the recovered service with `recovered up -d --wait appdgo`. Use the recovered Compose project for subsequent starts. For simulation, use `compose.sim.yml`, separate Compose project names, `--profile sim`, `-profile sim`, and `/data/appdgo-sim.sqlite`. Stop both original simulation services before starting the recovered project so the published ports are available.
