// Command sw-e2e checks the real audio chain without a human:
//
//	real mic (clock only) -> engine -> [noisy speech WAV -> denoise.Suppressor]
//	                      -> BlackHole 2ch -> recorder (reads BlackHole input)
//
// The processor ignores the microphone and streams a noisy WAV through the
// real Suppressor; the same WAV is denoised offline by a second Suppressor.
// The recording is aligned with the offline result (cross-correlation) and
// compared: residual difference, dropped blocks, glitches, latency.
// It changes no system audio setting and no volume.
//
// When the two clocks differ, the engine follows the drift with a resampler
// whose ratio moves by a few ppm, so the recording is the offline result
// slowly and smoothly time-stretched (not bit-exact). The comparison
// therefore follows a sub-sample alignment track (one point per 250 ms,
// linear in between, the recording read with sinc interpolation): smooth
// drift costs nothing, while a dropped/repeated sample, a jump or silence
// shows up as a glitch block or a timeline shift. At a ratio of exactly 1
// (equal clocks) the track is an integer and the comparison bit-exact.
//
//	go run ./cmd/sw-e2e [-wav file.wav] [-mic name|bluetooth|builtin] [-out "BlackHole 2ch"]
//	go run ./cmd/sw-e2e -idle Sourdine   # exit 0 if no app uses the Sourdine mic, 1 if one does
package main

import (
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"sourdine/internal/audio"
	"sourdine/internal/denoise"
	"sourdine/internal/eval"
)

const (
	rate      = denoise.SampleRate
	block     = denoise.FrameSize
	padBlocks = 150 // 1.5 s of silence before and after the speech (a Bluetooth mic starts after 1 s)
)

// filePlayer is the engine's BufferProcessor: it ignores the mic and feeds
// the next part of the WAV through the real Suppressor, noting when each
// block left the processor.
type filePlayer struct {
	src    []float32
	pos    int
	chunk  []float32
	sup    *denoise.Suppressor
	emitUs []int64 // per processed block (preallocated)
	nb     int
}

func (f *filePlayer) ProcessBuffer(out, in []float32) {
	c := f.chunk[:len(out)]
	clear(c)
	if f.pos < len(f.src) {
		copy(c, f.src[f.pos:])
	}
	f.pos += len(out)
	f.sup.ProcessBuffer(out, c)
	if f.nb < len(f.emitUs) {
		f.emitUs[f.nb] = audio.NowMicros()
		f.nb++
	}
}

func main() {
	wavPath := flag.String("wav", "", "noisy 48 kHz mono WAV (default: one from eval-out/ or testdata/, else synthetic)")
	mic := flag.String("mic", "", "physical mic used as the capture clock (default: first 48 kHz physical input)")
	outDev := flag.String("out", "BlackHole 2ch", "virtual output device")
	outFrames := flag.Int("outframes", 0, "engine output callback frames (0 = engine default)")
	readDev := flag.String("read", "", `device read back like a meeting app (default: -out; use -out "" -read Sourdine for the Sourdine mic)`)
	idle := flag.String("idle", "", "only check that no app uses this device (exit 0 idle, 1 in use, 2 error)")
	dry := flag.Bool("dry", false, "only resolve -mic and print it (exit 4 when no such mic)")
	flag.Parse()
	if *idle != "" {
		used, err := audio.DeviceInUse(*idle)
		switch {
		case err != nil:
			fmt.Println("ERROR:", err)
			os.Exit(2)
		case used:
			fmt.Printf("%q is in use by an app\n", *idle)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if *readDev == "" {
		*readDev = *outDev
	}
	os.Exit(run(*wavPath, *mic, *outDev, *readDev, *outFrames, *dry))
}

func run(wavPath, mic, outDev, readDev string, outFrames int, dry bool) int {
	if dry {
		if err := audio.Init(); err != nil {
			fmt.Println("FAIL:", err)
			return 2
		}
		defer audio.Terminate()
		devs, err := audio.ListDevices()
		if err != nil {
			fmt.Println("FAIL:", err)
			return 2
		}
		name, code := pickMic(mic, devs)
		if code == 0 {
			fmt.Println(name)
		}
		return code
	}
	noisy, name, err := loadInput(wavPath)
	if err != nil {
		fmt.Println("FAIL: input:", err)
		return 2
	}
	pad := padBlocks * block
	src := make([]float32, pad+len(noisy)+pad)
	copy(src[pad:], noisy)
	src = src[:(len(src)/block)*block]

	// Offline reference: same input, fresh Suppressor, same block size.
	refP, err := denoise.NewRNNoise()
	if err != nil {
		fmt.Println("FAIL: denoiser:", err, "(run: bash scripts/fetch-model.sh)")
		return 2
	}
	refSup := denoise.NewSuppressor(refP)
	ref := make([]float32, len(src))
	for i := 0; i+block <= len(src); i += block {
		refSup.ProcessBuffer(ref[i:i+block], src[i:i+block])
	}
	_ = refSup.Close()

	if err := audio.Init(); err != nil {
		fmt.Println("FAIL:", err)
		return 2
	}
	defer audio.Terminate()
	devs, err := audio.ListDevices()
	if err != nil {
		fmt.Println("FAIL:", err)
		return 2
	}
	mic, code := pickMic(mic, devs)
	if code != 0 {
		return code
	}
	if mic == "" {
		fmt.Println("FAIL: no physical 48 kHz microphone to use as the capture clock (use -mic)")
		return 2
	}

	p, err := denoise.NewRNNoise()
	if err != nil {
		fmt.Println("FAIL: denoiser:", err)
		return 2
	}
	sup := denoise.NewSuppressor(p)
	defer sup.Close()
	fp := &filePlayer{src: src, chunk: make([]float32, 8192), sup: sup, emitUs: make([]int64, len(src)/block+1000)}

	secs := float64(len(src))/rate + 1.5
	rec, err := audio.StartRecorder(readDev, secs+2)
	if err != nil {
		fmt.Println("FAIL: recorder:", err)
		return 2
	}
	e := audio.NewEngine()
	if err := e.Start(audio.Config{InputDevice: mic, OutputDevice: outDev, OutputFramesPerBuffer: outFrames}, fp); err != nil {
		_, _ = rec.Stop()
		fmt.Println("FAIL: engine:", err)
		return 2
	}
	fmt.Printf("sw-e2e: %q (%.1f s) through RNNoise, clock %q -> %q, reading %q back\n",
		name, float64(len(noisy))/rate, mic, outDev, readDev)
	deadline := time.Now().Add(time.Duration(secs * float64(time.Second)))
	for time.Now().Before(deadline) && e.Stats().Running {
		time.Sleep(100 * time.Millisecond)
	}
	st := e.Stats()
	stopErr := e.Stop()
	time.Sleep(100 * time.Millisecond)
	recorded, recErr := rec.Stop()
	if e.Err() != nil {
		fmt.Println("FAIL: engine error:", e.Err())
		return 1
	}
	if stopErr != nil || recErr != nil {
		fmt.Println("warning: stop:", stopErr, recErr)
	}
	if rec.Callbacks() == 0 {
		fmt.Println("BLOCKED: BlackHole input never called back (microphone permission for this terminal?)")
		return 3
	}
	if allZero(recorded) {
		fmt.Println("BLOCKED: BlackHole input is pure digital zeros: grant microphone access to this terminal (System Settings > Privacy & Security > Microphone)")
		return 3
	}
	return analyse(ref, recorded, pad, len(noisy), fp, rec, st, sup.LatencySamples())
}

// comparison is the recording checked against the offline result.
type comparison struct {
	lag                       int // coarse alignment
	lo, hi                    int // compared region (reference indices)
	lagAt                     func(i int) float64
	gain, resDB               float64
	glitches, dropped, shifts int
	blocks                    int
	moved                     float64 // how far the alignment drifted (samples)
}

func compare(ref, rec []float32, lo, hi int, verbose bool) (comparison, error) {
	ref64, rec64 := f64(ref), f64(rec)
	c := comparison{lo: lo}
	lag := eval.EstimateLag(ref64, rec64, 3*rate)
	c.lag = lag
	// Region: the speech part of the reference, where the recording exists.
	hi = min(hi, len(rec)-lag-sincHalf-2)
	if lag < 0 || hi-lo < rate {
		return c, fmt.Errorf("could not align the recording (lag %d, overlap %d samples)", lag, hi-lo)
	}
	// Alignment track: one sub-sample lag per 250 ms window. The engine's
	// drift resampler moves it slowly and smoothly; a dropout or a
	// dropped/repeated block makes it jump. A jump not explained by the
	// trend of the previous windows is a timeline shift.
	const win, search = rate / 4, rate / 20
	var centers, lags []float64
	prev := float64(lag)
	for a := lo; a+win/2 < hi; a += win {
		b := min(a+win, hi)
		trend := prev
		if k := len(lags); k >= 2 {
			trend = 2*lags[k-1] - lags[k-2]
		}
		ip := int(math.Round(prev))
		l := trend
		var energy float64
		for _, v := range ref64[a:b] {
			energy += v * v
		}
		// Quiet windows correlate ambiguously: they follow the trend.
		if s0, s1 := a+ip-search, b+ip+search; s0 >= 0 && s1 <= len(rec64) && energy/float64(b-a) > 1e-7 {
			cl := eval.EstimateLag(ref64[a:b], rec64[s0:s1], 2*search) + ip - search
			best := math.Inf(1)
			for _, cand := range []float64{trend, prev, float64(cl)} {
				x := refineLag(ref64[a:b], rec64, a, cand)
				if m := misfitAt(ref64[a:b], rec64, a, x); m < best {
					best, l = m, x
				}
			}
		}
		centers = append(centers, float64(a+b)/2)
		lags = append(lags, l)
		prev = l
	}
	// A dropout or a dropped block makes the timeline jump: split the
	// track there (each jump is one timeline shift) and treat each
	// segment on its own.
	seg := make([]int, len(lags)) // segment number per window
	for k := 1; k < len(lags); k++ {
		seg[k] = seg[k-1]
		// Expected step: the median step of the neighbours (smooth drift).
		var d []float64
		for j := max(k-4, 1); j <= min(k+4, len(lags)-1); j++ {
			if j != k {
				d = append(d, lags[j]-lags[j-1])
			}
		}
		sort.Float64s(d)
		exp := 0.0
		if len(d) > 0 {
			exp = d[len(d)/2]
		}
		if math.Abs(lags[k]-lags[k-1]-exp) > 3 {
			seg[k]++
			c.shifts++
		}
	}
	segRange := func(k, r int) (int, int) {
		k0, k1 := max(k-r, 0), min(k+r, len(lags)-1)
		for seg[k0] != seg[k] {
			k0++
		}
		for seg[k1] != seg[k] {
			k1--
		}
		return k0, k1
	}
	// Second pass: within a window the lag moves (150 ppm: 1.8 samples in
	// 250 ms) and speech energy is uneven, which biases a constant-lag fit.
	// Refit each window with the local slope from its neighbours.
	pass2 := make([]float64, len(lags))
	for k := range lags {
		pass2[k] = lags[k]
		k0, k1 := segRange(k, 1)
		if k1 == k0 {
			continue
		}
		slope := (lags[k1] - lags[k0]) / (centers[k1] - centers[k0])
		a := int(centers[k]) - win/2
		b := min(a+win, hi)
		if slope != 0 && a >= lo {
			pass2[k] = refineSlope(ref64[a:b], rec64, a, lags[k], slope)
		}
	}
	lags = pass2
	// Drift is smooth: a local quadratic fit over +-3 windows (1.75 s)
	// removes estimation noise.
	smooth := make([]float64, len(lags))
	for k := range lags {
		k0, k1 := segRange(k, 3)
		xs := make([]float64, 0, 7)
		for j := k0; j <= k1; j++ {
			xs = append(xs, (centers[j]-centers[k])/rate)
		}
		smooth[k] = quadAt0(xs, lags[k0:k1+1])
		if lags[k] == math.Round(lags[k]) && math.Abs(smooth[k]-lags[k]) < 0.01 {
			smooth[k] = lags[k] // keep bit-exact integer stretches exact
		}
	}
	lags = smooth
	lagAt := func(i int) float64 { // linear between window centres, extrapolated at the ends
		x := float64(i)
		if len(centers) == 1 {
			return lags[0]
		}
		k := sort.SearchFloat64s(centers, x)
		k = min(max(k, 1), len(centers)-1)
		t := (x - centers[k-1]) / (centers[k] - centers[k-1])
		return lags[k-1] + t*(lags[k]-lags[k-1])
	}
	c.lagAt = lagAt
	hi = min(hi, len(rec)-int(math.Ceil(lagAt(hi)))-sincHalf-2)
	c.hi = hi
	recAt := func(i int) float64 { return interp(rec64, float64(i)+lagAt(i)) }
	var rr, rf float64
	for i := lo; i < hi; i++ {
		rr += recAt(i) * ref64[i]
		rf += ref64[i] * ref64[i]
	}
	g := rr / rf
	c.gain = g
	var res, sig float64
	for b := lo; b+block <= hi; b += block {
		var bs, br float64
		zeros := 0
		for i := b; i < b+block; i++ {
			y := recAt(i)
			d := y - g*ref64[i]
			bs += g * ref64[i] * g * ref64[i]
			br += d * d
			if rec64[i+int(math.Round(lagAt(i)))] == 0 && ref64[i] != 0 { // silence where the reference has sound
				zeros++
			} else {
				zeros = 0
			}
			if zeros == 32 {
				c.dropped++
			}
		}
		res += br
		sig += bs
		c.blocks++
		// A glitch: this 10 ms differs clearly from the offline result.
		if bs/block > 1e-8 && br > bs*0.01 { // residual above -20 dB in a non-silent block
			c.glitches++
			if verbose && c.glitches <= 5 {
				fmt.Printf("  glitch at %.2f s (block residual %.1f dB)\n", float64(b)/rate, 10*math.Log10(br/bs))
			}
		}
	}
	c.resDB = 10 * math.Log10(res/sig)
	minL, maxL := lags[0], lags[0]
	for _, l := range lags {
		minL, maxL = min(minL, l), max(maxL, l)
	}
	c.moved = maxL - minL
	return c, nil
}

func analyse(ref, rec []float32, pad, n int, fp *filePlayer, r *audio.Recorder, st audio.EngineStats, supLat int) int {
	c, err := compare(ref, rec, pad, pad+n, true)
	if err != nil {
		fmt.Println("FAIL:", err)
		return 1
	}
	hi, lagAt, g, resDB := c.hi, c.lagAt, c.gain, c.resDB
	dropped, glitches, shifts, blocks := c.dropped, c.glitches, c.shifts, c.blocks

	// Latency: processor output -> BlackHole input, per block, median.
	var lats []float64
	for j := pad / block; j < (pad+n)/block && j < fp.nb; j++ {
		if j*block >= hi {
			break
		}
		c := r.CaptureTime(j*block + int(math.Round(lagAt(j*block))))
		if c > 0 {
			lats = append(lats, float64(c-fp.emitUs[j])/1000)
		}
	}
	sort.Float64s(lats)
	med := math.NaN()
	if len(lats) > 0 {
		med = lats[len(lats)/2]
	}
	denoiseMs := float64(supLat) / rate * 1000
	total := st.InputLatencyMs + float64(block)/rate*1000 + denoiseMs + med

	exact := "bit-exact"
	if !math.IsInf(resDB, -1) {
		exact = fmt.Sprintf("%.1f dB", resDB)
	}
	fmt.Printf("  alignment lag      %d samples (moved %.2f samples over the run), level %.1f dB vs offline\n", c.lag, c.moved, 20*math.Log10(g))
	fmt.Printf("  residual vs offline %s over %d blocks of 10 ms\n", exact, blocks)
	fmt.Printf("  dropped blocks     %d   glitch blocks %d   timeline shifts %d   engine underruns %d, overruns %d, discontinuities %d\n",
		dropped, glitches, shifts, st.Underruns, st.Overruns, st.DriftCorrections)
	fmt.Printf("  drift              resampler ratio %+.1f ppm, mic delivers every %.1f ms\n", st.DriftPPM, st.InputBurstMs)
	fmt.Printf("  worker             max wake delay %.1f ms, max processing %.1f ms, max output callback gap %.1f ms\n",
		st.MaxWorkerDelayMs, st.MaxProcessMs, st.MaxCallbackGapMs)
	fmt.Printf("  latency            processor -> read-back: median %.1f ms (min %.1f, max %.1f)\n",
		med, lats[0], lats[len(lats)-1])
	fmt.Printf("                     + denoiser %.0f ms + mic block 10 ms + mic input (CoreAudio) %.1f ms = %.0f ms mic-to-virtual-mic\n",
		denoiseMs, st.InputLatencyMs, total)
	fmt.Printf("                     added by Sourdine (without the mic's own latency): %.0f ms\n", total-st.InputLatencyMs)

	var fails []string
	if dropped > 0 {
		fails = append(fails, fmt.Sprintf("%d dropped blocks", dropped))
	}
	if glitches > 0 {
		fails = append(fails, fmt.Sprintf("%d glitch blocks", glitches))
	}
	if resDB > -40 {
		fails = append(fails, fmt.Sprintf("residual %.1f dB > -40 dB", resDB))
	}
	if shifts > 0 {
		fails = append(fails, fmt.Sprintf("%d timeline shifts", shifts))
	}
	if st.Underruns > 0 {
		fails = append(fails, fmt.Sprintf("%d underruns", st.Underruns))
	}
	// A mic that delivers 20 ms at once (Bluetooth) needs that much more
	// buffer: the limit grows by the burst beyond 10 ms, plus 20 ms of radio margin.
	lim := 20 + max(st.InputBurstMs-10, 0)
	if st.InputBurstMs > 15 {
		lim += 20 // bursty (Bluetooth) mics get a wider jitter margin
	}
	if med > lim {
		fails = append(fails, fmt.Sprintf("engine path latency %.1f ms > %.0f ms", med, lim))
	}
	if len(fails) > 0 {
		fmt.Println("FAIL:", strings.Join(fails, ", "))
		return 1
	}
	if exact == "bit-exact" {
		fmt.Println("PASS: the virtual mic carries exactly the offline-denoised audio, no dropouts or glitches")
	} else {
		fmt.Println("PASS: the virtual mic carries the offline-denoised audio, smoothly resampled for clock drift, no dropouts or glitches")
	}
	return 0
}

const sincHalf = 16 // analysis interpolator: 32 taps

// interp reads x at a fractional position with a Kaiser-windowed sinc
// (exact at integer positions).
func interp(x []float64, pos float64) float64 {
	i := math.Floor(pos)
	f := pos - i
	k := int(i)
	if f == 0 {
		if k >= 0 && k < len(x) {
			return x[k]
		}
		return 0
	}
	if k-sincHalf+1 < 0 || k+sincHalf >= len(x) {
		return 0
	}
	fp := f * sincPhases
	p := int(fp)
	a := fp - float64(p)
	k0, k1 := sincTable[p], sincTable[min(p+1, sincPhases)]
	var s0, s1 float64
	for j := 0; j < 2*sincHalf; j++ {
		v := x[k-sincHalf+1+j]
		s0 += v * k0[j]
		s1 += v * k1[j]
	}
	return s0 + a*(s1-s0)
}

const sincPhases = 1024

// sincTable[p][j]: weight of x[k-sincHalf+1+j] for fraction p/sincPhases.
var sincTable = func() [][2 * sincHalf]float64 {
	t := make([][2 * sincHalf]float64, sincPhases+1)
	for p := range t {
		f := float64(p) / sincPhases
		var sum float64
		for j := 0; j < 2*sincHalf; j++ {
			d := float64(j-sincHalf+1) - f
			u := d / sincHalf
			v := bessel0(8.6*math.Sqrt(max(0, 1-u*u))) * sincF(d)
			t[p][j] = v
			sum += v
		}
		for j := range t[p] {
			t[p][j] /= sum
		}
	}
	return t
}()

func sincF(x float64) float64 {
	if x == 0 {
		return 1
	}
	return math.Sin(math.Pi*x) / (math.Pi * x)
}

func bessel0(x float64) float64 {
	sum, term := 1.0, 1.0
	for k := 1; k < 40; k++ {
		term *= (x / (2 * float64(k))) * (x / (2 * float64(k)))
		sum += term
	}
	return sum
}

// quadAt0 fits y = a + b x + c x^2 (least squares; a line or a mean when
// there are too few points) and returns a.
func quadAt0(x, y []float64) float64 {
	n := len(x)
	if n < 4 {
		var m float64
		for _, v := range y {
			m += v
		}
		return m / float64(n)
	}
	var s [5]float64 // sums of x^0..x^4
	var t [3]float64 // sums of y x^0..x^2
	for i := range x {
		p := 1.0
		for k := 0; k < 5; k++ {
			s[k] += p
			if k < 3 {
				t[k] += y[i] * p
			}
			p *= x[i]
		}
	}
	m := [3][3]float64{{s[0], s[1], s[2]}, {s[1], s[2], s[3]}, {s[2], s[3], s[4]}}
	det := func(m [3][3]float64) float64 {
		return m[0][0]*(m[1][1]*m[2][2]-m[1][2]*m[2][1]) - m[0][1]*(m[1][0]*m[2][2]-m[1][2]*m[2][0]) + m[0][2]*(m[1][0]*m[2][1]-m[1][1]*m[2][0])
	}
	d := det(m)
	if d == 0 {
		return y[len(y)/2]
	}
	m0 := m
	for r := 0; r < 3; r++ {
		m0[r][0] = t[r]
	}
	return det(m0) / d // Cramer's rule for a
}

// misfitAt is the residual energy of the window ref (starting at a) against
// the recording read at lag l (+ slope per sample from the window centre),
// after the best gain.
func misfitAt(ref, rec []float64, a int, l float64) float64 { return misfitSlope(ref, rec, a, l, 0) }

func misfitSlope(ref, rec []float64, a int, l, slope float64) float64 {
	y := make([]float64, len(ref))
	c := float64(len(ref)) / 2
	for i := range ref {
		y[i] = interp(rec, float64(a+i)+l+slope*(float64(i)-c))
	}
	return misfit(ref, y)
}

// refineLag finds the sub-sample lag near l0 that fits the window best
// (an exact integer when the recording is bit-exact).
func refineLag(ref, rec []float64, a int, l0 float64) float64 { return refineSlope(ref, rec, a, l0, 0) }

func refineSlope(ref, rec []float64, a int, l0, slope float64) float64 {
	var energy float64
	for _, v := range ref {
		energy += v * v
	}
	if r := math.Round(l0); slope == 0 && misfitAt(ref, rec, a, r) <= 1e-12*energy { // bit-exact at this integer lag
		return r
	}
	f := func(l float64) float64 { return misfitSlope(ref, rec, a, l, slope) }
	e0 := f(l0)
	lo, hi := l0-1.5, l0+1.5 // golden-section search
	const gr = 0.6180339887498949
	x1, x2 := hi-gr*(hi-lo), lo+gr*(hi-lo)
	f1, f2 := f(x1), f(x2)
	for k := 0; k < 30; k++ {
		if f1 < f2 {
			hi, x2, f2 = x2, x1, f1
			x1 = hi - gr*(hi-lo)
			f1 = f(x1)
		} else {
			lo, x1, f1 = x1, x2, f2
			x2 = lo + gr*(hi-lo)
			f2 = f(x2)
		}
	}
	if best := (lo + hi) / 2; f(best) < e0 {
		return best
	}
	return l0
}

// pickMic resolves -mic: a name, "bluetooth" or "builtin" (first physical
// mic of that kind), or "" (first 48 kHz physical mic). Exit code 4 when
// there is no such mic (the caller skips).
func pickMic(mic string, devs []audio.Device) (string, int) {
	switch mic {
	case "bluetooth", "builtin":
		want := mic == "bluetooth"
		for _, d := range audio.PhysicalInputs(devs) {
			if d.IsBluetooth == want && (want || d.DefaultSampleRate == rate) {
				return d.Name, 0
			}
		}
		fmt.Printf("SKIP: no %s microphone connected\n", map[bool]string{true: "Bluetooth", false: "built-in"}[want])
		return "", 4
	case "":
		for _, d := range audio.PhysicalInputs(devs) {
			if d.DefaultSampleRate == rate {
				return d.Name, 0
			}
		}
	}
	return mic, 0
}

// loadInput finds a noisy 48 kHz WAV, or synthesizes speech-like + noise.
func loadInput(path string) ([]float32, string, error) {
	if path == "" {
		for _, pat := range []string{"eval-out/wav/babble_10dB_*/noisy.wav", "eval-out/wav/*/noisy.wav", "testdata/generated/speech/*.wav"} {
			if m, _ := filepath.Glob(pat); len(m) > 0 {
				path = m[0]
				break
			}
		}
	}
	if path != "" {
		x, r, err := eval.ReadWAV(path)
		if err != nil {
			return nil, "", err
		}
		if r != rate {
			return nil, "", fmt.Errorf("%s is %d Hz, need %d", path, r, rate)
		}
		return x, path, nil
	}
	return synth(6 * rate), "synthetic speech-like + noise", nil
}

// synth: vowel-like harmonic bursts with a moving pitch, plus pink-ish noise.
func synth(n int) []float32 {
	x := make([]float32, n)
	rng := eval.NewRNG(7)
	var b0, b1 float64
	ph := 0.0
	for i := range x {
		t := float64(i) / rate
		env := math.Max(0, math.Sin(2*math.Pi*2.5*t)) // syllables
		f0 := 140 + 30*math.Sin(2*math.Pi*0.7*t)
		ph += 2 * math.Pi * f0 / rate
		v := 0.0
		for h := 1; h <= 12; h++ {
			v += math.Sin(float64(h)*ph) / float64(h)
		}
		w := rng.NormFloat64()
		b0 = 0.99*b0 + 0.1*w
		b1 = 0.6*b1 + 0.4*b0
		x[i] = float32(0.25*env*v + 0.03*b1)
	}
	return x
}

func f64(x []float32) []float64 {
	y := make([]float64, len(x))
	for i, v := range x {
		y[i] = float64(v)
	}
	return y
}

func allZero(x []float32) bool {
	for _, v := range x {
		if v != 0 {
			return false
		}
	}
	return true
}

// misfit is the residual energy after the best gain: |y - g*x|^2.
func misfit(x, y []float64) float64 {
	n := min(len(x), len(y))
	var xy, xx, yy float64
	for i := 0; i < n; i++ {
		xy += x[i] * y[i]
		xx += x[i] * x[i]
		yy += y[i] * y[i]
	}
	if xx == 0 {
		return yy
	}
	return yy - xy*xy/xx
}
