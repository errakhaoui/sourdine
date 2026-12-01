package meetrec

import (
	"math"
	"sync/atomic"
)

// micRing receives the denoised mic audio from the audio engine (it is an
// audio.Sink) and hands it to the recorder goroutine.
//
// It is a lock-free single-producer / single-consumer FIFO: the engine's
// real-time worker writes, the recorder reads. Each index has one writer,
// so atomic loads/stores are enough. The write side never blocks and never
// allocates: when the ring is full, the samples that do not fit are dropped
// and counted. If a second producer ever shows up at the same instant (an
// engine restarting while the old worker finishes its last block), the
// busy flag makes it drop its block instead of corrupting the ring.
type micRing struct {
	buf  []float32
	mask uint64
	w    atomic.Uint64 // written by the producer only
	r    atomic.Uint64 // written by the consumer only
	busy atomic.Bool

	dropped atomic.Uint64
	rate    atomic.Uint64 // float64 bits of the producer's sample rate
}

func newMicRing(minCap int) *micRing {
	c := 1
	for c < minCap {
		c <<= 1
	}
	return &micRing{buf: make([]float32, c), mask: uint64(c - 1)}
}

// WriteProcessed implements audio.Sink. Real-time safe.
func (m *micRing) WriteProcessed(p []float32, rate float64) {
	if !m.busy.CompareAndSwap(false, true) {
		m.dropped.Add(uint64(len(p)))
		return
	}
	if b := math.Float64bits(rate); m.rate.Load() != b {
		m.rate.Store(b)
	}
	w := m.w.Load()
	room := uint64(len(m.buf)) - (w - m.r.Load())
	n := uint64(len(p))
	if n > room {
		m.dropped.Add(n - room)
		n = room
	}
	for i := uint64(0); i < n; i++ {
		m.buf[(w+i)&m.mask] = p[i]
	}
	m.w.Store(w + n)
	m.busy.Store(false)
}

// Read copies up to len(p) samples (consumer only). Never blocks.
func (m *micRing) Read(p []float32) int {
	r := m.r.Load()
	n := min(uint64(len(p)), m.w.Load()-r)
	for i := uint64(0); i < n; i++ {
		p[i] = m.buf[(r+i)&m.mask]
	}
	m.r.Store(r + n)
	return int(n)
}

// Rate is the producer's sample rate, 0 before the first block.
func (m *micRing) Rate() float64 { return math.Float64frombits(m.rate.Load()) }

// Dropped is the number of samples lost to a full ring.
func (m *micRing) Dropped() uint64 { return m.dropped.Load() }
