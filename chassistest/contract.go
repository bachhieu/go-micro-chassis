package chassistest

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
)

// contractTimeout bounds each step of RunModuleContract.
const contractTimeout = 10 * time.Second

// RunModuleContract checks that a module follows the contract of app.Module,
// in subtests. newModule returns a new module, ready for Init; it is called
// once per subtest.
//
//	func TestModuleContract(t *testing.T) {
//		chassistest.RunModuleContract(t, func(testing.TB) app.Module {
//			return worker.New("emails", worker.WithConfig(worker.DefaultConfig()))
//		})
//	}
//
// It checks that:
//
//   - the name and the category are set, and the name never changes;
//   - Stop releases a module that was initialized but never started;
//   - Start calls ready, or returns nil when there is no background work, and
//     a running module is healthy;
//   - Stop makes Start return nil;
//   - Stop can be called again. The app never does, but a test that stops a
//     module and also cleans it up does;
//   - Start returns when its context is cancelled.
//
// Use VerifyTestMain in the package to also find the goroutines a module
// leaves behind.
func RunModuleContract(t *testing.T, newModule func(t testing.TB) app.Module) {
	t.Helper()

	t.Run("identity", func(t *testing.T) {
		m := newModule(t)
		name := m.Name()
		if name == "" || strings.TrimSpace(name) != name {
			t.Errorf("Name = %q: empty or surrounded by spaces", name)
		}
		if m.Category() == "" {
			t.Error("Category is empty")
		}
		initModule(t, m)
		if got := m.Name(); got != name {
			t.Errorf("Name = %q after Init, %q before", got, name)
		}
		stopModule(t, m)
	})

	t.Run("stop without start", func(t *testing.T) {
		m := newModule(t)
		initModule(t, m)
		stopModule(t, m)
	})

	t.Run("start and stop", func(t *testing.T) {
		m := newModule(t)
		initModule(t, m)
		returned := startModule(t, context.Background(), m)
		if err := m.Check(contractContext(t)); err != nil {
			t.Errorf("Check of a running module: %v", err)
		}
		stopModule(t, m)
		if err := waitStart(t, returned); err != nil {
			t.Errorf("Start after Stop = %v, want nil", err)
		}
	})

	t.Run("stop again", func(t *testing.T) {
		m := newModule(t)
		initModule(t, m)
		returned := startModule(t, context.Background(), m)
		stopModule(t, m)
		stopModule(t, m)
		_ = waitStart(t, returned)
	})

	t.Run("cancelled start returns", func(t *testing.T) {
		m := newModule(t)
		initModule(t, m)
		ctx, cancel := context.WithCancel(context.Background())
		returned := startModule(t, ctx, m)
		cancel()
		_ = waitStart(t, returned) // any result: the app has given the module up
		_ = m.Stop(contractContext(t))
	})
}

func contractContext(t testing.TB) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), contractTimeout)
	t.Cleanup(cancel)
	return ctx
}

func initModule(t testing.TB, m app.Module) {
	t.Helper()
	if err := m.Validate(contractContext(t)); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := m.Init(contractContext(t)); err != nil {
		t.Fatalf("Init: %v", err)
	}
}

// startModule runs Start and waits until the module is ready. The channel
// gets the result of Start.
func startModule(t testing.TB, ctx context.Context, m app.Module) <-chan error { //nolint:revive // t first, as in every helper
	t.Helper()
	ready := make(chan struct{})
	returned := make(chan error, 1)
	var once sync.Once
	go func() { returned <- m.Start(ctx, func() { once.Do(func() { close(ready) }) }) }()
	select {
	case <-ready:
	case err := <-returned:
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		returned <- nil // no background work: ready
	case <-time.After(contractTimeout):
		t.Fatalf("Start did not call ready within %s", contractTimeout)
	}
	return returned
}

func waitStart(t testing.TB, returned <-chan error) error {
	t.Helper()
	select {
	case err := <-returned:
		return err
	case <-time.After(contractTimeout):
		t.Fatalf("Start did not return within %s", contractTimeout)
		return nil
	}
}

func stopModule(t testing.TB, m app.Module) {
	t.Helper()
	if err := m.Stop(contractContext(t)); err != nil {
		t.Errorf("Stop: %v", err)
	}
}
