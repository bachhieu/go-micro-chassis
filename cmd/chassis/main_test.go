package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// runCLI runs the tool and returns its exit code and what it printed. go and
// docker are answered by programs, which is nil when the command needs none.
func runCLI(t *testing.T, programs func(name string, args []string) ([]byte, error), args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	c := &cli{out: &out, errOut: &errOut, run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		if programs == nil {
			t.Errorf("unexpected program: %s %v", name, args)
			return nil, errors.New("unexpected")
		}
		return programs(name, args)
	}}
	code = c.main(context.Background(), args)
	return code, out.String(), errOut.String()
}

func TestExitCodes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
		want int
	}{
		{"no command", nil, exitUsage},
		{"help", []string{"help"}, exitOK},
		{"flag help", []string{"generate", "migration", "-h"}, exitOK},
		{"generate help", []string{"generate", "-h"}, exitOK},
		{"version", []string{"version"}, exitOK},
		{"version help", []string{"version", "-h"}, exitOK},
		{"config help", []string{"config", "--help"}, exitOK},
		{"completion help", []string{"completion", "-h"}, exitOK},
		{"version with argument", []string{"version", "x"}, exitUsage},
		{"completion", []string{"completion", "bash"}, exitOK},
		{"completion of another shell", []string{"completion", "fish"}, exitUsage},
		{"unknown command", []string{"new"}, exitUsage},
		{"unknown flag", []string{"doctor", "--nope"}, exitUsage},
		{"config without docs", []string{"config"}, exitUsage},
		{"generate without kind", []string{"generate"}, exitUsage},
		{"generate unknown kind", []string{"generate", "model", "x"}, exitUsage},
		{"generate without name", []string{"generate", "consumer"}, exitUsage},
		{"generate bad name", []string{"generate", "consumer", "../x"}, exitUsage},
		{"migration has no package", []string{"generate", "migration", "x", "--package", "a"}, exitUsage},
		{"generate bad package", []string{"generate", "consumer", "x", "--package", "a-b"}, exitUsage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if code, _, stderr := runCLI(t, nil, tt.args...); code != tt.want {
				t.Errorf("exit code = %d, want %d (stderr %q)", code, tt.want, stderr)
			}
		})
	}
}

func TestGenerateMigrationNumbersFiles(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "migrations")
	for _, name := range []string{"create-orders", "add_status"} { // the first call creates dir
		if code, _, stderr := runCLI(t, nil, "generate", "migration", name, "--dir", dir); code != exitOK {
			t.Fatalf("exit code = %d: %s", code, stderr)
		}
	}
	for _, name := range []string{"0001_create_orders.up.sql", "0002_add_status.up.sql"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
}

func TestGenerateKeepsExistingFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	kept := filepath.Join(dir, "orders_handler_test.go") // the second file it would write
	if err := os.WriteFile(kept, []byte("package api\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runCLI(t, nil, "generate", "http-handler", "orders", "--dir", dir, "--package", "api")
	if code != exitFailed || !strings.Contains(stderr, "already exists") {
		t.Errorf("exit code = %d, stderr %q", code, stderr)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("files = %v, want only the existing one", entries)
	}
}

func TestGeneratePackageName(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "order-api")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if got, err := packageName(dir, ""); err != nil || got != "orderapi" {
		t.Errorf("empty directory: %q, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package api\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := packageName(dir, ""); err != nil || got != "api" {
		t.Errorf("directory with Go files: %q, %v", got, err)
	}
}

// TestGeneratedCodePasses runs the generated tests. An overlay makes the files
// part of this repository, so they build against this version of the chassis.
func TestGeneratedCodePasses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, args := range [][]string{{"http-handler", "order-items"}, {"consumer", "order-created"}} {
		args = append([]string{"generate"}, append(args, "--dir", dir, "--package", "generated")...)
		if code, _, stderr := runCLI(t, nil, args...); code != exitOK {
			t.Fatalf("%v: exit code = %d: %s", args, code, stderr)
		}
	}

	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) != 4 {
		t.Fatalf("files = %v, %v", files, err)
	}
	pkg, err := filepath.Abs("generated") // exists only in the overlay
	if err != nil {
		t.Fatal(err)
	}
	overlay := struct{ Replace map[string]string }{map[string]string{}}
	for _, f := range files {
		overlay.Replace[filepath.Join(pkg, filepath.Base(f))] = f
	}
	b, err := json.Marshal(overlay)
	if err != nil {
		t.Fatal(err)
	}
	overlayFile := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlayFile, b, 0o600); err != nil {
		t.Fatal(err)
	}
	// Build, then run: go test would run in the package directory, which does
	// not exist.
	bin := filepath.Join(dir, "generated.test.exe")
	for _, cmd := range []*exec.Cmd{
		exec.CommandContext(t.Context(), "go", "test", "-c", "-vet=off", "-overlay", overlayFile, "-o", bin, "./generated"),
		exec.CommandContext(t.Context(), bin),
	} {
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", cmd.Args, err, out)
		}
	}
}

func TestConfigDocs(t *testing.T) {
	t.Parallel()
	var list bytes.Buffer
	for _, name := range []string{"service", "limits"} {
		if err := json.NewEncoder(&list).Encode(map[string]any{
			"ImportPath": "example.com/" + name,
			"Dir":        filepath.Join("testdata", name),
			"GoFiles":    []string{name + ".go"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	code, got, stderr := runCLI(t, func(string, []string) ([]byte, error) { return list.Bytes(), nil }, "config", "docs")
	if code != exitOK {
		t.Fatalf("exit code = %d: %s", code, stderr)
	}

	golden := filepath.Join("testdata", "config.golden.md")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Errorf("output differs from %s (run with -update to accept):\n%s", golden, got)
	}
}

func TestDoctor(t *testing.T) {
	t.Parallel()
	const released = `{"Version":"v0.1.0"}`
	tests := []struct {
		name     string
		config   string // content of the file given with --config; "" means no flag, "-" a missing file
		module   string // answer of go list -m; "" means it fails
		noDocker bool
		wantCode int
		want     []string
	}{
		{name: "healthy", config: "app: {name: orders}", module: released, wantCode: exitOK,
			want: []string{"ok    go", "ok    module  chassis v0.1.0", "ok    config", "ok    docker"}},
		{name: "only warnings", module: `{"Version":"v0.0.0","Replace":{"Path":"../.."}}`, noDocker: true, wantCode: exitOK,
			want: []string{"warn  module", "warn  config", "warn  docker"}},
		{name: "module without the chassis", module: "", wantCode: exitFailed, want: []string{"fail  module"}},
		{name: "invalid section", config: "log: {level: loud}", module: released, wantCode: exitFailed,
			want: []string{"fail  config", "log.level"}},
		{name: "missing file", config: "-", module: released, wantCode: exitFailed, want: []string{"fail  config"}},
		{name: "unresolved secret", config: "a: ${env:CHASSIS_TEST_NOT_SET}", module: released, wantCode: exitFailed,
			want: []string{"fail  config", "CHASSIS_TEST_NOT_SET"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "config.yaml")
			args := []string{"doctor"}
			if tt.config != "" {
				args = append(args, "--config", file)
			}
			if tt.config != "" && tt.config != "-" {
				if err := os.WriteFile(file, []byte(tt.config), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			code, out, _ := runCLI(t, func(name string, args []string) ([]byte, error) {
				switch {
				case name == "docker" && tt.noDocker, args[0] == "list" && tt.module == "":
					return nil, errors.New("exit status 1")
				case args[0] == "list":
					return []byte(tt.module), nil
				}
				return []byte("1.0\n"), nil
			}, args...)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			for _, want := range tt.want {
				if !strings.Contains(out, want) {
					t.Errorf("output has no %q:\n%s", want, out)
				}
			}
		})
	}
}
