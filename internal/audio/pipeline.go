package audio

import (
	"math"
	"sync/atomic"
)

// pipeline is the device-independent heart of the engine:
//
//	C input callback (mic clock)  : interleaved -> mono -> input ring  (rt.c)
//	Go worker (this file)         : input ring -> [resample] -> 480-frame
//	                                blocks -> BufferProcessor -> [resample]
//	                                -> drift control -> output ring(s)
//	C output callback (out clock) : output ring -> every channel     (rt.c)
//
// The real-time callbacks are C: Go code on a CoreAudio thread caused
// dropouts (docs/audio.md). The Go worker has a jitter margin instead of a
// hard deadline. Tests drive the same C callback bodies with simulated
// clocks. Nothing here allocates, locks or logs after construction.
type pipeline struct {
	frames int // processing block (480)
	rate   float64
	proc   BufferProcessor

	in    *ring      // filled by the input callback (or a test source)
	inRes *resampler // device rate -> 48 kHz, nil when not needed
	mono  []float32  // drained from the input ring
	rsOut []float32  // resampled capture
	block []float32  // accumulating processing block
	nblk  int
	done  []float32 // processed block

	sinks []*sink
	tap   *atomic.Pointer[sinkBox] // Engine.SetSink; nil in tests
	clock func() int64             // monotonic microseconds (simulated in tests)

	blocks     atomic.Uint64 // processed blocks
	maxDelayUs atomic.Int64  // longest input-callback -> worker delay
	maxProcUs  atomic.Int64  // longest BufferProcessor call
	inPeak     atomic.Uint32 // float32 bits
	zeroRun    int           // worker only
	zeroLimit  int
	inSilent   atomic.Bool

	// Input timing (worker only): Bluetooth mics deliver 20 ms at once.
	lastDelivUs int64
	burstStart  int64
	burstUs     float64    // typical period between input bursts (median)
	intervals   [9]float64 // last periods between bursts
	nBursts     int
	firstDeliv  int64         // time of the first input delivery
	newBurst    bool          // the next block is the first of a burst (lowest level)
	burstBits   atomic.Uint64 // float64 bits of burstUs, for stats
}

// sink is one output device (the virtual mic, or the monitor). Its ring is
// consumed by a C callback on the device clock; the Go worker is the
// producer and does the drift control.
type sink struct {
	ring     *ring
	res      *resampler // 48 kHz -> device rate, ratio adjusted for drift
	baseStep float64    // nominal ratio (48000 / device rate)
	rbuf     []float32
	zeros    []float32 // start-up padding

	rate        float64 // device rate
	blk         int     // one processing block at the device rate
	margin      int     // wanted lowest level just before new audio arrives
	maxMarg     int
	userMargin  bool // margin set by the caller (kept)
	burstyFloor bool // wider margin applied for a bursty mic

	// Drift control, worker only (see push).
	ready     bool    // input timing known, output may start
	started   bool    // aligned on the target after (re)priming
	lastUnder uint64  // underruns already handled
	target    float64 // wanted lowest level (frames)
	bStart    int64   // current measurement window
	bMin      float64 // lowest level seen in it
	bHas      bool
	mins      [5]float64 // last window minimums (median: one late burst is ignored)
	nMins     int
	est       float64 // slow estimate of the lowest level (frames)
	integ     float64 // PI integral: the learned clock mismatch (fraction)
	want      float64 // ratio correction asked by the PI controller
	corr      float64 // ratio correction in use (fraction, + = fewer samples)
	lastUpd   int64
	avgLvl    float64 // mean level, for the latency stat

	corrections atomic.Uint64 // discontinuous fixes after start (skip/pad): should stay 0
	ppmBits     atomic.Uint64 // float64 bits: corr in ppm
	latFrames   atomic.Uint64 // float64 bits: mean wait in the ring, frames
}

// Drift controller tuning (docs/audio.md, "Clock drift").
const (
	burstGapUs   = 2000      // input callbacks closer than this belong to one burst
	minWindowUs  = 100_000   // level measurement window (and >= 4 input bursts)
	estTau       = 2.0       // s: smoothing of the window minimums
	pllTau       = 15.0      // s: PI loop time constant (critically damped)
	deadBandMs   = 1.0       // level error ignored (no reaction to jitter)
	maxCorr      = 1000e-6   // ratio correction limit (+-1000 ppm)
	maxSlew      = 100e-6    // ratio change limit per second (applied per block)
	maxBurstXtra = 20_000.0  // us: cap on the extra margin for bursty inputs
	excessMs     = 5.0       // level this far above the target is not drift (see control)
	readyBursts  = 5         // input deliveries seen before the output starts
	btMarginMs   = 25.0      // margin floor for bursty (Bluetooth) mics
	settleUs     = 1_000_000 // bursty (Bluetooth) mics: wait this long first
)

const maxCallbackFrames = 8192

func newPipeline(frames int, rate float64, proc BufferProcessor, nch int, mix ChannelMix) *pipeline {
	p := &pipeline{
		frames:    frames,
		rate:      rate,
		proc:      proc,
		in:        newDeviceRing(4*maxCallbackFrames, nch, mix, true),
		mono:      make([]float32, maxCallbackFrames),
		block:     make([]float32, frames),
		done:      make([]float32, frames),
		zeroLimit: int(rate), // 1 s
		clock:     nowUs,
	}
	return p
}

// setInputRate enables capture-side resampling when the mic runs at devRate.
func (p *pipeline) setInputRate(devRate float64) {
	if devRate == p.rate || devRate <= 0 {
		p.inRes = nil
		return
	}
	p.inRes = newResampler(devRate, p.rate)
	p.rsOut = make([]float32, p.inRes.MaxOut(maxCallbackFrames))
	p.zeroLimit = int(devRate)
}

// addSink adds an output device with nch interleaved channels at outRate.
// margin is the lowest level (frames) to keep just before new audio
// arrives; 0 = 7.5 ms.
func (p *pipeline) addSink(outRate float64, nch, margin int) *sink {
	s := &sink{rate: outRate}
	s.baseStep = p.rate / outRate
	s.res = newResampler(p.rate, outRate)
	s.rbuf = make([]float32, s.res.MaxOut(p.frames))
	blk := int(math.Ceil(float64(p.frames) * outRate / p.rate))
	s.blk = blk
	userSet := margin > 0
	if margin <= 0 {
		margin = blk * 3 / 4 // 7.5 ms
	}
	s.margin = margin
	s.userMargin = userSet
	s.maxMarg = max(margin, 6*blk) // grows after underruns up to 60 ms
	s.zeros = make([]float32, 8*blk)
	s.ring = newDeviceRing(16*blk+2*maxCallbackFrames, nch, MixFirstChannel, false)
	s.ring.setPrimeLevel(1 << 40) // never by itself: the worker starts it (requestStart)
	p.sinks = append(p.sinks, s)
	return s
}

// drain processes everything the input ring holds. Called by the worker
// after each input-callback signal.
func (p *pipeline) drain() {
	last := p.in.lastCallbackUs()
	for first := true; ; first = false {
		n := p.in.ReadAvail(p.mono)
		if n == 0 {
			return
		}
		if first && last != 0 {
			if d := p.clock() - last; d > p.maxDelayUs.Load() {
				p.maxDelayUs.Store(d)
			}
		}
		p.capture(p.mono[:n])
	}
}

// capture handles mono samples at the input device rate.
func (p *pipeline) capture(m []float32) {
	var peak float32
	allZero := true
	for _, v := range m {
		if v != 0 {
			allZero = false
		}
		peak = max(peak, float32(math.Abs(float64(v))))
	}
	p.inPeak.Store(math.Float32bits(peak))
	if allZero {
		p.zeroRun += len(m)
		if p.zeroRun >= p.zeroLimit {
			p.inSilent.Store(true)
		}
	} else {
		p.zeroRun = 0
		p.inSilent.Store(false)
	}
	t := p.in.lastCallbackUs()
	if t == 0 {
		t = p.clock() // test source
	}
	p.noteDelivery(t)
	src := m
	if p.inRes != nil {
		src = p.rsOut[:p.inRes.Process(m, p.rsOut)]
	}
	for len(src) > 0 {
		k := copy(p.block[p.nblk:], src)
		p.nblk += k
		src = src[k:]
		if p.nblk < p.frames {
			continue
		}
		p.nblk = 0
		t0 := p.clock()
		if p.proc != nil {
			p.proc.ProcessBuffer(p.done, p.block)
		} else {
			copy(p.done, p.block)
		}
		p.blocks.Add(1)
		now := p.clock()
		if d := now - t0; d > p.maxProcUs.Load() {
			p.maxProcUs.Store(d)
		}
		// Judge the buffer level as of the mic callback that delivered this
		// audio, not as of now: then a late worker wake-up does not look
		// like a level change (it is absorbed by the margin instead).
		ref := p.in.lastCallbackUs()
		if ref == 0 || ref > now || now-ref > 100_000 {
			ref = now // test source, or no callback yet
		}
		first := p.newBurst
		p.newBurst = false
		known := p.inputSettled()
		for _, s := range p.sinks {
			s.push(p.done, now, ref, first, known, p.burstUs, float64(p.frames)/p.rate*1e6)
		}
		emit(p.tap, p.done, p.rate)
	}
}

// noteDelivery tracks how the mic delivers audio: one block every 10 ms
// (built-in mics) or bursts, e.g. 20 ms at once every 20 ms (Bluetooth
// headsets). t is the time of the input callback that delivered it.
func (p *pipeline) noteDelivery(t int64) {
	if p.lastDelivUs != 0 && t-p.lastDelivUs < burstGapUs && t >= p.lastDelivUs {
		p.lastDelivUs = t // same burst
		return
	}
	if p.nBursts > 0 {
		// The median ignores radio hiccups (one late burst, then a
		// catch-up): the margin must follow the mic's rhythm, not them.
		d := float64(t - p.burstStart)
		copy(p.intervals[:], p.intervals[1:])
		p.intervals[len(p.intervals)-1] = d
		n := min(p.nBursts, len(p.intervals))
		p.burstUs = median(p.intervals[len(p.intervals)-n:])
		p.burstBits.Store(math.Float64bits(p.burstUs))
	}
	if p.nBursts == 0 {
		p.firstDeliv = t
	}
	p.nBursts++
	p.burstStart, p.lastDelivUs = t, t
	p.newBurst = true
}

// inputSettled: the output may start once the mic's rhythm is known. A
// Bluetooth headset's link often stalls once for 60-150 ms in its first few
// hundred milliseconds: for bursty mics, wait 1 s so that stall falls in
// the start-up silence instead of causing an underrun.
func (p *pipeline) inputSettled() bool {
	if p.nBursts < readyBursts {
		return false
	}
	blockUs := float64(p.frames) / p.rate * 1e6
	return p.burstUs < 1.5*blockUs || p.burstStart-p.firstDeliv >= settleUs
}

// level estimates how much audio is buffered, as if the consumer read
// continuously instead of one callback at a time. The raw fill drops by a
// whole callback at each read, and where the writer falls in that cycle
// slowly rotates with clock drift: controlling on the raw fill would see
// false jumps. Adding back the part of the next read that a continuous
// consumer would already have taken makes it smooth.
func (s *sink) level(now int64) float64 {
	t, cnt := s.ring.lastRead()
	fill := float64(s.ring.Len() - s.ring.pendingSkip())
	if cnt == 0 {
		return fill
	}
	frac := float64(now-t) / (float64(cnt) / s.rate * 1e6)
	return fill - float64(cnt)*min(max(frac, 0), 1)
}

// push resamples one processed block (48 kHz) to the device and writes it.
//
// Drift control. The two devices have their own clocks, so the ring level
// slowly drifts. Bluetooth mics also deliver in bursts (20 ms at once), so
// the level saw-tooths by a whole burst: that is jitter, not drift, and
// must not be "corrected". So:
//
//   - the level is measured just before each write, as of the mic callback
//     that delivered the audio (a late worker does not look like a change);
//   - only the lowest level of each window (>= 100 ms, >= 4 bursts) counts:
//     that is the safety margin right before a burst arrives. The median of
//     the last 5 minimums (one late burst is ignored) is smoothed over ~2 s;
//   - the target for that lowest level is the margin (7.5 ms) plus half of
//     the burst length beyond one block (Bluetooth: +5 ms);
//   - a PI controller (time constant 15 s, 1 ms dead band) sets the
//     resampler ratio, within +-1000 ppm, gliding at most 100 ppm/s: the
//     pitch change is inaudible and there is never a jump in the waveform.
//
// Exceptional cases: the start (aligned exactly on the target while the
// output still plays silence), the consumer stalling (over 100 ms too much:
// the excess is dropped with a 1 ms crossfade), and underruns (the input stopped for longer than
// the margin, e.g. a Bluetooth radio gap: 1 ms fade-out, the consumer
// waits, then restarts at the target with a 1 ms fade-in; the margin
// grows a little, up to 30 ms). When the headset then catches up with the
// audio it held back, the excess (> 5 ms) is dropped in one 1 ms
// crossfaded splice instead of being drained for many seconds.
func (s *sink) push(b []float32, now, ref int64, first, known bool, burstUs, blockUs float64) {
	if s.corr != s.want { // glide towards the controller's ratio
		d := maxSlew * blockUs / 1e6
		s.corr += min(max(s.want-s.corr, -d), d)
		s.res.SetStep(s.baseStep * (1 + s.corr))
		s.ppmBits.Store(math.Float64bits(s.corr * 1e6))
	}
	out := s.rbuf[:s.res.Process(b, s.rbuf)]
	if !s.ready {
		if !known {
			return // learn the mic's timing first; the device plays silence
		}
		s.ready = true
	}
	if burstUs > 1.5*blockUs && !s.burstyFloor {
		// Bursty (Bluetooth) mic: radio jitter is far larger than for a
		// built-in one; start with a wider margin instead of learning it
		// through glitches.
		s.burstyFloor = true
		if f := int(btMarginMs * s.rate / 1000); s.margin < f && !s.userMargin {
			s.margin = min(f, s.maxMarg)
		}
	}
	if u := s.ring.Underruns(); u != s.lastUnder {
		// The ring ran dry (e.g. a Bluetooth radio gap): the consumer
		// waits; widen the margin a little and start again below.
		s.lastUnder = u
		if s.margin < s.maxMarg {
			s.margin = min(s.margin+s.blk/2, s.maxMarg)
		}
		s.started = false
	}
	xtra := min(max(burstUs-blockUs, 0)/2, maxBurstXtra) * s.rate / 1e6
	s.target = float64(s.margin) + xtra
	if !s.started {
		// (Re)start exactly at the target, on a burst's first block (the
		// lowest point): the consumer drops the excess and starts playing
		// in the same callback, with a 1 ms fade-in.
		_, cnt := s.ring.lastRead()
		if l := float64(s.ring.Len() - s.ring.pendingSkip()); first && l >= s.target+float64(cnt) && !s.ring.Primed() {
			s.ring.requestStart(int(l-s.target), ref, s.rate)
			s.started = true
			s.est, s.avgLvl, s.nMins = s.target, s.target, 0
			s.bHas, s.bStart, s.lastUpd = false, now, now
		}
		s.ring.Write(out)
		return
	}
	if !s.ring.Primed() {
		s.ring.Write(out) // the start request is still pending
		return
	}
	lvl := s.level(now) + float64(now-ref)*s.rate/1e6
	if over := lvl - s.target - float64(10*s.blk) - 2*xtra; over > 0 && s.ring.pendingSkip() == 0 {
		// Over 100 ms too much: the consumer stalled. Drop the excess
		// with a 1 ms crossfade when it resumes.
		k := int(over) + 8*s.blk
		s.ring.requestSplice(k)
		s.corrections.Add(1)
		lvl -= float64(k)
		s.nMins, s.est = 0, s.target
	}
	if !s.bHas || lvl < s.bMin {
		s.bMin, s.bHas = lvl, true
	}
	if now-s.bStart >= int64(max(minWindowUs, 4*burstUs)) {
		s.control(s.bMin, float64(now-s.lastUpd)/1e6)
		s.bHas, s.bStart, s.lastUpd = false, now, now
	}
	s.avgLvl += 0.01 * (lvl - s.avgLvl)
	// Mean wait: the level saw-tooths up by one block per write, the raw
	// fill is half a consumer callback above it, and the resampler holds
	// back its half width.
	_, cnt := s.ring.lastRead()
	s.latFrames.Store(math.Float64bits(max(s.avgLvl, 0) + float64(len(out)+cnt)/2 + float64(s.res.half)/s.baseStep))
	s.ring.Write(out)
}

// control runs once per measurement window: it smooths the windows'
// lowest levels and updates the wanted resampler ratio (PI controller).
func (s *sink) control(winMin, dt float64) {
	if dt <= 0 {
		return
	}
	copy(s.mins[:], s.mins[1:])
	s.mins[len(s.mins)-1] = winMin
	s.nMins = min(s.nMins+1, len(s.mins))
	m := median(s.mins[len(s.mins)-s.nMins:])
	big := excessMs * s.rate / 1000
	last := s.mins[len(s.mins)-3:]
	settled := math.Abs(last[2]-last[1]) < float64(s.blk)/8 // the catch-up is over
	if ex := min(last[1], last[2]) - s.target; s.nMins >= 3 && ex > big && settled {
		// Far too much audio: not drift (that moves a few samples per
		// second) but a Bluetooth headset catching up after a radio gap.
		// Draining it at 1000 ppm would take many seconds: drop it at once
		// with a 1 ms crossfade instead (rare: only right after a dropout).
		s.ring.requestSplice(int(ex))
		s.corrections.Add(1)
		s.nMins, s.est = 0, s.target
		return
	}
	s.est += min(1, dt/estTau) * (m - s.est)
	e := s.est - s.target
	db := deadBandMs * s.rate / 1000
	switch {
	case e > db:
		e -= db
	case e < -db:
		e += db
	default:
		e = 0
	}
	// Plant: d(level)/dt = rate * (mismatch - corr). Critically damped
	// with time constant pllTau: kp = 2/(rate*tau), ki = 1/(rate*tau^2).
	kp := 2 / (s.rate * pllTau)
	ki := 1 / (s.rate * pllTau * pllTau)
	if math.Abs(e) < big { // the integral learns drift, not transients
		s.integ = min(max(s.integ+ki*e*dt, -maxCorr), maxCorr)
	}
	s.want = min(max(kp*e+s.integ, -maxCorr), maxCorr)
}

// median of up to 9 values, without allocating.
func median(v []float64) float64 {
	var a [9]float64
	n := copy(a[:], v)
	for i := 1; i < n; i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
	if n == 0 {
		return 0
	}
	return a[n/2]
}
