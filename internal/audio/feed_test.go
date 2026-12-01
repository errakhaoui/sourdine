package audio

import (
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestFeedRenderLayouts: the feed IOProc copies the mono ring into every
// channel of every buffer, whatever the layout the device hands us.
func TestFeedRenderLayouts(t *testing.T) {
	for _, chans := range [][]int{{1}, {2}, {1, 1}, {0}, {6}, {2, 1}} {
		r := newRing(4096)
		r.setPrimeLevel(1)
		src := make([]float32, 256)
		for i := range src {
			src[i] = float32(i+1) / 1000
		}
		r.Write(src)
		out := renderFeed(r, chans, 256)
		for b, buf := range out {
			nch := max(chans[b], 1)
			for i := 0; i < 256; i++ {
				for c := 0; c < nch; c++ {
					if got := buf[i*nch+c]; got != src[i] {
						t.Fatalf("layout %v buffer %d frame %d ch %d: %v want %v", chans, b, i, c, got, src[i])
					}
				}
			}
		}
		if r.Len() != 0 || r.Underruns() != 0 || r.Callbacks() != 1 {
			t.Errorf("layout %v: len %d underruns %d callbacks %d", chans, r.Len(), r.Underruns(), r.Callbacks())
		}
	}
}

// TestFeedRenderUnderrun: an empty ring gives silence and counts one
// underrun, never garbage.
func TestFeedRenderUnderrun(t *testing.T) {
	r := newRing(4096)
	r.setPrimeLevel(100)
	r.Write(make([]float32, 10)) // below the prime level: silence
	out := renderFeed(r, []int{2}, 128)
	for _, v := range out[0] {
		if v != 0 {
			t.Fatal("unprimed feed must play silence")
		}
	}
	r.Write(make([]float32, 200))
	for i := range 3 {
		renderFeed(r, []int{1}, 128)
		_ = i
	}
	if r.Underruns() == 0 {
		t.Error("draining the ring must count an underrun")
	}
}

func TestPlistVersion(t *testing.T) {
	xml := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>io.sourdine.driver</string>
<key>CFBundleShortVersionString</key><string>1.2.3</string>
</dict></plist>`
	if v := plistVersion([]byte(xml)); v != "1.2.3" {
		t.Fatalf("xml: %q", v)
	}
	if v := plistVersion([]byte("garbage")); v != "" {
		t.Errorf("garbage: %q", v)
	}
	if v := plistVersion(nil); v != "" {
		t.Errorf("empty: %q", v)
	}

	// A driver bundle on disk, XML then binary (Xcode may write either).
	bundle := filepath.Join(t.TempDir(), DriverBundleName)
	plist := filepath.Join(bundle, "Contents", "Info.plist")
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plist, []byte(xml), 0o644); err != nil {
		t.Fatal(err)
	}
	if v := DriverVersion(bundle); v != "1.2.3" {
		t.Fatalf("DriverVersion: %q", v)
	}
	if err := exec.Command("plutil", "-convert", "binary1", plist).Run(); err == nil {
		if v := DriverVersion(bundle); v != "1.2.3" {
			t.Fatalf("binary plist: %q", v)
		}
	}
	if v := DriverVersion(filepath.Join(bundle, "missing")); v != "" {
		t.Errorf("missing bundle: %q", v)
	}
}

func TestDriverStatusFakes(t *testing.T) {
	oldPath, oldPresent := DriverInstallPath, feedPresent
	t.Cleanup(func() { DriverInstallPath, feedPresent = oldPath, oldPresent })

	DriverInstallPath = filepath.Join(t.TempDir(), DriverBundleName)
	feedPresent = func() bool { return false }
	if ok, v := DriverStatus(); ok || v != "" {
		t.Fatalf("missing: %v %q", ok, v)
	}
	os.MkdirAll(filepath.Join(DriverInstallPath, "Contents"), 0o755)
	os.WriteFile(filepath.Join(DriverInstallPath, "Contents", "Info.plist"),
		[]byte(`<plist version="1.0"><dict><key>CFBundleShortVersionString</key><string>0.9</string></dict></plist>`), 0o644)
	if ok, v := DriverStatus(); ok || v != "0.9" {
		t.Fatalf("copied, not loaded yet: %v %q", ok, v)
	}
	feedPresent = func() bool { return true }
	if ok, v := DriverStatus(); !ok || v != "0.9" {
		t.Fatalf("installed: %v %q", ok, v)
	}
}

// TestDriverStatusReal only checks that the real lookup does not crash.
func TestDriverStatusReal(t *testing.T) {
	ok, v := DriverStatus()
	t.Logf("Sourdine driver installed=%v version=%q", ok, v)
	if findUID("io.sourdine.no-such-device") != 0 {
		t.Error("unknown UID found")
	}
}

func TestMarkVirtual(t *testing.T) {
	devs := []Device{{Name: "Shure MV7", MaxInputChannels: 1}, {Name: "Odd Loop", MaxInputChannels: 2}}
	markVirtual(devs, map[string]bool{"Odd Loop": true})
	if devs[0].IsVirtual || !devs[1].IsVirtual {
		t.Fatalf("%+v", devs)
	}
	if got := PhysicalInputs(devs); len(got) != 1 || got[0].Name != "Shure MV7" {
		t.Fatalf("PhysicalInputs %+v", got)
	}
	for _, n := range []string{MicName, FeedName} {
		if !isVirtualName(n) {
			t.Errorf("%q must never be offered as a microphone", n)
		}
	}
	t.Logf("CoreAudio virtual devices here: %v", coreAudioVirtualNames())
}

func TestMarkBluetooth(t *testing.T) {
	devs := []Device{{Name: "Micro MacBook Pro", MaxInputChannels: 1}, {Name: "Urbanista Buenos Aires", MaxInputChannels: 1}}
	markBluetooth(devs, map[string]bool{"Urbanista Buenos Aires": true})
	if devs[0].IsBluetooth || !devs[1].IsBluetooth {
		t.Fatalf("%+v", devs)
	}
	bt := coreAudioBluetoothNames()
	t.Logf("CoreAudio Bluetooth devices here: %v", bt)
	for n := range bt {
		if coreAudioVirtualNames()[n] {
			t.Errorf("%q is both Bluetooth and virtual", n)
		}
	}
}

// ---- engine with a fake feed ----

// fakeFeed plays the CoreAudio side: a goroutine calls the real C render
// body every `frames` at the device rate, on a 2-channel buffer.
type fakeFeed struct {
	sr      float64
	openErr error
	stall   atomic.Bool
	peak    atomic.Uint32
	frames  int
	mu      sync.Mutex
	streams []*fakeFeedStream
}

func (f *fakeFeed) rate() float64 { return f.sr }

func (f *fakeFeed) open(r *ring, frames int) (stream, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}
	f.frames = frames
	s := &fakeFeedStream{f: f, r: r, stop: make(chan struct{}), done: make(chan struct{})}
	f.mu.Lock()
	f.streams = append(f.streams, s)
	f.mu.Unlock()
	return s, nil
}

type fakeFeedStream struct {
	f          *fakeFeed
	r          *ring
	stop, done chan struct{}
	started    bool
	closed     bool
}

func (s *fakeFeedStream) start() error {
	s.started = true
	go func() {
		defer close(s.done)
		period := time.Duration(float64(s.f.frames) / s.f.sr * float64(time.Second))
		t := time.NewTicker(period)
		defer t.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-t.C:
			}
			if s.f.stall.Load() {
				continue
			}
			out := renderFeed(s.r, []int{2}, s.f.frames)
			var p float32
			for _, v := range out[0] {
				p = max(p, float32(math.Abs(float64(v))))
			}
			if p > 0 {
				s.f.peak.Store(math.Float32bits(p))
			}
		}
	}()
	return nil
}

func (s *fakeFeedStream) close() error {
	if s.started && !s.closed {
		close(s.stop)
		<-s.done
	}
	s.closed = true
	return nil
}

func (s *fakeFeedStream) latencyMs(bool) float64 { return 1.5 }

func withFakeFeed(t *testing.T, f *fakeFeed, err error) {
	t.Helper()
	old := findFeed
	findFeed = func(float64) (feedDevice, error) {
		if err != nil {
			return nil, err
		}
		return f, nil
	}
	t.Cleanup(func() { findFeed = old })
}

func sineSource() func([]float32) {
	ph := 0.0
	return func(b []float32) {
		for i := range b {
			b[i] = float32(0.3 * math.Sin(ph))
			ph += 2 * math.Pi * 440 / 48000
		}
	}
}

func startFakeEngine(t *testing.T) *Engine {
	t.Helper()
	if err := Init(); err != nil {
		t.Skipf("PortAudio unavailable: %v", err)
	}
	e := NewEngine()
	e.source = sineSource()
	return e
}

// TestEngineWritesToFeed: with no OutputDevice the engine targets the
// Sourdine feed; audio flows, stats and the drift controller work.
func TestEngineWritesToFeed(t *testing.T) {
	for _, rate := range []float64{48000, 44100} {
		f := &fakeFeed{sr: rate}
		withFakeFeed(t, f, nil)
		e := startFakeEngine(t)
		if err := e.Start(Config{}, gain(1)); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for math.Float32frombits(f.peak.Load()) < 0.2 {
			if time.Now().After(deadline) {
				t.Fatalf("rate %v: no audio reached the feed: %+v", rate, e.Stats())
			}
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(300 * time.Millisecond)
		st := e.Stats()
		if !st.Running || st.OutputDevice != FeedName || st.OutputSampleRate != rate || st.OutputLatencyMs != 1.5 {
			t.Errorf("rate %v: stats %+v", rate, st)
		}
		if st.OutputPeak < 0.2 || st.RingLatencyMs <= 0 || st.RingLatencyMs > 40 {
			t.Errorf("rate %v: peak %v ring latency %v", rate, st.OutputPeak, st.RingLatencyMs)
		}
		t.Logf("rate %v: %+v", rate, st)
		if err := e.Stop(); err != nil {
			t.Fatal(err)
		}
		if !f.streams[0].closed {
			t.Error("feed stream not closed")
		}
	}
}

func TestEngineNoDriver(t *testing.T) {
	withFakeFeed(t, nil, ErrNoDriver)
	e := startFakeEngine(t)
	if err := e.Start(Config{}, nil); !errors.Is(err, ErrNoDriver) || !errors.Is(err, ErrNoOutput) {
		t.Fatalf("got %v, want ErrNoDriver", err)
	}
	if e.Stats().Running {
		t.Fatal("running without a driver")
	}
	// Open failure: the error is returned, nothing keeps running.
	withFakeFeed(t, &fakeFeed{sr: 48000, openErr: errors.New("boom")}, nil)
	if err := e.Start(Config{}, nil); err == nil || e.Stats().Running {
		t.Fatalf("open error: %v", err)
	}
}

// TestEngineFeedStall: the feed stops calling back (driver removed,
// coreaudiod restarted): the watchdog stops the engine with ErrStalled.
func TestEngineFeedStall(t *testing.T) {
	f := &fakeFeed{sr: 48000}
	withFakeFeed(t, f, nil)
	e := startFakeEngine(t)
	if err := e.Start(Config{}, nil); err != nil {
		t.Fatal(err)
	}
	defer e.Stop()
	time.Sleep(200 * time.Millisecond)
	f.stall.Store(true)
	deadline := time.Now().Add(5 * time.Second)
	for e.Stats().Running {
		if time.Now().After(deadline) {
			t.Fatal("watchdog did not stop the engine")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !errors.Is(e.Err(), ErrStalled) {
		t.Fatalf("Err() = %v", e.Err())
	}
}
