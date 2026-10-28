package eventbus

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ev(id string) *bellapi.Event { return &bellapi.Event{ID: id} }

func TestNewCapacityFloor(t *testing.T) {
	assert.Len(t, New(0).buf, 1024, "default capacity")
	assert.Len(t, New(-5).buf, 1024)
	assert.Len(t, New(3).buf, 3)
}

func TestFIFOOrder(t *testing.T) {
	b := New(8)
	b.Publish(ev("a"))
	b.Publish(ev("b"))
	b.Publish(ev("c"))

	// the Eventually poll reads got from another goroutine while Consume
	// appends — the mutex keeps the -race build clean
	var mu sync.Mutex
	var got []string
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		b.Consume(ctx, func(e *bellapi.Event) {
			mu.Lock()
			got = append(got, e.ID)
			mu.Unlock()
		})
		close(done)
	}()
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) == 3
	}, time.Second, 5*time.Millisecond)
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"a", "b", "c"}, got)
	assert.EqualValues(t, 0, b.Dropped())
}

func TestDropOldestWhenFull(t *testing.T) {
	b := New(3)
	b.Publish(ev("1"))
	b.Publish(ev("2"))
	b.Publish(ev("3"))
	b.Publish(ev("4")) // drops "1"
	b.Publish(ev("5")) // drops "2"
	assert.EqualValues(t, 2, b.Dropped())

	var mu sync.Mutex
	var got []string
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		b.Consume(ctx, func(e *bellapi.Event) {
			mu.Lock()
			got = append(got, e.ID)
			mu.Unlock()
		})
		close(done)
	}()
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) == 3
	}, time.Second, 5*time.Millisecond)
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"3", "4", "5"}, got)
}

func TestCloseWakesConsumerAndDropsAfter(t *testing.T) {
	b := New(4)
	b.Publish(ev("x"))

	done := make(chan struct{})
	go func() {
		b.Consume(context.Background(), func(*bellapi.Event) {})
		close(done)
	}()
	b.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close did not wake the consumer")
	}

	b.Publish(ev("y"))
	assert.EqualValues(t, 1, b.Dropped(), "publish after close counted as dropped")
}

func TestContextCancelStopsConsumer(t *testing.T) {
	b := New(4)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		b.Consume(ctx, func(*bellapi.Event) {})
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ctx cancel did not stop the consumer")
	}
}

func TestDrainsPendingOnContextCancel(t *testing.T) {
	b := New(4)
	b.Publish(ev("p1"))
	b.Publish(ev("p2"))
	ctx, cancel := context.WithCancel(context.Background())
	var got []string
	done := make(chan struct{})
	go func() {
		b.Consume(ctx, func(e *bellapi.Event) { got = append(got, e.ID) })
		close(done)
	}()
	cancel()
	<-done
	assert.Equal(t, []string{"p1", "p2"}, got, "pending events drained before exit")
}
