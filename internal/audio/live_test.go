//go:build live

// Live smoke tests against real CoreAudio devices. Run with:
//
//	go test -tags live -v -run Live ./internal/audio/
//
// They never change system settings (default devices, volumes). Reading any
// input device (BlackHole included) is subject to macOS microphone privacy
// (TCC): a terminal without permission gets pure zeros or no callbacks. That
// is detected and reported as a skip, never a hang (everything has timeouts).
//
// Env knobs: SW_OUTN (engine output callback frames), SW_RECN (recorder
// callback frames, default 480), SW_INPROC=1 (record BlackHole inside the
// test process instead of a child process), SW_DUMP=path (save the recording).
package audio

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gordonklaus/portaudio"
)

const (
	liveRate = 48000
	bhName   = "BlackHole 2ch"
)

// recorder captures channel 0 of an input stream into a fixed buffer.
type recorder struct {
	buf       []float32
	n         atomic.Int64
	callbacks atomic.Int64
	firstSig  atomic.Int64 // unix ns at which the first loud sample was captured, -1 = none
	firstIdx  atomic.Int64 // buffer index of that sample
}

func newRecorder(secs float64) *recorder {
	r := &recorder{buf: make([]float32, int(secs*liveRate))}
	r.firstSig.Store(-1)
	return r
}

func (r *recorder) cb(in [][]float32) {
	r.callbacks.Add(1)
	now := time.Now().UnixNano()
	ch := in[0]
	pos := r.n.Load()
	for i, v := range ch {
		if r.firstSig.Load() < 0 && math.Abs(float64(v)) > 0.01 {
			// This sample was captured (len(ch)-i) samples before the callback.
			r.firstIdx.Store(pos)
			r.firstSig.Store(now - int64(float64(len(ch)-i)/liveRate*1e9))
		}
		if int(pos) < len(r.buf) {
			r.buf[pos] = v
			pos++
		}
	}
	r.n.Store(pos)
}

func startRecorder(name string, rec *recorder) (*portaudio.Stream, error) {
	info, err := findPA(name)
	if err != nil {
		return nil, err
	}
	prm := portaudio.LowLatencyParameters(info, nil)
	prm.Input.Channels = min(info.MaxInputChannels, 2)
	prm.SampleRate = liveRate
	prm.FramesPerBuffer = 480
	if n, _ := strconv.Atoi(os.Getenv("SW_RECN")); n > 0 {
		prm.FramesPerBuffer = n // emulate a meeting app's buffer size
	}
	var s *portaudio.Stream
	err = withTimeout(5*time.Second, func() (err error) {
		s, err = portaudio.OpenStream(prm, rec.cb)
		if err == nil {
			err = s.Start()
		}
		return err
	})
	return s, err
}

// TestLiveRecorderHelper is not a test: TestLiveBlackHoleLoopback runs it in
// a child process (like Zoom would be) to record BlackHole for 3 s.
func TestLiveRecorderHelper(t *testing.T) {
	out := os.Getenv("SW_REC_HELPER")
	if out == "" {
		t.Skip("helper process only")
	}
	if os.Getenv("SW_RAW_READER") != "" { // raw CoreAudio IOProc reader
		bufN, _ := strconv.Atoi(os.Getenv("SW_RECN"))
		r, err := startRawIO(bhName, false, bufN, 3)
		if err != nil {
			fmt.Println("ERROR", err)
			return
		}
		fmt.Println("READY")
		time.Sleep(3100 * time.Millisecond)
		r.stop()
		x := r.recording()
		rec := newRecorder(float64(len(x)) / liveRate)
		copy(rec.buf, x)
		rec.n.Store(int64(len(x)))
		cyc := r.cycles()
		rec.callbacks.Store(int64(len(cyc)))
		// Onset: first loud sample; its capture time from the IOProc's host
		// time (end of that cycle's buffer), converted to wall-clock ns.
		off := float64(time.Now().UnixNano()) - float64(nowUs())*1000
		pos := 0
		for _, c := range cyc {
			found := false
			for i := pos; i < pos+c.Frames && i < len(x); i++ {
				if math.Abs(float64(x[i])) > 0.01 {
					rec.firstIdx.Store(int64(i))
					rec.firstSig.Store(int64(c.HostNs + off - float64(pos+c.Frames-i)/liveRate*1e9))
					found = true
					break
				}
			}
			if found {
				break
			}
			pos += c.Frames
		}
		writeRecording(out, rec)
		cj, _ := json.Marshal(cyc)
		_ = os.WriteFile(out+".cyc.json", cj, 0o644)
		return
	}
	if err := Init(); err != nil {
		fmt.Println("ERROR", err)
		return
	}
	defer Terminate()
	rec := newRecorder(3)
	s, err := startRecorder(bhName, rec)
	if err != nil {
		fmt.Println("ERROR", err)
		return
	}
	fmt.Println("READY")
	time.Sleep(3100 * time.Millisecond)
	_ = closeStream(s)
	writeRecording(out, rec)
}

// File format: firstSig int64, firstIdx int64, callbacks int64, samples float32...
func writeRecording(path string, rec *recorder) {
	n := int(rec.n.Load())
	b := make([]byte, 24+4*n)
	binary.LittleEndian.PutUint64(b[0:], uint64(rec.firstSig.Load()))
	binary.LittleEndian.PutUint64(b[8:], uint64(rec.firstIdx.Load()))
	binary.LittleEndian.PutUint64(b[16:], uint64(rec.callbacks.Load()))
	for i, v := range rec.buf[:n] {
		binary.LittleEndian.PutUint32(b[24+4*i:], math.Float32bits(v))
	}
	_ = os.WriteFile(path, b, 0o644)
}

func readRecording(path string) (*recorder, error) {
	b, err := os.ReadFile(path)
	if err != nil || len(b) < 24 {
		return nil, fmt.Errorf("no recording: %v", err)
	}
	rec := newRecorder(float64(len(b)-24) / 4 / liveRate)
	rec.firstSig.Store(int64(binary.LittleEndian.Uint64(b[0:])))
	rec.firstIdx.Store(int64(binary.LittleEndian.Uint64(b[8:])))
	rec.callbacks.Store(int64(binary.LittleEndian.Uint64(b[16:])))
	for i := range rec.buf {
		rec.buf[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[24+4*i:]))
	}
	rec.n.Store(int64(len(rec.buf)))
	return rec, nil
}

func TestLiveBlackHoleLoopback(t *testing.T) {
	if err := Init(); err != nil {
		t.Skipf("PortAudio: %v", err)
	}
	defer Terminate()
	devs, err := ListDevices()
	if err != nil {
		t.Skip(err)
	}
	found := false
	for _, d := range devs {
		found = found || d.Name == bhName
	}
	if !found {
		t.Skip("BlackHole 2ch not installed")
	}

	// Reader: a child process by default, the way a meeting app reads the
	// virtual mic. SW_INPROC=1 records inside this process instead.
	var rec *recorder
	var finish func() error
	if os.Getenv("SW_INPROC") != "" {
		rec = newRecorder(3)
		rs, err := startRecorder(bhName, rec)
		if err != nil {
			t.Skipf("BLOCKED: cannot open %q for reading (TCC?): %v", bhName, err)
		}
		finish = func() error { return closeStream(rs) }
	} else {
		if os.Getenv("SW_PA_READER") == "" { // raw CoreAudio reader: no Go on its RT thread
			os.Setenv("SW_RAW_READER", "1")
			defer os.Unsetenv("SW_RAW_READER")
		}
		finish = startChildRecorder(t, &rec)
	}

	// The tone comes from a BufferProcessor that ignores its input: 300 ms
	// of silence, then 440 Hz at 0.3. The capture side is clocked by a real
	// microphone (CoreAudio real-time thread, its own clock: real drift),
	// or by a Go timer (SW_FAKESRC=1, or if no 48 kHz physical mic).
	sp := &sineProc{}
	e := NewEngine()
	cfg := Config{OutputDevice: bhName}
	cfg.OutputFramesPerBuffer, _ = strconv.Atoi(os.Getenv("SW_OUTN"))
	if os.Getenv("SW_FAKESRC") == "" {
		for _, d := range PhysicalInputs(devs) {
			if d.DefaultSampleRate == liveRate && !strings.Contains(strings.ToLower(d.Name), "airpods") {
				cfg.InputDevice = d.Name
				break
			}
		}
	}
	if cfg.InputDevice == "" {
		e.source = func(buf []float32) { clear(buf) }
	}
	t.Logf("capture clock: %q", cmp.Or(cfg.InputDevice, "Go timer (fake source)"))
	if err := e.Start(cfg, sp); err != nil {
		_ = finish()
		t.Fatalf("engine start: %v", err)
	}
	toneStart := &sp.toneStart
	engStart := time.Now()
	var mid EngineStats
	underAtTone := int64(-1)
	trace := ""
	for i := 0; i < 26; i++ {
		time.Sleep(50 * time.Millisecond)
		st := e.Stats()
		trace += fmt.Sprintf(" %d/%d/%.0f", st.Underruns, st.BufferedFrames, st.LatencyMs)
		if underAtTone < 0 && sp.toneStart.Load() != 0 {
			underAtTone = int64(st.Underruns)
		}
		if i == 21 {
			mid = st
		}
	}
	t.Logf("every 50 ms (underruns/buffered/latency ms):%s", trace)
	if pl := e.pl; pl != nil {
		el := time.Since(engStart).Seconds()
		t.Logf("output callbacks: %d in %.3f s = %.1f frames/s (48000 expected if no IO cycle was skipped)",
			pl.sinks[0].ring.Callbacks(), el, float64(pl.sinks[0].ring.Callbacks())*480/el)
	}
	t0 := time.Now()
	if err := e.Stop(); err != nil {
		t.Errorf("stop: %v", err)
	}
	t.Logf("Stop took %v", time.Since(t0).Round(time.Millisecond))
	t.Logf("engine stats @1.1s: %+v", mid)
	if e.Err() != nil {
		t.Errorf("async error: %v", e.Err())
	}
	if err := finish(); err != nil {
		t.Fatalf("recorder: %v", err)
	}

	n := int(rec.n.Load())
	cbs := rec.callbacks.Load()
	t.Logf("BlackHole input: %d callbacks, %d samples", cbs, n)
	if cbs == 0 {
		t.Skip("BLOCKED: BlackHole input stream never called back (microphone permission for this terminal?)")
	}
	x := rec.buf[:n]
	if path := os.Getenv("SW_DUMP"); path != "" {
		writeRecording(path, rec)
	}
	var peak float64
	for _, v := range x {
		peak = max(peak, math.Abs(float64(v)))
	}
	if peak == 0 {
		t.Skip("BLOCKED: BlackHole input returned pure digital zeros. macOS microphone privacy (TCC) " +
			"denies input to this terminal: grant it in System Settings > Privacy & Security > Microphone.")
	}
	fs := rec.firstSig.Load()
	if fs < 0 {
		t.Fatalf("input has data (peak %.4f) but the tone never arrived", peak)
	}
	onset := int(rec.firstIdx.Load())
	// Analyse 0.9 s of tone: the engine stops ~1 s after the tone starts,
	// and after a writer stops BlackHole replays stale ring content.
	toneEnd := min(n, onset+int(0.9*liveRate))
	// Dropouts: runs of >= 32 exact zeros inside the tone (a sine never
	// produces that). Seen as whole lost IO cycles in BlackHole's loopback.
	var gaps, gapSamples int
	for i := onset; i < toneEnd; {
		j := i
		for j < toneEnd && x[j] == 0 {
			j++
		}
		if j-i >= 32 {
			gaps++
			gapSamples += j - i
		}
		i = j + 1
	}
	// Per 10 ms block: is it a clean 440 Hz sine?
	var clean, blocks int
	var ampSum float64
	for i := onset + 480; i+480 <= toneEnd-480; i += 480 {
		blocks++
		amp, thd := fitSine(x[i:i+480], 440.0/liveRate)
		if thd < -40 {
			clean++
			ampSum += amp
		}
	}
	lat := time.Duration(fs - toneStart.Load())
	fin := mid
	t.Logf("C-side max wake delay %.1f ms", float64(e.pl.in.c.maxWakeUs)/1000)
	t.Logf("final: underruns %d (during tone: %d), overruns %d, corrections %d, max output callback gap %.1f ms, max worker delay %.1f ms",
		fin.Underruns, int64(fin.Underruns)-underAtTone, fin.Overruns, fin.DriftCorrections, fin.MaxCallbackGapMs, fin.MaxWorkerDelayMs)
	t.Logf("tone length %.0f ms; clean 440 Hz blocks: %d/%d; dropouts: %d (%.0f ms total)",
		float64(toneEnd-onset)/48, clean, blocks, gaps, float64(gapSamples)/48)
	t.Logf("onset latency source->BlackHole input (wall clock, ±5 ms): %v; engine estimate %.1f ms",
		lat.Round(100*time.Microsecond), mid.LatencyMs)
	if blocks < 50 {
		t.Logf("blocks %d", blocks)
		t.Fatalf("tone too short: %d blocks", blocks)
	}
	if gaps > 0 {
		t.Errorf("%d dropouts (%.0f ms) inside the tone", gaps, float64(gapSamples)/48)
	}
	if clean*100 < blocks*95 {
		t.Fatalf("tone did not arrive cleanly: %d/%d clean blocks", clean, blocks)
	}
	amp := ampSum / float64(clean)
	// The level depends on BlackHole's own volume controls (a system
	// setting we never touch), so only report it.
	t.Logf("received amplitude %.3f (sent 0.300 = %.1f dB)", amp, 20*math.Log10(amp/0.3))
}

// TestLiveMicCapture runs the real engine: default physical mic -> gain ->
// BlackHole 2ch, and reports whether the mic delivers sound to a CLI.
func TestLiveMicCapture(t *testing.T) {
	if err := Init(); err != nil {
		t.Skipf("PortAudio: %v", err)
	}
	defer Terminate()
	devs, err := ListDevices()
	if err != nil {
		t.Skip(err)
	}
	if _, ok := PickVirtualOutput(devs); !ok {
		t.Skip("no virtual output device")
	}
	if len(PhysicalInputs(devs)) == 0 {
		t.Skip("no physical microphone")
	}
	outN, _ := strconv.Atoi(os.Getenv("SW_OUTN"))
	e := NewEngine()
	if err := e.Start(Config{OutputFramesPerBuffer: outN}, gain(1)); err != nil {
		t.Skipf("engine start with the real mic failed (TCC?): %v", err)
	}
	var st EngineStats
	var peak float32
	var underrunsAt1s uint64
	for i := 0; i < 40; i++ {
		time.Sleep(100 * time.Millisecond)
		st = e.Stats()
		peak = max(peak, st.InputPeak)
		if i == 19 {
			underrunsAt1s = st.Underruns
		}
	}
	if err := e.Stop(); err != nil {
		t.Errorf("stop: %v", err)
	}
	t.Logf("mic run (4 s): %+v (max input peak %.5f)", st, peak)
	if e.Err() != nil {
		t.Errorf("async error: %v", e.Err())
	}
	if st.InputSilent || peak == 0 {
		t.Skipf("BLOCKED: mic %q delivered pure zeros: microphone permission (TCC) not granted to this terminal",
			st.InputDevice)
	}
	// A few underruns while the adaptive margin settles are expected
	// (Bluetooth mics deliver 20 ms bursts); none after that.
	if st.Underruns > underrunsAt1s {
		t.Errorf("underruns after warm-up: %d -> %d", underrunsAt1s, st.Underruns)
	}
}

// startChildRecorder records BlackHole for 3 s in a child process (the way
// a meeting app reads the virtual mic). finish waits and fills *recp.
func startChildRecorder(t *testing.T, recp **recorder) (finish func() error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rec.f32")
	lastChildRecording = path
	cmd := exec.Command(os.Args[0], "-test.run=^TestLiveRecorderHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "SW_REC_HELPER="+path)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ready := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if l := sc.Text(); l == "READY" || strings.HasPrefix(l, "ERROR") {
				ready <- l
			}
		}
	}()
	select {
	case l := <-ready:
		if l != "READY" {
			_ = cmd.Process.Kill()
			t.Skipf("BLOCKED: recorder process: %s", l)
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Skip("BLOCKED: recorder process did not start within 10 s (TCC prompt?)")
	}
	finish = func() error {
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			return fmt.Errorf("recorder process hung")
		}
		r, err := readRecording(path)
		*recp = r
		return err
	}
	return finish
}

// sineProc is a BufferProcessor that ignores its input and emits 30 blocks
// of silence then a 440 Hz sine at amplitude 0.3.
type sineProc struct {
	block, phase int
	toneStart    atomic.Int64 // unix ns of the first tone block
}

func (p *sineProc) ProcessBuffer(out, in []float32) {
	const silentBlocks = 30
	if p.block == silentBlocks {
		p.toneStart.Store(time.Now().UnixNano())
	}
	for i := range out {
		if p.block < silentBlocks {
			out[i] = 0
			continue
		}
		out[i] = float32(0.3 * math.Sin(2*math.Pi*440*float64(p.phase)/liveRate))
		p.phase++
	}
	p.block++
}

// TestLiveBarePortAudioWriter is a diagnostic without the engine: a bare
// PortAudio stream with a *Go* callback (the old design) writes a sine to
// BlackHole while a child process reads it. It reproduces the dropouts that
// Go code on the CoreAudio thread causes; it only logs. Compare with
// TestLiveRawDiag (SW_PAC_WRITER=1: same stream, C callback: no dropouts).
func TestLiveBarePortAudioWriter(t *testing.T) {
	if err := Init(); err != nil {
		t.Skip(err)
	}
	defer Terminate()
	if _, err := findPA(bhName); err != nil {
		t.Skip(err)
	}
	var rec *recorder
	finish := startChildRecorder(t, &rec)
	info, _ := findPA(bhName)
	n, _ := strconv.Atoi(os.Getenv("SW_OUTN"))
	n = cmp.Or(n, 480)
	ph := 0
	var maxGap, maxDur atomic.Int64
	last := time.Now()
	cb := func(out [][]float32) {
		t0 := time.Now()
		if g := int64(t0.Sub(last)); g > maxGap.Load() {
			maxGap.Store(g)
		}
		last = t0
		for i := range out[0] {
			v := float32(0.3 * math.Sin(2*math.Pi*440*float64(ph)/48000))
			ph++
			for _, ch := range out {
				ch[i] = v
			}
		}
		if d := int64(time.Since(t0)); d > maxDur.Load() {
			maxDur.Store(d)
		}
	}
	prm := portaudio.LowLatencyParameters(nil, info)
	prm.Output.Channels = 2
	prm.SampleRate = 48000
	prm.FramesPerBuffer = n
	s, err := portaudio.OpenStream(prm, cb)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	maxGap.Store(0)
	time.Sleep(2 * time.Second)
	s.Abort()
	s.Close()
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	t.Logf("max gap between callbacks %v, max callback duration %v", time.Duration(maxGap.Load()), time.Duration(maxDur.Load()))
	x := rec.buf[:rec.n.Load()]
	a, b, z := -1, 0, 0
	for i, v := range x {
		if v != 0 {
			if a < 0 {
				a = i
			}
			b = i
		}
	}
	for _, v := range x[max(a, 0):b] {
		if v == 0 {
			z++
		}
	}
	t.Logf("bare writer (%d frames): signal span %d..%d, exact zeros inside: %d (%.0f ms)",
		n, a, b, z, float64(z)/48)
}

var lastChildRecording string

// dropouts counts runs of >= 32 exact zeros between the first and last
// non-zero sample (a sine never produces that) and returns their count and
// total length in samples.
func dropouts(x []float32) (gaps, samples, span int) {
	a, b := -1, -1
	for i, v := range x {
		if v != 0 {
			if a < 0 {
				a = i
			}
			b = i
		}
	}
	if a < 0 {
		return 0, 0, 0
	}
	for i := a; i <= b; {
		j := i
		for j <= b && x[j] == 0 {
			j++
		}
		if j-i >= 32 {
			gaps++
			samples += j - i
		}
		i = j + 1
	}
	return gaps, samples, b - a
}

// closeStream aborts and closes a PortAudio (Go binding) stream with a timeout.
func closeStream(s *portaudio.Stream) error {
	return withTimeout(closeTimeout, func() error {
		_ = s.Abort()
		return s.Close()
	})
}
