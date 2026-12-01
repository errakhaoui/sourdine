// Package guard is the safety net around the denoiser: whatever the model
// does, the user's voice must never be erased. It watches the input and the
// output of a switchable denoiser; when the input clearly carries speech
// (energy well above the noise floor, with the level swings of speech) but
// the output stays far below it for about two seconds, the voice is being
// erased: the guard bypasses the denoiser (the Suppressor crossfades, its
// latency does not change). It tries the denoiser again after 1 min (then
// 2, 4, 8, 10 min), or at once on Reset.
//
// Pure noise that the denoiser removes is NOT an alarm: stationary noise has
// no energy rise over the noise floor and no level swings, so it never counts
// as speech activity.
//
// ProcessBuffer runs on the real-time audio thread: no allocation, no lock,
// no syscall; the statistics are atomics.
package guard

import (
	"math"
	"sync/atomic"
	"time"
)

// Switch is the denoiser as the guard sees it (denoise.Suppressor).
type Switch interface {
	ProcessBuffer(out, in []float32)
	SetEnabled(bool)
	Enabled() bool
}

// Stats is a snapshot for the UI.
type Stats struct {
	Tripped    bool      // the denoiser was bypassed because it erased the voice
	Since      time.Time // when it tripped (zero when not tripped)
	InputDBFS  float32   // level of the last 500 ms window, before the denoiser
	OutputDBFS float32   // same, after
}

const (
	sampleRate   = 48000
	blockSamples = sampleRate / 100 // 10 ms level blocks
	windowBlocks = 50               // 500 ms decision windows
	minDB        = -100

	activeOverFloorDB = 15.0  // speech activity: this far above the noise floor...
	activeMinDB       = -50.0 // ...and above this absolute level
	swingDB           = 10.0  // ...with at least this level swing in the window (speech is not stationary)
	erasedBelowDB     = 25.0  // output this far below the input = erased
	tripWindows       = 4     // 4 x 500 ms = 2 s of erased speech
	floorRiseDB       = 6.0   // the floor follows a rising level at 12 dB/s at most
	floorMinDB        = -60.0 // digital silence is not a noise floor

	// Typing next to the mic (MacBook keyboard) is loud, swings like speech
	// and is rightly removed by the denoiser: it must not count as voice.
	// A window is speech only if enough of its blocks are "voiced": loud
	// (above activeMinDB; the window itself must also beat the floor),
	// low-pitched (vowels: most energy under ~1.5 kHz) and sustained (close
	// to the level of the previous block; a keystroke decays in a few ms).
	voicedTilt     = 0.05 // max energy of the sample-to-sample difference / energy
	voicedSteadyDB = 6.0  // max level change from the previous block
	voicedMin      = 10   // voiced blocks needed in a 500 ms window (100 ms)

	// After a trip the denoiser is tried again automatically, after 1 min,
	// then 2, 4, 8, at most 10 min (a real problem trips again in 2 s).
	retryFirst = 120  // windows (60 s)
	retryMax   = 1200 // windows (10 min)
)

// Guard implements audio.BufferProcessor.
type Guard struct {
	inner Switch

	// Audio-thread state.
	blkN           int
	blkIn, blkOut  float64 // sum of squares in the current block
	blkDiff        float64 // sum of squares of the input's sample-to-sample difference
	prevIn         float64 // last input sample
	prevBlk        float64 // dB of the previous block
	voiced         int     // voiced blocks in the current window
	retryIn        int     // windows left before an automatic retry (tripped)
	retryNext      int     // wait of the next retry, in windows
	winIn, winOut  float64 // sum of squares in the current window
	winBlocks      int
	minBlk, maxBlk float64 // dB of the quietest / loudest block of the window
	floor          float64
	haveFloor      bool
	erased, quiet  int
	tripped        atomic.Bool // written by both sides
	resetReq       atomic.Bool
	since          atomic.Int64 // unix nanoseconds
	inDB, outDB    atomic.Uint32
}

// New wraps inner.
func New(inner Switch) *Guard {
	g := &Guard{inner: inner, retryNext: retryFirst, prevBlk: minDB}
	g.inDB.Store(math.Float32bits(minDB))
	g.outDB.Store(math.Float32bits(minDB))
	g.clearWindow()
	return g
}

// Stats returns the current state. Safe from any goroutine.
func (g *Guard) Stats() Stats {
	s := Stats{
		Tripped:    g.tripped.Load(),
		InputDBFS:  math.Float32frombits(g.inDB.Load()),
		OutputDBFS: math.Float32frombits(g.outDB.Load()),
	}
	if s.Tripped {
		if ns := g.since.Load(); ns != 0 {
			s.Since = time.Unix(0, ns)
		}
	}
	return s
}

// Reset clears the trip and turns the denoiser back on (the user tries
// again, or the microphone changed). Safe from any goroutine.
func (g *Guard) Reset() {
	was := g.tripped.Swap(false)
	g.since.Store(0)
	g.resetReq.Store(true) // the audio thread also sets the retry delay back to 1 min
	if was {
		g.inner.SetEnabled(true)
	}
}

func (g *Guard) clearWindow() {
	g.winIn, g.winOut, g.winBlocks, g.voiced = 0, 0, 0, 0
	g.minBlk, g.maxBlk = math.Inf(1), math.Inf(-1)
}

func dbOf(sq float64, n int) float64 {
	if sq <= 0 || n <= 0 {
		return minDB
	}
	return math.Max(minDB, 10*math.Log10(sq/float64(n)))
}

// ProcessBuffer runs the denoiser, then watches its input and output.
func (g *Guard) ProcessBuffer(out, in []float32) {
	g.inner.ProcessBuffer(out, in)
	if g.resetReq.Swap(false) {
		g.erased, g.quiet = 0, 0
		g.clearWindow()
		g.blkN, g.blkIn, g.blkOut, g.blkDiff = 0, 0, 0, 0
		g.retryNext = retryFirst
	}
	for i := range in {
		a, b := float64(in[i]), float64(out[i])
		g.blkIn += a * a
		g.blkOut += b * b
		d := a - g.prevIn
		g.blkDiff += d * d
		g.prevIn = a
		g.blkN++
		if g.blkN == blockSamples {
			g.endBlock()
		}
	}
}

func (g *Guard) endBlock() {
	d := dbOf(g.blkIn, g.blkN)
	g.minBlk = math.Min(g.minBlk, d)
	g.maxBlk = math.Max(g.maxBlk, d)
	if d > activeMinDB && math.Abs(d-g.prevBlk) <= voicedSteadyDB && g.blkDiff <= voicedTilt*g.blkIn {
		g.voiced++
	}
	g.prevBlk = d
	g.winIn += g.blkIn
	g.winOut += g.blkOut
	g.blkN, g.blkIn, g.blkOut, g.blkDiff = 0, 0, 0, 0
	g.winBlocks++
	if g.winBlocks == windowBlocks {
		g.endWindow()
	}
}

func (g *Guard) endWindow() {
	n := g.winBlocks * blockSamples
	inDB, outDB := dbOf(g.winIn, n), dbOf(g.winOut, n)
	g.inDB.Store(math.Float32bits(float32(inDB)))
	g.outDB.Store(math.Float32bits(float32(outDB)))

	// Noise floor: the quietest block; it drops at once and rises slowly.
	switch {
	case !g.haveFloor:
		g.floor, g.haveFloor = g.minBlk, true
	case g.minBlk < g.floor:
		g.floor = g.minBlk
	default:
		g.floor = math.Min(g.floor+floorRiseDB, g.minBlk)
	}
	g.floor = math.Max(g.floor, floorMinDB)
	swing := g.maxBlk - g.minBlk
	voiced := g.voiced
	g.clearWindow()

	if g.tripped.Load() {
		g.erased, g.quiet = 0, 0
		if g.retryIn--; g.retryIn <= 0 {
			g.retry()
		}
		return
	}
	if !g.inner.Enabled() {
		g.erased, g.quiet = 0, 0
		return
	}
	active := inDB > g.floor+activeOverFloorDB && inDB > activeMinDB && swing >= swingDB &&
		voiced >= voicedMin
	switch {
	case active && outDB < inDB-erasedBelowDB:
		g.quiet = 0
		g.erased++
		if g.erased >= tripWindows {
			g.trip()
		}
	case active:
		g.erased, g.quiet = 0, 0
	default: // a pause: keeps the count, but a long silence forgets it
		if g.quiet++; g.quiet >= tripWindows {
			g.erased = 0
		}
	}
}

func (g *Guard) trip() {
	g.since.Store(time.Now().UnixNano())
	g.tripped.Store(true)
	g.inner.SetEnabled(false)
	g.erased, g.quiet = 0, 0
	g.retryIn = g.retryNext
	g.retryNext = min(2*g.retryNext, retryMax)
}

// retry turns the denoiser back on after a trip (audio thread). The
// delay before the next retry keeps doubling until Reset.
func (g *Guard) retry() {
	if !g.tripped.Swap(false) {
		return
	}
	g.since.Store(0)
	g.inner.SetEnabled(true)
}
