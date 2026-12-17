# Local development

Needs Go, `make`, a POSIX shell (Git Bash on Windows) and Docker.

```sh
make dev-up     # PostgreSQL, MySQL, Redis, Jaeger, EMQX and MinIO; waits until healthy
make dev-seed   # tables and sample orders of examples/chassis-demo
make dev        # runs examples/chassis-demo, restarts it when a file changes
make dev-logs   # logs of the containers
make dev-down   # removes the containers and their data
```

Ports and credentials are in [`compose.yaml`](../../compose.yaml). Traces are
at http://127.0.0.1:16686.

## Hot reload

`make dev` uses [air](https://github.com/air-verse/air) with
[`.air.toml`](../../.air.toml). For a service of your own, copy that file and
change the package and the arguments. On Windows air kills the process, so a
reload does not show the graceful shutdown: use Ctrl+C with `go run` for that.

## Secrets

Copy [`.env.example`](../../.env.example) to `.env`. Git ignores it and
`make dev` loads it. The config file refers to the values as `${env:NAME}`,
so it never holds them.

## Settings for development

| Key | Development | Production |
| --- | --- | --- |
| `log.format` | `console` | `json` |
| `log.level` | `debug` when needed | `info` |
| `servers.admin.pprof` | `true` | `false`; turn it on only to debug |
| `servers.grpc.reflection` | `true` | `false` |
| `app.lifecycle.drain_delay` | `0s`: Ctrl+C stops at once | `5s` |
| `app.lifecycle.startup_timeout` | longer when a debugger stops `Init` | `30s` |

## Debugging

VS Code: [`.vscode/launch.json`](../../.vscode/launch.json) starts the
examples and the tests of the open package. GoLand: create a Go Build
configuration for the package `examples/chassis-demo` with the repository root
as working directory.

## Tests

```sh
go test ./app -run TestX -count=1   # one test
make test-race                      # every module
make test-integration               # needs make dev-up
make check                          # everything, before a commit
```
