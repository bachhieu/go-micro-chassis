package bootstrap

import (
	"os"
	"testing"
)

func TestConfigFileFallsBackToDefaults(t *testing.T) {
	t.Chdir(t.TempDir())

	if got := configFile(); got != "" {
		t.Fatalf("configFile() = %q without config.yaml, want defaults", got)
	}
	if err := os.WriteFile("config.yaml", []byte("app:\n  name: demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := configFile(); got != "config.yaml" {
		t.Fatalf("configFile() = %q with config.yaml, want it loaded", got)
	}
}
