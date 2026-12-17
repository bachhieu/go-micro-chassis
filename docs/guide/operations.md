# Operations

[`examples/chassis-demo`](../../examples/chassis-demo) has a
[`Dockerfile`](../../examples/chassis-demo/Dockerfile) and
[`kubernetes.yaml`](../../examples/chassis-demo/kubernetes.yaml) to copy from.

## Image

Build a static binary (`CGO_ENABLED=0`) and copy it to a distroless image.
It runs as a user other than root, and needs no writable file system unless
`log.file` is enabled.

Run the binary as the entry point itself, not through a shell: a shell does
not forward SIGTERM.

## Probes

`httpserver.WithHealth(a)` serves them on the API server. The admin server
serves them too.

| Probe | Path | Fails when |
| --- | --- | --- |
| startup | `/startupz` | the app is still starting |
| readiness | `/readyz` | a required module is unhealthy, or the app is stopping |
| liveness | `/healthz` | the app has stopped or failed; never while it starts or stops |

An unhealthy database fails readiness, not liveness: restarting the pod does
not repair the database. The timeout of the readiness probe must be longer
than `app.lifecycle.health_timeout`.

On the admin server `/readyz` also lists the modules. The API server only
answers the status, since anyone can call it.

## Shutdown

On SIGTERM readiness fails at once, but the service still answers for
`app.lifecycle.drain_delay` (5s). Then the modules stop in reverse order. The
whole stop, the delay included, ends within `app.lifecycle.shutdown_timeout`
(25s). A second signal changes nothing: the timeout bounds the stop.

Kubernetes removes the pod from the Service at the same time as it sends
SIGTERM, so requests still arrive for a few seconds. The delay answers them; a
`preStop` sleep is not needed. See
[ADR 0012](../adr/0012-drain-delay.md). Keep:

```text
terminationGracePeriodSeconds > shutdown_timeout > drain_delay
```

Otherwise Kubernetes kills the pod before the modules have stopped.

The process must exit with 0 after a clean stop and with another code after a
failure: return the error of `Serve` from `main` as the examples do.

## CPU and memory

- `GOMAXPROCS`: Go reads the CPU limit of the container.
- `GOMEMLIMIT`: the app sets it to 80% of the memory limit, unless the
  environment variable is set. Write `450MiB`, not `450Mi`. `off` disables it.
- Set a memory limit. Without one there is no soft limit either.

The banner shows both values.

## Config and secrets

Mount the config file from a ConfigMap and the secrets from a Secret, as
files: `${file:/run/secrets/name}`. A changed secret is read at the next
start, so restart the deployment after a rotation.

`log.format` should be `json`.

## Database migrations

Run `migrate up` as a Job before the deployment. With
`sqldb.WithMinSchemaVersion` a pod with a schema that is too old stops at
startup, and the rollout stops with it.

During a rollout both versions of the service use the new schema. Add
columns first, remove them in a later release.

## Metrics, logs and traces

- Prometheus scrapes `/metrics` on the admin server. In a pod that server
  must listen on `:9090`, not on loopback. Do not add the port to the Service,
  and allow only Prometheus with a NetworkPolicy.
- Dashboards and alert rules are in
  [`observability/monitoring`](../../observability/monitoring).
- Traces, metrics and logs can go to a collector over OTLP. If the collector
  is down, the service keeps working. At shutdown the last flush waits for it
  at most 5 seconds, then the service logs "last telemetry not exported" and
  still exits with 0. Leave that time in `shutdown_timeout`.

## When something fails

| Symptom | Look at |
| --- | --- |
| Exits at startup | the last error log: it names the module and the phase |
| `ErrClientNotReady` | the registration order in `main` |
| Not ready | `/readyz` on the admin server, `chassis_module_up` |
| Degraded | an optional module failed; its log has the reason |
| "last telemetry not exported" at shutdown | the collector could not be reached, or did not answer in time |
| Killed at shutdown (exit code 137) | the rule above; `chassis_shutdown_duration` per module |
| Killed for memory | the memory limit, `go_memstats_heap_inuse_bytes` |
