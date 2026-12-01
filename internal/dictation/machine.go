// Package dictation is push-to-talk dictation: hold a key, speak, release,
// and the text is typed at the cursor of the frontmost app. Everything
// platform specific (hotkey, pasteboard, keystroke, overlay) is injected,
// so the logic here is plain Go and unit tested.
package dictation

import (
	"context"
	"errors"
	"sync"
	"time"
)

// State is what the machine is doing.
type State int

const (
	Idle State = iota
	Listening
	Transcribing
)

func (s State) String() string { return [...]string{"idle", "listening", "transcribing"}[s] }

// Outcome says how a dictation ended; it accompanies the move back to Idle.
type Outcome int

const (
	None      Outcome = iota
	Inserted          // text was pasted
	Cancelled         // Esc, or another key pressed while holding
	TooShort          // tap shorter than MinHold: ignored
	NoSpeech          // nothing intelligible was said
	Failed            // transcription or paste error (Event.Err)
)

func (o Outcome) String() string {
	return [...]string{"none", "inserted", "cancelled", "too-short", "no-speech", "failed"}[o]
}

// Event is sent to Config.OnEvent on every state change. Outcome is None
// except on the event that returns the machine to Idle.
type Event struct {
	State   State
	Outcome Outcome
	Text    string // the inserted text, with Inserted
	Err     error  // with Failed
}

// Recorder captures the (denoised) microphone while Listening.
type Recorder interface {
	Start()
	// Stop ends the recording and returns it as 16 kHz mono samples.
	Stop() []float32
	// Abort ends the recording and drops it.
	Abort()
	// Level is the current input level, 0..1 (for the overlay).
	Level() float32
}

// Transcriber turns speech into text. Transcribe returns "" when there is
// no speech. Warm may load the model in the background (called on key down).
type Transcriber interface {
	Warm()
	Transcribe(ctx context.Context, pcm []float32) (string, error)
}

// Inserter puts text at the cursor of the frontmost app.
type Inserter interface{ Insert(text string) error }

// ErrNoAudio means the microphone delivered nothing (the audio engine is
// not running).
var ErrNoAudio = errors.New("dictation: no audio from the microphone")

// SampleRate is what Recorder.Stop returns.
const SampleRate = 16000

// Config wires a Machine.
type Config struct {
	Recorder    Recorder
	Transcriber Transcriber
	Inserter    Inserter
	// MinHold: shorter presses are ignored. Default 300 ms.
	MinHold time.Duration
	Now     func() time.Time // default time.Now
	OnEvent func(Event)      // default: ignore. Called without locks held.
}

// Machine is the dictation state machine. All methods are safe for
// concurrent use; KeyDown/KeyUp/Cancel return quickly.
type Machine struct {
	cfg Config

	mu     sync.Mutex
	state  State
	t0     time.Time
	cancel context.CancelFunc // of the running transcription
	gen    int                // dictation counter, to drop stale results
	wg     sync.WaitGroup
}

// New returns an idle Machine.
func New(cfg Config) *Machine {
	if cfg.MinHold <= 0 {
		cfg.MinHold = 300 * time.Millisecond
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.OnEvent == nil {
		cfg.OnEvent = func(Event) {}
	}
	return &Machine{cfg: cfg}
}

// State returns the current state.
func (m *Machine) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Level is the live input level while Listening, else 0.
func (m *Machine) Level() float32 {
	if m.State() != Listening {
		return 0
	}
	return m.cfg.Recorder.Level()
}

// Wait blocks until background work (transcription) has ended. For tests.
func (m *Machine) Wait() { m.wg.Wait() }

// KeyDown starts listening (only from Idle).
func (m *Machine) KeyDown() {
	m.mu.Lock()
	if m.state != Idle {
		m.mu.Unlock()
		return
	}
	m.state = Listening
	m.t0 = m.cfg.Now()
	m.gen++
	m.mu.Unlock()
	m.cfg.Recorder.Start()
	m.cfg.Transcriber.Warm() // hides the model load behind the speech
	m.cfg.OnEvent(Event{State: Listening})
}

// KeyUp ends the recording: short taps are dropped, anything longer is
// transcribed and inserted.
func (m *Machine) KeyUp() {
	m.mu.Lock()
	if m.state != Listening {
		m.mu.Unlock()
		return
	}
	held := m.cfg.Now().Sub(m.t0)
	if held < m.cfg.MinHold {
		m.state = Idle
		m.mu.Unlock()
		m.cfg.Recorder.Abort()
		m.cfg.OnEvent(Event{State: Idle, Outcome: TooShort})
		return
	}
	m.state = Transcribing
	gen := m.gen
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.wg.Add(1)
	m.mu.Unlock()

	pcm := m.cfg.Recorder.Stop()
	m.cfg.OnEvent(Event{State: Transcribing})
	go func() {
		defer m.wg.Done()
		defer cancel()
		m.finish(ctx, gen, pcm)
	}()
}

// Cancel drops the dictation: while listening the recording is discarded,
// while transcribing the result is.
func (m *Machine) Cancel() {
	m.mu.Lock()
	switch m.state {
	case Listening:
		m.state = Idle
		m.mu.Unlock()
		m.cfg.Recorder.Abort()
		m.cfg.OnEvent(Event{State: Idle, Outcome: Cancelled})
	case Transcribing:
		m.gen++ // the running job's result is now stale
		cancel := m.cancel
		m.state = Idle
		m.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		m.cfg.OnEvent(Event{State: Idle, Outcome: Cancelled})
	default:
		m.mu.Unlock()
	}
}

func (m *Machine) finish(ctx context.Context, gen int, pcm []float32) {
	end := func(ev Event) {
		m.mu.Lock()
		if m.gen != gen || m.state != Transcribing {
			m.mu.Unlock() // cancelled meanwhile
			return
		}
		m.state = Idle
		m.mu.Unlock()
		ev.State = Idle
		m.cfg.OnEvent(ev)
	}
	if len(pcm) == 0 {
		end(Event{Outcome: Failed, Err: ErrNoAudio})
		return
	}
	text, err := m.cfg.Transcriber.Transcribe(ctx, pcm)
	if ctx.Err() != nil {
		return
	}
	switch {
	case err != nil:
		end(Event{Outcome: Failed, Err: err})
		return
	case text == "":
		end(Event{Outcome: NoSpeech})
		return
	}
	// Past this point the paste cannot be taken back: Cancel no longer applies.
	m.mu.Lock()
	if m.gen != gen || m.state != Transcribing {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	if err := m.cfg.Inserter.Insert(text); err != nil {
		end(Event{Outcome: Failed, Err: err})
		return
	}
	end(Event{Outcome: Inserted, Text: text})
}
