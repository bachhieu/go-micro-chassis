package clients

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

var errDown = errors.New("down")

// fakeOpener opens clients that are their own name. Those called bad fail.
type fakeOpener struct {
	down   bool // Check fails
	closed []string
}

func (*fakeOpener) Open(_ context.Context, name, section string) (string, error) {
	if name == "bad" {
		return "", errDown
	}
	return section, nil
}

func (o *fakeOpener) Check(context.Context, string) error {
	if o.down {
		return errDown
	}
	return nil
}

func (o *fakeOpener) Close(client string) { o.closed = append(o.closed, client) }

// setClients replaces the process config: its tests are not parallel.
func setClients(t *testing.T, names ...string) {
	t.Helper()
	section := map[string]any{}
	for _, name := range names {
		section[name] = map[string]any{"key": "value"}
	}
	c, err := config.New(config.WithOverrides(map[string]any{"things": section}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
}

func TestModuleContract(t *testing.T) {
	setClients(t, "a", "b")
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return New("things", "test", &fakeOpener{})
	})
}

func TestClientIsReadyBetweenInitAndStop(t *testing.T) {
	setClients(t, "a", "b")
	ctx := context.Background()
	opener := &fakeOpener{}
	m := New("things", "test", opener)
	if _, err := m.Client("a"); !errors.Is(err, ErrNotReady) {
		t.Errorf("before Init: %v, want ErrNotReady", err)
	}
	if err := m.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if c, err := m.Client("a"); err != nil || c != "things.a" {
		t.Errorf("Client = %q, %v", c, err)
	}
	if _, err := m.Client("c"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown name: %v, want ErrNotFound", err)
	}
	if err := m.Check(ctx); err != nil {
		t.Errorf("Check = %v", err)
	}
	opener.down = true
	if err := m.Check(ctx); !errors.Is(err, errDown) {
		t.Errorf("Check = %v, want the error of the client", err)
	}
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Client("a"); !errors.Is(err, ErrNotReady) {
		t.Errorf("after Stop: %v, want ErrNotReady", err)
	}
	if !slices.Equal(opener.closed, []string{"things.a", "things.b"}) {
		t.Errorf("closed = %v", opener.closed)
	}
}

func TestInitClosesOtherClientsWhenOneFails(t *testing.T) {
	setClients(t, "a", "bad", "c")
	opener := &fakeOpener{}
	if err := New("things", "test", opener).Init(context.Background()); !errors.Is(err, errDown) {
		t.Errorf("Init = %v, want the error of the client", err)
	}
	if !slices.Equal(opener.closed, []string{"things.a", "things.c"}) {
		t.Errorf("closed = %v", opener.closed)
	}
}

func TestInitNeedsAClient(t *testing.T) {
	setClients(t)
	if err := New("things", "test", &fakeOpener{}).Init(context.Background()); err == nil {
		t.Error("Init without clients did not fail")
	}
}
