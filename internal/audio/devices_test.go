package audio

import (
	"errors"
	"testing"
	"time"

	"github.com/gordonklaus/portaudio"
)

func TestIsVirtualName(t *testing.T) {
	virtual := []string{"BlackHole 2ch", "BlackHole 16ch", "Loopback Audio", "Soundflower (2ch)",
		"Sourdine Microphone", "SoundWaiver Microphone", "Krisp Microphone", "Microsoft Teams Audio", "ZoomAudioDevice",
		"Aggregate Device", "Multi-Output Device", "Monitor + BlackHole"}
	physical := []string{"MacBook Pro Microphone", "Micro MacBook Pro", "External Microphone",
		"AirPods Pro", "Urbanista Buenos Aires", "Shure MV7", "LG HDR WQHD"}
	for _, n := range virtual {
		if !isVirtualName(n) {
			t.Errorf("%q should be virtual", n)
		}
	}
	for _, n := range physical {
		if isVirtualName(n) {
			t.Errorf("%q should be physical", n)
		}
	}
}

func TestBuildDeviceListDedupe(t *testing.T) {
	infos := []*portaudio.DeviceInfo{
		{Name: "Urbanista Buenos Aires ", MaxOutputChannels: 2, DefaultSampleRate: 48000},
		{Name: "Urbanista Buenos Aires", MaxInputChannels: 1, DefaultSampleRate: 16000},
		{Name: "BlackHole 2ch", MaxInputChannels: 2, MaxOutputChannels: 2, DefaultSampleRate: 48000},
		{Name: "Micro MacBook Pro", MaxInputChannels: 1, DefaultSampleRate: 48000},
		nil,
	}
	devs := buildDeviceList(infos, "Micro MacBook Pro", "Urbanista Buenos Aires")
	if len(devs) != 3 {
		t.Fatalf("got %d devices: %+v", len(devs), devs)
	}
	u := devs[0]
	if u.MaxInputChannels != 1 || u.MaxOutputChannels != 2 || !u.IsDefaultOutput {
		t.Fatalf("merge failed: %+v", u)
	}
	if v, ok := PickVirtualOutput(devs); !ok || v.Name != "BlackHole 2ch" {
		t.Fatalf("PickVirtualOutput = %+v %v", v, ok)
	}
	phys := PhysicalInputs(devs)
	if len(phys) != 2 || phys[0].Name != "Urbanista Buenos Aires" || phys[1].Name != "Micro MacBook Pro" {
		t.Fatalf("PhysicalInputs = %+v", phys)
	}
}

func TestPickVirtualOutputPreference(t *testing.T) {
	devs := []Device{
		{Name: "Loopback Audio", MaxOutputChannels: 2, IsVirtual: true},
		{Name: "BlackHole 16ch", MaxOutputChannels: 16, IsVirtual: true},
		{Name: "BlackHole 2ch", MaxOutputChannels: 2, IsVirtual: true},
		{Name: "SoundWaiver Microphone", MaxInputChannels: 1, IsVirtual: true}, // no outputs
	}
	if d, _ := PickVirtualOutput(devs); d.Name != "BlackHole 2ch" {
		t.Fatalf("got %q", d.Name)
	}
	devs = append(devs, Device{Name: "SoundWaiver Microphone", MaxOutputChannels: 2, IsVirtual: true})
	if d, _ := PickVirtualOutput(devs); d.Name != "SoundWaiver Microphone" {
		t.Fatalf("got %q", d.Name)
	}
	devs = append(devs, Device{Name: "Sourdine Microphone", MaxOutputChannels: 2, IsVirtual: true})
	if d, _ := PickVirtualOutput(devs); d.Name != "Sourdine Microphone" {
		t.Fatalf("got %q", d.Name)
	}
	if _, ok := PickVirtualOutput([]Device{{Name: "Speakers", MaxOutputChannels: 2}}); ok {
		t.Fatal("no virtual device should give ok=false")
	}
}

// TestListDevices talks to the real system; it skips if there is no audio.
func TestListDevices(t *testing.T) {
	if err := Init(); err != nil {
		t.Skipf("PortAudio unavailable: %v", err)
	}
	if err := Init(); err != nil { // second Init must be a no-op
		t.Fatalf("second Init: %v", err)
	}
	defer Terminate()
	devs, err := ListDevices()
	if err != nil {
		t.Skipf("cannot list devices: %v", err)
	}
	if len(devs) == 0 {
		t.Skip("no audio devices on this machine")
	}
	seen := map[string]bool{}
	for _, d := range devs {
		if seen[d.Name] {
			t.Errorf("duplicate device %q", d.Name)
		}
		seen[d.Name] = true
		t.Logf("%-32q in=%d out=%d rate=%.0f defIn=%v defOut=%v virtual=%v",
			d.Name, d.MaxInputChannels, d.MaxOutputChannels, d.DefaultSampleRate,
			d.IsDefaultInput, d.IsDefaultOutput, d.IsVirtual)
	}
	if v, ok := PickVirtualOutput(devs); ok {
		t.Logf("virtual output: %q", v.Name)
	}
	for _, d := range PhysicalInputs(devs) {
		if d.IsVirtual {
			t.Errorf("PhysicalInputs returned virtual %q", d.Name)
		}
	}
}

func TestEngineStopWhenStopped(t *testing.T) {
	e := NewEngine()
	if err := e.Stop(); err != nil {
		t.Fatal(err)
	}
	if st := e.Stats(); st.Running {
		t.Fatal("running")
	}
	if e.Err() != nil {
		t.Fatal(e.Err())
	}
}

func TestDeviceInUse(t *testing.T) {
	if _, err := DeviceInUse("no such device 12345"); err == nil {
		t.Fatal("want not-found error")
	}
	for _, name := range []string{"BlackHole 2ch", "Micro MacBook Pro", "Haut-parleurs MacBook Pro"} {
		if used, err := DeviceInUse(name); err == nil {
			t.Logf("%q running somewhere: %v", name, used)
		}
	}
}

// TestWatchdogStall simulates a vanished device: the output keeps running
// but the input callbacks stop. The engine must record ErrStalled and stop
// itself, without devices, panics or hangs.
func TestWatchdogStall(t *testing.T) {
	pl := newPipeline(480, 48000, nil, 1, MixFirstChannel)
	sk := pl.addSink(48000, 1, 0)
	e := NewEngine()
	e.mu.Lock()
	e.gen, e.running, e.pl = 1, true, pl
	e.inName, e.outName = "Fake Mic", "Fake Out"
	e.stopCh, e.watchDone, e.workDone = make(chan struct{}), make(chan struct{}), make(chan struct{})
	close(e.workDone)
	runningEngines.Add(1)
	go e.watch(1, pl, e.stopCh, e.watchDone, e.inName, e.outName, false)
	e.mu.Unlock()

	in := make([]float32, 480)
	out := make([]float32, 480)
	deadline := time.Now().Add(6 * time.Second)
	for i := 0; e.Stats().Running; i++ {
		if time.Now().After(deadline) {
			t.Fatal("watchdog did not stop the engine")
		}
		if i < 20 { // mic works for 200 ms, then is "unplugged"
			pl.in.produce(in, 480, nowUs())
		}
		sk.ring.consume(out, 480, nowUs())
		time.Sleep(10 * time.Millisecond)
	}
	if !errors.Is(e.Err(), ErrStalled) {
		t.Fatalf("Err() = %v, want ErrStalled", e.Err())
	}
	t.Logf("async error: %v", e.Err())
	if err := e.Stop(); err != nil { // already stopped: no-op
		t.Fatal(err)
	}
}
