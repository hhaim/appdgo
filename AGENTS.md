# AppDGo project instructions

- Use this AppDGo checkout as the source of truth for code changes.
- Keep app-instance code under `apps/<app-name>/` and register app types in `apps/register.go`.
- Keep each app's unit and scenario tests in `apps/<app-name>/tests/`. Reuse the local fixtures in `internal/testsupport` for runtime and Home Assistant simulation.
- Keep changes app-scoped. Do not modify the runtime engine or SDK for an app request unless the user asks or a concrete missing SDK capability blocks the app.
- Read `PROJECT_STATE.md` when continuing the Boiler or PIR work from an earlier handoff.
