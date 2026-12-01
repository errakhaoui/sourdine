//go:build !demo

package main

// wire.go is the only file that imports the real audio and denoise
// packages. It adapts them to internal/app's small interfaces.

import (
	"context"
	"fmt"
	"log"
	"math"
	"sourdine/internal/agc"
	"sync"
	"sync/atomic"

	"sourdine/internal/app"
	"sourdine/internal/audio"
	"sourdine/internal/denoise"
	"sourdine/internal/dictation"
	"sourdine/internal/guard"
	"sourdine/internal/meeting"
	"sourdine/internal/meetrec"
	"sourdine/internal/playback"
	"sourdine/internal/transcribe"
)

// The real dictator takes the vocabulary prompt (learn_iface.go).
var _ promptTranscriber = (*transcribe.Dictator)(nil)

func newBackend() (*backend, error) {
	if err := audio.Init(); err != nil {
		return nil, fmt.Errorf("audio init: %w", err)
	}
	// The denoiser: RNNoise for full-band mics, the 16 kHz model for
	// Bluetooth headsets and other narrow-band mics; chosen again every
	// time the engine starts (switching mic switches model).
	sup, err := newSwitchSup()
	if err != nil {
		audio.Terminate()
		return nil, fmt.Errorf("denoiser: %w", err)
	}
	// The guard bypasses the denoiser if it ever erases the voice.
	gd := guard.New(sup)
	// Then the automatic voice level brings a quiet voice up.
	lv := agc.New(gd)
	eng := &realEngine{proc: lv, sup: sup, guard: gd}
	// Meetings: the recorder takes the denoised mic from the engine (a
	// sink) and the other participants from a system-audio tap; it also
	// tells when a call is going on (another app opened the Sourdine mic).
	rec := meetrec.New(eng)
	// Dictation: the same denoised mic, recorded while the key is held.
	dictRec := &dictation.MicRecorder{}
	eng.SetDictationSink(dictRec)
	dictator := transcribe.NewDictator(transcribe.Options{})
	return &backend{
		player: func(dir string) (app.Player, error) {
			p, err := playback.Open(dir)
			if err != nil {
				return nil, err
			}
			return p, nil
		},
		dictation:   &dictationBackend{rec: dictRec, tr: dictator},
		guard:       gd,
		voice:       lv,
		recorder:    rec,
		calls:       rec,
		transcriber: realTranscriber{},
		devices:     &realDevices{eng: eng},
		engine:      eng,
		suppressor:  realSuppressor{sup},
		// The Sourdine microphone: probed through CoreAudio, installed by
		// the scripts bundled in Sourdine.app/Contents/Resources.
		driver: &app.SystemDriver{
			Resources:   app.AppResourcesDir(),
			ProbeFunc:   audio.DriverStatus,
			VersionFunc: audio.DriverVersion,
		},
		close: func() {
			dictator.Close()
			eng.Stop()
			sup.Close()
			audio.Terminate()
		},
	}, nil
}

type realDevices struct{ eng *realEngine }

func (d *realDevices) ListDevices() ([]app.Device, error) {
	// PortAudio only sees devices present when it was initialised:
	// re-initialise it when no stream is open (the controller stops the
	// engine before an explicit Refresh).
	if !d.eng.active() {
		if err := audio.Rescan(); err != nil {
			return nil, err
		}
	}
	devs, err := audio.ListDevices()
	if err != nil {
		return nil, err
	}
	out := make([]app.Device, 0, len(devs))
	for _, d := range devs {
		out = append(out, app.Device{
			Name:           d.Name,
			Inputs:         d.MaxInputChannels,
			Outputs:        d.MaxOutputChannels,
			IsDefaultInput: d.IsDefaultInput,
			IsVirtual:      d.IsVirtual,
			IsBluetooth:    d.IsBluetooth,
		})
	}
	return out, nil
}

// realEngine creates a fresh audio.Engine for every Start. It always
// writes to the Sourdine microphone (the hidden "Sourdine Feed").
type realEngine struct {
	proc  audio.BufferProcessor // agc -> guard -> sup
	sup   *switchSup
	guard *guard.Guard
	mu    sync.Mutex
	eng   *audio.Engine
	// mux feeds the denoised mic to the call recorder (slot 0) and to
	// dictation (slot 1); it is installed on every engine started.
	mux audio.Mux
}

// SetSink installs the call recorder's sink (meetrec.MicSource); it
// survives engine restarts.
func (e *realEngine) SetSink(s audio.Sink) { e.mux.Set(0, s) }

// SetDictationSink installs the dictation recorder's sink.
func (e *realEngine) SetDictationSink(s audio.Sink) { e.mux.Set(1, s) }

func (e *realEngine) Start(input string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.eng != nil {
		e.eng.Stop()
		e.eng = nil
	}
	// The audio thread is stopped: safe to swap the denoise model.
	rate, bw := inputBand(input)
	if err := e.sup.choose(denoise.IsNarrowband(rate, bw)); err != nil {
		log.Printf("denoiser: %v", err)
	}
	eng := audio.NewEngine()
	eng.SetSink(&e.mux)
	cfg := audio.Config{
		InputDevice:     input,
		SampleRate:      denoise.SampleRate,
		FramesPerBuffer: denoise.FrameSize,
		Mix:             audio.MixAverage,
	}
	if err := eng.Start(cfg, e.proc); err != nil {
		return err
	}
	e.eng = eng
	return nil
}

func (e *realEngine) active() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.eng != nil
}

func (e *realEngine) Stop() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.eng == nil {
		return nil
	}
	err := e.eng.Stop()
	e.eng = nil
	return err
}

func (e *realEngine) Stats() app.EngineStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.eng == nil {
		return app.EngineStats{}
	}
	s := e.eng.Stats()
	return app.EngineStats{
		Running:     s.Running,
		LatencyMs:   s.LatencyMs,
		Underruns:   s.Underruns,
		Overruns:    s.Overruns,
		InputSilent: s.InputSilent,
	}
}

func (e *realEngine) Err() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.eng == nil {
		return nil
	}
	return e.eng.Err()
}

// inputBand returns the native rate of the input device (input == "" is
// the default mic) and a bandwidth hint: a Bluetooth mic on macOS runs the
// HFP call profile (8 or 16 kHz codec, nothing above 8 kHz) whatever rate
// the stream is opened at.
func inputBand(input string) (rate, bandwidthHz float64) {
	devs, err := audio.ListDevices()
	if err != nil {
		return 0, 0
	}
	for _, d := range devs {
		if d.MaxInputChannels == 0 || (input == "" && !d.IsDefaultInput) || (input != "" && d.Name != input) {
			continue
		}
		if d.IsBluetooth {
			bandwidthHz = 8000
		}
		return d.DefaultSampleRate, bandwidthHz
	}
	return 0, 0
}

// switchSup is the Suppressor the app and the engine see. It holds a
// denoise.Suppressor around RNNoise or the narrowband model and swaps it
// (keeping on/off and strength) when the engine restarts on a mic of the
// other kind. choose must only run while the audio thread is stopped.
type switchSup struct {
	cur    atomic.Pointer[denoise.Suppressor]
	narrow bool
}

func newSwitchSup() (*switchSup, error) {
	p, err := denoise.NewRNNoise()
	if err != nil {
		return nil, err
	}
	s := &switchSup{}
	s.cur.Store(denoise.NewSuppressor(p))
	return s, nil
}

// choose installs the narrowband model (narrow) or RNNoise.
func (s *switchSup) choose(narrow bool) error {
	if narrow == s.narrow {
		return nil
	}
	var p denoise.Processor
	var err error
	if narrow {
		p, err = denoise.NewNarrowband()
	} else {
		p, err = denoise.NewRNNoise()
	}
	if err != nil {
		return err
	}
	old := s.cur.Load()
	n := denoise.NewSuppressor(p)
	n.SetEnabled(old.Enabled())
	n.SetStrength(old.Strength())
	s.cur.Store(n)
	s.narrow = narrow
	log.Printf("denoiser: %s model (latency %.0f ms)", map[bool]string{true: "narrow-band 16 kHz", false: "RNNoise 48 kHz"}[narrow],
		math.Round(1000*float64(n.LatencySamples())/denoise.SampleRate))
	return old.Close()
}

func (s *switchSup) ProcessBuffer(out, in []float32) { s.cur.Load().ProcessBuffer(out, in) }
func (s *switchSup) SetEnabled(on bool)              { s.cur.Load().SetEnabled(on) }
func (s *switchSup) Enabled() bool                   { return s.cur.Load().Enabled() }
func (s *switchSup) SetStrength(v float32)           { s.cur.Load().SetStrength(v) }
func (s *switchSup) Strength() float32               { return s.cur.Load().Strength() }
func (s *switchSup) LatencySamples() int             { return s.cur.Load().LatencySamples() }
func (s *switchSup) Stats() denoise.Stats            { return s.cur.Load().Stats() }
func (s *switchSup) Close() error                    { return s.cur.Load().Close() }

// realSuppressor converts denoise.Stats to app.Levels.
type realSuppressor struct{ s *switchSup }

func (r realSuppressor) SetEnabled(on bool)    { r.s.SetEnabled(on) }
func (r realSuppressor) Enabled() bool         { return r.s.Enabled() }
func (r realSuppressor) SetStrength(v float32) { r.s.SetStrength(v) }
func (r realSuppressor) LatencySamples() int   { return r.s.LatencySamples() }
func (r realSuppressor) Stats() app.Levels {
	st := r.s.Stats()
	return app.Levels{VAD: st.VAD, InputDBFS: st.InputDBFS, OutputDBFS: st.OutputDBFS}
}

// realTranscriber adapts internal/transcribe (whisper.cpp + diarization,
// default options) to app.Transcriber.
type realTranscriber struct{}

func (realTranscriber) ModelsReady() bool { return transcribe.ModelsReady() }

func (realTranscriber) EnsureModels(ctx context.Context, progress func(float64)) error {
	return transcribe.EnsureModels(ctx, func(_ string, f float64) { progress(f) })
}

func (realTranscriber) Transcribe(ctx context.Context, dir string, progress func(string, float64)) (*meeting.Transcript, error) {
	return transcribe.Transcribe(ctx, dir, transcribe.Options{}, progress)
}
