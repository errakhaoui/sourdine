package main

// dictation.go: push-to-talk dictation in the app. A key watcher (the
// platform hotkey) drives a dictation.Machine; the machine records the
// denoised mic, transcribes with whisper and pastes the text; the pill
// window shows what is going on. See docs/dictation.md.

import (
	"context"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"

	"sourdine/internal/dictation"
)

// dictationBackend is what the audio/ASR stack provides (wire.go).
type dictationBackend struct {
	rec *dictation.MicRecorder
	tr  dictation.Transcriber
}

// pillShowDelay: the pill appears only once the key has been held this
// long, so a quick Option+key shortcut (accents...) does not flash it.
const pillShowDelay = 150 * time.Millisecond

// dictationUI owns the machine, the hotkey and the pill window. A nil
// *dictationUI is valid and does nothing (builds without dictation).
type dictationUI struct {
	a       fyne.App
	machine *dictation.Machine
	view    *pillView

	// Fyne goroutine only:
	win     fyne.Window
	shown   bool
	gen     int // listening session, to drop stale show timers
	stop    chan struct{}
	lastTic time.Time
	alpha   float64
	pending atomic.Bool // a tick is queued on the Fyne goroutine

	// demoLevel, when set, replaces the microphone level (SOURDINE_DEMO_PILL).
	demoLevel func() float64

	// history: this session's dictations (Fyne goroutine), shown in the
	// Dictation tab. Never written to disk.
	history []dictEntry

	hkMu    sync.Mutex
	hkOn    bool
	closeCh chan struct{}
}

func newDictation(a fyne.App, be *dictationBackend, ins dictation.Inserter) *dictationUI {
	if be == nil {
		return nil
	}
	u := &dictationUI{a: a, view: newPillView(), closeCh: make(chan struct{})}
	u.machine = dictation.New(dictation.Config{
		Recorder:    be.rec,
		Transcriber: be.tr,
		Inserter:    ins,
		OnEvent:     func(e dictation.Event) { fyne.Do(func() { u.handle(e) }) },
	})
	go u.keys()
	return u
}

// recent returns this session's dictations, oldest first (Fyne goroutine).
func (u *dictationUI) recent() []dictEntry {
	if u == nil {
		return nil
	}
	return u.history
}

// newPasteInserter is the real insertion: clipboard + Cmd+V.
func newPasteInserter() dictation.Inserter {
	return &dictation.PasteInserter{PB: pasteboard{}, Keys: keyboard{}}
}

// keys turns hotkey events into machine calls.
func (u *dictationUI) keys() {
	for {
		select {
		case <-u.closeCh:
			return
		case k := <-hotkeyEvents:
			switch k {
			case hkDown:
				u.machine.KeyDown()
			case hkUp:
				u.machine.KeyUp()
			case hkEsc:
				u.machine.Cancel()
			case hkOther:
				if u.machine.State() == dictation.Listening {
					u.machine.Cancel()
				}
			}
		}
	}
}

// sync starts or stops the key watcher to follow the setting and the
// Accessibility permission (granted later: picked up within a second or
// two). Fyne goroutine; cheap when nothing changes.
func (u *dictationUI) sync(enabled bool) {
	if u == nil {
		return
	}
	u.hkMu.Lock()
	defer u.hkMu.Unlock()
	switch {
	case enabled && !u.hkOn:
		if hotkeyStart(hotkeyRightOption) {
			u.hkOn = true
			log.Printf("dictation: hold Right Option to dictate")
		}
	case !enabled && u.hkOn:
		u.machine.Cancel()
		hotkeyStop()
		u.hkOn = false
		log.Printf("dictation: off")
	}
}

func (u *dictationUI) close() {
	if u == nil {
		return
	}
	close(u.closeCh)
	u.hkMu.Lock()
	if u.hkOn {
		hotkeyStop()
		u.hkOn = false
	}
	u.hkMu.Unlock()
}

// handle reacts to a machine event (Fyne goroutine).
func (u *dictationUI) handle(e dictation.Event) {
	log.Printf("dictation: %v", e.State)
	switch {
	case e.State == dictation.Listening:
		hotkeyBusy(true)
		u.gen++
		gen := u.gen
		time.AfterFunc(pillShowDelay, func() {
			fyne.Do(func() {
				if gen == u.gen && u.machine.State() == dictation.Listening {
					u.show()
				}
			})
		})
	case e.State == dictation.Transcribing:
		if !u.shown {
			u.show()
		}
		u.view.m.setMode(pillTranscribing)
	case e.State == dictation.Idle:
		u.gen++
		if e.Outcome == dictation.Inserted && e.Text != "" {
			u.history = append(u.history, dictEntry{At: time.Now(), Text: e.Text})
			if n := len(u.history); n > 20 {
				u.history = u.history[n-20:]
			}
		}
		hotkeyBusy(false)
		if e.Outcome == dictation.Failed {
			log.Printf("dictation: %v", e.Err)
		}
		if !u.shown {
			return
		}
		switch e.Outcome {
		case dictation.Inserted:
			u.view.m.setMode(pillSuccess)
		case dictation.Failed:
			u.view.m.setMode(pillError)
		default: // cancelled, too short, nothing heard
			u.view.m.setMode(pillFading)
		}
	}
}

// show brings the pill up and starts the animation loop.
func (u *dictationUI) show() {
	if u.shown {
		return
	}
	u.shown = true
	// With no active display (screens asleep or locked) GLFW has no monitor
	// and Fyne panics while centering the pill: dictation must go on
	// without it rather than crash the app.
	defer func() {
		if r := recover(); r != nil {
			log.Printf("dictation: cannot show the pill (no display?): %v", r)
			u.win, u.shown = nil, false
		}
	}()
	u.view.m = pillModel{reduce: reduceMotion()}
	u.view.m.setMode(pillListening)
	u.view.draw()
	u.alpha = -1
	if u.win == nil {
		if drv, ok := u.a.Driver().(desktop.Driver); ok {
			u.win = drv.CreateSplashWindow()
		} else {
			u.win = u.a.NewWindow("")
		}
		u.win.SetTitle(pillTitle)
		u.win.SetContent(u.view.content)
		u.win.SetPadded(false)
		u.win.Resize(pillSize)
		u.win.SetFixedSize(true)
		showWithoutFocus(u.win.Show) // never activate the app: the paste must land in the user's app
		pillAttachNative(pillTitle, float64(pillSize.Width), float64(pillSize.Height), pillRadius)
	} else {
		// The window kept its last frame: let it redraw first, then show it.
		u.view.refresh()
		time.AfterFunc(40*time.Millisecond, pillShowNative)
	}
	u.stop = make(chan struct{})
	u.lastTic = time.Now()
	go u.ticker(u.stop)
}

// ticker drives the animation at 60 fps while the pill is up.
func (u *dictationUI) ticker(stop chan struct{}) {
	t := time.NewTicker(time.Second / 60)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if u.pending.CompareAndSwap(false, true) {
				fyne.Do(func() {
					u.pending.Store(false)
					u.tick()
				})
			}
		}
	}
}

func (u *dictationUI) tick() {
	if !u.shown {
		return
	}
	now := time.Now()
	dt := min(now.Sub(u.lastTic).Seconds(), 0.05)
	u.lastTic = now
	level := float64(u.machine.Level())
	if u.demoLevel != nil {
		level = u.demoLevel()
	}
	u.view.m.step(dt, level)
	u.view.refresh()
	if a := u.view.m.alpha; a != u.alpha {
		u.alpha = a
		pillAlphaNative(a)
	}
	if u.view.m.done() {
		pillHideNative()
		u.shown = false
		close(u.stop)
	}
}

// demo plays the pill without a key press, for visual checks of the real
// window (SOURDINE_DEMO_PILL=1): listening, transcribing, success, again.
func (u *dictationUI) demo() {
	if u == nil {
		return
	}
	t0 := time.Now()
	u.demoLevel = func() float64 {
		t := time.Since(t0).Seconds()
		env := 0.5 + 0.5*math.Sin(t*2.3)
		return math.Min(1, 0.12+0.8*env*math.Pow(math.Abs(math.Sin(t*9.5)), 1.4))
	}
	if os.Getenv("SOURDINE_DEMO_PILL") == "frames" {
		u.demoFrames(t0)
		return
	}
	var play func()
	play = func() {
		u.show()
		time.AfterFunc(4*time.Second, func() {
			fyne.Do(func() { u.view.m.setMode(pillTranscribing) })
		})
		time.AfterFunc(7*time.Second, func() {
			fyne.Do(func() { u.view.m.setMode(pillSuccess) })
		})
		time.AfterFunc(9*time.Second, func() { fyne.Do(play) })
	}
	play()
}

// demoFrames (SOURDINE_DEMO_PILL=frames) plays one fixed cycle and takes
// four screenshots of the pill region SOURDINE_DEMO_PILL_RECT="x,y,w,h"
// (points) into SOURDINE_DEMO_PILL_OUT-1..4.png: listening loud, listening
// soft, transcribing, success.
func (u *dictationUI) demoFrames(t0 time.Time) {
	out, rect := os.Getenv("SOURDINE_DEMO_PILL_OUT"), os.Getenv("SOURDINE_DEMO_PILL_RECT")
	u.demoLevel = func() float64 {
		t := time.Since(t0).Seconds()
		if t < 3 {
			return math.Min(1, 0.8+0.2*math.Abs(math.Sin(t*9.5)))
		}
		return 0.1 + 0.05*math.Abs(math.Sin(t*7))
	}
	shot := func(n int, at time.Duration) {
		time.AfterFunc(at, func() {
			if out != "" && rect != "" {
				_ = exec.Command("/usr/sbin/screencapture", "-x", "-R", rect, fmt.Sprintf("%s-%d.png", out, n)).Run()
			}
		})
	}
	u.show()
	shot(1, 1500*time.Millisecond)
	shot(2, 4500*time.Millisecond)
	time.AfterFunc(6*time.Second, func() { fyne.Do(func() { u.view.m.setMode(pillTranscribing) }) })
	shot(3, 7500*time.Millisecond)
	time.AfterFunc(9*time.Second, func() { fyne.Do(func() { u.view.m.setMode(pillSuccess) }) })
	shot(4, 9300*time.Millisecond)
}

// logInserter writes the text to the log instead of pasting it (tests).
type logInserter struct{}

func (logInserter) Insert(text string) error {
	log.Printf("test: dictated %q", text)
	return nil
}

// fixedTranscriber returns a fixed text (tests of the success path).
type fixedTranscriber struct{}

func (fixedTranscriber) Warm() {}
func (fixedTranscriber) Transcribe(ctx context.Context, pcm []float32) (string, error) {
	return "bonjour, ceci est un test de Sourdine", nil
}

// wavTranscriber feeds a 16 kHz mono s16 WAV to the real transcriber
// instead of the microphone (tests of the real Whisper path in the app).
type wavTranscriber struct {
	path string
	next dictation.Transcriber
}

func (w wavTranscriber) Warm() { w.next.Warm() }
func (w wavTranscriber) Transcribe(ctx context.Context, _ []float32) (string, error) {
	return w.TranscribePrompt(ctx, nil, "")
}

// TranscribePrompt keeps the vocabulary prompt on the way to the real
// transcriber.
func (w wavTranscriber) TranscribePrompt(ctx context.Context, _ []float32, prompt string) (string, error) {
	b, err := os.ReadFile(w.path)
	if err != nil || len(b) < 44 {
		return "", err
	}
	b = b[44:]
	pcm := make([]float32, len(b)/2)
	for i := range pcm {
		pcm[i] = float32(int16(uint16(b[2*i])|uint16(b[2*i+1])<<8)) / 32768
	}
	if pt, ok := w.next.(promptTranscriber); ok && prompt != "" {
		return pt.TranscribePrompt(ctx, pcm, prompt)
	}
	return w.next.Transcribe(ctx, pcm)
}

// noKeys skips the Cmd+V keystroke (clipboard-only tests).
type noKeys struct{}

func (noKeys) Paste() error { log.Printf("test: Cmd+V skipped"); return nil }
