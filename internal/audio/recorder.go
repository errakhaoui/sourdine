package audio

import (
	"fmt"
	"sync"
	"time"
)

// Recorder captures channel 0 of an input device into memory, using the
// same C real-time callback as the engine. Used by end-to-end checks (read
// back what the virtual mic carries) and usable for a "test microphone"
// feature. It changes no system setting.
type Recorder struct {
	in    *ring
	s     *cstream
	rate  float64
	mu    sync.Mutex
	buf   []float32
	marks []recMark
	stop  chan struct{}
	done  chan struct{}
}

type recMark struct {
	end  int   // samples recorded after this read
	cbUs int64 // time of the latest input callback (NowMicros clock)
}

// NowMicros is the monotonic clock (microseconds) used by the engine's
// real-time callbacks and by Recorder.CaptureTime.
func NowMicros() int64 { return nowUs() }

// StartRecorder starts recording device at 48 kHz for at most maxSeconds.
func StartRecorder(device string, maxSeconds float64) (*Recorder, error) {
	if err := Init(); err != nil {
		return nil, err
	}
	info, err := findPADir(device, dirIn)
	if err != nil {
		return nil, err
	}
	if info.MaxInputChannels < 1 {
		return nil, fmt.Errorf("audio: %q has no inputs", device)
	}
	r := &Recorder{
		in:   newDeviceRing(4*maxCallbackFrames, 1, MixFirstChannel, true),
		rate: defaultRate,
		buf:  make([]float32, 0, int(maxSeconds*defaultRate)),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	r.s, err = openCStream(true, info.Index, 1, r.rate, defaultFrames, info.DefaultLowInputLatency, r.in)
	if err != nil {
		return nil, fmt.Errorf("audio: open %q for recording (microphone permission?): %w", device, err)
	}
	if err := r.s.start(); err != nil {
		_ = r.s.close()
		return nil, err
	}
	go r.loop()
	return r, nil
}

func (r *Recorder) loop() {
	defer close(r.done)
	tmp := make([]float32, maxCallbackFrames)
	for {
		select {
		case <-r.stop:
			return
		default:
		}
		r.in.wait(50)
		for {
			n := r.in.ReadAvail(tmp)
			if n == 0 {
				break
			}
			cb := r.in.lastCallbackUs()
			r.mu.Lock()
			n = min(n, cap(r.buf)-len(r.buf))
			r.buf = append(r.buf, tmp[:n]...)
			r.marks = append(r.marks, recMark{len(r.buf), cb})
			r.mu.Unlock()
		}
	}
}

// Stop ends the recording and returns the samples (mono, 48 kHz).
func (r *Recorder) Stop() ([]float32, error) {
	err := r.s.close()
	close(r.stop)
	select {
	case <-r.done:
	case <-time.After(closeTimeout):
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf, err
}

// Callbacks is the number of input callbacks so far (0 = device silent,
// e.g. microphone permission pending).
func (r *Recorder) Callbacks() uint64 { return r.in.Callbacks() }

// CaptureTime estimates when sample i arrived from the device (NowMicros
// clock, end of its callback buffer), or -1 if unknown.
func (r *Recorder) CaptureTime(i int) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.marks {
		if m.end > i {
			return m.cbUs - int64(float64(m.end-1-i)/r.rate*1e6)
		}
	}
	return -1
}
