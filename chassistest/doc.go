// Package chassistest helps test services built on go-micro-chassis: fake
// modules with configurable behavior, a recorder of lifecycle calls,
// assertions on the lifecycle order, a helper that runs an app for the
// length of a test, and goroutine leak checks.
//
//	rec := chassistest.NewRecorder()
//	db := chassistest.NewFakeModule("db", chassistest.WithRecorder(rec))
//	cache := chassistest.NewFakeModule("cache", chassistest.WithRecorder(rec),
//		chassistest.WithInitError(errors.New("redis down")))
//
//	a := app.New(app.WithLogger(logger.Nop()))
//	_ = a.Register(db)
//	_ = a.RegisterOptional(cache)
//	stop := chassistest.Start(t, a)
//	chassistest.AssertDegraded(t, a, "cache")
//	if err := stop(); err != nil {
//		t.Fatal(err)
//	}
//	chassistest.AssertStopOrder(t, rec, "db")
package chassistest
