package playback

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// fakeSink is driven manually: tests call pull to emulate the device.
type fakeSink struct {
	rate int
	fill func([]float32)
}

func (f *fakeSink) Rate() int { return f.rate }
func (f *fakeSink) Start(fill func([]float32)) error {
	f.fill = fill
	return nil
}
func (f *fakeSink) Stop() error  { return nil }
func (f *fakeSink) Close() error { return nil }
func (f *fakeSink) pull(n int) []float32 {
	out := make([]float32, n)
	f.fill(out)
	return out
}

func sine(n int, hz, amp float64) []int16 {
	s := make([]int16, n)
	for i := range s {
		s[i] = int16(amp * 32767 * math.Sin(2*math.Pi*hz*float64(i)/srcRate))
	}
	return s
}

func writeWAV(t *testing.T, path string, s []int16) {
	t.Helper()
	b := make([]byte, 44+2*len(s))
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+2*len(s)))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], srcRate)
	binary.LittleEndian.PutUint32(b[28:], srcRate*2)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(2*len(s)))
	for i, v := range s {
		binary.LittleEndian.PutUint16(b[44+2*i:], uint16(v))
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func near(t *testing.T, what string, got, want, tol time.Duration) {
	t.Helper()
	if d := got - want; d < -tol || d > tol {
		t.Fatalf("%s = %v, want %v +-%v", what, got, want, tol)
	}
}

func newTest(src []int16, rate int) (*Player, *fakeSink) {
	f := &fakeSink{rate: rate}
	return newPlayer(src, f), f
}

func rms(x []float32) float64 {
	var s float64
	for _, v := range x {
		s += float64(v) * float64(v)
	}
	return math.Sqrt(s / float64(len(x)))
}

func TestMixSumAndLimiter(t *testing.T) {
	a := []int16{1000, 20000, -30000, 5}
	b := []int16{2000, 20000, -30000}
	m := mix(a, b)
	if len(m) != 4 {
		t.Fatalf("len %d", len(m))
	}
	if m[0] != 3000 && m[0] != 2999 {
		t.Errorf("small sum not linear: %d", m[0])
	}
	if m[1] <= 20000 || m[1] >= 32767 {
		t.Errorf("limited sum out of range: %d", m[1])
	}
	if m[2] >= -20000 || m[2] <= -32768 {
		t.Errorf("negative limited: %d", m[2])
	}
	if m[3] != 5 {
		t.Errorf("tail of longer track: %d", m[3])
	}
	for x := float32(0); x < 4; x += 0.01 {
		if y := softLimit(x); y > 1 || y < 0 {
			t.Fatalf("softLimit(%v)=%v", x, y)
		}
	}
}

func TestOpenErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := loadMix(dir); err == nil {
		t.Error("empty dir: want error")
	}
	writeWAV(t, filepath.Join(dir, "mic.wav"), sine(1600, 440, .5))
	os.WriteFile(filepath.Join(dir, "meta.json"), []byte(`{"audio_kept":false}`), 0o644)
	if _, err := loadMix(dir); err != ErrNoAudio {
		t.Errorf("AudioKept=false: got %v", err)
	}
	os.WriteFile(filepath.Join(dir, "meta.json"), []byte(`{"audio_kept":true}`), 0o644)
	src, err := loadMix(dir) // mic only
	if err != nil || len(src) != 1600 {
		t.Errorf("mic only: %v len %d", err, len(src))
	}
	writeWAV(t, filepath.Join(dir, "system.wav"), sine(3200, 440, .1))
	src, err = loadMix(dir)
	if err != nil || len(src) != 3200 {
		t.Errorf("both: %v len %d", err, len(src))
	}
}

func TestPlayOutputMatchesSource(t *testing.T) {
	src := sine(srcRate, 440, .5) // 1 s
	p, f := newTest(src, 48000)
	p.Play()
	out := f.pull(4800)
	// 3x upsample: output[3*i] ~ src[i]
	for i := 10; i < 1000; i += 37 {
		want := float64(src[i]) / 32768
		if d := math.Abs(float64(out[3*i]) - want); d > 0.01 {
			t.Fatalf("sample %d: %v vs %v", i, out[3*i], want)
		}
	}
}

func TestPositionPauseResume(t *testing.T) {
	src := sine(srcRate*10, 300, .3)
	p, f := newTest(src, 48000)
	if p.Duration() != 10*time.Second {
		t.Fatal(p.Duration())
	}
	p.Play()
	if !p.Playing() {
		t.Fatal("not playing")
	}
	f.pull(48000 * 2) // 2 s
	near(t, "after 2s", p.Position(), 2*time.Second, 5*time.Millisecond)
	p.Pause()
	if p.Playing() {
		t.Fatal("still playing")
	}
	f.pull(48000) // device calls while paused: silence, no advance
	near(t, "paused", p.Position(), 2*time.Second, 5*time.Millisecond)
	p.Play()
	f.pull(24000)
	near(t, "resumed", p.Position(), 2500*time.Millisecond, 5*time.Millisecond)
}

func TestSeekAccuracy(t *testing.T) {
	src := make([]int16, srcRate*6)
	for i := range src {
		src[i] = int16(i % 20000) // ramp encodes the index
	}
	p, f := newTest(src, 16000)
	p.Play()
	for _, at := range []time.Duration{0, 1500 * time.Millisecond, 4321 * time.Millisecond} {
		p.Seek(at)
		near(t, "seek pos", p.Position(), at, time.Millisecond)
		out := f.pull(100)
		idx := int(at.Seconds() * srcRate)
		want := float64(int16(idx%20000)) / 32768
		if math.Abs(float64(out[0])-want) > 1e-3 {
			t.Errorf("seek %v first sample %v want %v", at, out[0], want)
		}
	}
	p.Seek(time.Hour)
	if p.Position() != p.Duration() {
		t.Error("seek past end not clamped")
	}
	p.Seek(-time.Second)
	if p.Position() != 0 {
		t.Error("negative seek not clamped")
	}
}

func TestEndCallback(t *testing.T) {
	p, f := newTest(sine(srcRate/2, 440, .3), 16000)
	var n atomic.Int32
	done := make(chan struct{}, 2)
	p.OnEnd(func() { n.Add(1); done <- struct{}{} })
	p.Play()
	out := f.pull(16000)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("OnEnd not called")
	}
	f.pull(1000)
	time.Sleep(20 * time.Millisecond)
	if n.Load() != 1 {
		t.Errorf("OnEnd called %d times", n.Load())
	}
	if p.Playing() || p.Position() != p.Duration() {
		t.Error("state after end")
	}
	if rms(out[len(out)-1000:]) != 0 {
		t.Error("expected silence after end")
	}
	// Play again restarts from the beginning.
	p.Play()
	if p.Position() != 0 || !p.Playing() {
		t.Error("replay after end")
	}
}

func TestSpeedStretch(t *testing.T) {
	const hz = 300
	for _, sp := range []float64{1.25, 1.5, 2} {
		src := sine(srcRate*8, hz, .5)
		p, f := newTest(src, 16000)
		p.SetSpeed(sp)
		p.Play()
		secs := 4
		out := f.pull(16000 * secs)
		// output of 4 s covers ~4*speed s of input
		near(t, "pos", p.Position(), time.Duration(float64(secs)*sp*float64(time.Second)), 120*time.Millisecond)
		// Pitch preserved: zero crossings of the middle second ~ 2*hz.
		mid := out[16000 : 2*16000]
		cross := 0
		for i := 1; i < len(mid); i++ {
			if (mid[i-1] < 0) != (mid[i] < 0) {
				cross++
			}
		}
		if cross < 2*hz-20 || cross > 2*hz+20 {
			t.Errorf("speed %v: %d zero crossings, want ~%d (pitch changed)", sp, cross, 2*hz)
		}
		if r := rms(mid); r < 0.3 || r > 0.4 {
			t.Errorf("speed %v: rms %v, want ~0.354", sp, r)
		}
	}
	// Speed change keeps the position and total duration at 2x.
	p, f := newTest(sine(srcRate*4, hz, .5), 16000)
	p.Play()
	f.pull(16000)
	p.SetSpeed(2)
	near(t, "pos after SetSpeed", p.Position(), time.Second, time.Millisecond)
	var got atomic.Bool
	p.OnEnd(func() { got.Store(true) })
	f.pull(16000 * 2) // 3 s of input left at 2x = 1.5 s
	time.Sleep(20 * time.Millisecond)
	if !got.Load() {
		t.Error("no end at 2x")
	}
}
