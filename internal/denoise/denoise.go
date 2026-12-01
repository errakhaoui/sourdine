// Package denoise holds the noise-suppression core of Sourdine.
//
// CONTRACT (owned by the DSP agent, consumed by audio/app/eval):
//   - Audio is mono float32 in [-1, 1] at 48 kHz.
//   - A Processor works on fixed frames of FrameSize samples (10 ms).
//   - A Suppressor adapts any buffer length to those frames and adds
//     bypass, strength and stats. Its latency is constant: FrameSize samples
//     of buffering plus the Processor's own delay (see Delayer). That is
//     FrameSize with NewPassthrough, 3*FrameSize (30 ms) with RNNoise and
//     2064 samples (43 ms) with NewNarrowband.
//     Use Suppressor.LatencySamples() rather than assuming a value.
package denoise

// SampleRate is the only sample rate the denoiser accepts.
const SampleRate = 48000

// FrameSize is the number of samples per processing frame (10 ms at 48 kHz).
const FrameSize = 480

// Processor denoises one frame at a time. Not safe for concurrent use.
type Processor interface {
	// Process denoises in into out. Both have length FrameSize and hold
	// samples in [-1, 1]. It returns the voice activity probability [0, 1].
	Process(out, in []float32) float32
	// Close frees native resources. The Processor is unusable afterwards.
	Close() error
}

// Stats is a snapshot of the latest activity, safe to read from the UI.
type Stats struct {
	VAD        float32 // voice activity probability of the last frame, 0..1
	InputDBFS  float32 // RMS level of the last input frame, dBFS (<= 0)
	OutputDBFS float32 // RMS level of the last output frame, dBFS (<= 0)
}
