package audio

/*
#cgo pkg-config: portaudio-2.0
#include "rt.h"
*/
import "C"

import (
	"math"
	"runtime"
	"unsafe"
)

// ring is a lock-free single-producer / single-consumer FIFO of mono
// float32 samples, living in C memory (rt.c) so that the C real-time
// callbacks can use it without touching Go. Each index has exactly one
// writer, so atomic load/store pairs are enough: no CAS, no locks.
//
// Roles in the engine:
//   - input ring: C input callback produces, Go worker consumes;
//   - output ring (one per output device): Go worker produces, C output
//     callback consumes.
type ring struct{ c *C.swring }

// newRing returns a ring holding at least minCap samples (power of two).
// nch/mix describe the device side (interleaved channels; how to make mono).
func newRing(minCap int) *ring { return newDeviceRing(minCap, 1, MixFirstChannel, false) }

func newDeviceRing(minCap, nch int, mix ChannelMix, withSem bool) *ring {
	sem := 0
	if withSem {
		sem = 1
	}
	r := &ring{C.sw_ring_new(C.int(minCap), C.int(nch), C.int(mix), C.int(sem))}
	// Freed when unreachable. The engine keeps rings alive while a stream
	// may still call back (see Engine.shutdown).
	runtime.SetFinalizer(r, func(r *ring) { C.sw_ring_free(r.c) })
	return r
}

func fptr(p []float32) *C.float {
	if len(p) == 0 {
		return nil
	}
	return (*C.float)(unsafe.Pointer(&p[0]))
}

func (r *ring) Cap() int { return int(C.sw_ring_cap(r.c)) }

// Len is the number of samples waiting. Safe from any goroutine.
func (r *ring) Len() int { return int(C.sw_ring_len(r.c)) }

// Write appends p (producer only). When full, the newest samples that do
// not fit are dropped and an overflow is counted.
func (r *ring) Write(p []float32) int { return int(C.sw_ring_write(r.c, fptr(p), C.int(len(p)))) }

// Read fills p (consumer only); on a short read the rest is zeroed and an
// underrun is counted.
func (r *ring) Read(p []float32) int { return int(C.sw_ring_read(r.c, fptr(p), C.int(len(p)))) }

// ReadAvail reads up to len(p) available samples without counting anything.
func (r *ring) ReadAvail(p []float32) int {
	return int(C.sw_ring_read_avail(r.c, fptr(p), C.int(len(p))))
}

// DropOldest discards up to n of the oldest samples (consumer only).
func (r *ring) DropOldest(n int) int { return int(C.sw_ring_drop_oldest(r.c, C.int(n))) }

func (r *ring) Overflows() uint64 { return uint64(C.sw_load(&r.c.overflows)) }
func (r *ring) Underruns() uint64 { return uint64(C.sw_load(&r.c.underruns)) }
func (r *ring) Callbacks() uint64 { return uint64(C.sw_load(&r.c.callbacks)) }
func (r *ring) lastCallbackUs() int64 {
	return int64(C.sw_load((*C.uint64_t)(unsafe.Pointer(&r.c.lastCbUs))))
}
func (r *ring) MaxGapUs() int64 {
	return int64(C.sw_load((*C.uint64_t)(unsafe.Pointer(&r.c.maxGapUs))))
}
func (r *ring) Primed() bool {
	return C.sw_load((*C.uint64_t)(unsafe.Pointer(&r.c.primed)))&0xffffffff != 0
}
func (r *ring) Peak() float32 {
	return math.Float32frombits(uint32(C.sw_load((*C.uint64_t)(unsafe.Pointer(&r.c.primed))) >> 32))
}

// lastRead returns when (us) and how many frames the consumer last read.
func (r *ring) lastRead() (us int64, frames int) {
	v := uint64(C.sw_load(&r.c.lastRead))
	return int64(v >> 16), int(v & 0xffff)
}

// requestSkip asks the consumer to drop n oldest samples at its next read.
// quiet skips are not counted as overflows (start-up trim).
func (r *ring) requestSkip(n int, quiet bool) {
	v := uint64(n)
	if quiet {
		v |= 1 << 63
	}
	C.sw_store(&r.c.skipReq, C.uint64_t(v))
}

// pendingSkip is the number of samples a requested skip will still drop.
func (r *ring) pendingSkip() int {
	return int(uint64(C.sw_load(&r.c.skipReq)) &^ (7 << 61))
}

// requestSplice asks the playing consumer to drop n samples with a 1 ms
// crossfade (no click). Used only for excess audio after a dropout.
func (r *ring) requestSplice(n int) {
	C.sw_store(&r.c.skipReq, C.uint64_t(uint64(n)|1<<61))
}

// requestStart asks the waiting (not primed) consumer to start playing
// with the level at `excess` frames above the target as of refUs: in one
// callback it drops that excess, plus what a continuously running consumer
// would have read since refUs, minus the chunk it reads right then. No
// jump in the waveform; a 1 ms fade-in.
func (r *ring) requestStart(excess int, refUs int64, rate float64) {
	r.c.perUs = C.double(rate / 1e6)
	C.sw_store_i64(&r.c.startRefUs, C.int64_t(refUs))
	C.sw_store(&r.c.skipReq, C.uint64_t(uint64(max(excess, 0))|1<<63|1<<62))
}

// setPrimeLevel: the consumer plays silence until the fill reaches n.
func (r *ring) setPrimeLevel(n int) { C.sw_store_i64(&r.c.primeLevel, C.int64_t(n)) }

// produce runs the input-callback body on interleaved samples (tests).
func (r *ring) produce(interleaved []float32, frames int, nowUs int64) {
	C.sw_produce(r.c, fptr(interleaved), C.int(frames), C.int64_t(nowUs))
}

// consume runs the output-callback body into an interleaved buffer (tests).
func (r *ring) consume(interleaved []float32, frames int, nowUs int64) {
	C.sw_consume(r.c, fptr(interleaved), C.int(frames), C.int64_t(nowUs))
}

// wait blocks until the input callback signals, or ms elapse.
func (r *ring) wait(ms int) bool { return C.sw_wait(r.c, C.int(ms)) != 0 }

func nowUs() int64 { return int64(C.sw_now_us()) }
