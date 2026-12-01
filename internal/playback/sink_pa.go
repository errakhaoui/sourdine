package playback

import (
	"fmt"
	"strings"
	"sync"

	"github.com/gordonklaus/portaudio"

	"sourdine/internal/audio"
)

// paSink plays mono audio on both channels of a PortAudio output device.
type paSink struct {
	mu     sync.Mutex
	dev    *portaudio.DeviceInfo
	rate   int
	stream *portaudio.Stream
}

// newPortAudioSink opens the default output device (name == ""), or the
// named one (tests only: Open never passes a name).
func newPortAudioSink(name string) (sink, error) {
	if err := audio.Init(); err != nil {
		return nil, err
	}
	var dev *portaudio.DeviceInfo
	var err error
	if name == "" {
		if dev, err = portaudio.DefaultOutputDevice(); err != nil {
			return nil, fmt.Errorf("playback: no default output device: %w", err)
		}
		if isVirtual(dev.Name) {
			return nil, fmt.Errorf("playback: default output is %q, a virtual device; pick real speakers or headphones in System Settings", dev.Name)
		}
	} else {
		devs, err := portaudio.Devices()
		if err != nil {
			return nil, err
		}
		for _, d := range devs {
			if d != nil && d.MaxOutputChannels > 0 && strings.TrimSpace(d.Name) == name {
				dev = d
			}
		}
		if dev == nil {
			return nil, fmt.Errorf("playback: output device %q not found", name)
		}
	}
	return &paSink{dev: dev, rate: int(dev.DefaultSampleRate)}, nil
}

func (s *paSink) Rate() int { return s.rate }

func (s *paSink) Start(fill func([]float32)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stream != nil {
		return nil
	}
	var mono []float32
	p := portaudio.HighLatencyParameters(nil, s.dev)
	p.Output.Channels = 2
	p.SampleRate = float64(s.rate)
	p.FramesPerBuffer = 512
	st, err := portaudio.OpenStream(p, func(out []float32) { // interleaved stereo
		n := len(out) / 2
		if cap(mono) < n {
			mono = make([]float32, n)
		}
		mono = mono[:n]
		fill(mono)
		for i, v := range mono {
			out[2*i], out[2*i+1] = v, v
		}
	})
	if err != nil {
		return fmt.Errorf("playback: open output: %w", err)
	}
	if err := st.Start(); err != nil {
		st.Close()
		return fmt.Errorf("playback: start output: %w", err)
	}
	s.stream = st
	return nil
}

func (s *paSink) Stop() error {
	s.mu.Lock()
	st := s.stream
	s.stream = nil
	s.mu.Unlock()
	if st == nil {
		return nil
	}
	st.Abort()
	return st.Close()
}

func (s *paSink) Close() error { return s.Stop() }
