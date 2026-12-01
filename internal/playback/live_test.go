//go:build live

package playback

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/gordonklaus/portaudio"

	"sourdine/internal/audio"
)

// Plays a tone to "BlackHole 2ch" (never the speakers) and records it back.
func TestLiveBlackHole(t *testing.T) {
	if err := audio.Init(); err != nil {
		t.Fatal(err)
	}
	devs, _ := portaudio.Devices()
	var bh *portaudio.DeviceInfo
	for _, d := range devs {
		if d != nil && d.Name == "BlackHole 2ch" && d.MaxInputChannels > 0 && d.MaxOutputChannels > 0 {
			bh = d
		}
	}
	if bh == nil {
		t.Skip("BlackHole 2ch not installed")
	}
	dir := t.TempDir()
	writeWAV(t, filepath.Join(dir, "mic.wav"), sine(srcRate*3, 440, .5))
	src, err := loadMix(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := newPortAudioSink("BlackHole 2ch")
	if err != nil {
		t.Fatal(err)
	}
	p := newPlayer(src, s)
	defer p.Close()

	var rec []float32
	ip := portaudio.LowLatencyParameters(bh, nil)
	ip.Input.Channels = 2
	ip.SampleRate = float64(s.Rate())
	ip.FramesPerBuffer = 512
	t.Logf("bh in=%d out=%d rate=%v", bh.MaxInputChannels, bh.MaxOutputChannels, bh.DefaultSampleRate)
	in, err := portaudio.OpenStream(ip, func(in []float32) { rec = append(rec, in...) })
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := in.Start(); err != nil {
		t.Fatal(err)
	}
	if err := p.Play(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	if !p.Playing() || p.Position() < 500*time.Millisecond {
		t.Errorf("position %v playing %v", p.Position(), p.Playing())
	}
	in.Stop()
	p.Pause()
	// RMS of the loudest second should be near 0.354.
	var best float64
	win := s.Rate() / 2
	for i := 0; i+win <= len(rec); i += win {
		var e float64
		for j := 0; j < win; j += 2 {
			e += float64(rec[i+j]) * float64(rec[i+j])
		}
		if r := math.Sqrt(e / float64(win/2)); r > best {
			best = r
		}
	}
	var pk float32
	for _, v := range rec {
		if v > pk {
			pk = v
		}
	}
	t.Logf("frames=%d peak=%v best=%v", len(rec)/2, pk, best)
	if best < 0.08 || pk < 0.1 { // BlackHole volume is not necessarily 1.0
		t.Errorf("recorded rms %v, expected a ~0.35 tone", best)
	}
}
