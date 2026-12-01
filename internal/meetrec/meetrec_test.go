package meetrec

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sourdine/internal/audio"
	"sourdine/internal/meeting"
)

// ---- ring -------------------------------------------------------------------

func TestMicRingBasics(t *testing.T) {
	m := newMicRing(1000) // rounds up to 1024
	if len(m.buf) != 1024 {
		t.Fatalf("cap %d", len(m.buf))
	}
	p := make([]float32, 600)
	for i := range p {
		p[i] = float32(i)
	}
	m.WriteProcessed(p, 48000)
	m.WriteProcessed(p, 48000) // 176 do not fit
	if d := m.Dropped(); d != 176 {
		t.Fatalf("dropped %d, want 176", d)
	}
	if m.Rate() != 48000 {
		t.Fatalf("rate %v", m.Rate())
	}
	out := make([]float32, 2000)
	if n := m.Read(out); n != 1024 || out[599] != 599 || out[600] != 0 || out[1023] != 423 {
		t.Fatalf("read %d: %v %v %v", n, out[599], out[600], out[1023])
	}
	if m.Read(out) != 0 {
		t.Fatal("not empty")
	}
}

func TestMicRingNoAlloc(t *testing.T) {
	m := newMicRing(1 << 16)
	p := make([]float32, 480)
	out := make([]float32, 480)
	var s audio.Sink = m
	allocs := testing.AllocsPerRun(1000, func() {
		s.WriteProcessed(p, 48000)
		m.Read(out)
	})
	if allocs != 0 {
		t.Fatalf("WriteProcessed allocates %.1f times", allocs)
	}
}

// TestMicRingConcurrent: real producer/consumer goroutines (-race), plus a
// second producer now and then (engine restart overlap): every sample read
// is in order per producer and nothing is invented.
func TestMicRingConcurrent(t *testing.T) {
	m := newMicRing(4096)
	const blocks = 5000
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		p := make([]float32, 480)
		for b := 0; b < blocks; b++ {
			for i := range p {
				p[i] = float32(b*480 + i + 1)
			}
			m.WriteProcessed(p, 48000)
		}
	}()
	go func() { // intruder: values < 0
		defer wg.Done()
		p := make([]float32, 480)
		for b := 0; b < 200; b++ {
			for i := range p {
				p[i] = -float32(b*480 + i + 1)
			}
			m.WriteProcessed(p, 48000)
			time.Sleep(50 * time.Microsecond)
		}
	}()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	out := make([]float32, 1000)
	var lastPos, lastNeg float32
	got := 0
	for finished := false; ; {
		select {
		case <-done:
			finished = true
		default:
		}
		n := m.Read(out)
		for _, v := range out[:n] {
			switch {
			case v > 0:
				if v <= lastPos {
					t.Fatalf("producer 1 out of order: %v after %v", v, lastPos)
				}
				lastPos = v
			case v < 0:
				if v >= lastNeg {
					t.Fatalf("producer 2 out of order: %v after %v", v, lastNeg)
				}
				lastNeg = v
			default:
				t.Fatal("invented sample")
			}
		}
		got += n
		if finished && n == 0 {
			break
		}
	}
	if uint64(got)+m.Dropped() != blocks*480+200*480 {
		t.Fatalf("read %d + dropped %d != written %d", got, m.Dropped(), blocks*480+200*480)
	}
}

// ---- WAV --------------------------------------------------------------------

func headerSizes(t *testing.T, path string) (riff, data uint32, size int64) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return binary.LittleEndian.Uint32(b[4:]), binary.LittleEndian.Uint32(b[40:]), int64(len(b))
}

func TestWAVRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.wav")
	w, err := createWAV(path, 16000)
	if err != nil {
		t.Fatal(err)
	}
	in := []float32{0, 0.5, -0.5, 1, -1, 2, -2, float32(math.NaN())}
	if err := w.WriteFloat(in); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteSilence(40000); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	riff, data, size := headerSizes(t, path)
	if size != 44+2*40008 || int64(data) != size-44 || int64(riff) != size-8 {
		t.Fatalf("riff %d data %d size %d", riff, data, size)
	}
	got, rate, err := ReadWAV(path)
	if err != nil || rate != 16000 || len(got) != 40008 {
		t.Fatalf("read: %v rate %d n %d", err, rate, len(got))
	}
	want := []float32{0, 0.5, -0.5, 1, -1, 1, -1, 0}
	for i, v := range want {
		if math.Abs(float64(got[i]-v)) > 1.0/16384 {
			t.Fatalf("[%d] = %v, want %v", i, got[i], v)
		}
	}
	for _, v := range got[8:] {
		if v != 0 {
			t.Fatal("silence is not zero")
		}
	}
}

// TestWAVCrashSafe: while recording, the header is rewritten periodically,
// so a file abandoned without Close (crash) is still a valid WAV.
func TestWAVCrashSafe(t *testing.T) {
	old := headerEvery
	headerEvery = 0 // every write
	defer func() { headerEvery = old }()
	path := filepath.Join(t.TempDir(), "crash.wav")
	w, err := createWAV(path, 16000)
	if err != nil {
		t.Fatal(err)
	}
	if _, data, _ := headerSizes(t, path); data != 0 {
		t.Fatalf("fresh file data size %d", data)
	}
	w.WriteFloat(make([]float32, 1600))
	// "crash": no Close. The header already covers what was written.
	riff, data, size := headerSizes(t, path)
	if data != 3200 || riff != 3236 || size != 44+3200 {
		t.Fatalf("after crash: riff %d data %d size %d", riff, data, size)
	}

	// With the normal period, the header may lag: RepairWAV fixes it.
	headerEvery = time.Hour
	w.WriteFloat(make([]float32, 800))
	if _, data, _ := headerSizes(t, path); data != 3200 {
		t.Fatalf("header updated too early: %d", data)
	}
	if got, _, err := ReadWAV(path); err != nil || len(got) != 2400 {
		t.Fatalf("ReadWAV trusts the file length: %v %d", err, len(got))
	}
	w.f.Close()
	if err := RepairWAV(path); err != nil {
		t.Fatal(err)
	}
	if riff, data, _ := headerSizes(t, path); data != 4800 || riff != 4836 {
		t.Fatalf("repaired: riff %d data %d", riff, data)
	}
	if err := RepairWAV(filepath.Join(t.TempDir(), "none.wav")); err == nil {
		t.Fatal("repair of a missing file must fail")
	}
}

// ---- resampling + alignment ---------------------------------------------------

func newTestTrack(t *testing.T) (*track, string) {
	path := filepath.Join(t.TempDir(), "t.wav")
	w, err := createWAV(path, outRate)
	if err != nil {
		t.Fatal(err)
	}
	return newTrack(w), path
}

func sine(n int, freq, rate, amp float64, phase int) []float32 {
	p := make([]float32, n)
	for i := range p {
		p[i] = float32(amp * math.Sin(2*math.Pi*freq*float64(i+phase)/rate))
	}
	return p
}

// TestResampleTo16k: 1 s of a 1 kHz sine at 48 kHz in 10 ms blocks gives
// ~16000 samples of the same 1 kHz sine at 16 kHz; a 12 kHz tone (above the
// 8 kHz Nyquist) is filtered out instead of aliasing.
func TestResampleTo16k(t *testing.T) {
	for _, tc := range []struct {
		freq    float64
		wantRMS float64
	}{{1000, 0.5 / math.Sqrt2}, {12000, 0}} {
		tr, path := newTestTrack(t)
		for b := 0; b < 100; b++ {
			tr.add(sine(480, tc.freq, 48000, 0.5, b*480), 48000, time.Duration(b+1)*10*time.Millisecond)
		}
		if tr.padded != 0 {
			t.Fatalf("padded %d samples for a continuous stream", tr.padded)
		}
		tr.w.Close()
		got, rate, err := ReadWAV(path)
		if err != nil || rate != 16000 {
			t.Fatal(err, rate)
		}
		if math.Abs(float64(len(got))-16000) > 20 {
			t.Fatalf("%d samples, want ~16000", len(got))
		}
		var e float64
		body := got[1000:15000]
		for _, v := range body {
			e += float64(v) * float64(v)
		}
		rms := math.Sqrt(e / float64(len(body)))
		if math.Abs(rms-tc.wantRMS) > 0.01 {
			t.Fatalf("%v Hz: rms %.4f, want %.4f", tc.freq, rms, tc.wantRMS)
		}
		if tc.freq == 1000 { // zero crossings: 2 per period
			z := 0
			for i := 1; i < len(body); i++ {
				if (body[i-1] < 0) != (body[i] < 0) {
					z++
				}
			}
			if f := float64(z) / 2 / (float64(len(body)) / 16000); math.Abs(f-1000) > 5 {
				t.Fatalf("frequency %.1f Hz, want 1000", f)
			}
		}
	}
}

func TestAlignmentPadding(t *testing.T) {
	tr, path := newTestTrack(t)
	ones := func(n int) []float32 {
		p := make([]float32, n)
		for i := range p {
			p[i] = 0.25
		}
		return p
	}
	ms := time.Millisecond
	// First audio (100 ms) arrives at 600 ms: it belongs at 500 ms.
	tr.add(ones(1600), outRate, 600*ms)
	// Jitter: next 100 ms arrives 50 ms late -> no padding.
	tr.add(ones(1600), outRate, 750*ms)
	// Pause: next 100 ms arrives at 2 s -> belongs at 1.9 s.
	tr.add(ones(1600), outRate, 2000*ms)
	tr.padTo(2 * outRate * 11 / 10) // 2.2 s
	tr.w.Close()
	got, _, _ := ReadWAV(path)
	if len(got) != 35200 {
		t.Fatalf("len %d", len(got))
	}
	runs := []struct {
		from, to int
		loud     bool
	}{
		{0, 8000, false},      // 0-500 ms silence
		{8000, 11200, true},   // 500-700 ms audio
		{11200, 30400, false}, // 700-1900 ms silence
		{30400, 32000, true},  // 1.9-2.0 s audio
		{32000, 35200, false}, // tail padding
	}
	for _, r := range runs {
		for i := r.from; i < r.to; i++ {
			if (got[i] != 0) != r.loud {
				t.Fatalf("sample %d (%.1f ms) = %v, want loud=%v", i, float64(i)/16, got[i], r.loud)
			}
		}
	}
	if tr.captured != 4800 || tr.padded != 35200-4800 {
		t.Fatalf("captured %d padded %d", tr.captured, tr.padded)
	}
}

// ---- recorder -------------------------------------------------------------------

// fakeEngine plays the role of audio.Engine: a goroutine hands 10 ms blocks
// of a 48 kHz tone to the installed sink, like the worker does.
type fakeEngine struct {
	mu   sync.Mutex
	sink audio.Sink
	stop chan struct{}
	done chan struct{}
	sets atomic.Int32
}

func newFakeEngine() *fakeEngine {
	e := &fakeEngine{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(e.done)
		p := make([]float32, 480)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		ph := 0
		for {
			select {
			case <-e.stop:
				return
			case <-tick.C:
			}
			for i := range p {
				p[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(ph)/48000))
				ph++
			}
			e.mu.Lock()
			s := e.sink
			e.mu.Unlock()
			if s != nil {
				s.WriteProcessed(p, 48000)
			}
		}
	}()
	return e
}

func (e *fakeEngine) SetSink(s audio.Sink) {
	e.sets.Add(1)
	e.mu.Lock()
	e.sink = s
	e.mu.Unlock()
}

func (e *fakeEngine) close() { close(e.stop); <-e.done }

// fakeSystem produces a 48 kHz tone in real time, starting `delay` after Start.
type fakeSystem struct {
	delay   time.Duration
	started time.Time
	pos     int
	closed  atomic.Bool
	failOn  string
}

func (f *fakeSystem) Start() error {
	if f.failOn == "start" {
		return errors.New("boom")
	}
	f.started = time.Now()
	return nil
}
func (f *fakeSystem) Rate() float64 { return 48000 }
func (f *fakeSystem) Read(p []float32) int {
	el := time.Since(f.started) - f.delay
	if el < 0 {
		return 0
	}
	due := int(el.Seconds() * 48000)
	n := min(due-f.pos, len(p))
	for i := 0; i < n; i++ {
		p[i] = float32(0.5 * math.Sin(2*math.Pi*300*float64(f.pos+i)/48000))
	}
	f.pos += n
	return n
}
func (f *fakeSystem) Dropped() uint64 { return 0 }
func (f *fakeSystem) Close() error    { f.closed.Store(true); return nil }

func firstLoud(p []float32) int {
	for i, v := range p {
		if math.Abs(float64(v)) > 0.05 {
			return i
		}
	}
	return -1
}

func TestRecorderAlignedTracks(t *testing.T) {
	eng := newFakeEngine()
	defer eng.close()
	sys := &fakeSystem{delay: 400 * time.Millisecond}
	r := New(eng)
	r.OpenSystem = func() (SystemSource, error) { return sys, nil }
	dir := filepath.Join(t.TempDir(), "m1")
	if err := r.Start(dir); err != nil {
		t.Fatal(err)
	}
	if !r.Recording() || r.StartedAt().IsZero() {
		t.Fatal("not recording")
	}
	if err := r.Start(dir); !errors.Is(err, ErrRecording) {
		t.Fatalf("second Start: %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	st, err := r.Stop()
	if err != nil {
		t.Fatal(err)
	}
	if !sys.closed.Load() {
		t.Fatal("system source not closed")
	}
	if !st.SystemOK || st.SystemError != "" {
		t.Fatalf("stats %+v", st)
	}
	mic, _, err := ReadWAV(filepath.Join(dir, meeting.MicFile))
	if err != nil {
		t.Fatal(err)
	}
	sy, _, err := ReadWAV(filepath.Join(dir, meeting.SystemFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("stats %+v, mic %d samples, system %d samples", st, len(mic), len(sy))
	if len(mic) != len(sy) {
		t.Fatalf("lengths differ: mic %d system %d", len(mic), len(sy))
	}
	if d := float64(len(mic)) / 16000; d < 1.45 || d > 1.7 {
		t.Fatalf("duration %.2f s, want ~1.5", d)
	}
	if i := firstLoud(mic); i < 0 || i > 16000*8/100 {
		t.Fatalf("mic starts at %d (%.0f ms), want ~0", i, float64(i)/16)
	}
	// system audio starts 400 ms in (allow scheduling slop)
	if i := firstLoud(sy); i < 16000*30/100 || i > 16000*50/100 {
		t.Fatalf("system starts at %.0f ms, want ~400", float64(i)/16)
	}
	if st.MicSeconds < 1.3 || st.SystemSeconds < 0.9 || st.SystemSeconds > 1.25 {
		t.Fatalf("captured seconds: %+v", st)
	}
	if _, err := r.Stop(); !errors.Is(err, ErrNotRecording) {
		t.Fatalf("second Stop: %v", err)
	}
	eng.mu.Lock()
	defer eng.mu.Unlock()
	if eng.sink != nil {
		t.Fatal("sink not removed from the engine")
	}
}

func TestRecorderSystemFails(t *testing.T) {
	r := New(nil) // no engine: mic is silence
	r.OpenSystem = func() (SystemSource, error) { return &fakeSystem{failOn: "start"}, nil }
	dir := t.TempDir()
	if err := r.Start(dir); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for r.SystemErr() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if r.SystemErr() == nil {
		t.Fatal("SystemErr not reported")
	}
	time.Sleep(200 * time.Millisecond)
	st, err := r.Stop()
	if err != nil {
		t.Fatal(err)
	}
	if st.SystemOK || st.SystemError != "boom" || st.MicSeconds != 0 {
		t.Fatalf("stats %+v", st)
	}
	mic, _, _ := ReadWAV(filepath.Join(dir, meeting.MicFile))
	sy, _, _ := ReadWAV(filepath.Join(dir, meeting.SystemFile))
	if len(mic) != len(sy) || len(mic) < 16000*2/10 || firstLoud(mic) != -1 || firstLoud(sy) != -1 {
		t.Fatalf("want two equal silent files: %d %d", len(mic), len(sy))
	}
}

func TestRecorderBadDir(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	os.WriteFile(f, nil, 0o600)
	r := New(nil)
	if err := r.Start(filepath.Join(f, "sub")); err == nil {
		t.Fatal("Start under a file must fail")
	}
	if r.Recording() {
		t.Fatal("recording after a failed Start")
	}
}

// TestStartStopRace hammers Start/Stop from many goroutines (-race).
func TestStartStopRace(t *testing.T) {
	eng := newFakeEngine()
	defer eng.close()
	r := New(eng)
	r.OpenSystem = func() (SystemSource, error) { return &fakeSystem{}, nil }
	r.Tick = 2 * time.Millisecond
	base := t.TempDir()
	var wg sync.WaitGroup
	var starts, stops atomic.Int32
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				switch err := r.Start(filepath.Join(base, "d", string(rune('a'+g)), string(rune('a'+i)))); {
				case err == nil:
					starts.Add(1)
				case !errors.Is(err, ErrRecording):
					t.Error(err)
				}
				_ = r.Recording()
				_ = r.SystemErr()
				time.Sleep(time.Millisecond)
				switch _, err := r.Stop(); {
				case err == nil:
					stops.Add(1)
				case !errors.Is(err, ErrNotRecording):
					t.Error(err)
				}
			}
		}(g)
	}
	wg.Wait()
	if starts.Load() != stops.Load() || starts.Load() == 0 {
		t.Fatalf("starts %d stops %d", starts.Load(), stops.Load())
	}
	if r.Recording() {
		t.Fatal("still recording")
	}
}

func TestAppName(t *testing.T) {
	for _, tc := range []struct{ path, bid, want string }{
		{"/Applications/Google Chrome.app/Contents/Frameworks/Google Chrome Framework.framework/Versions/1/Helpers/Google Chrome Helper.app/Contents/MacOS/Google Chrome Helper", "com.google.Chrome.helper", "Google Chrome"},
		{"/Applications/zoom.us.app/Contents/MacOS/zoom.us", "us.zoom.xos", "zoom.us"},
		{"/System/Library/Frameworks/WebKit.framework/Versions/A/XPCServices/com.apple.WebKit.GPU.xpc/Contents/MacOS/com.apple.WebKit.GPU", "com.apple.WebKit.GPU", "Safari"},
		{"/usr/local/bin/tool", "", "tool"},
		{"", "org.example.x", "org.example.x"},
		{"", "", ""},
	} {
		if got := appName(tc.path, tc.bid); got != tc.want {
			t.Errorf("appName(%q, %q) = %q, want %q", tc.path, tc.bid, got, tc.want)
		}
	}
}

func TestSelectCallPIDs(t *testing.T) {
	procs := []procInfo{
		{PID: 10, Bundle: "com.google.Chrome", InMic: true, RunsInput: true},
		{PID: 11, Bundle: "com.google.Chrome.helper", RunsOut: true},
		{PID: 12, Bundle: "com.google.Chrome.helper"}, // silent
		{PID: 20, Bundle: "com.spotify.client", RunsOut: true},
		{PID: 99, Bundle: "io.sourdine.app", InMic: true, RunsOut: true}, // self
	}
	got := selectCallPIDs(procs, 99)
	if len(got) != 2 || got[0] != 10 || got[1] != 11 {
		t.Fatalf("got %v, want [10 11]", got)
	}
	if got := selectCallPIDs(procs[3:4], 99); len(got) != 0 {
		t.Fatalf("no mic reader: got %v", got)
	}
}
