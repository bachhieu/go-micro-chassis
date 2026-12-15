package chassis

import (
	"context"
	"fmt"
	"sync"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// Transport is a server that exposes the service, such as an HTTP API or a
// gRPC server.
//
//   - Serve binds and serves until Shutdown is called. It calls ready once
//     it accepts requests (port bound). It returns nil after Shutdown.
//   - Shutdown stops accepting new requests and drains in-flight ones
//     within the deadline of ctx.
//
// The ctx of Serve is cancelled only to abort the server hard (shutdown
// deadline passed); a normal stop goes through Shutdown. It carries the app
// config (app.ConfigFromContext).
type Transport interface {
	Name() string
	Serve(ctx context.Context, ready func()) error
	Shutdown(ctx context.Context) error
}

// MockTransport is a Transport that serves nothing: it becomes ready at once
// and waits for Shutdown. Use it until a real transport exists, and in tests
// and examples. The zero value is ready to use and named "mock".
type MockTransport struct {
	// Label is the transport name; empty means "mock".
	Label string
	// ServeErr, if set, is returned by Serve at once, before ready.
	ServeErr error

	mu       sync.Mutex
	stop     chan struct{}
	served   bool
	shutdown bool
}

// Name returns Label, or "mock".
func (m *MockTransport) Name() string {
	if m.Label == "" {
		return "mock"
	}
	return m.Label
}

// Serve logs, calls ready and blocks until Shutdown or until ctx is done.
func (m *MockTransport) Serve(ctx context.Context, ready func()) error {
	stop := m.stopCh()
	m.mu.Lock()
	m.served = true
	m.mu.Unlock()
	if m.ServeErr != nil {
		return m.ServeErr
	}
	logger.Default().Info(ctx, "mock transport serving", "transport", m.Name())
	ready()
	select {
	case <-stop:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("mock transport %s: %w", m.Name(), context.Cause(ctx))
	}
}

// Shutdown makes Serve return. It is safe to call more than once.
func (m *MockTransport) Shutdown(ctx context.Context) error {
	stop := m.stopCh()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.shutdown {
		m.shutdown = true
		close(stop)
		logger.Default().Info(ctx, "mock transport stopped", "transport", m.Name())
	}
	return nil
}

// Served reports whether Serve was called.
func (m *MockTransport) Served() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.served
}

// ShutDown reports whether Shutdown was called.
func (m *MockTransport) ShutDown() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.shutdown
}

func (m *MockTransport) stopCh() chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stop == nil {
		m.stop = make(chan struct{})
	}
	return m.stop
}
