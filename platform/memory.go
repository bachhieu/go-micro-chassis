package platform

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// unlimited is the smallest value read as "no limit": cgroup v1 reports a
// number near the maximum int64, rounded down to the page size.
const unlimited = 1 << 60

// ContainerMemoryLimit returns the memory limit of the container in bytes, or
// 0 when there is none or the process does not run in a Linux container.
func ContainerMemoryLimit() int64 {
	return cgroupMemoryLimit("/sys/fs/cgroup")
}

// cgroupMemoryLimit reads the limit of cgroup v2, or else v1, mounted at root.
func cgroupMemoryLimit(root string) int64 {
	for _, name := range []string{"memory.max", "memory/memory.limit_in_bytes"} {
		b, err := os.ReadFile(filepath.Join(root, name)) //nolint:gosec // fixed kernel files
		if err != nil {
			continue
		}
		limit, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err != nil || limit <= 0 || limit >= unlimited { // v2 writes "max" for no limit
			return 0
		}
		return limit
	}
	return 0
}
