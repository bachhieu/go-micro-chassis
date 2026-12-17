// Package memdb keeps keys with a TTL in the memory of the process, for a
// service that runs without Redis. Nothing is shared between replicas, and a
// restart loses everything.
package memdb

import (
	"bytes"
	"errors"
	"sync"
	"time"
)

// ErrFull means the value does not fit in the limit given to New.
var ErrFull = errors.New("memdb: full")

// sweepInterval is how often a write also deletes every expired key.
const sweepInterval = 10 * time.Second

// entryOverhead estimates what an entry takes besides its key and value.
const entryOverhead = 128

// DB holds the keys. Create it with New; it is safe for concurrent use. The
// caller must not change a value it has passed or received.
type DB struct {
	maxBytes int

	mu        sync.Mutex
	entries   map[string]entry // guarded by mu
	size      int              // guarded by mu: bytes of entries
	nextSweep time.Time        // guarded by mu
}

type entry struct {
	value   []byte
	expires time.Time
}

// New returns an empty DB that holds at most about maxBytes. It never evicts
// a key before its TTL: past the limit, writes fail with ErrFull.
func New(maxBytes int) *DB {
	return &DB{maxBytes: maxBytes, entries: map[string]entry{}}
}

// SetIfAbsent stores value at key for ttl unless the key exists: then it
// returns the value it holds, and nil otherwise.
func (d *DB) SetIfAbsent(key string, value []byte, ttl time.Duration) (existing []byte, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e, ok := d.get(key); ok {
		return e.value, nil
	}
	return nil, d.set(key, value, ttl)
}

// CompareAndSwap stores value at key for ttl if the key holds old, and reports
// whether it did.
func (d *DB) CompareAndSwap(key string, old, value []byte, ttl time.Duration) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e, ok := d.get(key); !ok || !bytes.Equal(e.value, old) {
		return false, nil
	}
	if err := d.set(key, value, ttl); err != nil {
		return false, err
	}
	return true, nil
}

// CompareAndDelete deletes key if it holds old, and reports whether it did.
func (d *DB) CompareAndDelete(key string, old []byte) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e, ok := d.get(key); !ok || !bytes.Equal(e.value, old) {
		return false
	}
	d.remove(key)
	return true
}

// The methods below run with mu held.

func (d *DB) get(key string) (entry, bool) {
	e, ok := d.entries[key]
	return e, ok && time.Now().Before(e.expires)
}

func (d *DB) set(key string, value []byte, ttl time.Duration) error {
	now := time.Now()
	if !now.Before(d.nextSweep) {
		d.nextSweep = now.Add(sweepInterval)
		for k, e := range d.entries {
			if !now.Before(e.expires) {
				d.remove(k)
			}
		}
	}
	size := d.size + entrySize(key, value)
	if e, ok := d.entries[key]; ok {
		size -= entrySize(key, e.value)
	}
	if size > d.maxBytes {
		return ErrFull
	}
	d.entries[key], d.size = entry{value: value, expires: now.Add(ttl)}, size
	return nil
}

func (d *DB) remove(key string) {
	d.size -= entrySize(key, d.entries[key].value)
	delete(d.entries, key)
}

func entrySize(key string, value []byte) int { return len(key) + len(value) + entryOverhead }
