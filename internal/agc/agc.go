// Package agc is the automatic voice level: after the denoiser, it brings
// a quiet voice (laptop far away, low mic input volume, soft speaker) up
// to a normal call level, and a very loud one slightly down.
//
// Only the volume changes, never the sound of the voice: one slowly moving
// gain for the whole signal, measured on voiced speech only (loud,
// low-pitched, sustained 10 ms blocks; keystrokes and noise are ignored)
// and frozen between words, so silence and noise are never pumped up.
// A peak limiter keeps the boosted voice from clipping.
//
// ProcessBuffer runs on the real-time audio thread: no allocation, no
// lock, no syscall.
package agc

import (
	"math"
	"sync/atomic"
)

// Processor is the stage before the AGC (the denoise guard).
type Processor interface {
	ProcessBuffer(out, in []float32)
}

const (
	sampleRate   = 48000
	blockSamples = sampleRate / 100 // 10 ms

	targetDB = -28.0 // upper envelope of voiced 10 ms blocks in a normal call
	maxGain  = 20.0  // dB: at most x10 (a very quiet voice)
	minGain  = -6.0  // dB: a shouting voice is only trimmed a little

	speechMinDB    = -62.0  // a voiced block is above this...
	overFloorDB    = 12.0   // ...and this far above the noise floor...
	speechTilt     = 0.08   // ...with most energy low (vowels; not clicks or hiss)
	steadyDB       = 6.0    // ...and close to the previous block (not a click)
	floorBlocks    = 50     // the floor is the quietest block of each 500 ms...
	floorRiseDB    = 6.0    // ...and rises at most 6 dB per 500 ms (12 dB/s)
	levelFast      = 0.05   // level follower, first second of voice (fast start)
	levelSlow      = 0.01   // then ~1 s of voice
	fastBlocks     = 100    // voiced blocks followed fast
	levelDownRatio = 0.15   // the level falls this much slower than it rises
	upPerBlock     = 0.15   // dB per voiced 10 ms block: the gain rises at 15 dB/s of voice at most
	downPerBlock   = 0.25   // falls at 25 dB/s of voice at most
	ceiling        = 0.89   // limiter: -1 dBFS
	release        = 0.9995 // limiter envelope release per sample (~40 ms)
)

// AGC implements audio.BufferProcessor.
type AGC struct {
	inner   Processor
	enabled atomic.Bool
	gainDB  atomic.Uint32 // float32 bits, for the UI

	// Audio-thread state.
	n              int
	sq, dsq, prevX float64
	prevBlk        float64
	floor          float64
	haveFloor      bool
	winMin         float64 // quietest block of the current 500 ms
	winN           int
	level          float64 // voiced level estimate (dB)
	voicedSeen     int
	g              float64 // current gain (dB)
	lin            float64 // current gain (linear)
	env            float64 // limiter envelope
}

// New wraps inner; the AGC starts enabled.
func New(inner Processor) *AGC {
	a := &AGC{inner: inner, prevBlk: -100, floor: -100, winMin: 100, level: targetDB, lin: 1}
	a.enabled.Store(true)
	return a
}

// SetEnabled turns the automatic level on or off (any goroutine).
func (a *AGC) SetEnabled(on bool) { a.enabled.Store(on) }

// Enabled reports whether the automatic level is on.
func (a *AGC) Enabled() bool { return a.enabled.Load() }

// GainDB is the gain applied now, in dB (any goroutine).
func (a *AGC) GainDB() float32 { return math.Float32frombits(a.gainDB.Load()) }

// ProcessBuffer runs inner, then levels its output in place.
func (a *AGC) ProcessBuffer(out, in []float32) {
	a.inner.ProcessBuffer(out, in)
	on := a.enabled.Load()
	for i, v := range out {
		x := float64(v)
		a.sq += x * x
		d := x - a.prevX
		a.dsq += d * d
		a.prevX = x
		if a.n++; a.n == blockSamples {
			a.endBlock(on)
		}
		if !on {
			continue
		}
		y := x * a.lin
		if m := math.Abs(y); m > a.env {
			a.env = m
		} else {
			a.env *= release
		}
		if a.env > ceiling {
			y *= ceiling / a.env
		}
		out[i] = float32(y)
	}
}

func (a *AGC) endBlock(on bool) {
	d := -100.0
	if a.sq > 0 {
		d = math.Max(-100, 10*math.Log10(a.sq/blockSamples))
	}
	voiced := a.haveFloor && d > speechMinDB && d > a.floor+overFloorDB &&
		math.Abs(d-a.prevBlk) <= steadyDB && a.dsq <= speechTilt*a.sq
	// Noise floor: the quietest block of each 500 ms; it drops at once
	// and rises slowly.
	a.winMin = math.Min(a.winMin, d)
	if d < a.floor {
		a.floor = d
	}
	if a.winN++; a.winN == floorBlocks {
		if !a.haveFloor || a.winMin < a.floor {
			a.floor, a.haveFloor = a.winMin, true
		} else {
			a.floor = math.Min(a.floor+floorRiseDB, a.winMin)
		}
		a.winN, a.winMin = 0, 100
	}
	a.prevBlk = d
	a.n, a.sq, a.dsq = 0, 0, 0

	if voiced {
		// An upper envelope of the voiced blocks (the stressed syllables,
		// about the 90th percentile): quick up, slow down.
		// The first second of voice is followed fast both ways.
		k := levelSlow
		if d < a.level {
			k *= levelDownRatio
		}
		if a.voicedSeen < fastBlocks {
			a.voicedSeen++
			k = levelFast
		}
		a.level += (d - a.level) * k
	}
	want := 0.0
	if on {
		want = math.Min(maxGain, math.Max(minGain, targetDB-a.level))
	}
	// Move only while speaking (or to 0 dB when turned off): the gain is
	// frozen in pauses, so a pause never pumps the noise up.
	if voiced || !on {
		switch {
		case want > a.g:
			a.g = math.Min(want, a.g+upPerBlock)
		case want < a.g:
			a.g = math.Max(want, a.g-downPerBlock)
		}
	}
	if !on {
		a.g = 0 // off: unity at once (the output is the input)
	}
	a.lin = math.Pow(10, a.g/20)
	a.gainDB.Store(math.Float32bits(float32(a.g)))
}
