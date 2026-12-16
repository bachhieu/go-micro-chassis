package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCgroupMemoryLimit(t *testing.T) {
	t.Parallel()

	const v2, v1 = "memory.max", "memory/memory.limit_in_bytes"
	tests := map[string]struct {
		file, content string
		want          int64
	}{
		"v2":           {v2, "536870912\n", 512 << 20},
		"v2 unlimited": {v2, "max\n", 0},
		"v1":           {v1, "536870912\n", 512 << 20},
		"v1 unlimited": {v1, "9223372036854771712\n", 0},
		"no cgroup":    {"other", "1\n", 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			file := filepath.Join(root, tt.file)
			if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := cgroupMemoryLimit(root); got != tt.want {
				t.Errorf("limit = %d, want %d", got, tt.want)
			}
		})
	}
}
