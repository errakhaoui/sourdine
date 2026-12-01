// Package audio moves sound between real devices and the denoiser.
//
// CONTRACT (owned by the Audio agent, consumed by app):
//   - Capture from an input device (real microphone), mono 48 kHz float32.
//   - Pass each buffer through a BufferProcessor (the denoise.Suppressor).
//   - Write the result to the hidden "Sourdine Feed" device of the
//     Sourdine driver (docs/driver.md); meeting apps select the visible
//     "Sourdine" microphone. Opened by UID with raw CoreAudio (feed.c).
package audio

// Device describes one audio device seen by the system.
type Device struct {
	Name              string
	MaxInputChannels  int
	MaxOutputChannels int
	DefaultSampleRate float64
	IsDefaultInput    bool
	IsDefaultOutput   bool
	IsVirtual         bool // true for loopback drivers (BlackHole, Sourdine...)
	// IsBluetooth is true when CoreAudio reports a Bluetooth (classic or
	// LE) transport: its mic is phone quality (16 kHz, delivered in bursts).
	IsBluetooth bool
}

// BufferProcessor transforms a mono buffer. len(out) == len(in).
// It is called on the real-time audio path: no allocation, no locks, no I/O.
type BufferProcessor interface {
	ProcessBuffer(out, in []float32)
}

// Config selects devices. An empty InputDevice means "system default
// physical microphone".
type Config struct {
	InputDevice string
	// OutputDevice is empty in the app: audio goes to the Sourdine feed.
	// Developer tools may name a visible PortAudio output instead (e.g.
	// "BlackHole 2ch" for loopback tests).
	OutputDevice    string
	SampleRate      float64 // 48000
	FramesPerBuffer int     // 480 (10 ms)
	// MonitorDevice, when non-empty, also plays the processed audio on this
	// output (e.g. headphones) so the user can hear themselves. Optional.
	MonitorDevice string

	// OutputFramesPerBuffer is the callback size of the output stream(s).
	// 0 means 128 (2.7 ms). Smaller means less latency; the ring margin
	// absorbs the difference with the 480-frame processing blocks.
	OutputFramesPerBuffer int
	// TargetBufferedFrames is the safety margin (frames at the output rate)
	// the drift controller keeps in the output ring just before new audio
	// arrives. 0 means automatic: 7.5 ms, plus half the burst beyond 10 ms
	// for mics that deliver in bursts (Bluetooth: +5 ms), growing after
	// each underrun (up to 30 ms).
	TargetBufferedFrames int
	// Mix selects how a multi-channel microphone becomes mono.
	// The zero value takes channel 0.
	Mix ChannelMix
	// AllowVirtualInput lets a virtual device be the input (tests, special
	// setups). It is still refused when it equals the output device.
	AllowVirtualInput bool
}

// ChannelMix selects how a multi-channel input becomes mono.
type ChannelMix int

const (
	MixFirstChannel ChannelMix = iota // take channel 0 (default)
	MixAverage                        // average all channels
)

// EngineStats is a snapshot for the UI and for tests.
type EngineStats struct {
	Running        bool
	InputDevice    string
	OutputDevice   string
	Underruns      uint64  // output needed data that was not there
	Overruns       uint64  // input produced data that could not be stored
	BufferedFrames int     // samples waiting between capture and playback
	LatencyMs      float64 // estimate: InputLatencyMs + RingLatencyMs + OutputLatencyMs

	InputLatencyMs  float64 // reported by CoreAudio for the mic stream (Bluetooth: large)
	RingLatencyMs   float64 // average wait in our ring buffer (drift/jitter margin)
	OutputLatencyMs float64 // reported by CoreAudio for the output (feed) stream

	InputSampleRate  float64 // rate the input stream runs at (48000 unless fallback)
	OutputSampleRate float64 // rate the output stream runs at
	DriftCorrections uint64  // discontinuous fixes after start (consumer stalled): normally 0
	DriftPPM         float64 // resampler ratio correction following clock drift (+ = fewer samples)
	InputBurstMs     float64 // how the mic delivers: 10 ms blocks, or bursts (Bluetooth: 20 ms)
	MaxCallbackGapMs float64 // longest pause between two output callbacks (10 ms is normal)
	MaxWorkerDelayMs float64 // longest delay from mic callback to processing (Go scheduling)
	MaxProcessMs     float64 // longest BufferProcessor call (must stay well under 10 ms)
	InputPeak        float32 // peak |sample| of the last captured block
	OutputPeak       float32 // peak |sample| of the last played block
	// InputSilent is true when the input delivered exact digital zeros for
	// more than 1 s: usually macOS denied microphone access (TCC).
	InputSilent bool
}
