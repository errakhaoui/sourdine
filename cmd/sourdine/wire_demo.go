//go:build demo

package main

// wire_demo.go replaces wire.go with `-tags demo`: fake devices and a
// fake engine with moving meters, to try the UI without audio.

import (
	"context"
	"log"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"sourdine/internal/app"
	"sourdine/internal/meeting"
)

func newBackend() (*backend, error) {
	s := &demoSuppressor{enabled: true, strength: 1, start: time.Now()}
	// Meetings live in a throw-away directory unless SOURDINE_MEETINGS is
	// set; SOURDINE_DEMO_SEED=1 fills it with sample meetings.
	if os.Getenv(meeting.RootEnv) == "" {
		dir, err := os.MkdirTemp("", "sourdine-demo-meetings-")
		if err == nil {
			os.Setenv(meeting.RootEnv, dir)
		}
	}
	if os.Getenv("SOURDINE_DEMO_SEED") == "1" {
		if root, err := meeting.DefaultRoot(); err == nil {
			demoSeed(meeting.NewStore(root))
		}
	}
	return &backend{
		player:      func(dir string) (app.Player, error) { return &demoPlayer{dur: 66 * time.Second}, nil },
		recorder:    &demoRecorder{},
		calls:       demoCalls{start: time.Now()},
		transcriber: &demoTranscriber{ready: os.Getenv("SOURDINE_DEMO_MODELS") != "missing"},
		devices:     demoDevices{},
		engine:      &demoEngine{},
		suppressor:  s,
		driver:      &demoDriver{installed: os.Getenv("SOURDINE_DEMO_DRIVER") != "missing"},
		close:       func() {},
	}, nil
}

// demoDriver pretends to install the Sourdine microphone (2 s "password
// window"). SOURDINE_DEMO_DRIVER=missing starts without it.
type demoDriver struct {
	mu        sync.Mutex
	installed bool
}

func (d *demoDriver) Probe() (bool, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.installed {
		return true, "1.0.0"
	}
	return false, ""
}
func (d *demoDriver) BundledVersion() string { return "1.0.0" }
func (d *demoDriver) Install() error {
	time.Sleep(2 * time.Second)
	d.mu.Lock()
	d.installed = true
	d.mu.Unlock()
	return nil
}
func (d *demoDriver) Uninstall() error {
	time.Sleep(time.Second)
	d.mu.Lock()
	d.installed = false
	d.mu.Unlock()
	return nil
}

type demoDevices struct{}

func (demoDevices) ListDevices() ([]app.Device, error) {
	return []app.Device{
		{Name: "MacBook Pro Microphone", Inputs: 1, IsDefaultInput: true},
		{Name: "AirPods Pro", Inputs: 1, Outputs: 2, IsBluetooth: true},
		{Name: "MacBook Pro Speakers", Outputs: 2},
		{Name: "Sourdine", Inputs: 1, IsVirtual: true},
	}, nil
}

type demoEngine struct {
	mu      sync.Mutex
	running bool
}

func (e *demoEngine) Start(string) error {
	e.mu.Lock()
	e.running = true
	e.mu.Unlock()
	return nil
}
func (e *demoEngine) Stop() error { e.mu.Lock(); e.running = false; e.mu.Unlock(); return nil }
func (e *demoEngine) Err() error  { return nil }
func (e *demoEngine) Stats() app.EngineStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	return app.EngineStats{Running: e.running, LatencyMs: 20}
}

type demoSuppressor struct {
	mu       sync.Mutex
	enabled  bool
	strength float32
	start    time.Time
}

func (s *demoSuppressor) SetEnabled(on bool)    { s.mu.Lock(); s.enabled = on; s.mu.Unlock() }
func (s *demoSuppressor) Enabled() bool         { s.mu.Lock(); defer s.mu.Unlock(); return s.enabled }
func (s *demoSuppressor) SetStrength(v float32) { s.mu.Lock(); s.strength = v; s.mu.Unlock() }
func (s *demoSuppressor) LatencySamples() int   { return 480 }
func (s *demoSuppressor) Stats() app.Levels {
	t := time.Since(s.start).Seconds()
	speech := float32(0.5 + 0.5*math.Sin(t*2.1)*math.Sin(t*7.3))
	in := -40 + 25*speech
	out := in
	if s.Enabled() && speech < 0.4 {
		out = -60
	}
	return app.Levels{VAD: speech, InputDBFS: in, OutputDBFS: out}
}

// ---- meetings ----

// demoCalls: SOURDINE_DEMO_CALL=on pretends a call is always going on;
// SOURDINE_DEMO_CALL=45s pretends one runs for the first 45 s.
type demoCalls struct{ start time.Time }

func (c demoCalls) CallActive() (bool, error) {
	v := os.Getenv("SOURDINE_DEMO_CALL")
	if v == "on" {
		return true, nil
	}
	if d, err := time.ParseDuration(v); err == nil {
		return time.Since(c.start) < d, nil
	}
	return false, nil
}
func (demoCalls) CallApp() string { return "zoom.us" }

// demoRecorder writes silent WAV files whose length follows the clock.
type demoRecorder struct {
	mu    sync.Mutex
	dir   string
	start time.Time
}

func (r *demoRecorder) Start(dir string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dir, r.start = dir, time.Now()
	return nil
}

func (r *demoRecorder) Stop() (meeting.RecordStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sec := time.Since(r.start).Seconds()
	n := int(sec * meeting.SampleRate * 2)
	for _, f := range []string{meeting.MicFile, meeting.SystemFile} {
		os.WriteFile(filepath.Join(r.dir, f), make([]byte, 44+n), 0o644)
	}
	return meeting.RecordStats{MicSeconds: sec, SystemSeconds: sec, SystemOK: true}, nil
}

// demoTranscriber "downloads" its model in 5 s the first time, then
// takes 8 s per meeting and returns a canned three-speaker transcript.
type demoTranscriber struct {
	mu    sync.Mutex
	ready bool
}

func (t *demoTranscriber) ModelsReady() bool { t.mu.Lock(); defer t.mu.Unlock(); return t.ready }

func (t *demoTranscriber) EnsureModels(ctx context.Context, progress func(float64)) error {
	if err := demoWork(ctx, 5*time.Second, func(f float64) { progress(f) }); err != nil {
		return err
	}
	t.mu.Lock()
	t.ready = true
	t.mu.Unlock()
	return nil
}

func (t *demoTranscriber) Transcribe(ctx context.Context, dir string, progress func(string, float64)) (*meeting.Transcript, error) {
	if err := demoWork(ctx, 8*time.Second, func(f float64) { progress("transcribing", f) }); err != nil {
		return nil, err
	}
	return demoTranscript(), nil
}

func demoWork(ctx context.Context, d time.Duration, progress func(float64)) error {
	const steps = 40
	for i := 1; i <= steps; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d / steps):
		}
		progress(float64(i) / steps)
	}
	return nil
}

func demoTranscript() *meeting.Transcript {
	s := func(sec int) time.Duration { return time.Duration(sec) * time.Second }
	return &meeting.Transcript{
		Language: "en", Model: "demo", CreatedAt: time.Now(),
		Speakers: []meeting.Speaker{{ID: meeting.Me, Name: "Me", IsMe: true}, {ID: "s1", Name: "Speaker 1"}, {ID: "s2", Name: "Speaker 2"}},
		Segments: []meeting.Segment{
			{Start: s(2), End: s(6), Speaker: meeting.Me, Text: "Morning everyone. Shall we start with the launch checklist?"},
			{Start: s(7), End: s(18), Speaker: "s1", Text: "Yes. The installer is signed, and the driver passed the review on Friday. We still need the French screenshots for the store page."},
			{Start: s(19), End: s(27), Speaker: "s2", Text: "I can take the screenshots today. Do we ship the light theme too?"},
			{Start: s(29), End: s(40), Speaker: meeting.Me, Text: "Not in this version. Dark only, light comes with the next update. Let's keep the scope small."},
			{Start: s(42), End: s(50), Speaker: "s1", Text: "Agreed. Then the last open point is the transcription model size: about six hundred megabytes."},
			{Start: s(51), End: s(58), Speaker: meeting.Me, Text: "Fine, it downloads once, on first use, with a progress bar."},
			{Start: s(61), End: s(66), Speaker: "s2", Text: "Perfect. I'll send the screenshots by tonight."},
		},
	}
}

// demoSeed adds sample meetings (done, failed) to an empty store.
func demoSeed(st *meeting.Store) {
	if ms, _ := st.List(); len(ms) > 0 {
		return
	}
	now := time.Now()
	add := func(ago time.Duration, title string, dur time.Duration, state meeting.State, errMsg, app string) {
		m, err := st.Create(now.Add(-ago), title)
		if err != nil {
			log.Printf("demo seed: %v", err)
			return
		}
		m.Duration, m.State, m.Error, m.App, m.Progress = dur, state, errMsg, app, 1
		st.Save(m)
		if state == meeting.Done {
			st.SaveTranscript(m.ID, demoTranscript())
		}
	}
	add(26*time.Hour, "Launch checklist", 32*time.Minute, meeting.Done, "", "Google Chrome")
	add(6*24*time.Hour, "Weekly sync", 64*time.Minute, meeting.Failed, "whisper: out of memory", "zoom.us")
	add(9*24*time.Hour, "Customer call: Acme", 41*time.Minute, meeting.Done, "", "Microsoft Teams")
}

// demoPlayer plays nothing, but its clock moves.
type demoPlayer struct {
	mu      sync.Mutex
	dur     time.Duration
	pos     time.Duration
	since   time.Time
	playing bool
	speed   float64
}

func (p *demoPlayer) now() time.Duration {
	if !p.playing {
		return p.pos
	}
	sp := p.speed
	if sp == 0 {
		sp = 1
	}
	return min(p.dur, p.pos+time.Duration(float64(time.Since(p.since))*sp))
}
func (p *demoPlayer) Play() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.playing, p.since = true, time.Now()
	return nil
}
func (p *demoPlayer) Pause() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pos, p.playing = p.now(), false
}
func (p *demoPlayer) Seek(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pos, p.since = d, time.Now()
}
func (p *demoPlayer) Position() time.Duration { p.mu.Lock(); defer p.mu.Unlock(); return p.now() }
func (p *demoPlayer) Duration() time.Duration { return p.dur }
func (p *demoPlayer) Playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.playing && p.now() >= p.dur {
		p.pos, p.playing = p.dur, false
	}
	return p.playing
}
func (p *demoPlayer) SetSpeed(s float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pos, p.since, p.speed = p.now(), time.Now(), s
}
func (p *demoPlayer) OnEnd(func()) {}
func (p *demoPlayer) Close() error { return nil }
