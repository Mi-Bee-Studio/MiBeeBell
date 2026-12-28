// Package api hosts the management API (docs/api.md): JWT-protected REST,
// the SSE hub, and the embedded UI mount.
package api

import (
	"encoding/json"
	"sync"
)

// hubEvent is one broadcastable SSE event with a monotonic sequence id.
type hubEvent struct {
	ID   uint64 `json:"id"`
	Kind string `json:"kind"`
	Data []byte `json:"data"`
}

// Hub is a tiny in-process pub/sub with a replay ring (Last-Event-ID).
type Hub struct {
	mu    sync.Mutex
	seq   uint64
	ring  []hubEvent
	limit int
	subs  map[chan hubEvent]struct{}
}

// NewHub builds a hub replaying the last `limit` events.
func NewHub(limit int) *Hub {
	if limit <= 0 {
		limit = 512
	}
	return &Hub{limit: limit, subs: map[chan hubEvent]struct{}{}}
}

// Publish marshals payload, appends to the ring and fans out (slow
// subscribers drop events rather than block publishers).
func (h *Hub) Publish(kind string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.mu.Lock()
	h.seq++
	ev := hubEvent{ID: h.seq, Kind: kind, Data: data}
	h.ring = append(h.ring, ev)
	if len(h.ring) > h.limit {
		h.ring = h.ring[len(h.ring)-h.limit:]
	}
	for ch := range h.subs {
		select {
		case ch <- ev:
		default: // slow consumer: drop
		}
	}
	h.mu.Unlock()
}

// Seq returns the latest published sequence id (used by clients that
// want to start live-only without replaying the ring, #120).
func (h *Hub) Seq() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.seq
}

// Replay returns ring events with id > after.
func (h *Hub) Replay(after uint64) []hubEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []hubEvent
	for _, ev := range h.ring {
		if ev.ID > after {
			out = append(out, ev)
		}
	}
	return out
}

// Subscribe returns a channel of future events (buffered) and a cancel.
func (h *Hub) Subscribe() (<-chan hubEvent, func()) {
	ch := make(chan hubEvent, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	cancel := func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
	return ch, cancel
}
