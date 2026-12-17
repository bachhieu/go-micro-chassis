package memdb

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestKeyLifecycle(t *testing.T) {
	t.Parallel()
	d := New(1 << 20)
	a, b := []byte("a"), []byte("b")
	if got, err := d.SetIfAbsent("k", a, time.Minute); got != nil || err != nil {
		t.Fatalf("SetIfAbsent of a new key = %q, %v", got, err)
	}
	if got, err := d.SetIfAbsent("k", b, time.Minute); string(got) != "a" || err != nil {
		t.Errorf("SetIfAbsent of a taken key = %q, %v; want a", got, err)
	}
	if ok, err := d.CompareAndSwap("k", b, b, time.Minute); ok || err != nil {
		t.Errorf("CompareAndSwap of another value = %v, %v; want false", ok, err)
	}
	if d.CompareAndDelete("k", b) {
		t.Error("CompareAndDelete of another value = true")
	}
	if ok, err := d.CompareAndSwap("k", a, b, time.Minute); !ok || err != nil {
		t.Errorf("CompareAndSwap = %v, %v; want true", ok, err)
	}
	if !d.CompareAndDelete("k", b) || d.CompareAndDelete("k", b) {
		t.Error("want CompareAndDelete to delete once")
	}
	if d.size != 0 || len(d.entries) != 0 {
		t.Errorf("size = %d with %d entries, want an empty DB", d.size, len(d.entries))
	}
}

func TestExpiredKeysAreGone(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		d := New(1 << 20)
		for _, key := range []string{"k", "other"} {
			if _, err := d.SetIfAbsent(key, []byte("a"), time.Minute); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(time.Minute) // the fake clock of synctest
		if ok, _ := d.CompareAndSwap("k", []byte("a"), []byte("b"), time.Minute); ok {
			t.Error("CompareAndSwap of an expired key = true")
		}
		if got, err := d.SetIfAbsent("k", []byte("b"), time.Minute); got != nil || err != nil {
			t.Errorf("SetIfAbsent of an expired key = %q, %v; want nil", got, err)
		}
		if len(d.entries) != 1 || d.size != entrySize("k", []byte("b")) {
			t.Errorf("%d entries of %d bytes, want the expired ones deleted", len(d.entries), d.size)
		}
	})
}

func TestFullRefusesWrites(t *testing.T) {
	t.Parallel()
	d := New(2 * entrySize("a", []byte("1")))
	for _, key := range []string{"a", "b"} {
		if _, err := d.SetIfAbsent(key, []byte("1"), time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.SetIfAbsent("c", []byte("1"), time.Minute); !errors.Is(err, ErrFull) {
		t.Errorf("SetIfAbsent = %v, want ErrFull", err)
	}
	if _, err := d.CompareAndSwap("a", []byte("1"), []byte("22"), time.Minute); !errors.Is(err, ErrFull) {
		t.Errorf("CompareAndSwap = %v, want ErrFull", err)
	}
	if ok, err := d.CompareAndSwap("a", []byte("1"), []byte("2"), time.Minute); !ok || err != nil {
		t.Errorf("CompareAndSwap of the same size = %v, %v; want true", ok, err)
	}
}

func TestConcurrentSetIfAbsentHasOneWinner(t *testing.T) {
	t.Parallel()
	d := New(1 << 20)
	var winners atomic.Int32
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if got, err := d.SetIfAbsent("k", []byte{byte(i)}, time.Minute); got == nil && err == nil {
				winners.Add(1)
			}
		})
	}
	wg.Wait()
	if n := winners.Load(); n != 1 {
		t.Errorf("%d winners, want 1", n)
	}
}
