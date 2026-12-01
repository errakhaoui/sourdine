package audio

/*
#cgo pkg-config: portaudio-2.0
#include "rt.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// Errors returned by Engine.Start. Test with errors.Is.
var (
	ErrRunning      = errors.New("audio: engine already running")
	ErrSameDevice   = errors.New("audio: input and output are the same device")
	ErrFeedbackLoop = errors.New("audio: input is the virtual output device (feedback loop)")
	ErrVirtualInput = errors.New("audio: input is a virtual device, choose a physical microphone")
	ErrNoInput      = errors.New("audio: no physical input device found")
	// ErrNoOutput is ErrNoDriver: the Sourdine microphone is missing.
	ErrNoOutput = ErrNoDriver
	ErrStalled  = errors.New("audio: device stopped delivering audio (unplugged or taken by another app)")
)

const (
	defaultRate      = 48000
	defaultFrames    = 480
	defaultOutFrames = 128
	openTimeout      = 5 * time.Second
	closeTimeout     = 2 * time.Second
	stallTimeout     = 2 * time.Second // callbacks stopped: device gone
	startTimeout     = 8 * time.Second // first callback: Bluetooth mics take ~1.5 s
	watchInterval    = 250 * time.Millisecond
)

var (
	runningEngines atomic.Int32
	leakedMu       sync.Mutex
	leaked         []*pipeline // pipelines whose stream did not close in time: keep rings alive
)

// cstream is a PortAudio stream whose callback is C code from rt.c.
type cstream struct {
	s    unsafe.Pointer // PaStream*
	ring *ring
}

func paErr(e C.PaError) error {
	if e == C.paNoError {
		return nil
	}
	return fmt.Errorf("%s (%d)", C.GoString(C.Pa_GetErrorText(e)), int(e))
}

func openCStreamNice(dev, nch int, rate float64, frames int, latency time.Duration, r *ring) (*cstream, error) {
	cs := &cstream{ring: r}
	err := withTimeout(openTimeout, func() error {
		return paErr(C.sw_open_nice_out(C.int(dev), C.int(nch), C.double(rate), C.int(frames),
			C.double(latency.Seconds()), r.c, &cs.s))
	})
	if err != nil {
		return nil, err
	}
	return cs, nil
}

func openCStream(input bool, dev, nch int, rate float64, frames int, latency time.Duration, r *ring) (*cstream, error) {
	in := 0
	if input {
		in = 1
	}
	cs := &cstream{ring: r}
	err := withTimeout(openTimeout, func() error {
		return paErr(C.sw_open(C.int(in), C.int(dev), C.int(nch), C.double(rate), C.int(frames),
			C.double(latency.Seconds()), r.c, &cs.s))
	})
	if err != nil {
		return nil, err
	}
	return cs, nil
}

func (c *cstream) start() error {
	return withTimeout(openTimeout, func() error { return paErr(C.Pa_StartStream(c.s)) })
}

// close aborts and closes the stream without ever hanging the caller.
func (c *cstream) close() error {
	return withTimeout(closeTimeout, func() error {
		C.Pa_AbortStream(c.s)
		return paErr(C.Pa_CloseStream(c.s))
	})
}

func (c *cstream) latencyMs(input bool) float64 {
	info := C.Pa_GetStreamInfo(c.s)
	if info == nil {
		return 0
	}
	if input {
		return float64(info.inputLatency) * 1000
	}
	return float64(info.outputLatency) * 1000
}

// Engine captures the microphone, runs the BufferProcessor and plays the
// result on the hidden "Sourdine Feed" device of the Sourdine driver (or,
// for developer tools, on a named PortAudio output). Methods are safe for concurrent use.
type Engine struct {
	mu        sync.Mutex
	running   bool
	gen       uint64
	cfg       Config
	pl        *pipeline
	streams   []stream // input first, then outputs
	inName    string
	outName   string
	inRate    float64
	outRate   float64
	inLatMs   float64 // latencies reported by PortAudio
	outLatMs  float64
	err       error
	stopCh    chan struct{}
	watchDone chan struct{}
	workDone  chan struct{}

	// source, when set (tests), replaces the input device: it is called
	// every FramesPerBuffer frames (paced by the wall clock) to fill a block.
	source func(buf []float32)

	tap atomic.Pointer[sinkBox] // SetSink: copy of the processed audio
}

// NewEngine returns a stopped engine.
func NewEngine() *Engine { return &Engine{} }

// Err returns the last asynchronous error (e.g. a device vanished), or nil.
func (e *Engine) Err() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.err
}

// Start opens the devices and starts streaming. p may be nil (pass-through).
func (e *Engine) Start(cfg Config, p BufferProcessor) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running {
		return ErrRunning
	}
	if err := Init(); err != nil {
		return err
	}
	if cfg.SampleRate <= 0 {
		cfg.SampleRate = defaultRate
	}
	if cfg.FramesPerBuffer <= 0 {
		cfg.FramesPerBuffer = defaultFrames
	}
	if cfg.OutputFramesPerBuffer <= 0 {
		cfg.OutputFramesPerBuffer = defaultOutFrames
	}
	devs, err := ListDevices()
	if err != nil {
		return err
	}
	inDev, outDev, monDev, err := resolveDevices(cfg, devs, e.source != nil)
	if err != nil {
		return err
	}

	// The feed first: without the driver, do not even open the mic (the
	// orange privacy dot would flash for nothing).
	var feed feedDevice
	if cfg.OutputDevice == "" {
		if feed, err = findFeed(cfg.SampleRate); err != nil {
			return err
		}
	}

	inCh := 1
	if cfg.Mix == MixAverage && inDev.MaxInputChannels > 1 {
		inCh = 2
	}
	pl := newPipeline(cfg.FramesPerBuffer, cfg.SampleRate, p, inCh, cfg.Mix)
	pl.tap = &e.tap
	var streams []stream
	fail := func(err error) error {
		for i := len(streams) - 1; i >= 0; i-- {
			_ = streams[i].close()
		}
		return err
	}

	// Input first: its rate decides the input resampler.
	inRate := cfg.SampleRate
	var inLat float64
	if e.source == nil {
		info, err := findPADir(inDev.Name, dirIn)
		if err != nil {
			return err
		}
		open := func(rate float64) (*cstream, error) {
			return openCStream(true, info.Index, inCh, rate, cfg.FramesPerBuffer, info.DefaultLowInputLatency, pl.in)
		}
		s, err := open(inRate)
		if err != nil && info.DefaultSampleRate > 0 && info.DefaultSampleRate != inRate {
			inRate = info.DefaultSampleRate
			s, err = open(inRate)
		}
		if err != nil {
			return fmt.Errorf("audio: open input %q (microphone permission?): %w", inDev.Name, err)
		}
		pl.setInputRate(inRate)
		inLat = s.latencyMs(true)
		streams = append(streams, s)
	}

	var outRate, outLat float64
	var outs []Device
	if feed != nil {
		rate := feed.rate()
		margin := cfg.TargetBufferedFrames
		if margin > 0 && rate != cfg.SampleRate {
			margin = int(float64(margin) * rate / cfg.SampleRate)
		}
		sk := pl.addSink(rate, 1, margin) // mono ring: the IOProc fans it out
		s, err := feed.open(sk.ring, cfg.OutputFramesPerBuffer)
		if err != nil {
			return fail(err)
		}
		streams = append(streams, s)
		outRate, outLat = rate, s.latencyMs(false)
	} else {
		outs = append(outs, outDev)
	}
	if monDev.Name != "" {
		outs = append(outs, monDev)
	}
	for _, d := range outs {
		info, err := findPADir(d.Name, dirOut)
		if err != nil {
			return fail(err)
		}
		ch := min(info.MaxOutputChannels, 2)
		rate := cfg.SampleRate
		var s *cstream
		for _, r := range []float64{cfg.SampleRate, info.DefaultSampleRate} {
			if r <= 0 || (s != nil) {
				continue
			}
			margin := cfg.TargetBufferedFrames
			if margin > 0 && r != cfg.SampleRate {
				margin = int(float64(margin) * r / cfg.SampleRate)
			}
			sk := pl.addSink(r, ch, margin)
			s, err = openCStream(false, info.Index, ch, r, cfg.OutputFramesPerBuffer, info.DefaultLowOutputLatency, sk.ring)
			if err != nil {
				pl.sinks = pl.sinks[:len(pl.sinks)-1]
				continue
			}
			rate = r
		}
		if s == nil {
			return fail(fmt.Errorf("audio: open output %q: %w", d.Name, err))
		}
		streams = append(streams, s)
		if outRate == 0 {
			outRate, outLat = rate, s.latencyMs(false)
		}
	}

	// Start outputs (they play silence until primed), then the input.
	for i := len(streams) - 1; i >= 0; i-- {
		if err := streams[i].start(); err != nil {
			return fail(fmt.Errorf("audio: start stream: %w", err))
		}
	}

	e.gen++
	e.running = true
	e.cfg = cfg
	e.pl = pl
	e.streams = streams
	e.inName, e.outName = inDev.Name, outDev.Name
	if e.source != nil {
		e.inName = "(test source)"
	}
	e.inRate, e.outRate, e.inLatMs, e.outLatMs = inRate, outRate, inLat, outLat
	e.err = nil
	e.stopCh = make(chan struct{})
	e.watchDone = make(chan struct{})
	e.workDone = make(chan struct{})
	runningEngines.Add(1)
	go e.work(pl, e.stopCh, e.workDone)
	go e.watch(e.gen, pl, e.stopCh, e.watchDone, e.inName, e.outName, e.source != nil)
	return nil
}

// work is the processing goroutine: it waits for the input callback's
// signal, then denoises and feeds the output rings. It runs on its own OS
// thread with a real-time (time-constraint) scheduling policy, so it wakes
// promptly even on a busy machine; a late wake-up is absorbed by the
// output rings' margin instead of breaking a hard deadline.
func (e *Engine) work(pl *pipeline, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	period := int(float64(pl.frames) / pl.rate * 1e6)
	C.sw_boost_thread(C.int(period), C.int(period/4))
	if e.source != nil {
		buf := make([]float32, pl.frames)
		start := time.Now()
		produced := 0
		for {
			select {
			case <-stop:
				return
			default:
			}
			due := int(time.Since(start).Seconds() * pl.rate / float64(pl.frames))
			for ; produced < due; produced++ {
				e.source(buf)
				pl.capture(buf)
			}
			time.Sleep(time.Millisecond)
		}
	}
	for {
		select {
		case <-stop:
			return
		default:
		}
		pl.in.wait(100)
		pl.drain()
	}
}

// resolveDevices applies defaults and the safety rules.
func resolveDevices(cfg Config, devs []Device, fakeInput bool) (in, out, mon Device, err error) {
	byName := func(name string) (Device, bool) {
		for _, d := range devs {
			if d.Name == name {
				return d, true
			}
		}
		return Device{}, false
	}

	if cfg.OutputDevice == "" {
		// The Sourdine feed (found by UID in Start, not by PortAudio).
		out = Device{Name: FeedName, MaxOutputChannels: 1, IsVirtual: true}
	} else {
		var ok bool
		if out, ok = byName(cfg.OutputDevice); !ok || out.MaxOutputChannels == 0 {
			return in, out, mon, fmt.Errorf("audio: output device %q not found or has no outputs", cfg.OutputDevice)
		}
	}

	if !fakeInput {
		if cfg.InputDevice == "" {
			phys := PhysicalInputs(devs)
			for _, d := range phys {
				if d.IsDefaultInput {
					in = d
				}
			}
			if in.Name == "" {
				if len(phys) == 0 {
					return in, out, mon, ErrNoInput
				}
				in = phys[0]
			}
		} else {
			var ok bool
			if in, ok = byName(cfg.InputDevice); !ok || in.MaxInputChannels == 0 {
				return in, out, mon, fmt.Errorf("audio: input device %q not found or has no inputs", cfg.InputDevice)
			}
		}
		if in.Name == out.Name {
			if out.IsVirtual {
				return in, out, mon, fmt.Errorf("%w: %q would hear its own output", ErrFeedbackLoop, in.Name)
			}
			return in, out, mon, fmt.Errorf("%w: %q", ErrSameDevice, in.Name)
		}
		if in.IsVirtual && !cfg.AllowVirtualInput {
			return in, out, mon, fmt.Errorf("%w: %q", ErrVirtualInput, in.Name)
		}
	}

	if cfg.MonitorDevice != "" {
		var ok bool
		if mon, ok = byName(cfg.MonitorDevice); !ok || mon.MaxOutputChannels == 0 {
			return in, out, mon, fmt.Errorf("audio: monitor device %q not found or has no outputs", cfg.MonitorDevice)
		}
		if mon.Name == out.Name {
			return in, out, mon, fmt.Errorf("%w: monitor and output are both %q", ErrSameDevice, mon.Name)
		}
	}
	return in, out, mon, nil
}

// watch is the hot-plug watchdog. CoreAudio does not report a vanished
// device through PortAudio's callback API: the callbacks simply stop. So we
// check that every stream keeps calling back; if one stalls we record the
// error and shut the engine down.
func (e *Engine) watch(gen uint64, pl *pipeline, stop <-chan struct{}, done chan<- struct{}, inName, outName string, fake bool) {
	defer close(done)
	tick := time.NewTicker(watchInterval)
	defer tick.Stop()
	counters := []func() uint64{pl.in.Callbacks}
	names := []string{"input " + fmt.Sprintf("%q", inName)}
	if fake {
		counters[0] = pl.blocks.Load
	}
	for _, s := range pl.sinks {
		counters = append(counters, s.ring.Callbacks)
		names = append(names, "output "+fmt.Sprintf("%q", outName))
	}
	last := make([]uint64, len(counters))
	seen := make([]time.Time, len(counters))
	started := make([]bool, len(counters))
	now := time.Now()
	for i, c := range counters {
		last[i], seen[i] = c(), now
	}
	for {
		select {
		case <-stop:
			return
		case now := <-tick.C:
			for i, c := range counters {
				if v := c(); v != last[i] {
					last[i], seen[i], started[i] = v, now, true
				}
				limit := stallTimeout
				if !started[i] {
					limit = startTimeout
				}
				if now.Sub(seen[i]) > limit {
					go e.shutdown(gen, fmt.Errorf("%w: %s", ErrStalled, names[i]), false)
					return
				}
			}
		}
	}
}

// Stop stops streaming and closes the devices. Safe to call when stopped.
func (e *Engine) Stop() error {
	e.mu.Lock()
	gen := e.gen
	e.mu.Unlock()
	return e.shutdown(gen, nil, true)
}

func (e *Engine) shutdown(gen uint64, cause error, waitWatch bool) error {
	e.mu.Lock()
	if !e.running || e.gen != gen {
		e.mu.Unlock()
		return nil
	}
	if cause != nil {
		e.err = cause
	}
	e.running = false
	streams := e.streams
	e.streams = nil
	pl := e.pl
	stop, done, work := e.stopCh, e.watchDone, e.workDone
	close(stop)
	e.mu.Unlock()

	if waitWatch {
		<-done
	}
	var errs []error
	for _, s := range streams { // input first: stop producing, then outputs
		if err := s.close(); err != nil {
			errs = append(errs, err)
			leakedMu.Lock() // a callback may still run: keep its rings alive
			leaked = append(leaked, pl)
			leakedMu.Unlock()
		}
	}
	select { // the worker waits at most 100 ms on the input signal
	case <-work:
	case <-time.After(closeTimeout):
	}
	runningEngines.Add(-1)
	return errors.Join(errs...)
}

// withTimeout runs fn but gives up waiting after d (fn keeps running in
// the background: CoreAudio calls cannot be cancelled).
func withTimeout(d time.Duration, fn func() error) error {
	ch := make(chan error, 1)
	go func() { ch <- fn() }()
	select {
	case err := <-ch:
		return err
	case <-time.After(d):
		return fmt.Errorf("audio: CoreAudio call timed out after %v", d)
	}
}

// Stats returns a snapshot. Counters keep their last values after Stop.
func (e *Engine) Stats() EngineStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := EngineStats{
		Running:          e.running,
		InputDevice:      e.inName,
		OutputDevice:     e.outName,
		InputSampleRate:  e.inRate,
		OutputSampleRate: e.outRate,
	}
	pl := e.pl
	if pl == nil || len(pl.sinks) == 0 {
		return st
	}
	s := pl.sinks[0]
	st.Underruns = s.ring.Underruns()
	st.Overruns = s.ring.Overflows() + pl.in.Overflows()
	st.BufferedFrames = s.ring.Len()
	st.DriftCorrections = s.corrections.Load()
	st.DriftPPM = math.Float64frombits(s.ppmBits.Load())
	st.InputBurstMs = math.Float64frombits(pl.burstBits.Load()) / 1000
	st.InputPeak = math.Float32frombits(pl.inPeak.Load())
	st.OutputPeak = s.ring.Peak()
	st.InputSilent = pl.inSilent.Load()
	st.MaxCallbackGapMs = float64(s.ring.MaxGapUs()) / 1000
	st.MaxWorkerDelayMs = float64(pl.maxDelayUs.Load()) / 1000
	st.MaxProcessMs = float64(pl.maxProcUs.Load()) / 1000
	st.InputLatencyMs = e.inLatMs
	st.OutputLatencyMs = e.outLatMs
	st.RingLatencyMs = s.ringLatencyMs()
	st.LatencyMs = st.InputLatencyMs + st.RingLatencyMs + st.OutputLatencyMs
	return st
}

// ringLatencyMs is the average time a sample waits in the output ring.
func (s *sink) ringLatencyMs() float64 {
	return math.Float64frombits(s.latFrames.Load()) / s.rate * 1000
}
