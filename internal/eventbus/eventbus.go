// Package eventbus implements the bounded FIFO event bus (ADR-007):
// when full the oldest event is dropped and counted — publishers are never
// blocked, mirroring the MiBeeNvr event-bus overflow policy.
package eventbus

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Bus is safe for concurrent use. A single Consume call acts as the single
// consumer (the pipeline worker in production).
type Bus struct {
	mu       sync.Mutex
	notEmpty *sync.Cond
	buf      []*bellapi.Event
	head     int // index of the oldest event
	count    int
	dropped  atomic.Int64
	closed   bool
}

// New returns a bus with the given capacity (minimum 1, default 1024).
func New(capacity int) *Bus {
	if capacity <= 0 {
		capacity = 1024
	}
	b := &Bus{buf: make([]*bellapi.Event, capacity)}
	b.notEmpty = sync.NewCond(&b.mu)
	return b
}

// Publish appends ev; if the bus is full the oldest event is dropped and
// counted instead of blocking. Publishing to a closed bus counts as dropped.
func (b *Bus) Publish(ev *bellapi.Event) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		b.dropped.Add(1)
		return
	}
	if b.count == len(b.buf) {
		b.buf[b.head] = nil
		b.head = (b.head + 1) % len(b.buf)
		b.count--
		b.dropped.Add(1)
	}
	b.buf[(b.head+b.count)%len(b.buf)] = ev
	b.count++
	b.mu.Unlock()
	b.notEmpty.Signal()
}

// Dropped reports how many events were dropped since startup.
func (b *Bus) Dropped() int64 { return b.dropped.Load() }

// Consume calls fn for every event in FIFO order until ctx is cancelled or
// the bus is closed; pending events are drained before returning.
func (b *Bus) Consume(ctx context.Context, fn func(*bellapi.Event)) {
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		// wake the Cond wait on cancellation (sync.Cond cannot select)
		select {
		case <-ctx.Done():
			b.notEmpty.Broadcast()
		case <-stop:
		}
	}()

	for {
		b.mu.Lock()
		for b.count == 0 && !b.closed && ctx.Err() == nil {
			b.notEmpty.Wait()
		}
		if b.count > 0 {
			ev := b.buf[b.head]
			b.buf[b.head] = nil
			b.head = (b.head + 1) % len(b.buf)
			b.count--
			b.mu.Unlock()
			fn(ev)
			continue
		}
		b.mu.Unlock()
		return // closed and drained, or ctx cancelled
	}
}

// Close wakes all consumers; further publishes are counted as dropped.
func (b *Bus) Close() {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	b.notEmpty.Broadcast()
}
