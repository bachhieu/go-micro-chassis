package bootstrap

import (
	"math"
	"runtime/debug"
	"testing"
)

// The memory limit belongs to the process: these tests are not parallel.
func TestSetMemoryLimit(t *testing.T) {
	const none = math.MaxInt64
	tests := map[string]struct {
		env       string
		current   int64
		container int64
		want      int64
	}{
		"80% of the container":   {current: none, container: 1000 << 20, want: 800 << 20},
		"no container limit":     {current: none, container: 0, want: none},
		"GOMEMLIMIT wins":        {env: "450MiB", current: 450 << 20, container: 1000 << 20, want: 450 << 20},
		"GOMEMLIMIT=off wins":    {env: "off", current: none, container: 1000 << 20, want: none},
		"limit set by main wins": {current: 300 << 20, container: 1000 << 20, want: 300 << 20},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GOMEMLIMIT", tt.env)
			previous := debug.SetMemoryLimit(tt.current)
			defer debug.SetMemoryLimit(previous)

			setMemoryLimit(tt.container)
			if got := debug.SetMemoryLimit(-1); got != tt.want {
				t.Errorf("limit = %d, want %d", got, tt.want)
			}
		})
	}
}
