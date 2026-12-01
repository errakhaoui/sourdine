// Package app holds Sourdine's application logic: which devices to use,
// when to start and restart the audio engine, and what to show the user.
// It knows nothing about the GUI and nothing about PortAudio or RNNoise:
// it talks to them through the small interfaces below, so it can be
// tested with fakes.
package app

import (
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sourdine/internal/guard"
)

// Device is one audio device, as the controller needs to see it.
type Device struct {
	Name           string
	Inputs         int  // max input channels
	Outputs        int  // max output channels
	IsDefaultInput bool // the system default microphone
	IsVirtual      bool // virtual device (Sourdine itself, loopback drivers): never a mic choice
	IsBluetooth    bool // Bluetooth headset or earbuds (phone-quality mic)
}

// DeviceLister lists the audio devices currently present.
type DeviceLister interface {
	ListDevices() ([]Device, error)
}

// EngineStats is a snapshot of the audio engine.
type EngineStats struct {
	Running   bool
	LatencyMs float64 // buffering latency of the engine (without the denoiser)
	Underruns uint64
	Overruns  uint64
	// InputSilent: the mic delivers exact zeros (usually macOS denied
	// microphone access).
	InputSilent bool
}

// Engine moves audio from a microphone, through the suppressor, to the
// Sourdine virtual microphone (always: there is no output to choose).
// Start and Stop may block for a while; the controller only calls them
// from its own goroutine.
type Engine interface {
	Start(input string) error
	Stop() error
	Stats() EngineStats
	// Err reports a fatal error of the running stream (device unplugged...).
	Err() error
}

// Levels are the live meters, read from the suppressor.
type Levels struct {
	VAD        float32 // voice activity probability 0..1
	InputDBFS  float32 // dBFS, <= 0
	OutputDBFS float32 // dBFS, <= 0
}

// Suppressor is the denoiser seen from the UI. All methods must be cheap
// and safe to call from any goroutine (the real one uses atomics).
type Suppressor interface {
	SetEnabled(bool)
	Enabled() bool
	SetStrength(float32)
	Stats() Levels
	LatencySamples() int
}

// VoiceLeveler is the automatic voice level (*agc.AGC).
type VoiceLeveler interface{ SetEnabled(bool) }

// DenoiseGuard is the safety net around the denoiser (*guard.Guard).
type DenoiseGuard interface {
	Stats() guard.Stats
	Reset()
}

// SampleRate is the engine sample rate, used to turn samples into ms.
const SampleRate = 48000

// SilenceDBFS is reported as level when nothing is running.
const SilenceDBFS = -100

// DriverHint is the SetupHint while the Sourdine microphone is not
// installed (Status.Driver says more).
const DriverHint = "The Sourdine microphone is not installed."

// NoMicHint is shown when no physical microphone is connected.
const NoMicHint = "No microphone found. Connect one, then choose Refresh devices."

// SilentMicHint is shown when the microphone only delivers digital silence.
const SilentMicHint = "No sound from the microphone. Allow Sourdine in " +
	"System Settings > Privacy & Security > Microphone."

// Options configures a Controller.
type Options struct {
	ConfigPath string // where config.json lives (DefaultConfigPath in the app)
	Devices    DeviceLister
	Engine     Engine
	Suppressor Suppressor
	// Driver manages the Sourdine microphone. nil means "always there"
	// (tests of other features).
	Driver        DriverManager
	PollInterval  time.Duration // how often Engine.Err/Stats are read; default 250 ms
	RetryInterval time.Duration // delay before restarting after a failure; default 3 s
	// DriverSettle is how long to wait after an install before using the
	// driver (coreaudiod restarts); default 2 s. DriverTimeout bounds the
	// wait for its device to appear; default 30 s.
	DriverSettle  time.Duration
	DriverTimeout time.Duration
	// Meetings records calls and transcribes them (meetings.go). nil
	// disables the feature.
	Meetings *MeetingOptions
	// Guard watches the denoiser and bypasses it when it erases the voice
	// (internal/guard). nil disables the safety net in the UI.
	Guard DenoiseGuard
	// VoiceLevel is the automatic voice level; nil = none (no-op).
	VoiceLevel VoiceLeveler
	// Player opens the audio of a meeting for playback (playback.go).
	// nil disables playback.
	Player PlayerOpener
}

// Status is a snapshot for the UI. It is a plain value: safe to keep.
type Status struct {
	Running           bool // audio is flowing mic -> Sourdine microphone
	Starting          bool // user wants audio on, engine not running yet
	NoiseCancellation bool // denoiser on (false = pass-through)
	Strength          float32
	DockAtTop         bool     // compact bar docked at the top of the screen
	DictationEnabled  bool     // push-to-talk dictation is on
	VocabLearn        bool     // dictation learns from the user's corrections
	DictationStyle    bool     // dictation adapts its style to the target app
	VoiceLevel        bool     // automatic voice level is on
	Inputs            []string // physical microphones
	Input             string   // microphone actually used
	InputBluetooth    bool     // that microphone is Bluetooth (phone quality: suggest the Mac's mic)
	InputDBFS         float32
	OutputDBFS        float32
	VAD               float32
	LatencyMs         float64 // engine buffering + denoiser frame
	Underruns         uint64
	Overruns          uint64
	Error             string // last error, "" when fine
	SetupHint         string // what the user must do (DriverHint, NoMicHint)
	Notice            string // informational (fallback device...)
	// Structured versions of the notices, for a localised UI.
	MissingInput string // saved microphone that is not connected ("" when fine)
	MicSilent    bool   // the mic delivers digital silence (permission denied?)
	// DenoiseGuardTripped: the denoiser was erasing the voice and was
	// bypassed automatically (the mic passes through untouched). Cleared
	// by ResetDenoiseGuard, by turning noise cancellation on again, or by a
	// microphone change.
	DenoiseGuardTripped bool

	// The Sourdine microphone (driver).
	Driver          DriverState
	DriverInstalled bool   // its device exists (audio can flow)
	DriverVersion   string // installed version, "" if none
	DriverBundled   string // version shipped in the app, "" if none
	CanInstall      bool   // the app carries the driver and its installer
	DriverError     string // why the last install/uninstall failed
	DriverCancelled bool   // the user closed the password window last time

	// Meetings (call recording and transcripts).
	AutoTranscribe bool // "Transcribe calls automatically"
	Meeting        MeetingStatus
}

// NeedsDriver reports whether the Sourdine microphone blocks audio
// (missing, being installed or removed, or waiting to appear).
func (s Status) NeedsDriver() bool {
	switch s.Driver {
	case DriverMissing, DriverInstalling, DriverStarting, DriverUninstalling:
		return true
	case DriverFailed:
		return !s.DriverInstalled
	}
	return false
}

// Controller owns the configuration and the audio engine.
//
// Threads: every public method returns quickly and may be called from the
// UI goroutine. Work that touches the audio engine or the disk is queued
// to one private goroutine (loop), so the engine is only ever driven from
// a single goroutine and the UI never waits for audio.
type Controller struct {
	opts        Options
	guardLogged atomic.Bool // the current trip was logged
	qmu         sync.Mutex
	queue       []func()      // commands for the loop goroutine (unbounded: post never blocks)
	wake        chan struct{} // signals that queue is not empty
	quit        chan struct{}
	done        chan struct{}
	once        sync.Once

	mu       sync.Mutex // guards the fields below; never held during engine calls
	cfg      Config
	dirty    bool // cfg must be saved
	devices  []Device
	sel      selection
	wantRun  bool
	running  bool
	stats    EngineStats
	errMsg   string
	lastFail time.Time

	// driver (see driver.go)
	drv          DriverState
	drvInstalled bool
	drvVersion   string
	drvBundled   string
	drvErr       string
	drvCancelled bool
	drvSettle    time.Time // install done: do not use the driver before
	drvDeadline  time.Time // install done: give up waiting after
	drvGoneUntil time.Time // uninstall done: ignore a lingering device until

	meet *meetings // nil without Options.Meetings
}

// New loads the configuration, applies it to the suppressor and starts the
// controller goroutine. It does not start audio: call Start.
func New(opts Options) (*Controller, error) {
	if opts.Devices == nil || opts.Engine == nil || opts.Suppressor == nil {
		return nil, fmt.Errorf("app: Devices, Engine and Suppressor are required")
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 250 * time.Millisecond
	}
	if opts.RetryInterval <= 0 {
		opts.RetryInterval = 3 * time.Second
	}
	if opts.DriverSettle <= 0 {
		opts.DriverSettle = 2 * time.Second
	}
	if opts.DriverTimeout <= 0 {
		opts.DriverTimeout = 30 * time.Second
	}
	c := &Controller{
		opts: opts,
		wake: make(chan struct{}, 1),
		quit: make(chan struct{}),
		done: make(chan struct{}),
		cfg:  DefaultConfig(),
	}
	if opts.ConfigPath != "" {
		cfg, err := LoadConfig(opts.ConfigPath)
		c.cfg = cfg
		if err != nil {
			c.errMsg = err.Error()
		}
	}
	opts.Suppressor.SetEnabled(c.cfg.NoiseCancellation)
	opts.Suppressor.SetStrength(c.cfg.Strength)
	if opts.VoiceLevel != nil {
		opts.VoiceLevel.SetEnabled(c.cfg.VoiceLevel)
	}
	if o := opts.Meetings; o != nil {
		if o.Store == nil {
			return nil, fmt.Errorf("app: Meetings.Store is required")
		}
		c.meet = newMeetings(*o, c.autoTranscribe, c.keepAudio)
	}
	go c.loop()
	return c, nil
}

// Start asks for audio to flow. It refreshes the device list first.
func (c *Controller) Start() {
	c.post(func() {
		c.mu.Lock()
		c.wantRun = true
		c.mu.Unlock()
		c.checkDriver()
		c.refreshDevices()
		c.tryStart()
	})
}

// Stop stops audio.
func (c *Controller) Stop() {
	c.post(func() {
		c.mu.Lock()
		c.wantRun = false
		c.mu.Unlock()
		c.stopEngine()
	})
}

// SetNoiseCancellation turns the denoiser on or off (off = pass-through).
// It takes effect immediately; audio keeps flowing either way.
func (c *Controller) SetNoiseCancellation(on bool) {
	c.opts.Suppressor.SetEnabled(on)
	if on {
		c.ResetDenoiseGuard()
	}
	c.mu.Lock()
	c.cfg.NoiseCancellation = on
	c.dirty = true
	c.mu.Unlock()
}

// ResetDenoiseGuard clears an automatic bypass and gives the denoiser
// another try ("Try again" in the Noise tab).
func (c *Controller) ResetDenoiseGuard() {
	if c.opts.Guard == nil {
		return
	}
	c.opts.Guard.Reset()
	c.guardLogged.Store(false)
	// Reset re-enables the denoiser; honour the user's own switch.
	c.mu.Lock()
	on := c.cfg.NoiseCancellation
	c.mu.Unlock()
	c.opts.Suppressor.SetEnabled(on)
}

// SetStrength sets the wet/dry mix, 0..1. Cheap: fine for slider drags.
func (c *Controller) SetStrength(v float32) {
	v = clamp01(v)
	c.opts.Suppressor.SetStrength(v)
	c.mu.Lock()
	c.cfg.Strength = v
	c.dirty = true
	c.mu.Unlock()
}

// SetDockAtTop shows or hides the bar docked at the top of the screen.
// It only changes (and persists) the setting; the GUI acts on Status.
func (c *Controller) SetDockAtTop(on bool) {
	c.mu.Lock()
	if c.cfg.DockAtTop != on {
		c.cfg.DockAtTop = on
		c.dirty = true
	}
	c.mu.Unlock()
}

// SetDictation turns push-to-talk dictation on or off. It only changes
// (and persists) the setting; the GUI acts on Status.DictationEnabled.
func (c *Controller) SetDictation(on bool) {
	c.mu.Lock()
	if c.cfg.DictationEnabled != on {
		c.cfg.DictationEnabled = on
		c.dirty = true
	}
	c.mu.Unlock()
}

// SetVocabLearn turns learning from corrections on or off (persisted).
func (c *Controller) SetVocabLearn(on bool) {
	c.mu.Lock()
	if c.cfg.VocabLearn != on {
		c.cfg.VocabLearn = on
		c.dirty = true
	}
	c.mu.Unlock()
}

// SetDictationStyle turns the per-app style of dictated text on or off.
func (c *Controller) SetDictationStyle(on bool) {
	c.mu.Lock()
	if c.cfg.DictationStyle != on {
		c.cfg.DictationStyle = on
		c.dirty = true
	}
	c.mu.Unlock()
}

// SetVoiceLevel turns the automatic voice level on or off (persisted).
func (c *Controller) SetVoiceLevel(on bool) {
	if c.opts.VoiceLevel != nil {
		c.opts.VoiceLevel.SetEnabled(on)
	}
	c.mu.Lock()
	if c.cfg.VoiceLevel != on {
		c.cfg.VoiceLevel = on
		c.dirty = true
	}
	c.mu.Unlock()
}

// SetInput chooses the physical microphone. The engine restarts if needed.
func (c *Controller) SetInput(name string) {
	c.mu.Lock()
	c.cfg.InputDevice = name
	c.dirty = true
	c.mu.Unlock()
	c.post(c.reselect)
}

// Refresh re-reads the device list (call it when the user opens the
// window or plugs in a headset). The engine restarts if the effective
// devices changed.
func (c *Controller) Refresh() {
	c.post(func() {
		c.checkDriver()
		c.mu.Lock()
		running := c.running
		c.mu.Unlock()
		if running {
			// Re-enumerating while a stream is open is not safe with
			// every backend: stop, enumerate, start again.
			c.stopEngine()
			c.refreshDevices()
			c.tryStart()
			return
		}
		c.refreshDevices()
		c.mu.Lock()
		want := c.wantRun
		c.mu.Unlock()
		if want {
			c.tryStart()
		}
	})
}

// Config returns a copy of the current configuration.
func (c *Controller) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Status returns a snapshot for the UI. It never waits for the audio engine.
func (c *Controller) Status() Status {
	c.mu.Lock()
	s := Status{
		Running:           c.running,
		Starting:          c.wantRun && !c.running && c.errMsg == "" && c.sel.hint == "" && c.driverUsable(),
		NoiseCancellation: c.cfg.NoiseCancellation,
		Strength:          c.cfg.Strength,
		DockAtTop:         c.cfg.DockAtTop,
		DictationEnabled:  c.cfg.DictationEnabled,
		VocabLearn:        c.cfg.VocabLearn,
		DictationStyle:    c.cfg.DictationStyle,
		VoiceLevel:        c.cfg.VoiceLevel,
		Inputs:            slices.Clone(c.sel.inputs),
		Input:             c.sel.input,
		InputBluetooth:    c.sel.bluetooth,
		Underruns:         c.stats.Underruns,
		Overruns:          c.stats.Overruns,
		Error:             c.errMsg,
		SetupHint:         c.sel.hint,
		Notice:            c.sel.notice,
		MissingInput:      c.sel.missing,
		MicSilent:         c.running && c.stats.InputSilent,
		Driver:            c.drv,
		DriverInstalled:   c.drvInstalled,
		DriverVersion:     c.drvVersion,
		DriverBundled:     c.drvBundled,
		CanInstall:        c.drvBundled != "",
		DriverError:       c.drvErr,
		DriverCancelled:   c.drvCancelled,
		AutoTranscribe:    c.cfg.AutoTranscribe,
	}
	if s.NeedsDriver() {
		s.SetupHint = DriverHint // first things first: no audio without it
	}
	engLatency := c.stats.LatencyMs
	if c.running && c.stats.InputSilent && s.Notice == "" {
		s.Notice = SilentMicHint
	}
	c.mu.Unlock()
	if c.meet != nil {
		s.Meeting = c.meet.status()
	}
	if c.opts.Guard != nil {
		if gs := c.opts.Guard.Stats(); gs.Tripped {
			s.DenoiseGuardTripped = true
			if c.guardLogged.CompareAndSwap(false, true) {
				log.Printf("guard: noise cancellation bypassed: it erased the voice (input %.0f dBFS, output %.0f dBFS)",
					gs.InputDBFS, gs.OutputDBFS)
			}
		} else {
			c.guardLogged.Store(false)
		}
	}
	if s.Running {
		lv := c.opts.Suppressor.Stats()
		s.InputDBFS, s.OutputDBFS, s.VAD = lv.InputDBFS, lv.OutputDBFS, lv.VAD
		s.LatencyMs = engLatency + float64(c.opts.Suppressor.LatencySamples())*1000/SampleRate
	} else {
		s.InputDBFS, s.OutputDBFS = SilenceDBFS, SilenceDBFS
	}
	return s
}

// Flush waits until every queued command has run and the config is saved.
// Mostly for tests and for shutdown.
func (c *Controller) Flush() {
	ch := make(chan struct{})
	c.post(func() { c.saveIfDirty(); close(ch) })
	select {
	case <-ch:
	case <-c.done:
	}
}

// Close stops the engine, saves the configuration and ends the goroutine.
func (c *Controller) Close() error {
	c.once.Do(func() { close(c.quit) })
	<-c.done
	if c.meet != nil {
		c.meet.close()
	}
	return nil
}

// ---- controller goroutine ----

// post queues fn for the loop goroutine. It never blocks.
func (c *Controller) post(fn func()) {
	c.qmu.Lock()
	c.queue = append(c.queue, fn)
	c.qmu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default: // already signalled
	}
}

func (c *Controller) loop() {
	defer close(c.done)
	t := time.NewTicker(c.opts.PollInterval)
	defer t.Stop()
	for {
		select {
		case <-c.wake:
			c.qmu.Lock()
			q := c.queue
			c.queue = nil
			c.qmu.Unlock()
			for _, fn := range q {
				fn()
			}
		case <-t.C:
			c.poll()
		case <-c.quit:
			c.stopEngine()
			c.saveIfDirty()
			return
		}
	}
}

// poll surfaces engine errors and stats, and retries after failures.
func (c *Controller) poll() {
	c.mu.Lock()
	running, want, lastFail := c.running, c.wantRun, c.lastFail
	c.mu.Unlock()

	if running {
		if err := c.opts.Engine.Err(); err != nil {
			_ = c.opts.Engine.Stop()
			c.mu.Lock()
			c.running = false
			c.stats = EngineStats{}
			c.errMsg = "Audio stopped: " + err.Error()
			c.lastFail = time.Now()
			c.mu.Unlock()
		} else {
			st := c.opts.Engine.Stats()
			c.mu.Lock()
			c.stats = st
			c.mu.Unlock()
		}
	} else if c.driverWaiting() {
		// Just installed: watch for the device at the poll rate, then
		// start audio on our own.
		if c.checkDriver() {
			c.refreshDevices()
			c.tryStart()
		}
	} else if want && time.Since(lastFail) >= c.opts.RetryInterval {
		// Not running but wanted: a device may have come back, or the
		// driver may have been installed (Terminal...). Look again; the
		// device list is only re-read when audio can actually start.
		c.mu.Lock()
		c.lastFail = time.Now()
		c.mu.Unlock()
		if c.checkDriver() {
			c.refreshDevices()
			c.tryStart()
		}
	}
	c.saveIfDirty()
}

func (c *Controller) refreshDevices() {
	devs, err := c.opts.Devices.ListDevices()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.errMsg = "Cannot list audio devices: " + err.Error()
		c.lastFail = time.Now()
		return
	}
	c.devices = devs
	old := c.sel
	c.sel = selectDevices(devs, c.cfg)
	if old.input != c.sel.input && c.opts.Guard != nil {
		c.opts.Guard.Reset() // another mic: a fresh start
	}
}

// reselect applies a new device choice; restarts the engine if it changed.
func (c *Controller) reselect() {
	c.mu.Lock()
	old := c.sel
	c.sel = selectDevices(c.devices, c.cfg)
	changed := old.input != c.sel.input
	if changed && c.opts.Guard != nil {
		c.opts.Guard.Reset() // another mic: a fresh start
	}
	running, want := c.running, c.wantRun
	c.mu.Unlock()
	if running && changed {
		c.stopEngine()
		c.tryStart()
	} else if want && !running {
		c.tryStart()
	}
}

func (c *Controller) tryStart() {
	c.mu.Lock()
	in, want, running, usable := c.sel.input, c.wantRun, c.running, c.driverUsable()
	c.mu.Unlock()
	if !want || running {
		return
	}
	if !usable {
		// The setup card explains it; nothing to start yet.
		c.mu.Lock()
		c.lastFail = time.Now()
		c.mu.Unlock()
		return
	}
	if in == "" {
		c.mu.Lock()
		c.lastFail = time.Now()
		if c.sel.hint == "" && c.errMsg == "" {
			c.errMsg = "No usable audio device."
		}
		c.mu.Unlock()
		return
	}
	err := c.opts.Engine.Start(in)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.errMsg = "Cannot start audio: " + err.Error()
		c.lastFail = time.Now()
		return
	}
	c.running = true
	c.errMsg = ""
}

func (c *Controller) stopEngine() {
	c.mu.Lock()
	running := c.running
	c.mu.Unlock()
	if !running {
		return
	}
	err := c.opts.Engine.Stop()
	c.mu.Lock()
	c.running = false
	c.stats = EngineStats{}
	if err != nil {
		c.errMsg = "Error while stopping audio: " + err.Error()
	}
	c.mu.Unlock()
}

func (c *Controller) saveIfDirty() {
	c.mu.Lock()
	if !c.dirty || c.opts.ConfigPath == "" {
		c.mu.Unlock()
		return
	}
	cfg := c.cfg
	c.dirty = false
	c.mu.Unlock()
	if err := SaveConfig(c.opts.ConfigPath, cfg); err != nil {
		c.mu.Lock()
		c.errMsg = "Cannot save settings: " + err.Error()
		c.mu.Unlock()
	}
}

// ---- device selection (pure, easy to test) ----

type selection struct {
	inputs       []string
	input        string
	hint, notice string
	missing      string // saved microphone that is not connected
	bluetooth    bool   // the selected microphone is Bluetooth
	btNames      []string
}

// selectDevices decides which microphone to use. The output is always the
// Sourdine microphone: nothing to select.
//   - Inputs are physical devices only (like Krisp: a virtual mic as input
//     would loop back on itself). "Sourdine" itself is excluded by name
//     too, in case a lister does not flag it as virtual.
//   - A saved microphone that disappeared falls back to the system default
//     physical microphone (the saved choice is kept for when it returns).
func selectDevices(devs []Device, cfg Config) selection {
	var s selection
	defaultIn := ""
	for _, d := range devs {
		if d.Inputs > 0 && !d.IsVirtual && !isSourdineDevice(d.Name) {
			s.inputs = append(s.inputs, d.Name)
			if d.IsBluetooth {
				s.btNames = append(s.btNames, d.Name)
			}
			if d.IsDefaultInput && defaultIn == "" {
				defaultIn = d.Name
			}
		}
	}
	if defaultIn == "" && len(s.inputs) > 0 {
		defaultIn = s.inputs[0]
	}

	switch {
	case cfg.InputDevice != "" && slices.Contains(s.inputs, cfg.InputDevice):
		s.input = cfg.InputDevice
	default:
		s.input = defaultIn
		if cfg.InputDevice != "" && s.input != "" {
			s.notice = fmt.Sprintf("Microphone %q is not connected; using %q.", cfg.InputDevice, s.input)
			s.missing = cfg.InputDevice
		}
	}
	if len(s.inputs) == 0 {
		s.hint = NoMicHint
	}
	s.bluetooth = s.input != "" && slices.Contains(s.btNames, s.input)
	return s
}

// isSourdineDevice: "Sourdine", "Sourdine Feed" (and the pre-rename name).
func isSourdineDevice(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(n, "sourdine") || strings.HasPrefix(n, "soundwaiver")
}
