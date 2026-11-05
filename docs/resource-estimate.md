# One app, five entities: resource estimate

Date: 2026-11-05.

For a Docker container running one SimpleTimerOff app with five ordinary entities, plan approximately **20–40 MiB runtime memory** and **less than 1% of one modern CPU core under light activity**. A 64 MiB working budget, 128 MiB memory limit and 0.25 CPU limit give useful headroom. These are planning estimates, not measured Docker statistics.

Docker was stopped on the measurement host; the daemon socket was absent. No Docker image was built or started for this measurement. The equivalent native Go process was measured, and a stripped Linux ARM64 example-host executable was built to ground the image-size estimate. No real HA devices were used.

## Native measurements

Host: Apple M4 Pro, 12 logical CPUs, macOS ARM64, Go 1.26.2. CGO disabled, trimpath enabled, stripped release build. CPU is process CPU time divided by elapsed wall time; 100% means one full core. RSS is resident process memory, including shared pages; it is not a Linux cgroup working-set measurement.

Setup: one runtime, one SimpleTimerOff object, five HA entity subscriptions (two inputs and three switches), one active ten-minute timer, SQLite and the HTTP/UI server. Fake HA ran in a separate process and is excluded. Warm up ten seconds, then sample each scenario for approximately thirty seconds. UI polling issues app-status and runtime-status GETs every two seconds. Connection used localhost without TLS; reconnect/startup bursts were not sampled.

| Scenario | CPU, one-core basis | Mean RSS | Maximum sampled RSS |
|---|---:|---:|---:|
| Connected idle; UI closed | 0.15% | 16.0 MiB | 19.9 MiB |
| 1 state update/s + UI polling | 0.23% | 14.7 MiB | 15.0 MiB |
| 10 state updates/s + UI polling | 0.44% | 15.8 MiB | 16.5 MiB |

At the last sample, Go reported about 4.1 MiB allocated heap, 5.6 MiB heap in use, 17.7 MiB total Go system memory and 13 goroutines. Native RSS differences between samples can reflect garbage collection and OS memory accounting; this short sample is not a long-duration leak or production soak check.

## Docker planning numbers

| Item | Estimate or evidence |
|---|---|
| Normal runtime memory | 20–40 MiB estimated for Linux container accounting |
| Starting working budget | 64 MiB |
| Memory limit | 128 MiB suggested headroom |
| Light-load CPU | Approximately 0.1–1% of one comparable modern core; hardware and event rate matter |
| CPU limit | 0.25 CPU is a conservative cap for the sampled workload |
| Stripped Linux ARM64 example-host executable | 10,944,674 bytes / 10.4 MiB, measured |
| Final runtime image on disk | Approximately 20–30 MiB uncompressed, estimated from the executable plus the Alpine runtime/certificate layers |

The final-image estimate excludes the Go builder image and build cache. Runtime memory excludes Docker Desktop's shared Linux VM and the separate HA server. The production Dockerfile pins the Go 1.25 Alpine builder; the local cross-build used the installed Go 1.26.2, so an exact image size must be checked from a completed Docker build. None of these measurements establishes behavior under large attribute payloads, heavy history processing or many simultaneous service results.

Once Docker is available, check the deployed image/container directly with `docker image inspect appdgo:local --format '{{.Size}}'` and `docker stats --no-stream appdgo-appdgo-1`. Exact readings depend on the actual registered app and HA workload.
