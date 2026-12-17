// Package test runs an app with an HTTP server under load. It has its own
// package because a process has one app.
package test

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
)

const (
	clients = 50
	// minRequests are answered before the shutdown starts.
	minRequests = 2000
)

func TestMain(m *testing.M) {
	logger.SetDefault(slog.New(slog.DiscardHandler))
	chassistest.VerifyTestMain(m)
}

// TestShutdownUnderLoad stops an app while clients keep calling it: every
// request that reached the handler is answered, and the database is still up
// meanwhile. CHASSIS_SOAK_DURATION (make soak) keeps the load on for longer.
func TestShutdownUnderLoad(t *testing.T) {
	var soak time.Duration
	if v := os.Getenv("CHASSIS_SOAK_DURATION"); v != "" {
		var err error
		if soak, err = time.ParseDuration(v); err != nil {
			t.Fatal(err)
		}
	}

	db := chassistest.NewFakeModule("db")
	var entered, answered, withoutDB atomic.Int64
	enough := make(chan struct{})
	srv := httpserver.New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if entered.Add(1) == minRequests {
			close(enough)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		if db.StopCalled() {
			withoutDB.Add(1)
		}
		_, _ = io.WriteString(w, "done")
	}), httpserver.WithConfig(httpserver.DefaultConfig()), httpserver.WithAddr("127.0.0.1:0"))

	a := app.Instance(app.WithShutdownTimeout(10*time.Second), app.WithDrainDelay(0))
	if err := a.Register(db, transport.New(srv)); err != nil {
		t.Fatal(err)
	}
	stop := chassistest.Start(t, a)

	url := "http://" + srv.Addr()
	tr := &http.Transport{MaxIdleConnsPerHost: clients}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr}
	var wg sync.WaitGroup
	for range clients {
		wg.Go(func() {
			for { // until the server refuses connections
				if err := call(t, client, url); err != nil {
					return
				}
				answered.Add(1)
			}
		})
	}

	<-enough
	if soak > 0 {
		<-time.After(soak)
	}
	if err := stop(); err != nil {
		t.Errorf("Run = %v", err)
	}
	wg.Wait()

	t.Logf("%d requests", entered.Load())
	if entered.Load() != answered.Load() {
		t.Errorf("%d requests reached the handler, %d were answered", entered.Load(), answered.Load())
	}
	if n := withoutDB.Load(); n > 0 {
		t.Errorf("%d requests ran after the database stopped", n)
	}
}

func call(t *testing.T, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("call: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != "done" {
		t.Errorf("answer = %d %q", resp.StatusCode, body)
	}
	return nil
}
