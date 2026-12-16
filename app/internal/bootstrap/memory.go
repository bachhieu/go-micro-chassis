package bootstrap

import (
	"math"
	"os"
	"runtime/debug"
)

// memoryLimitPercent is the share of the container memory limit given to the
// Go runtime. The rest is for memory the runtime does not manage, and lets
// the GC react before the container is killed.
const memoryLimitPercent = 80

// setMemoryLimit sets the soft memory limit of the Go runtime from the memory
// limit of the container, 0 if it has none. Go does not read it itself. A
// limit that is already set, by GOMEMLIMIT (also "off") or by main, is kept.
func setMemoryLimit(container int64) {
	if container == 0 || os.Getenv("GOMEMLIMIT") != "" || debug.SetMemoryLimit(-1) != math.MaxInt64 {
		return
	}
	debug.SetMemoryLimit(container / 100 * memoryLimitPercent)
}
