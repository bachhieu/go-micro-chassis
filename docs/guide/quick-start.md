# Quick start

You need the Go version of [`go.mod`](../../go.mod) or newer.

> The modules are not tagged yet. Until the first release, work inside a
> checkout of this repository, or add
> `replace github.com/bachhieu/go-micro-chassis => ../go-micro-chassis`
> to the `go.mod` of the service.

## 1. Write the service

`main.go`:

```go
package main

import (
	"net/http"
	"os"

	chassis "github.com/bachhieu/go-micro-chassis"
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/transport"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
)

var errNoName = contract.InvalidArgument(400001, "name is required")

func main() {
	a := app.Instance() // reads config.yaml, sets the logger

	mux := http.NewServeMux()
	mux.Handle("GET /hello", httpserver.HandlerFunc(hello))
	api := httpserver.New(mux, httpserver.WithHealth(a))

	// Runs until SIGINT or SIGTERM. The error is already logged.
	if err := chassis.New(a, transport.New(api)).Serve(); err != nil {
		os.Exit(1)
	}
}

func hello(w http.ResponseWriter, r *http.Request) error {
	name := r.URL.Query().Get("name")
	if name == "" {
		return errNoName
	}
	return httpserver.OK(w, map[string]string{"greeting": "hello " + name})
}
```

`config.yaml`, next to it:

```yaml
app:
  name: hello
  environment: dev
  lifecycle:
    drain_delay: 0s # stop at once on Ctrl+C; leave it out in production
log:
  format: console
servers:
  http:
    addr: ":8080"
```

## 2. Run it

```sh
go run .
curl 'localhost:8080/hello?name=An'   # {"code":0,"message":"success","data":{"greeting":"hello An"}}
curl 'localhost:8080/hello'           # 400, code 400001
curl 'localhost:8080/readyz'          # ok
```

Press Ctrl+C: the server stops taking requests, finishes those in flight and
the process exits with 0.

## 3. Grow it

```sh
go install github.com/bachhieu/go-micro-chassis/cmd/chassis@latest  # after the first release
chassis doctor                         # checks Go, the module and config.yaml
chassis generate http-handler orders   # handler and test
chassis generate migration create-orders
chassis generate consumer order-created
chassis config docs --deps ./...       # every key the service reads
```

In a checkout, use `go run ./cmd/chassis` instead of `chassis`. The generated
files are yours: nothing depends on the tool afterwards.

Next: [concepts](concepts.md), then
[`examples/chassis-demo`](../../examples/chassis-demo/main.go) for a service
with a database, a cache, a worker pool and a scheduler.
