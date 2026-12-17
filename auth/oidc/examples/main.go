// Command examples serves a route for logged-in users only, calls it without a
// token and with a bad one, then stops. Without a Keycloak on 127.0.0.1:8180, the
// app runs degraded and the second call gets a 503.
//
//	go run ./auth/oidc/examples
package main

import (
	"context"
	"flag"
	"io"
	"net/http"
	"time"

	chassis "github.com/bachhieu/go-micro-chassis"
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/auth"
	"github.com/bachhieu/go-micro-chassis/auth/oidc"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
)

func main() {
	_ = flag.Set("config", "auth/oidc/examples/config.yaml") // the default; --config wins
	a := app.Instance(app.WithName("orders"))
	verifier := oidc.New()
	_ = a.RegisterOptional(verifier) // so that the example runs alone; a service uses Register

	api := http.NewServeMux()
	api.Handle("GET /me", httpserver.Authenticate(httpserver.HandlerFunc(me), verifier))
	srv := httpserver.New(api, httpserver.WithAddr("127.0.0.1:0"))

	// Stand-in for real clients and Ctrl+C so the example ends by itself.
	go func() {
		<-a.Running()
		call("http://"+srv.Addr()+"/me", "")
		call("http://"+srv.Addr()+"/me", "Bearer not-a-token")
		_ = a.Shutdown(context.Background())
	}()
	logger.Info(context.Background(), "serve returned", "err", chassis.New(a, transport.New(srv)).Serve())
}

func me(w http.ResponseWriter, r *http.Request) error {
	user, _ := auth.UserFrom(r.Context())
	return httpserver.OK(w, user)
}

func call(url, authorization string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	req.Header.Set("Authorization", authorization)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		logger.Error(ctx, "call", "err", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	logger.Info(ctx, "call", "status", resp.StatusCode, "body", string(body))
}
