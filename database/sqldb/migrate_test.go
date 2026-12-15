package sqldb

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"
)

func TestReadMigrationsSortsByVersion(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"migrations/0002_add_status.up.sql":    {Data: []byte("ALTER TABLE orders ADD status TEXT")},
		"migrations/0001_create_orders.up.sql": {Data: []byte("CREATE TABLE orders (id INT)")},
		"migrations/10_index.up.sql":           {Data: []byte("CREATE INDEX i ON orders (id)")},
		"migrations/README.md":                 {Data: []byte("not a migration")},
	}
	got, err := readMigrations(fsys)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range got {
		names = append(names, m.Name)
	}
	if want := "create_orders,add_status,index"; strings.Join(names, ",") != want {
		t.Fatalf("migrations = %v, want %s", names, want)
	}
	if got[0].Version != 1 || got[2].Version != 10 || got[0].SQL != "CREATE TABLE orders (id INT)" {
		t.Errorf("migrations = %+v", got)
	}
}

func TestReadMigrationsRejectsInvalidFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"no up suffix", map[string]string{"0001_create.sql": "x"}, "0001_create.sql"},
		{"no version", map[string]string{"create.up.sql": "x"}, "create.up.sql"},
		{"version zero", map[string]string{"0_create.up.sql": "x"}, "positive integer"},
		{"empty", map[string]string{"0001_create.up.sql": ""}, "empty"},
		{"duplicate version", map[string]string{"1_a.up.sql": "x", "0001_b.up.sql": "y"}, "version 1 is used twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fsys := fstest.MapFS{}
			for name, body := range tt.files {
				fsys[name] = &fstest.MapFile{Data: []byte(body)}
			}
			_, err := readMigrations(fsys)
			if !errors.Is(err, ErrInvalidMigration) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want ErrInvalidMigration mentioning %q", err, tt.want)
			}
		})
	}
}

func TestMigratorNeedsInitializedManager(t *testing.T) {
	t.Parallel()
	m, _ := newTestManager(t, WithConfig(clients("master")))
	if _, err := m.Migrator("master", fstest.MapFS{}); !errors.Is(err, ErrClientNotReady) {
		t.Fatalf("Migrator before Init = %v, want ErrClientNotReady", err)
	}
}

func TestMinSchemaVersionOfUnknownClientFailsInit(t *testing.T) {
	t.Parallel()
	m, d := newTestManager(t, WithConfig(clients("master")), WithMinSchemaVersion("replica", 1))
	err := m.Init(context.Background())
	if !errors.Is(err, ErrClientNotFound) {
		t.Fatalf("Init = %v, want ErrClientNotFound", err)
	}
	if d.closed.Load() == 0 {
		t.Error("client master was not closed")
	}
}
