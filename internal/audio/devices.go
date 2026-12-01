package audio

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/gordonklaus/portaudio"
)

var (
	paMu   sync.Mutex
	paInit bool
)

// Init initializes PortAudio. Calling it again while initialized is a no-op.
func Init() error {
	paMu.Lock()
	defer paMu.Unlock()
	if paInit {
		return nil
	}
	if err := portaudio.Initialize(); err != nil {
		return fmt.Errorf("audio: initialize PortAudio: %w", err)
	}
	paInit = true
	return nil
}

// Terminate releases PortAudio. Stop engines first. Safe to call when not
// initialized.
func Terminate() error {
	paMu.Lock()
	defer paMu.Unlock()
	if !paInit {
		return nil
	}
	paInit = false
	if err := portaudio.Terminate(); err != nil {
		return fmt.Errorf("audio: terminate PortAudio: %w", err)
	}
	return nil
}

// Rescan re-reads the device list from the system (PortAudio only sees
// devices present at initialization). It must not be called while an
// Engine is running, because it re-initializes PortAudio.
func Rescan() error {
	if runningEngines.Load() > 0 {
		return errors.New("audio: cannot rescan devices while an engine is running")
	}
	if err := Terminate(); err != nil {
		return err
	}
	return Init()
}

// virtualMarkers are lower-case name fragments of loopback/virtual/aggregate
// devices. Such devices must never be used as the "real" microphone.
var virtualMarkers = []string{
	"blackhole", "loopback", "soundflower", "sourdine", "soundwaiver", "krisp",
	"microsoft teams audio", "zoomaudiodevice", "zoom audio",
	"aggregate", "multi-output", "multi output", "agrégé", "sortie multiple",
	"background music", "vb-cable", "vb-audio", "cable input", "cable output",
	"ishowu", "rogue amoeba", "audio hijack", "obs virtual", "camtasia",
	"screenflick", "boom 3d", "eqmac", "virtual",
}

func isVirtualName(name string) bool {
	n := strings.ToLower(name)
	for _, m := range virtualMarkers {
		if strings.Contains(n, m) {
			return true
		}
	}
	return false
}

// ListDevices returns the audio devices, one entry per name.
func ListDevices() ([]Device, error) {
	infos, err := portaudio.Devices()
	if err != nil {
		return nil, fmt.Errorf("audio: list devices: %w", err)
	}
	var defIn, defOut string
	if d, err := portaudio.DefaultInputDevice(); err == nil && d != nil {
		defIn = d.Name
	}
	if d, err := portaudio.DefaultOutputDevice(); err == nil && d != nil {
		defOut = d.Name
	}
	devs := buildDeviceList(infos, defIn, defOut)
	markVirtual(devs, coreAudioVirtualNames())
	markBluetooth(devs, coreAudioBluetoothNames())
	return devs, nil
}

// markBluetooth flags devices whose CoreAudio transport is Bluetooth.
func markBluetooth(devs []Device, names map[string]bool) {
	for i := range devs {
		if names[devs[i].Name] {
			devs[i].IsBluetooth = true
		}
	}
}

// markVirtual flags devices that CoreAudio reports as virtual or aggregate
// (whatever their name), on top of the name-based rule.
func markVirtual(devs []Device, names map[string]bool) {
	for i := range devs {
		if names[devs[i].Name] {
			devs[i].IsVirtual = true
		}
	}
}

// buildDeviceList converts and de-duplicates PortAudio device infos.
func buildDeviceList(infos []*portaudio.DeviceInfo, defIn, defOut string) []Device {
	var out []Device
	idx := map[string]int{}
	for _, d := range infos {
		if d == nil {
			continue
		}
		name := strings.TrimSpace(d.Name)
		if name == "" {
			continue
		}
		dev := Device{
			Name:              name,
			MaxInputChannels:  d.MaxInputChannels,
			MaxOutputChannels: d.MaxOutputChannels,
			DefaultSampleRate: d.DefaultSampleRate,
			IsDefaultInput:    name == strings.TrimSpace(defIn),
			IsDefaultOutput:   name == strings.TrimSpace(defOut),
			IsVirtual:         isVirtualName(name),
		}
		if i, ok := idx[name]; ok { // duplicate (e.g. several host APIs): merge
			o := &out[i]
			o.MaxInputChannels = max(o.MaxInputChannels, dev.MaxInputChannels)
			o.MaxOutputChannels = max(o.MaxOutputChannels, dev.MaxOutputChannels)
			o.IsDefaultInput = o.IsDefaultInput || dev.IsDefaultInput
			o.IsDefaultOutput = o.IsDefaultOutput || dev.IsDefaultOutput
			if o.DefaultSampleRate == 0 {
				o.DefaultSampleRate = dev.DefaultSampleRate
			}
			continue
		}
		idx[name] = len(out)
		out = append(out, dev)
	}
	return out
}

// PickVirtualOutput picks a visible virtual output for developer tools
// (loopback tests through BlackHole): "Sourdine"/"SoundWaiver" names, then
// "BlackHole 2ch", then any virtual device with outputs. The app does not
// use it: the engine always writes to the hidden Sourdine feed.
func PickVirtualOutput(devs []Device) (Device, bool) {
	prefs := []func(Device) bool{
		func(d Device) bool { return strings.Contains(strings.ToLower(d.Name), "sourdine") },
		func(d Device) bool { return strings.Contains(strings.ToLower(d.Name), "soundwaiver") },
		func(d Device) bool { return d.Name == "BlackHole 2ch" },
		func(d Device) bool { return strings.Contains(strings.ToLower(d.Name), "blackhole") },
		func(d Device) bool { return d.IsVirtual },
	}
	for _, pref := range prefs {
		for _, d := range devs {
			if d.MaxOutputChannels > 0 && pref(d) {
				return d, true
			}
		}
	}
	return Device{}, false
}

// PhysicalInputs lists inputs that are not virtual. Like Krisp, we only
// accept a real microphone: feeding a virtual device back would loop
// ("Sourdine" itself is never offered).
func PhysicalInputs(devs []Device) []Device {
	var out []Device
	for _, d := range devs {
		if d.MaxInputChannels > 0 && !d.IsVirtual {
			out = append(out, d)
		}
	}
	return out
}

// findPA returns the PortAudio device with that name.
func findPA(name string) (*portaudio.DeviceInfo, error) { return findPADir(name, dirAny) }

// Directions for findPADir.
const (
	dirAny = iota
	dirIn
	dirOut
)

// findPADir finds a PortAudio device by name that has channels in the wanted
// direction. A Bluetooth headset shows up as two devices with the same name
// (mic only and output only), so the first name match can be the wrong one.
func findPADir(name string, dir int) (*portaudio.DeviceInfo, error) {
	infos, err := portaudio.Devices()
	if err != nil {
		return nil, err
	}
	var first *portaudio.DeviceInfo
	for _, d := range infos {
		if d == nil || strings.TrimSpace(d.Name) != name {
			continue
		}
		if first == nil {
			first = d
		}
		if dir == dirAny || (dir == dirIn && d.MaxInputChannels > 0) || (dir == dirOut && d.MaxOutputChannels > 0) {
			return d, nil
		}
	}
	if first != nil {
		return first, nil // let the open report the real error
	}
	return nil, fmt.Errorf("audio: device %q not found (unplugged? try Rescan)", name)
}
