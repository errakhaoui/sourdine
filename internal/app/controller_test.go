package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- fakes ----

type fakeDevices struct {
	mu   sync.Mutex
	devs []Device
	err  error
}

func (f *fakeDevices) ListDevices() ([]Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Device(nil), f.devs...), f.err
}

func (f *fakeDevices) set(d ...Device) {
	f.mu.Lock()
	f.devs = d
	f.mu.Unlock()
}

type fakeEngine struct {
	mu       sync.Mutex
	running  bool
	in       string
	starts   int
	stops    int
	startErr error
	err      error
	silent   bool
	block    chan struct{} // if non-nil, Start waits on it
}

func (e *fakeEngine) Start(in string) error {
	if e.block != nil {
		<-e.block
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.starts++
	if e.startErr != nil {
		return e.startErr
	}
	e.running, e.in, e.err = true, in, nil
	return nil
}

func (e *fakeEngine) Stop() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stops++
	e.running = false
	return nil
}

func (e *fakeEngine) Stats() EngineStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	return EngineStats{Running: e.running, LatencyMs: 20, Underruns: 3, InputSilent: e.silent}
}

func (e *fakeEngine) Err() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.err
}

func (e *fakeEngine) snapshot() (running bool, in string, starts, stops int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running, e.in, e.starts, e.stops
}

type fakeSuppressor struct {
	mu       sync.Mutex
	enabled  bool
	strength float32
}

func (s *fakeSuppressor) SetEnabled(on bool)    { s.mu.Lock(); s.enabled = on; s.mu.Unlock() }
func (s *fakeSuppressor) Enabled() bool         { s.mu.Lock(); defer s.mu.Unlock(); return s.enabled }
func (s *fakeSuppressor) SetStrength(v float32) { s.mu.Lock(); s.strength = v; s.mu.Unlock() }
func (s *fakeSuppressor) Stats() Levels         { return Levels{VAD: 0.9, InputDBFS: -20, OutputDBFS: -25} }
func (s *fakeSuppressor) LatencySamples() int   { return 480 }

// fakeDriver plays the Sourdine driver and its admin installer.
type fakeDriver struct {
	mu         sync.Mutex
	installed  bool
	version    string
	bundled    string
	installErr error
	gate       chan struct{} // if non-nil, Install/Uninstall wait on it (password window)
	installs   int
	uninstalls int
	// appearAfter: once installed, the device shows up after this many probes.
	appearAfter int
	pending     int
}

func (d *fakeDriver) Probe() (bool, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pending > 0 {
		d.pending--
		if d.pending == 0 {
			d.installed = true
		}
	}
	v := ""
	if d.installed || d.pending > 0 {
		v = d.version
	}
	return d.installed, v
}

func (d *fakeDriver) BundledVersion() string { d.mu.Lock(); defer d.mu.Unlock(); return d.bundled }

func (d *fakeDriver) Install() error {
	if d.gate != nil {
		<-d.gate
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.installs++
	if d.installErr != nil {
		return d.installErr
	}
	d.version = d.bundled
	if d.appearAfter > 0 {
		d.installed = false
		d.pending = d.appearAfter
	} else {
		d.installed = true
	}
	return nil
}

func (d *fakeDriver) Uninstall() error {
	if d.gate != nil {
		<-d.gate
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.uninstalls++
	if d.installErr != nil {
		return d.installErr
	}
	d.installed, d.version, d.pending = false, "", 0
	return nil
}

func (d *fakeDriver) set(installed bool, version string) {
	d.mu.Lock()
	d.installed, d.version = installed, version
	d.mu.Unlock()
}

var (
	macMic    = Device{Name: "MacBook Pro Microphone", Inputs: 1, IsDefaultInput: true}
	usbMic    = Device{Name: "USB Mic", Inputs: 1}
	speakers  = Device{Name: "MacBook Pro Speakers", Outputs: 2}
	blackhole = Device{Name: "BlackHole 2ch", Inputs: 2, Outputs: 2, IsVirtual: true}
	// The Sourdine mic itself; a lister that forgot to flag it virtual must
	// not make it a choice either.
	sourdineMic = Device{Name: "Sourdine", Inputs: 1}
)

type rig struct {
	c    *Controller
	devs *fakeDevices
	eng  *fakeEngine
	sup  *fakeSuppressor
	drv  *fakeDriver
	path string
}

func newRig(t *testing.T, devs ...Device) *rig {
	t.Helper()
	r := &rig{
		devs: &fakeDevices{devs: devs},
		eng:  &fakeEngine{},
		sup:  &fakeSuppressor{},
		drv:  &fakeDriver{installed: true, version: "1.0.0", bundled: "1.0.0"},
		path: filepath.Join(t.TempDir(), "Sourdine", "config.json"),
	}
	return r.open(t)
}

func (r *rig) open(t *testing.T) *rig {
	t.Helper()
	c, err := New(Options{
		ConfigPath: r.path, Devices: r.devs, Engine: r.eng, Suppressor: r.sup, Driver: r.drv,
		PollInterval: 5 * time.Millisecond, RetryInterval: 20 * time.Millisecond,
		DriverSettle: 10 * time.Millisecond, DriverTimeout: 300 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.c = c
	t.Cleanup(func() { c.Close() })
	return r
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

// ---- tests ----

func TestStartUsesDefaultMicAndSourdine(t *testing.T) {
	r := newRig(t, speakers, usbMic, macMic, blackhole, sourdineMic)
	r.c.Start()
	r.c.Flush()
	running, in, _, _ := r.eng.snapshot()
	if !running || in != "MacBook Pro Microphone" {
		t.Fatalf("engine running=%v in=%q", running, in)
	}
	s := r.c.Status()
	if !s.Running || s.Error != "" || s.SetupHint != "" || s.Driver != DriverReady || s.NeedsDriver() {
		t.Fatalf("status %+v", s)
	}
	if got := strings.Join(s.Inputs, ","); got != "USB Mic,MacBook Pro Microphone" {
		t.Errorf("inputs must be physical mics only (no BlackHole, no Sourdine), got %q", got)
	}
	if s.VAD != 0.9 || s.InputDBFS != -20 || s.OutputDBFS != -25 {
		t.Errorf("levels not forwarded: %+v", s)
	}
	waitFor(t, "stats poll", func() bool { return r.c.Status().Underruns == 3 })
	if l := r.c.Status().LatencyMs; l != 30 { // 20 ms engine + 480 samples
		t.Errorf("latency %v, want 30", l)
	}
}

func TestSourdineNeverAMicChoice(t *testing.T) {
	for _, name := range []string{"Sourdine", "Sourdine Feed", "SoundWaiver Microphone"} {
		sel := selectDevices([]Device{{Name: name, Inputs: 1, IsDefaultInput: true}, macMic}, Config{InputDevice: name})
		if slices.Contains(sel.inputs, name) || sel.input != macMic.Name {
			t.Errorf("%q offered as a microphone: %+v", name, sel)
		}
	}
}

// A Bluetooth mic is flagged for the UI (phone quality: suggest the Mac's
// mic), whether chosen or picked as the default; the Mac's mic is not.
func TestBluetoothInputFlagged(t *testing.T) {
	bt := Device{Name: "Urbanista Buenos Aires", Inputs: 1, Outputs: 2, IsBluetooth: true}
	if sel := selectDevices([]Device{macMic, bt}, Config{InputDevice: bt.Name}); !sel.bluetooth || sel.input != bt.Name {
		t.Errorf("chosen Bluetooth mic not flagged: %+v", sel)
	}
	if sel := selectDevices([]Device{macMic, bt}, Config{}); sel.bluetooth {
		t.Errorf("Mac mic flagged as Bluetooth: %+v", sel)
	}
	bt.IsDefaultInput = true
	if sel := selectDevices([]Device{bt, macMic}, Config{InputDevice: "Gone USB Mic"}); !sel.bluetooth || sel.input != bt.Name {
		t.Errorf("Bluetooth fallback not flagged: %+v", sel)
	}
	r := newRig(t, macMic, bt, speakers)
	r.c.Start()
	r.c.SetInput(bt.Name)
	r.c.Flush()
	if s := r.c.Status(); !s.InputBluetooth || s.Input != bt.Name {
		t.Errorf("Status: Input %q InputBluetooth %v", s.Input, s.InputBluetooth)
	}
}

// Without the driver: no engine start (the mic is not even opened), a
// setup hint, and the mic list still shown.
func TestDriverMissingGivesSetupState(t *testing.T) {
	r := newRig(t, macMic, speakers)
	r.drv.set(false, "")
	r.c.Start()
	r.c.Flush()
	s := r.c.Status()
	if s.Running || s.Starting || s.SetupHint != DriverHint || s.Driver != DriverMissing || !s.NeedsDriver() {
		t.Fatalf("status %+v", s)
	}
	if !s.CanInstall || s.DriverBundled != "1.0.0" || s.Input != macMic.Name {
		t.Fatalf("status %+v", s)
	}
	time.Sleep(60 * time.Millisecond) // several retry intervals
	if _, _, starts, _ := r.eng.snapshot(); starts != 0 {
		t.Fatalf("engine started without the driver")
	}
	// Installed from elsewhere (Terminal): the retry loop picks it up.
	r.drv.set(true, "1.0.0")
	waitFor(t, "auto start after install", func() bool { return r.c.Status().Running })
	if s := r.c.Status(); s.SetupHint != "" || s.Driver != DriverReady {
		t.Fatalf("status %+v", s)
	}
}

// Install button: Installing while the password window is up, then
// Starting while coreaudiod reloads, then audio starts by itself.
func TestInstallDriverFlow(t *testing.T) {
	r := newRig(t, macMic)
	r.drv.set(false, "")
	r.drv.gate = make(chan struct{})
	r.drv.appearAfter = 3
	r.c.Start()
	r.c.Flush()
	r.c.InstallDriver()
	if s := r.c.Status(); s.Driver != DriverInstalling || s.SetupHint != DriverHint {
		t.Fatalf("not installing: %+v", s)
	}
	r.c.InstallDriver() // a second click while busy is ignored
	time.Sleep(30 * time.Millisecond)
	if s := r.c.Status(); s.Driver != DriverInstalling || s.Running {
		t.Fatalf("while the password window is up: %+v", s)
	}
	close(r.drv.gate) // the user typed the password
	waitFor(t, "audio after install", func() bool { return r.c.Status().Running })
	s := r.c.Status()
	if s.Driver != DriverReady || s.DriverVersion != "1.0.0" || s.SetupHint != "" || s.DriverError != "" {
		t.Fatalf("status %+v", s)
	}
	if r.drv.installs != 1 {
		t.Errorf("installs %d", r.drv.installs)
	}
}

func TestInstallDriverCancelled(t *testing.T) {
	r := newRig(t, macMic)
	r.drv.set(false, "")
	r.drv.installErr = ErrCancelled
	r.c.Start()
	r.c.InstallDriver()
	waitFor(t, "cancel handled", func() bool { s := r.c.Status(); return s.DriverCancelled && s.Driver == DriverMissing })
	if s := r.c.Status(); s.DriverError != "" || s.Running {
		t.Fatalf("status %+v", s)
	}
	// Trying again clears the note.
	r.drv.mu.Lock()
	r.drv.installErr = nil
	r.drv.mu.Unlock()
	r.c.InstallDriver()
	if r.c.Status().DriverCancelled {
		t.Error("cancel note kept while retrying")
	}
	waitFor(t, "audio", func() bool { return r.c.Status().Running })
}

func TestInstallDriverError(t *testing.T) {
	r := newRig(t, macMic)
	r.drv.set(false, "")
	r.drv.installErr = errors.New("install.sh: cannot copy")
	r.c.Start()
	r.c.InstallDriver()
	waitFor(t, "failure", func() bool { return r.c.Status().Driver == DriverFailed })
	s := r.c.Status()
	if s.DriverError != "install.sh: cannot copy" || s.SetupHint != DriverHint || s.Running {
		t.Fatalf("status %+v", s)
	}
	time.Sleep(50 * time.Millisecond) // the retry loop keeps the card
	if s := r.c.Status(); s.Driver != DriverFailed {
		t.Fatalf("failure card dropped: %+v", s)
	}
}

func TestInstallDriverTimeout(t *testing.T) {
	r := newRig(t, macMic)
	r.drv.set(false, "")
	r.drv.appearAfter = 1 << 30 // never appears
	r.c.Start()
	r.c.InstallDriver()
	waitFor(t, "starting", func() bool { return r.c.Status().Driver == DriverStarting })
	waitFor(t, "timeout", func() bool { return r.c.Status().Driver == DriverFailed })
	if s := r.c.Status(); s.DriverError != DriverTimeoutMsg || s.Running {
		t.Fatalf("status %+v", s)
	}
}

// An older installed driver still carries audio; Update installs the
// bundled one and audio comes back on its own.
func TestDriverUpdate(t *testing.T) {
	r := newRig(t, macMic)
	r.drv.set(true, "0.9.0")
	r.c.Start()
	r.c.Flush()
	s := r.c.Status()
	if s.Driver != DriverOutdated || !s.Running || s.SetupHint != "" || s.NeedsDriver() {
		t.Fatalf("outdated: %+v", s)
	}
	r.drv.gate = make(chan struct{})
	r.c.InstallDriver()
	waitFor(t, "engine stopped for the update", func() bool { running, _, _, _ := r.eng.snapshot(); return !running })
	close(r.drv.gate)
	waitFor(t, "audio after update", func() bool { s := r.c.Status(); return s.Running && s.Driver == DriverReady })
	if v := r.c.Status().DriverVersion; v != "1.0.0" {
		t.Errorf("version %q", v)
	}
	if s := r.c.Status(); s.Error != "" {
		t.Errorf("an update must not show an audio error: %q", s.Error)
	}
}

func TestUninstallDriver(t *testing.T) {
	r := newRig(t, macMic)
	r.c.Start()
	r.c.Flush()
	r.c.UninstallDriver()
	waitFor(t, "uninstalled", func() bool { return r.c.Status().Driver == DriverMissing })
	waitFor(t, "engine stopped", func() bool { running, _, _, _ := r.eng.snapshot(); return !running })
	s := r.c.Status()
	if s.Running || s.SetupHint != DriverHint || r.drv.uninstalls != 1 {
		t.Fatalf("status %+v", s)
	}
}

func TestNoDriverManagerMeansReady(t *testing.T) {
	c, err := New(Options{Devices: &fakeDevices{devs: []Device{macMic}}, Engine: &fakeEngine{}, Suppressor: &fakeSuppressor{}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Start()
	c.Flush()
	c.InstallDriver() // no-op
	if s := c.Status(); !s.Running || s.NeedsDriver() {
		t.Fatalf("status %+v", s)
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0}, {"1.0", "1.0.0", 0}, {"0.9.0", "1.0.0", -1}, {"1.10", "1.9", 1},
		{"2", "10", -1}, {"1.0.1", "1.0", 1}, {"1.0b", "1.0a", 1}, {"", "0", 0},
	} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestMissingSavedMicFallsBackToDefault(t *testing.T) {
	r := newRig(t, macMic, blackhole)
	r.c.SetInput("USB Mic") // not connected
	r.c.Start()
	r.c.Flush()
	_, in, _, _ := r.eng.snapshot()
	if in != "MacBook Pro Microphone" {
		t.Fatalf("in=%q", in)
	}
	s := r.c.Status()
	if !strings.Contains(s.Notice, "USB Mic") {
		t.Errorf("notice %q", s.Notice)
	}
	if r.c.Config().InputDevice != "USB Mic" {
		t.Errorf("saved choice must be kept for when the mic returns")
	}
	// Plug it in: Refresh switches to it.
	r.devs.set(macMic, usbMic, blackhole)
	r.c.Refresh()
	r.c.Flush()
	if _, in, _, _ := r.eng.snapshot(); in != "USB Mic" {
		t.Fatalf("after refresh in=%q", in)
	}
	if s := r.c.Status(); s.Notice != "" || !s.Running {
		t.Errorf("status %+v", s)
	}
}

func TestDeviceChangeWhileRunningRestarts(t *testing.T) {
	r := newRig(t, macMic, usbMic)
	r.c.Start()
	r.c.Flush()
	r.c.SetInput("USB Mic")
	r.c.Flush()
	running, in, starts, stops := r.eng.snapshot()
	if !running || in != "USB Mic" || starts != 2 || stops != 1 {
		t.Fatalf("running=%v in=%q starts=%d stops=%d", running, in, starts, stops)
	}
	// Choosing the mic already in use does not restart.
	r.c.SetInput("USB Mic")
	r.c.Flush()
	if _, _, starts, _ := r.eng.snapshot(); starts != 2 {
		t.Fatalf("needless restart, starts=%d", starts)
	}
}

func TestEngineErrorIsSurfacedAndRetried(t *testing.T) {
	r := newRig(t, macMic, blackhole)
	r.c.Start()
	r.c.Flush()
	r.eng.mu.Lock()
	r.eng.err = errors.New("device unplugged")
	r.eng.startErr = errors.New("still gone")
	r.eng.mu.Unlock()
	waitFor(t, "error surfaced", func() bool {
		s := r.c.Status()
		return !s.Running && strings.Contains(s.Error, "unplugged")
	})
	waitFor(t, "retry error", func() bool { return strings.Contains(r.c.Status().Error, "still gone") })
	r.eng.mu.Lock()
	r.eng.startErr = nil
	r.eng.mu.Unlock()
	waitFor(t, "recovered", func() bool { s := r.c.Status(); return s.Running && s.Error == "" })
}

func TestStartErrorSurfaced(t *testing.T) {
	r := newRig(t, macMic, blackhole)
	r.eng.startErr = errors.New("permission denied")
	r.c.Start()
	r.c.Flush()
	if s := r.c.Status(); s.Running || !strings.Contains(s.Error, "permission denied") {
		t.Fatalf("status %+v", s)
	}
}

func TestStop(t *testing.T) {
	r := newRig(t, macMic, blackhole)
	r.c.Start()
	r.c.Flush()
	r.c.Stop()
	r.c.Flush()
	if running, _, _, _ := r.eng.snapshot(); running {
		t.Fatal("still running")
	}
	s := r.c.Status()
	if s.Running || s.Starting || s.InputDBFS != SilenceDBFS {
		t.Fatalf("status %+v", s)
	}
	time.Sleep(50 * time.Millisecond) // longer than RetryInterval: no auto restart
	if r.c.Status().Running {
		t.Fatal("restarted after Stop")
	}
}

func TestNoiseCancellationAndStrengthPersist(t *testing.T) {
	r := newRig(t, macMic, blackhole)
	if !r.sup.Enabled() || r.sup.strength != 1 {
		t.Fatalf("defaults not applied: %+v", r.sup)
	}
	r.c.SetNoiseCancellation(false)
	r.c.SetStrength(0.4)
	if r.sup.Enabled() || r.sup.strength != 0.4 {
		t.Fatal("suppressor not updated immediately")
	}
	r.c.Flush()
	r.c.Close()

	data, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"noise_cancellation": false`) {
		t.Errorf("config file: %s", data)
	}

	// A new controller (next launch) restores the settings.
	r.sup = &fakeSuppressor{enabled: true}
	r.open(t)
	cfg := r.c.Config()
	if cfg.NoiseCancellation || cfg.Strength != 0.4 || cfg.StartAtLogin {
		t.Fatalf("cfg %+v", cfg)
	}
	if r.sup.Enabled() || r.sup.strength != 0.4 {
		t.Fatal("restored config not applied to suppressor")
	}
	if s := r.c.Status(); s.NoiseCancellation || s.Strength != 0.4 {
		t.Fatalf("status %+v", s)
	}
}

func TestStrengthClamped(t *testing.T) {
	r := newRig(t)
	r.c.SetStrength(3)
	if r.c.Config().Strength != 1 {
		t.Fatal("not clamped")
	}
	r.c.SetStrength(-1)
	if r.c.Config().Strength != 0 {
		t.Fatal("not clamped")
	}
}

func TestUIMethodsDoNotBlockOnAudio(t *testing.T) {
	r := newRig(t, macMic, blackhole)
	r.eng.block = make(chan struct{})
	defer close(r.eng.block)
	r.c.Start() // engine Start now hangs in the controller goroutine

	done := make(chan struct{})
	go func() {
		for i := 0; i < 200; i++ {
			r.c.Status()
			r.c.SetNoiseCancellation(i%2 == 0)
			r.c.SetStrength(0.5)
			r.c.SetInput("MacBook Pro Microphone")
			r.c.Refresh()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("UI-facing methods blocked while the engine was starting")
	}
}

func TestListDevicesError(t *testing.T) {
	r := newRig(t)
	r.devs.err = errors.New("boom")
	r.c.Start()
	r.c.Flush()
	if s := r.c.Status(); !strings.Contains(s.Error, "boom") {
		t.Fatalf("status %+v", s)
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadConfig(filepath.Join(dir, "missing.json"))
	if err != nil || cfg != DefaultConfig() {
		t.Fatalf("missing: %+v %v", cfg, err)
	}
	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte("{"), 0o644)
	if cfg, err := LoadConfig(bad); err == nil || cfg != DefaultConfig() {
		t.Fatalf("bad: %+v %v", cfg, err)
	}
	old := filepath.Join(dir, "old.json")
	os.WriteFile(old, []byte(`{"input_device":"USB Mic"}`), 0o644)
	cfg, err = LoadConfig(old)
	if err != nil || cfg.InputDevice != "USB Mic" || !cfg.NoiseCancellation || cfg.Strength != 1 {
		t.Fatalf("old: %+v %v", cfg, err)
	}
}

func TestBrokenConfigShownAsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte("not json"), 0o644)
	c, err := New(Options{ConfigPath: path, Devices: &fakeDevices{}, Engine: &fakeEngine{}, Suppressor: &fakeSuppressor{}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !strings.Contains(c.Status().Error, "invalid") {
		t.Fatalf("status %+v", c.Status())
	}
}

func TestDefaultConfigPath(t *testing.T) {
	t.Setenv(ConfigEnv, "")
	t.Setenv(LegacyConfigEnv, "")
	t.Setenv("HOME", t.TempDir()) // never touch the real config
	t.Setenv("XDG_CONFIG_HOME", "")
	p, err := DefaultConfigPath()
	if err != nil {
		t.Skip(err)
	}
	if !strings.HasSuffix(p, filepath.Join("Sourdine", "config.json")) {
		t.Fatal(p)
	}
	t.Setenv(LegacyConfigEnv, "/tmp/legacy.json")
	if p, _ := DefaultConfigPath(); p != "/tmp/legacy.json" {
		t.Errorf("legacy env ignored: %s", p)
	}
	t.Setenv(ConfigEnv, "/tmp/new.json")
	if p, _ := DefaultConfigPath(); p != "/tmp/new.json" {
		t.Errorf("env: %s", p)
	}
}

func TestConfigMigration(t *testing.T) {
	home := t.TempDir()
	t.Setenv(ConfigEnv, "")
	t.Setenv(LegacyConfigEnv, "")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Skip(err)
	}
	old := filepath.Join(dir, "SoundWaiver", "config.json")
	// A SoundWaiver-era file, with the output choice that no longer exists.
	legacy := `{"input_device":"Shure MV7","output_device":"BlackHole 2ch","noise_cancellation":false,"strength":0.6,"dock_at_top":true}`
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	want := Config{InputDevice: "Shure MV7", Strength: 0.6, DockAtTop: true, AutoTranscribe: true, DictationEnabled: true, VocabLearn: true, DictationStyle: true, VoiceLevel: true, KeepAudioDays: DefaultKeepAudioDays}

	p, err := DefaultConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if p != filepath.Join(dir, "Sourdine", "config.json") {
		t.Fatalf("path %s", p)
	}
	got, err := LoadConfig(p)
	if err != nil || got != want {
		t.Fatalf("migrated config %+v, %v; want %+v", got, err, want)
	}
	if _, err := os.Stat(old); err != nil {
		t.Errorf("old config must stay in place: %v", err)
	}

	// One-time: a newer Sourdine config is never overwritten.
	changed := want
	changed.Strength = 0.2
	if err := SaveConfig(p, changed); err != nil {
		t.Fatal(err)
	}
	if ok, err := MigrateConfig(old, p); ok || err != nil {
		t.Fatalf("second migration ran: %v %v", ok, err)
	}
	if got, _ := LoadConfig(p); got != changed {
		t.Errorf("config overwritten: %+v", got)
	}

	// Nothing to migrate: no file is created.
	if ok, err := MigrateConfig(filepath.Join(home, "missing.json"), filepath.Join(home, "new", "c.json")); ok || err != nil {
		t.Errorf("missing old: %v %v", ok, err)
	}
	if _, err := os.Stat(filepath.Join(home, "new")); err == nil {
		t.Error("migration of a missing file created a directory")
	}
}

func TestSilentMicHint(t *testing.T) {
	r := newRig(t, macMic, blackhole)
	r.eng.mu.Lock()
	r.eng.silent = true
	r.eng.mu.Unlock()
	r.c.Start()
	waitFor(t, "silent hint", func() bool { return r.c.Status().Notice == SilentMicHint })
}

func TestConfigPathEnvOverride(t *testing.T) {
	want := filepath.Join(t.TempDir(), "other.json")
	t.Setenv(ConfigEnv, want)
	if p, err := DefaultConfigPath(); err != nil || p != want {
		t.Fatalf("got %q %v, want %q", p, err, want)
	}
}

func TestDockAtTopPersists(t *testing.T) {
	r := newRig(t, macMic, blackhole)
	if r.c.Status().DockAtTop || r.c.Config().DockAtTop {
		t.Fatal("dock at top must be off by default")
	}
	r.c.SetDockAtTop(true)
	if !r.c.Status().DockAtTop {
		t.Fatal("status not updated immediately")
	}
	r.c.Flush()
	r.c.Close()

	data, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"dock_at_top": true`) {
		t.Errorf("config file: %s", data)
	}

	// Next launch restores it; turning it off persists too.
	r.open(t)
	if !r.c.Status().DockAtTop {
		t.Fatal("dock at top not restored")
	}
	r.c.SetDockAtTop(false)
	r.c.Flush()
	if cfg, err := LoadConfig(r.path); err != nil || cfg.DockAtTop {
		t.Fatalf("off not saved: %+v %v", cfg, err)
	}
}

func TestLoadConfigDockAtTop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"dock_at_top":true}`), 0o644)
	cfg, err := LoadConfig(path)
	if err != nil || !cfg.DockAtTop || !cfg.NoiseCancellation {
		t.Fatalf("%+v %v", cfg, err)
	}
}

func TestLearnSettingsDefaultAndPersist(t *testing.T) {
	if c := DefaultConfig(); !c.VocabLearn || !c.DictationStyle {
		t.Fatalf("defaults: %+v", c)
	}
	// An old config file without the fields keeps the defaults.
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"dictation_enabled": true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, err := LoadConfig(p); err != nil || !c.VocabLearn || !c.DictationStyle {
		t.Fatalf("old file: %+v %v", c, err)
	}
	c := DefaultConfig()
	c.VocabLearn = false
	if err := SaveConfig(p, c); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadConfig(p); got.VocabLearn || !got.DictationStyle {
		t.Fatalf("round trip: %+v", got)
	}
}

type fakeVoice struct{ on, set bool }

func (f *fakeVoice) SetEnabled(on bool) { f.on, f.set = on, true }

func TestVoiceLevelDefaultAndPersist(t *testing.T) {
	if !DefaultConfig().VoiceLevel {
		t.Fatal("default must be on")
	}
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"dictation_enabled": true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, err := LoadConfig(p); err != nil || !c.VoiceLevel {
		t.Fatalf("old file: %+v %v", c, err)
	}
	v := &fakeVoice{}
	c, err := New(Options{ConfigPath: p, Devices: &fakeDevices{}, Engine: &fakeEngine{}, Suppressor: &fakeSuppressor{}, VoiceLevel: v})
	if err != nil {
		t.Fatal(err)
	}
	if !v.set || !v.on || !c.Status().VoiceLevel {
		t.Fatalf("saved value not applied at start: %+v", v)
	}
	c.SetVoiceLevel(false)
	if v.on || c.Status().VoiceLevel {
		t.Fatal("not turned off")
	}
	c.Close()
	if got, _ := LoadConfig(p); got.VoiceLevel {
		t.Fatalf("not persisted: %+v", got)
	}
	// nil VoiceLevel is a no-op.
	c2, err := New(Options{Devices: &fakeDevices{}, Engine: &fakeEngine{}, Suppressor: &fakeSuppressor{}})
	if err != nil {
		t.Fatal(err)
	}
	c2.SetVoiceLevel(true)
	c2.Close()
}
