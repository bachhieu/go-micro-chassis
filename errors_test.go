package chassis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"testing"
)

func TestErrorMessage(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		err  *Error
		want string
	}{
		"module": {
			&Error{Module: "postgres", Phase: PhaseInit, Code: CodeInitFailed, Cause: errors.New("connection refused")},
			`module "postgres": init: INIT_FAILED: connection refused`,
		},
		"app level": {
			&Error{Phase: PhaseStart, Code: CodeTimeout, Cause: ErrStartupTimeout},
			`chassis: start: TIMEOUT: chassis: startup timeout`,
		},
		"with rollback": {
			&Error{Module: "http", Phase: PhaseStart, Code: CodeStartFailed, Cause: errors.New("bind"),
				Rollback: []error{errors.New("close db")}},
			`module "http": start: START_FAILED: bind (rollback: 1 error(s): close db)`,
		},
		"empty": {&Error{}, "chassis"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := tt.err.Error(); got != tt.want {
				t.Errorf("Error() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestErrorUnwrapAndIs(t *testing.T) {
	t.Parallel()

	rollbackErr := fs.ErrClosed
	err := error(&Error{
		Module: "postgres", Phase: PhaseInit, Code: CodeInitFailed,
		Cause: ErrStartupTimeout, Rollback: []error{rollbackErr},
	})
	wrapped := errors.Join(errors.New("other"), err)

	for _, target := range []error{
		ErrStartupTimeout,
		rollbackErr,
		&Error{Code: CodeInitFailed},
		&Error{Module: "postgres", Phase: PhaseInit},
		&Error{},
	} {
		if !errors.Is(wrapped, target) {
			t.Errorf("errors.Is(err, %v) = false, want true", target)
		}
	}
	for _, target := range []error{
		ErrShutdownTimeout,
		&Error{Code: CodePanic},
		&Error{Module: "redis"},
		&Error{Module: "postgres", Phase: PhaseStart},
	} {
		if errors.Is(wrapped, target) {
			t.Errorf("errors.Is(err, %v) = true, want false", target)
		}
	}

	var ce *Error
	if !errors.As(wrapped, &ce) || ce.Module != "postgres" {
		t.Fatalf("errors.As = %v", ce)
	}
	if got := (&Error{}).Unwrap(); len(got) != 0 {
		t.Errorf("Unwrap of empty error = %v", got)
	}
}

func TestPanicErrorKeepsStackOutOfMessage(t *testing.T) {
	t.Parallel()

	stack := []byte("goroutine 1 [running]:\nmain.main()")
	tests := map[string]any{
		"string value": "nil map write",
		"error value":  fs.ErrPermission,
	}
	for name, recovered := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := newPanicError("worker", PhaseStart, recovered, stack)

			if err.Code != CodePanic || !bytes.Equal(err.Stack, stack) {
				t.Fatalf("err = %+v", err)
			}
			if strings.Contains(err.Error(), "goroutine") {
				t.Errorf("Error() contains the stack: %q", err.Error())
			}
			if !errors.Is(err, ErrPanic) || !errors.Is(err, &Error{Code: CodePanic}) {
				t.Errorf("panic error not matched by ErrPanic/CodePanic")
			}
			if rErr, ok := recovered.(error); ok && !errors.Is(err, rErr) {
				t.Errorf("recovered error not in chain")
			}
		})
	}
}

func TestErrorLogValue(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	l := slog.New(slog.NewJSONHandler(&buf, nil))
	err := &Error{
		Module: "postgres", Phase: PhaseInit, Code: CodeInitFailed,
		Cause: errors.New("refused"), Rollback: []error{errors.New("close")},
		Stack: []byte("goroutine 1"),
	}
	l.ErrorContext(context.Background(), "startup failed", "err", err)
	l.Error("app", "err", &Error{Phase: PhaseStart, Code: CodeTimeout})

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	var rec struct {
		Err map[string]string `json:"err"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"module": "postgres", "phase": "init", "code": "INIT_FAILED", "cause": "refused", "rollback": "close"}
	for k, v := range want {
		if rec.Err[k] != v {
			t.Errorf("err.%s = %q, want %q", k, rec.Err[k], v)
		}
	}
	if strings.Contains(buf.String(), "goroutine") {
		t.Errorf("stack logged: %s", buf.String())
	}
	if strings.Contains(lines[1], `"module"`) {
		t.Errorf("app-level error logs empty module: %s", lines[1])
	}
}

func TestAggregateError(t *testing.T) {
	t.Parallel()

	dbErr := &Error{Module: "postgres", Phase: PhaseStop, Code: CodeStopFailed, Cause: errors.New("busy")}
	httpErr := &Error{Module: "http", Phase: PhaseStop, Code: CodeTimeout, Cause: ErrShutdownTimeout}
	initErr := &Error{Module: "cache", Phase: PhaseInit, Code: CodeInitFailed, Cause: errors.New("x")}
	agg := &AggregateError{Errors: []*Error{dbErr, httpErr, initErr}}

	wantMsg := "chassis: 3 errors:\n" +
		`  - module "postgres": stop: STOP_FAILED: busy` + "\n" +
		`  - module "http": stop: TIMEOUT: chassis: shutdown timeout` + "\n" +
		`  - module "cache": init: INIT_FAILED: x`
	if got := agg.Error(); got != wantMsg {
		t.Errorf("Error() =\n%s\nwant\n%s", got, wantMsg)
	}
	if got := (&AggregateError{Errors: []*Error{dbErr}}).Error(); got != dbErr.Error() {
		t.Errorf("single Error() = %q", got)
	}
	if got := (&AggregateError{}).Error(); got != "chassis: no errors" {
		t.Errorf("empty Error() = %q", got)
	}

	if !errors.Is(agg, ErrShutdownTimeout) || !errors.Is(agg, &Error{Module: "cache"}) {
		t.Error("errors.Is does not see aggregated errors")
	}
	var ce *Error
	if !errors.As(agg, &ce) || ce != dbErr {
		t.Errorf("errors.As = %v, want first error", ce)
	}

	if !agg.HasModule("http") || agg.HasModule("redis") {
		t.Error("HasModule wrong")
	}
	if got := agg.ByPhase(PhaseStop); len(got) != 2 || got[0] != dbErr || got[1] != httpErr {
		t.Errorf("ByPhase(stop) = %v", got)
	}
	if got := agg.ByPhase(PhaseStart); got != nil {
		t.Errorf("ByPhase(start) = %v, want nil", got)
	}
}

func TestSentinelsMatchRegistry(t *testing.T) {
	t.Parallel()

	for _, err := range []error{ErrDuplicateModule, ErrRegistrationClosed, ErrInvalidModule} {
		if err == nil {
			t.Fatal("registry sentinel not exported")
		}
	}
}
