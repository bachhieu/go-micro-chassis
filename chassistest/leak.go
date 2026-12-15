package chassistest

import (
	"slices"
	"testing"

	"go.uber.org/goleak"
)

// leakOptions ignores goroutines that libraries used by the chassis never
// stop by design.
var leakOptions = []goleak.Option{
	// lumberjack starts one goroutine per log file that runs for the life
	// of the process.
	goleak.IgnoreTopFunction("gopkg.in/natefinch/lumberjack%2ev2.(*Logger).millRun"),
}

// VerifyNone fails t if goroutines started by the test are still running.
// It is for tests that do not run in parallel; for a package with parallel
// tests use VerifyTestMain.
func VerifyNone(t testing.TB, opts ...goleak.Option) {
	t.Helper()
	goleak.VerifyNone(t, slices.Concat(leakOptions, opts)...)
}

// VerifyTestMain runs the tests of a package and fails if goroutines are
// still running once they have all finished. Call it from TestMain:
//
//	func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }
func VerifyTestMain(m *testing.M, opts ...goleak.Option) {
	goleak.VerifyTestMain(m, slices.Concat(leakOptions, opts)...)
}
