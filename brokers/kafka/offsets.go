package kafka

import (
	"sync"

	"github.com/twmb/franz-go/pkg/kgo"
)

// offsets tracks the records being processed. Kafka keeps one offset per
// partition, which means that everything before it is done: with several
// handlers at once, an offset may be committed only when no earlier record
// is still running.
type offsets struct {
	mark func(*kgo.Record) // marks the offset after the record for the next commit

	mu         sync.Mutex
	partitions map[topicPartition]*partition
}

type topicPartition struct {
	topic     string
	partition int32
}

// partition holds the records of one assignment of a partition, in order.
type partition struct {
	revoked bool
	records []*tracked
}

// tracked is a record being processed.
type tracked struct {
	record *kgo.Record
	part   *partition
	done   bool
}

func newOffsets(mark func(*kgo.Record)) *offsets {
	return &offsets{mark: mark, partitions: map[topicPartition]*partition{}}
}

// add tracks r. The records of a partition are added in their order.
func (o *offsets) add(r *kgo.Record) *tracked {
	o.mu.Lock()
	defer o.mu.Unlock()
	key := topicPartition{r.Topic, r.Partition}
	p := o.partitions[key]
	if p == nil {
		p = &partition{}
		o.partitions[key] = p
	}
	t := &tracked{record: r, part: p}
	p.records = append(p.records, t)
	return t
}

// finish records that t is handled and marks the last record before which
// nothing is running. It ignores the records of a revoked partition: they
// belong to another consumer now.
func (o *offsets) finish(t *tracked) {
	o.mu.Lock()
	defer o.mu.Unlock()
	t.done = true
	if t.part.revoked {
		return
	}
	var last *kgo.Record
	for len(t.part.records) > 0 && t.part.records[0].done {
		last = t.part.records[0].record
		t.part.records = t.part.records[1:]
	}
	if last != nil {
		o.mark(last)
	}
}

// isRevoked reports whether the partition of t was taken away.
func (o *offsets) isRevoked(t *tracked) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return t.part.revoked
}

// revoke forgets partitions that were taken away.
func (o *offsets) revoke(topics map[string][]int32) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for topic, parts := range topics {
		for _, n := range parts {
			key := topicPartition{topic, n}
			if p := o.partitions[key]; p != nil {
				p.revoked, p.records = true, nil
				delete(o.partitions, key)
			}
		}
	}
}
