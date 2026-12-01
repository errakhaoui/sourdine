package audio

import (
	"errors"
	"math"
	"math/rand"
	"sync"
	"testing"
	"time"
)

// gain is a fake BufferProcessor.
type gain float32

func (g gain) ProcessBuffer(out, in []float32) {
	for i, v := range in {
		out[i] = v * float32(g)
	}
}

// rig drives a pipeline through the real C callback bodies (sw_produce /
// sw_consume), like the devices would, but with a simulated clock.
type rig struct {
	pl        *pipeline
	now       int64 // simulated microseconds
	workDelay int64 // worker wakes this long after the input callback
	inBuf     []float32
	outBuf    []float32
}

func newRig(proc BufferProcessor, inCh int, mix ChannelMix) *rig {
	r := &rig{pl: newPipeline(480, 48000, proc, inCh, mix)}
	r.pl.clock = func() int64 { return r.now }
	return r
}

// capture: one input-device callback (non-interleaved in[ch][frame]), then
// the worker drains it.
func (r *rig) capture(in [][]float32) {
	n, nch := len(in[0]), len(in)
	if cap(r.inBuf) < n*nch {
		r.inBuf = make([]float32, n*nch)
	}
	b := r.inBuf[:n*nch]
	for i := 0; i < n; i++ {
		for c := 0; c < nch; c++ {
			b[i*nch+c] = in[c][i]
		}
	}
	r.pl.in.produce(b, n, r.now)
	r.now += r.workDelay
	r.pl.drain()
	r.now -= r.workDelay
}

// play: one output-device callback for sink i into out[ch][frame].
func (r *rig) play(i int, out [][]float32) {
	n, nch := len(out[0]), len(out)
	if cap(r.outBuf) < n*nch {
		r.outBuf = make([]float32, n*nch)
	}
	b := r.outBuf[:n*nch]
	r.pl.sinks[i].ring.consume(b, n, r.now)
	for j := 0; j < n; j++ {
		for c := 0; c < nch; c++ {
			out[c][j] = b[j*nch+c]
		}
	}
}

type simResult struct {
	underruns, overruns, corrections uint64
	minLat, maxLat, meanLat          float64 // seconds, after warm-up
	maxFill                          int
	ppm                              float64 // resampler ratio correction at the end
}

// simulate drives the pipeline from two independent simulated clocks for
// `secs` seconds. The mic delivers 48 kHz in blocks of 480; the output
// device asks for blocks of outN at its own rate (really outRate as measured
// on the mic clock). The worker runs right after each mic callback, plus
// `workDelay` (Go scheduling) and random jitter.
//
// Each input sample's value is its own index, so every output sample tells
// exactly which input sample (or interpolation of two) it carries; from
// that we compute the true end-to-end latency.
func simulate(t *testing.T, inRate, outRate float64, outN int, secs float64, jitter, workJitter time.Duration) simResult {
	t.Helper()
	const n = 480
	r := newRig(gain(0.5), 1, MixFirstChannel)
	r.pl.addSink(48000, 2, 0)
	s := r.pl.sinks[0]
	rng := rand.New(rand.NewSource(1))
	jit := func() float64 { return rng.Float64() * jitter.Seconds() } // late only

	inBuf := [][]float32{make([]float32, n)}
	outBuf := [][]float32{make([]float32, outN), make([]float32, outN)} // 2-ch virtual device
	const phase0 = 0.0123
	tp, tc := float64(n)/inRate, phase0
	idx, m := 0, 0
	res := simResult{minLat: math.Inf(1)}
	var latSum float64
	var latN int
	var corrAtWarm, underAtWarm uint64
	warm := false
	for tp < secs || tc < secs {
		if tp <= tc {
			r.now = int64(tp * 1e6)
			for i := range inBuf[0] {
				inBuf[0][i] = float32(idx + i)
			}
			idx += n
			r.workDelay = int64(rng.Float64() * workJitter.Seconds() * 1e6)
			r.capture(inBuf)
			tp = float64(idx+n)/inRate + jit()
			continue
		}
		r.now = int64(tc * 1e6)
		if !warm && tc > 2 {
			warm, corrAtWarm, underAtWarm = true, s.corrections.Load(), s.ring.Underruns()
		}
		r.play(0, outBuf)
		for j, v := range outBuf[0] {
			if outBuf[1][j] != v {
				t.Fatalf("channels differ at %d: %v vs %v", j, v, outBuf[1][j])
			}
			if v == 0 {
				continue
			}
			src := float64(v) / 0.5
			captured := (src + 1) / inRate // sample exists once captured
			played := tc + float64(outN)/outRate + float64(j)/outRate
			lat := played - captured
			if tc > 2 {
				res.minLat = min(res.minLat, lat)
				res.maxLat = max(res.maxLat, lat)
				latSum += lat
				latN++
			}
		}
		res.maxFill = max(res.maxFill, s.ring.Len())
		m++
		// Jitter is around a fixed grid (a real clock does not random-walk).
		tc = phase0 + float64(m*outN)/outRate + jit()
	}
	res.meanLat = latSum / float64(latN)
	res.underruns = s.ring.Underruns() - underAtWarm
	res.overruns = s.ring.Overflows()
	res.corrections = s.corrections.Load() - corrAtWarm
	res.ppm = s.corr * 1e6
	return res
}

func TestPipelineClockDrift(t *testing.T) {
	cases := []struct {
		name            string
		inRate, outRate float64
		outN            int
		jitter          time.Duration // device callbacks late by up to this
		workJitter      time.Duration // worker wakes late by up to this
		maxMeanMs       float64
	}{
		{"out 480 faster 48000/48010", 48000, 48010, 480, 0, 0, 40},
		{"out 480 slower 48010/48000", 48010, 48000, 480, 0, 0, 40},
		{"out 128 faster 48000/48010", 48000, 48010, 128, 0, 0, 27},
		{"out 128 slower 48010/48000", 48010, 48000, 128, 0, 0, 27},
		{"out 480, 1ms callback jitter, 2ms worker jitter", 48000, 48010, 480, time.Millisecond, 2 * time.Millisecond, 41},
		{"out 480 500ppm, 1ms + 2ms jitter", 48000, 48024, 480, time.Millisecond, 2 * time.Millisecond, 41},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := simulate(t, c.inRate, c.outRate, c.outN, 60, c.jitter, c.workJitter)
			t.Logf("latency min/mean/max = %.1f/%.1f/%.1f ms, ratio %+.1f ppm, discontinuities=%d underruns=%d overruns=%d maxFill=%d",
				r.minLat*1000, r.meanLat*1000, r.maxLat*1000, r.ppm, r.corrections, r.underruns, r.overruns, r.maxFill)
			// The resampler must have learned the real clock mismatch
			// (48000 vs 48010: -208 ppm), with no sample dropped/repeated.
			want := (c.inRate/c.outRate - 1) * 1e6
			if math.Abs(r.ppm-want) > 0.1*math.Abs(want)+5 {
				t.Errorf("ratio correction %+.1f ppm, want about %+.1f", r.ppm, want)
			}
			if r.corrections != 0 {
				t.Errorf("discontinuous corrections = %d, want 0", r.corrections)
			}
			if r.overruns != 0 {
				t.Errorf("overruns = %d, want 0", r.overruns)
			}
			if r.underruns != 0 {
				t.Errorf("underruns after warm-up = %d, want 0", r.underruns)
			}
			if r.maxLat > c.maxMeanMs/1000+0.015 || r.meanLat > c.maxMeanMs/1000 || r.minLat < 0.005 {
				t.Errorf("latency out of bounds: min %.1f mean %.1f max %.1f ms",
					r.minLat*1000, r.meanLat*1000, r.maxLat*1000)
			}
			if r.maxFill > 4*480 {
				t.Errorf("ring fill reached %d samples", r.maxFill)
			}
		})
	}
}

// TestPipelineGain checks the processor really runs and the signal passes
// unchanged apart from it.
func TestPipelineGain(t *testing.T) {
	const n = 480
	r := newRig(gain(0.5), 1, MixFirstChannel)
	r.pl.addSink(48000, 1, 0)
	in := [][]float32{make([]float32, n)}
	out := [][]float32{make([]float32, n)}
	ph := 0
	var sumIn, sumOut float64
	for k := 0; k < 3000; k++ {
		for i := range in[0] {
			in[0][i] = float32(0.8 * math.Sin(2*math.Pi*440*float64(ph)/48000))
			ph++
		}
		r.now = int64(k) * 10_000
		r.capture(in)
		r.now += 5_000
		r.play(0, out)
		if k > 100 {
			for i := range out[0] {
				sumIn += float64(in[0][i] * in[0][i])
				sumOut += float64(out[0][i] * out[0][i])
			}
		}
	}
	if g := math.Sqrt(sumOut / sumIn); math.Abs(g-0.5) > 0.01 {
		t.Fatalf("rms gain = %.4f, want 0.5", g)
	}
	if u := r.pl.sinks[0].ring.Underruns(); u != 0 {
		t.Fatalf("underruns = %d", u)
	}
}

func TestChannelMapping(t *testing.T) {
	const n = 480
	for _, mix := range []ChannelMix{MixFirstChannel, MixAverage} {
		r := newRig(nil, 2, mix)
		r.pl.addSink(48000, 2, 1)
		in := [][]float32{make([]float32, n), make([]float32, n)}
		for i := 0; i < n; i++ {
			in[0][i] = 0.5
			in[1][i] = -0.1
		}
		out := [][]float32{make([]float32, n), make([]float32, n)}
		for k := 0; k < 20; k++ { // the output starts (1 ms fade-in) once the mic timing is known
			r.now = int64(k) * 10_000
			r.capture(in)
			r.now += 5_000
			r.play(0, out)
		}
		want := float32(0.5)
		if mix == MixAverage {
			want = 0.2
		}
		for ch := range out {
			for i, v := range out[ch] {
				if math.Abs(float64(v-want)) > 1e-6 {
					t.Fatalf("mix %d: out[%d][%d] = %v, want %v", mix, ch, i, v, want)
				}
			}
		}
	}
}

// TestPipelineResampledPaths: a 44.1 kHz mic, a 44.1 kHz output and a
// 48 kHz monitor (our own resamplers), callback sizes that do not match the
// 480 block.
func TestPipelineResampledPaths(t *testing.T) {
	r := newRig(gain(1), 1, MixFirstChannel)
	r.pl.setInputRate(44100)
	r.pl.addSink(44100, 1, 0)
	r.pl.addSink(48000, 2, 0)
	ph := 0
	var out44, out48 []float32
	o1 := [][]float32{make([]float32, 441)}
	o2 := [][]float32{make([]float32, 480), make([]float32, 480)}
	in := [][]float32{make([]float32, 441)}
	for k := 0; k < 300; k++ {
		for i := range in[0] {
			in[0][i] = float32(0.5 * math.Sin(2*math.Pi*1000*float64(ph)/44100))
			ph++
		}
		r.now = int64(k) * 10_000
		r.capture(in)
		r.now += 4_000 // outputs run 4 ms after the mic
		r.play(0, o1)
		r.play(1, o2)
		if k > 50 {
			out44 = append(out44, o1[0]...)
			out48 = append(out48, o2[0]...)
		}
	}
	for _, c := range []struct {
		x    []float32
		rate float64
	}{{out44, 44100}, {out48, 48000}} {
		amp, thd := fitSine(c.x, 1000/c.rate)
		if math.Abs(amp-0.5) > 0.01 || thd > -40 {
			t.Errorf("%v Hz path: amp %.3f THD+N %.1f dB", c.rate, amp, thd)
		}
		t.Logf("%v Hz path: amp %.4f THD+N %.1f dB", c.rate, amp, thd)
	}
	for i, s := range r.pl.sinks {
		if u := s.ring.Underruns(); u > 0 {
			t.Errorf("sink %d underruns: %d", i, u)
		}
	}
}

func TestPipelineNoAlloc(t *testing.T) {
	r := newRig(gain(0.5), 2, MixAverage)
	r.pl.setInputRate(16000)
	r.pl.addSink(48000, 2, 0)
	r.pl.addSink(44100, 1, 0)
	in := [][]float32{make([]float32, 160), make([]float32, 160)}
	o1 := [][]float32{make([]float32, 480), make([]float32, 480)}
	o2 := [][]float32{make([]float32, 441)}
	r.capture(in) // size the rig's own buffers
	r.play(0, o1)
	r.play(1, o2)
	allocs := testing.AllocsPerRun(500, func() {
		r.capture(in)
		r.play(0, o1)
		r.play(1, o2)
	})
	if allocs != 0 {
		t.Fatalf("processing path allocates %.1f times per cycle", allocs)
	}
}

// TestPipelineConcurrent runs device callbacks and the worker on real
// goroutines with wall clocks, for the race detector.
func TestPipelineConcurrent(t *testing.T) {
	pl := newPipeline(480, 48000, gain(0.5), 1, MixFirstChannel)
	s := pl.addSink(48000, 1, 0)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	run := func(f func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tk := time.NewTicker(time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-stop:
					return
				case <-tk.C:
					f()
				}
			}
		}()
	}
	in := make([]float32, 480)
	for i := range in {
		in[i] = 0.25
	}
	out := make([]float32, 480)
	bad := make(chan float32, 1)
	run(func() { pl.in.produce(in, 480, nowUs()) })
	run(func() { pl.in.wait(5); pl.drain() })
	run(func() {
		s.ring.consume(out, 480, nowUs())
		for _, v := range out {
			// 0 (dropout), 0.125 (signal) or a fade step in between: the
			// output fades in/out around dropouts instead of clicking.
			if v < 0 || v > 0.125 {
				select {
				case bad <- v:
				default:
				}
			}
		}
	})
	time.Sleep(300 * time.Millisecond)
	close(stop)
	wg.Wait()
	select {
	case v := <-bad:
		t.Fatalf("corrupted sample %v", v)
	default:
	}
}

func TestInputSilentDetection(t *testing.T) {
	r := newRig(nil, 1, MixFirstChannel)
	r.pl.addSink(48000, 1, 0)
	in := [][]float32{make([]float32, 480)}
	for k := 0; k < 99; k++ {
		r.capture(in)
	}
	if r.pl.inSilent.Load() {
		t.Fatal("silent too early")
	}
	r.capture(in)
	if !r.pl.inSilent.Load() {
		t.Fatal("1 s of digital zeros should flag InputSilent")
	}
	in[0][3] = 1e-6
	r.capture(in)
	if r.pl.inSilent.Load() {
		t.Fatal("flag should clear on signal")
	}
}

func TestResolveDevices(t *testing.T) {
	devs := []Device{
		{Name: "MacBook Pro Microphone", MaxInputChannels: 1, IsDefaultInput: true},
		{Name: "MacBook Pro Speakers", MaxOutputChannels: 2, IsDefaultOutput: true},
		{Name: "BlackHole 2ch", MaxInputChannels: 2, MaxOutputChannels: 2, IsVirtual: true},
	}
	in, out, _, err := resolveDevices(Config{}, devs, false)
	if err != nil || in.Name != "MacBook Pro Microphone" || out.Name != FeedName {
		t.Fatalf("defaults: %v %q %q", err, in.Name, out.Name)
	}
	_, _, _, err = resolveDevices(Config{InputDevice: "BlackHole 2ch"}, devs, false)
	if !errors.Is(err, ErrVirtualInput) {
		t.Fatalf("want virtual input error, got %v", err)
	}
	_, _, _, err = resolveDevices(Config{InputDevice: "BlackHole 2ch", OutputDevice: "BlackHole 2ch"}, devs, false)
	if !errors.Is(err, ErrFeedbackLoop) {
		t.Fatalf("want feedback loop error, got %v", err)
	}
	_, _, _, err = resolveDevices(Config{InputDevice: "BlackHole 2ch", OutputDevice: "MacBook Pro Speakers"}, devs, false)
	if !errors.Is(err, ErrVirtualInput) {
		t.Fatalf("want virtual input error, got %v", err)
	}
	_, _, _, err = resolveDevices(Config{InputDevice: "BlackHole 2ch", OutputDevice: "MacBook Pro Speakers", AllowVirtualInput: true}, devs, false)
	if err != nil {
		t.Fatalf("AllowVirtualInput: %v", err)
	}
	_, _, _, err = resolveDevices(Config{OutputDevice: "BlackHole 2ch", MonitorDevice: "BlackHole 2ch"}, devs, false)
	if !errors.Is(err, ErrSameDevice) {
		t.Fatalf("monitor == output: %v", err)
	}
	// No visible virtual device needed: the feed is found by UID in Start.
	_, out, _, err = resolveDevices(Config{}, devs[:2], false)
	if err != nil || out.Name != FeedName {
		t.Fatalf("feed by default: %v %q", err, out.Name)
	}
	// "Sourdine" (the virtual mic) is refused as input.
	devs = append(devs, Device{Name: MicName, MaxInputChannels: 1, IsVirtual: isVirtualName(MicName)})
	if _, _, _, err = resolveDevices(Config{InputDevice: MicName}, devs, false); !errors.Is(err, ErrVirtualInput) {
		t.Fatalf("Sourdine as input: %v", err)
	}
}
