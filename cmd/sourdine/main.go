// Command sourdine is the Sourdine menu bar app (formerly SoundWaiver): it
// removes noise from the real microphone and sends the result to the
// "Sourdine" virtual microphone (its own driver, docs/driver.md) that
// meeting apps pick. There is no output to configure.
//
// This file only builds the GUI. Application logic lives in
// internal/app; the real audio and denoise packages are wired in wire.go.
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	fyneapp "fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/driver/desktop"

	"sourdine/internal/app"
	"sourdine/internal/brand"
	"sourdine/internal/dictation"
	"sourdine/internal/meeting"
)

func main() {
	log.SetPrefix("sourdine: ")
	// Started from Finder: keep a log file (crash traces). Tests and
	// terminal runs (SOURDINE_LOG_STDERR=1 or a test hook) keep stderr.
	if os.Getenv("SOURDINE_LOG_STDERR") == "" && os.Getenv("SOURDINE_TEST_DICTATE") == "" {
		logToFile()
	}
	platformInit()

	cfgPath, err := app.DefaultConfigPath()
	if err != nil {
		log.Fatal(err)
	}
	// Test hook: SOURDINE_TEST_NO_MEETINGS=1 keeps a test run away from the
	// owner's data: no meeting is recorded, and the vocabulary (and the
	// config, unless SOURDINE_CONFIG is set) live in a throw-away folder.
	noData := os.Getenv("SOURDINE_TEST_NO_MEETINGS") != ""
	vocabPath := ""
	if noData {
		if dir, err := os.MkdirTemp("", "sourdine-test-"); err == nil {
			vocabPath = filepath.Join(dir, "vocab.json")
			if os.Getenv(app.ConfigEnv) == "" && os.Getenv(app.LegacyConfigEnv) == "" {
				cfgPath = filepath.Join(dir, "config.json")
			}
		}
	}
	be, err := newBackend()
	if err != nil {
		log.Fatal(err)
	}
	defer be.close()

	// Meetings: recorded calls and their transcripts (docs/meetings.md).
	var meetOpts *app.MeetingOptions
	if noData {
		log.Printf("meetings disabled (test run)")
	} else if root, err := meeting.DefaultRoot(); err != nil {
		log.Printf("meetings disabled: %v", err)
	} else {
		meetOpts = &app.MeetingOptions{
			Store:       meeting.NewStore(root),
			Recorder:    be.recorder,
			Calls:       be.calls,
			Transcriber: be.transcriber,
			Title:       defaultTitle,
		}
	}

	ctrl, err := app.New(app.Options{
		ConfigPath: cfgPath,
		Devices:    be.devices,
		Engine:     be.engine,
		Suppressor: be.suppressor,
		Driver:     be.driver,
		Meetings:   meetOpts,
		Player:     be.player,
		Guard:      be.guard,
		VoiceLevel: be.voice,
	})
	if err != nil {
		log.Fatal(err)
	}
	defer ctrl.Close()

	a := fyneapp.NewWithID(brand.BundleID)
	a.SetIcon(appIcon256)
	a.Settings().SetTheme(sourdineTheme{})

	// Main window: created once, hidden instead of closed. Landscape and
	// resizable between winMin and winMax (enforced natively too).
	view := newSettingsView(ctrl)
	view.openURL = a.OpenURL
	view.meet.openURL = a.OpenURL
	view.meet.copyText = func(s string) { a.Clipboard().SetContent(s) }
	w := a.NewWindow(brand.Name)
	w.SetIcon(appIcon256)
	w.SetContent(view.content)
	w.SetPadded(false)
	w.Resize(view.windowSize())
	w.SetFixedSize(false)
	view.clamp = w.Resize
	var visible atomic.Bool
	w.SetCloseIntercept(func() {
		visible.Store(false)
		view.meet.pausePlayback()
		w.Hide()
		yieldFocus() // back to the call
	})
	// Opening the settings window is the one place where Sourdine takes
	// the focus (the user asked for it).
	openWindow := func() {
		view.update()
		visible.Store(true)
		w.Show()
		styleWindow(brand.Name)
		limitWindow(brand.Name, fyne.NewSize(winMinW, winMinH), fyne.NewSize(winMaxW, winMaxH))
		w.RequestFocus()
	}

	// The tray's "Open Sourdine…" shows the Noise tab, "Meetings…" the
	// meetings; other ways in keep the tab the user left.
	openSettings := func() { view.showTab(tabNoise); openWindow() }
	openMeetings := func() { view.showTab(tabMeetings); openWindow() }

	// Push-to-talk dictation: hold Right Option (needs Accessibility).
	var ins dictation.Inserter = newPasteInserter()
	// Test hook: SOURDINE_TEST_DICTATE=fake|paste presses and releases the
	// dictation key by itself (6 s after start, held 4 s). "fake" only logs
	// the text instead of pasting it into the frontmost app.
	testDictate := os.Getenv("SOURDINE_TEST_DICTATE")
	if testDictate == "fake" || testDictate == "faketext" {
		ins = logInserter{}
	}
	if testDictate == "pbonly" { // real clipboard, no Cmd+V
		ins = &dictation.PasteInserter{PB: pasteboard{}, Keys: noKeys{}}
		be.dictation.tr = fixedTranscriber{}
	}
	if testDictate == "faketext" && be.dictation != nil {
		be.dictation.tr = fixedTranscriber{}
	}
	if w := os.Getenv("SOURDINE_TEST_DICTATE_WAV"); w != "" && be.dictation != nil {
		be.dictation.tr = wavTranscriber{path: w, next: be.dictation.tr}
	}
	// Dictation that learns: vocabulary prompt, replacements, per-app style
	// before the paste; the correction watcher after it.
	learn, err := openVocab(vocabPath)
	if err != nil {
		log.Printf("vocabulary: %v", err)
	}
	if learn != nil {
		flags := learnFlags{
			learn: func() bool { return ctrl.Status().VocabLearn },
			style: func() bool { return ctrl.Status().DictationStyle },
		}
		if be.dictation != nil {
			be.dictation.tr = &learnTranscriber{next: be.dictation.tr, src: learn, flags: flags}
		}
		ins = &learnInserter{next: ins, src: learn, flags: flags}
		view.vocab = learn
		learn.OnChange(func() { fyne.Do(view.refreshVocab) })
		view.refreshVocab()
	}
	dict := newDictation(a, be.dictation, ins)
	defer dict.close()
	view.history = dict.recent
	if testDictate == "keyv" {
		time.AfterFunc(5*time.Second, func() {
			log.Printf("test: key for V off the main thread...")
			log.Printf("test: key for V = %d", testKeyForV())
		})
	} else if testDictate != "" {
		time.AfterFunc(6*time.Second, func() {
			log.Printf("test: dictation key down")
			hotkeyEvents <- hkDown
			time.Sleep(4 * time.Second)
			log.Printf("test: dictation key up")
			hotkeyEvents <- hkUp
		})
	}

	// "Dock at top" bar: follows Status.DockAtTop (restored from config).
	dock := newDockWindow(a, ctrl, openWindow)

	// Menu bar icon. Without a tray (non-desktop driver) just show the window.
	desk, hasTray := a.(desktop.App)
	var lastKey string
	updateTray := func() {
		s := ctrl.Status()
		if k := trayKey(s); k != lastKey {
			lastKey = k
			desk.SetSystemTrayMenu(buildTrayMenu(s, ctrl, openSettings, openMeetings))
			desk.SetSystemTrayIcon(trayIcon(s))
		}
	}

	// stopping is set when Fyne shuts down: the refresh loop must not
	// touch widgets after the UI thread is gone.
	var stopping atomic.Bool
	a.Lifecycle().SetOnStopped(func() { stopping.Store(true) })

	a.Lifecycle().SetOnStarted(func() {
		if os.Getenv("SOURDINE_DEMO_PILL") == "" { // the pill demo must not touch audio
			ctrl.Start() // async: never blocks the UI
		}
		setAccessory()
		// OnStarted does not run on Fyne's UI thread: hop onto it.
		fyne.Do(func() {
			if hasTray {
				updateTray()
			}
			dock.sync(ctrl.Status())
			dict.sync(ctrl.Status().DictationEnabled)
			// Launched by hand (Finder, Spotlight...): show the window, so
			// the user sees something even when the menu bar is full and
			// macOS hides our icon behind the notch.
			// SOURDINE_OPEN=meetings starts on the Meetings tab (checks).
			switch os.Getenv("SOURDINE_OPEN") {
			case "meetings":
				view.showTab(tabMeetings)
			case "dictation":
				view.showTab(tabDictation)
			}
			openWindow()
		})
		if os.Getenv("SOURDINE_DEMO_PILL") != "" {
			time.AfterFunc(3*time.Second, func() { fyne.Do(dict.demo) })
		}
		installReopenHandler(openWindow)
		time.AfterFunc(3*time.Second, logStatusItems)
		// UI refresh loop: meters at ~15 Hz while the window or the dock
		// bar is visible, tray menu at ~2 Hz. All widget access goes through fyne.Do.
		go func() {
			t := time.NewTicker(time.Second / 15)
			defer t.Stop()
			for i := 0; ; i++ {
				<-t.C
				if stopping.Load() {
					return
				}
				fyne.Do(func() {
					if stopping.Load() {
						return
					}
					if visible.Load() {
						view.update()
					}
					dock.sync(ctrl.Status())
					if hasTray && i%8 == 0 {
						updateTray()
					}
					if i%15 == 0 { // 1 Hz: also notices the Accessibility grant
						dict.sync(ctrl.Status().DictationEnabled)
					}
				})
			}
		}()
		// Without the Sourdine microphone (first run), show the setup card.
		go func() {
			time.Sleep(2 * time.Second)
			s := ctrl.Status()
			log.Printf("status: running=%v input=%q driver=%d installed=%v version=%q bundled=%q latency=%.0fms err=%q hint=%q lang=%s dock=%v nonactivating=%q",
				s.Running, s.Input, s.Driver, s.DriverInstalled, s.DriverVersion, s.DriverBundled, s.LatencyMs, s.Error, s.SetupHint, uiLang, s.DockAtTop, dockNonActivating())
			if s.SetupHint != "" {
				fyne.Do(openWindow)
			}
		}()
	})

	// Quit (menu bar menu): stop Fyne; the deferred calls then stop the
	// audio. If anything hangs, leave anyway after 3 s: the OS frees the
	// devices and removes the menu bar icon when the process ends.
	quitApp = func() {
		log.Printf("quit")
		time.AfterFunc(3*time.Second, func() {
			log.Printf("quit: still running after 3 s, forcing exit")
			os.Exit(0)
		})
		a.Quit()
	}

	// Test hook: SOURDINE_TEST_RESIZE=2000x1300 resizes the window 4 s
	// after start (the native limits must bring it back within winMax).
	if sz := os.Getenv("SOURDINE_TEST_RESIZE"); sz != "" {
		var rw, rh float32
		if _, err := fmt.Sscanf(sz, "%fx%f", &rw, &rh); err == nil {
			time.AfterFunc(4*time.Second, func() {
				fyne.Do(func() { w.Resize(fyne.NewSize(rw, rh)) })
				time.Sleep(time.Second)
				fyne.Do(func() { log.Printf("test: resized to %s, canvas %v", sz, w.Canvas().Size()) })
			})
		}
	}

	// Test hook: SOURDINE_TEST_QUIT_AFTER=6s presses the menu's Quit item.
	if d, err := time.ParseDuration(os.Getenv("SOURDINE_TEST_QUIT_AFTER")); err == nil {
		time.AfterFunc(d, func() {
			m := buildTrayMenu(ctrl.Status(), ctrl, openSettings, openMeetings)
			log.Printf("test: pressing %q", m.Items[len(m.Items)-1].Label)
			fyne.Do(m.Items[len(m.Items)-1].Action)
		})
	}

	// The menu bar icon must exist before a.Run(): Fyne only starts its
	// tray once, when the run loop begins. Set later, it never appears.
	if hasTray {
		updateTray()
	}
	a.Run()
}
