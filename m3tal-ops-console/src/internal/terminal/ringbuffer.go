package terminal

import (
	"sync"
)

// RingBuffer stores bounded recent terminal output for reconnect replay while preventing unbounded RAM growth.
type RingBuffer struct {
	mu   sync.Mutex
	buf  []byte
	max  int
	head int
	full bool
}

// NewRingBuffer creates a bounded circular byte buffer.
func NewRingBuffer(maxBytes int) *RingBuffer {
	if maxBytes <= 0 {
		maxBytes = 256 * 1024
	}
	return &RingBuffer{
		buf: make([]byte, maxBytes),
		max: maxBytes,
	}
}

// Write appends p, overwriting oldest bytes if full.
func (r *RingBuffer) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(p) >= r.max {
		copy(r.buf, p[len(p)-r.max:])
		r.head = 0
		r.full = true
		return
	}

	for _, b := range p {
		r.buf[r.head] = b
		r.head = (r.head + 1) % r.max
		if r.head == 0 {
			r.full = true
		}
	}
}

// Snapshot returns a copy of all buffered bytes in chronological order.
func (r *RingBuffer) Snapshot() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.full {
		out := make([]byte, r.head)
		copy(out, r.buf[:r.head])
		return out
	}
	out := make([]byte, r.max)
	n := copy(out, r.buf[r.head:])
	copy(out[n:], r.buf[:r.head])
	return out
}
