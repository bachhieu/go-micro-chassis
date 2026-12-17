# Guide

| Page | Read it to |
| --- | --- |
| [Quick start](quick-start.md) | write and run a first service |
| [Concepts](concepts.md) | know what the app, modules and client managers do |
| [Local development](local-development.md) | run databases, reload on change, debug |
| [Recipes](recipes.md) | run background work, consume messages, log in users, answer retries once, send notifications, store files |
| [Testing](testing.md) | test a service or an adapter with `chassistest` |
| [Operations](operations.md) | deploy on Docker and Kubernetes |
| [Security](security.md) | see what is protected by default, and what is not |
| [Adoption](adoption.md) | move an existing service over, step by step |
| [Releasing](releasing.md) | version, check and release the modules |
| [Config reference](../reference/config.md) | look up a config key; `transport/fiber` takes the keys of `fiber.Config`, see `config.yaml` |
| [Metrics](../metrics.md) | name metrics and choose labels |
| [Logging](../logging.md) | choose a level and field names (in Vietnamese) |

The [root `config.yaml`](../../config.yaml) shows every key with its default.
The API of each package is in its doc comments (`go doc`).

Go programs in these pages are compiled by `go test ./docs`.
