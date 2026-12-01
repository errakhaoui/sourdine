# Sourdine app: structure

The app has three layers. Each one only talks to the layer below through a
small Go interface.

```
cmd/sourdine           GUI (Fyne): menu bar icon, settings window, dock bar
      │  calls Controller methods, reads Controller.Status()
internal/app           Controller: config, device choice, engine lifecycle
      │  DeviceLister / Engine / Suppressor interfaces
cmd/sourdine/wire.go   adapters to the real packages
      │
internal/audio, internal/denoise   PortAudio engine, RNNoise suppressor
```

## internal/app: the controller

`app.Controller` holds the state and makes the decisions. It does not import
Fyne, PortAudio or RNNoise. It only sees three interfaces:

| Interface | Methods | Real implementation |
|---|---|---|
| `DeviceLister` | `ListDevices()` | `audio.ListDevices` |
| `Engine` | `Start(in)`, `Stop()`, `Stats()`, `Err()` | `audio.Engine` (a new one per Start), always writing to the Sourdine feed |
| `Suppressor` | `SetEnabled`, `SetStrength`, `Stats`, `LatencySamples` | `denoise.Suppressor` |

A fourth, optional one manages the Sourdine microphone (the driver,
docs/driver.md):

| Interface | Methods | Real implementation |
|---|---|---|
| `DriverManager` | `Probe()`, `BundledVersion()`, `Install()`, `Uninstall()` | `app.SystemDriver`: `audio.DriverStatus` / `audio.DriverVersion` + the scripts in `Sourdine.app/Contents/Resources` |

The tests (`controller_test.go`, `driver_test.go`) use fakes for all of them.

What it does:

- **Device choice** (`selectDevices`, a pure function).
  - The microphone list holds physical inputs only. A virtual device as
    input would loop back on itself, and Krisp has the same rule.
  - If the saved microphone is gone, it falls back to the system default
    microphone. The saved choice is kept, so the mic is used again once
    it is plugged back in and the device list is refreshed.
  - There is no output choice: audio always goes to the "Sourdine"
    microphone. "Sourdine" / "Sourdine Feed" are never mic choices (by
    name here, and by CoreAudio transport type in `audio.ListDevices`).
- **The Sourdine microphone** (`controller_driver.go`, `driver.go`).
  - `Status().Driver`: `DriverReady`, `DriverMissing`, `DriverOutdated`
    (installed version < the one in the app: audio still flows, the UI
    offers *Update*), `DriverInstalling` (password window up),
    `DriverStarting` (installed, waiting up to 30 s for coreaudiod to load
    it, after a 2 s settle), `DriverUninstalling`, `DriverFailed`
    (`DriverError`). `DriverCancelled` is set when the password window
    was closed (osascript error -128): nothing changed.
  - While it is missing, `Status().NeedsDriver()` is true and `SetupHint`
    is `DriverHint`; the engine is not started (the mic is not opened).
    The 3 s retry loop only probes the driver (no device rescan) and
    starts audio as soon as it appears, even if installed from Terminal.
  - `InstallDriver()` / `UninstallDriver()` return at once. The engine is
    stopped first (the script restarts coreaudiod), the script runs on
    its own goroutine (the password window can stay up for minutes), then
    the controller polls `Probe` and restarts audio by itself.
  - `SystemDriver` runs
    `osascript -e 'do shell script "'<Resources>/install.sh' '<Resources>/Sourdine.driver'" with administrator privileges'`:
    each path is shell-quoted (`ShellQuote`), the command is escaped as
    an AppleScript string (`AppleScriptString`), and `exec` passes it as
    one argument (no outer shell). `driver_test.go` runs the generated
    script for real (without admin rights) with paths holding spaces,
    quotes, backslashes, `$` and backticks.
  - Resources = `$SOURDINE_RESOURCES`, else `Contents/Resources` next to
    the executable. Without the driver there (dev run, app built before
    the driver), `CanInstall` is false and the card says the installer is
    missing.
- **Engine lifecycle**.
  - `Start` runs the engine. Changing the input while running restarts it.
  - Turning noise cancellation off does not stop audio. The suppressor
    switches to pass-through, so the meeting app keeps hearing you.
- **Errors**.
  - `Engine.Err()` and `Engine.Stats()` are polled at 4 Hz.
  - An error stops the engine and shows up in `Status().Error`.
  - The controller retries every 3 s: it checks the driver, refreshes the
    devices and starts again.
  - If the mic only gives digital silence (`InputSilent`), the status
    points the user to the macOS microphone permission
    (`Status().MicSilent`).
  - `Status()` also carries structured fields for the UI to word in its
    own language: `MissingInput` (saved mic not connected), `MicSilent`,
    and the `InstallHint` / `NoMicHint` constants in `SetupHint`.
- **Config**.
  - A JSON file in `~/Library/Application Support/Sourdine/config.json`
    holds: input, noise cancellation, strength, dock_at_top,
    start_at_login (a placeholder for now), auto_transcribe (default
    true) and keep_audio_days (default 30). There is no output setting;
    an `output_device` left by older versions is ignored on load and
    dropped at the next save.
  - `$SOURDINE_CONFIG` overrides the path (`$SOUNDWAIVER_CONFIG`, the
    variable from before the rename, is still read as a fallback).
  - Migration from the old name: on the first launch, if
    `.../Sourdine/config.json` does not exist and
    `.../SoundWaiver/config.json` does, it is copied over
    (`MigrateConfig`, tested in `TestConfigMigration`). The old file is
    left in place and is never read again.
  - The path is injectable through `Options.ConfigPath`.
  - The file is written atomically and at most once per poll tick, so
    dragging the slider does not hammer the disk.

- **Meetings** (`meetings.go`, contract in [meetings.md](meetings.md)).
  `Options.Meetings` (a `meeting.Store` + three interfaces) turns it on:

  | Interface | Methods | Real implementation |
  |---|---|---|
  | `Recorder` | `Start(dir)`, `Stop() (RecordStats, error)` | `meetrec.Recorder` (mic sink on the engine + system-audio tap) |
  | `CallDetector` | `CallActive() (bool, error)` (optional `CallApp()`) | `meetrec.Recorder` |
  | `Transcriber` | `ModelsReady`, `EnsureModels(ctx, progress)`, `Transcribe(ctx, dir, progress)` | `internal/transcribe` (adapter `realTranscriber` in wire.go) |

  - Its own goroutine polls `CallActive` at 1 Hz (never the UI thread,
    never the audio loop). Call starts and `auto_transcribe` is on →
    `Store.Create` (state `recording`, default title from the UI,
    localised) + `Recorder.Start`. The call must be gone for more than
    5 s (debounce) before `Recorder.Stop`; then state `transcribing`.
  - `RecordNow()` records without a call (only Stop ends it); started
    during a call, the end of that call stops it too. `StopRecording()`
    during a call does not restart until that call has ended. A recorder
    that cannot start leaves no meeting behind and sets
    `Status().Meeting.Error` (not retried every second).
  - A worker transcribes one meeting at a time (FIFO). First use:
    `EnsureModels` with progress (`Models = ModelsDownloading`,
    `ModelProgress`). Progress is written to meta.json at most once a
    second. Success → `transcript.json` + `done`; error → `failed` +
    `Error` (`RetryMeeting` if the audio is still there);
    `CancelTranscription` → `failed`/"cancelled".
  - Quit: a running recording is stopped and the transcription is
    interrupted; both stay `transcribing`. Launch: meetings left
    `recording` (crash: duration recovered from the WAV sizes) or
    `transcribing` are queued again, oldest first.
  - Retention: at launch and every 6 h, `Store.Prune` deletes the WAVs of
    done/failed meetings older than `keep_audio_days` (30) and sets
    `audio_kept=false`; transcripts stay.
  - `Status().Meeting` (`MeetingStatus`): recording id/start, in call,
    transcribing id/progress, models, error, and `Version`, which moves on
    every change on disk so the UI reloads its list only then.
  - Store (`internal/meeting/store.go`): one directory per meeting,
    atomic JSON writes, `List` newest first, `RenameSpeaker` per meeting,
    `SetTitle`, `Delete`, `MarkdownOf` ("**Name** [mm:ss] text", turns
    of the same speaker merged).

### Threads

- Every public method of `Controller` returns at once, so the UI
  goroutine can call any of them.
- Work that touches the engine or the disk goes into a queue. One private
  goroutine (`loop`) runs that queue plus the 4 Hz poll. So the engine is
  only ever driven from one goroutine, and a slow `Start` (opening
  CoreAudio devices) never freezes the window.
- `Status()` takes a mutex. That mutex is never held during engine calls.
  Live levels come from `Suppressor.Stats()`, which uses atomics.
- `SetNoiseCancellation` and `SetStrength` go straight to the suppressor,
  through atomics, so they take effect at once.
- `Flush()` waits for the queue to drain. Tests and shutdown use it.

## cmd/sourdine: the GUI

The look follows [brand/BRAND.md](brand/BRAND.md) ("Ink & Brass": dark,
one brass accent, Inter, 1 px borders, 4-pt grid, radii 6/10).

| File | Content |
|---|---|
| `main.go` | Creates the controller and the Fyne app, the tray menu, the settings window, and the refresh ticker. Makes the app an accessory (see Focus). |
| `settings.go` | `settingsView`: the window content. Its `update()` copies a `Status` into the widgets. |
| `dock.go`, `dock_window.go`, `dock_darwin.{go,m,h}` | "Dock at top" bar, accessory policy, title bar styling (see below). |
| `tray.go` | `buildTrayMenu(status)`: state header, noise cancellation on/off, Microphone submenu, Dock at top, Open Sourdine…, then (secondary, above Quit) Install / Update / Uninstall the Sourdine microphone…, Quit Sourdine. Tray icon: `icon.TraySVG(on)` (wave / slashed wave for bypass) as a template image. App icons (`icon.App`). |
| `strings.go` | Every UI string in English and French (BRAND.md §9) and the language choice. |
| `lang_darwin.go` | First macOS preferred language (`CFLocaleCopyPreferredLanguages`). |
| `widgets.go` | Brand components drawn from canvas primitives: toggle (40×24, animated), select (`dropdown`), slider, meter (gradient, VU ballistics), status pill, link, icon button, wrapped text (`para`), ellipsised `label`, cards. |
| `theme.go` | `sourdineTheme`: `brand.Dark` colours, Inter (`brand.Font`; Bold = SemiBold, monospace falls back to Fyne), sizes from BRAND.md §11. |
| `meetings_view.go`, `meet_widgets.go`, `meetfmt.go` | The Meetings tab, its brand widgets (tab item, secondary/ghost buttons, progress bar, speaker chip, list row, Escape-aware entry), dates/durations/speaker names in FR/EN. |
| `wire.go` | The only file that imports `internal/audio`, `internal/denoise`, `internal/meetrec` and `internal/transcribe`. |
| `wire_demo.go` | `-tags demo`: fake devices, moving meters and a fake driver (`SOURDINE_DEMO_DRIVER=missing` to try the install flow), no audio. |

**Settings window** (380 pt wide; the height follows the content):
header (app icon, "Sourdine", status pill) → optional alert card (Sourdine
microphone missing: "One step left" with the brass primary button
*Install the Sourdine microphone*, then "Installing…" / "Starting…" with
the button disabled, "not ready" with *Try again*, or *Update* · *Later*
when a newer driver ships with the app; no microphone; microphone
permission with *Open System Settings*; audio error with *Try again*) →
noise cancellation card (toggle, one-line state, strength slider) →
devices card (microphone + refresh; "In your meeting app: In Zoom / Meet /
Teams, choose "Sourdine" as the microphone.") → meters (input,
output: slate → brass → red gradient; voice: brass) → Dock at top → status
line ("Active · 31 ms added latency") → collapsible "How to use". The
title bar is transparent and dark, so the traffic lights sit on the window
colour.

**Tabs.** The header holds the logo, two tabs (**Sourdine** | **Meetings**
/ **Réunions**: Title text, brass 2 pt underline under the active one, a
red dot on Meetings while recording) and the status pill. The Meetings
tab grows the window to 760×640 pt (master-detail); going back restores
380 pt. The tray's "Open Sourdine…" opens the first tab, "Meetings…" the
second.

**Meetings tab.** Left: recording card (*Record now* / *Record this call*
during a call, and the "Transcribe calls automatically" switch; while
recording a red-bordered card "● REC 12:34" + *Stop* + the consent line
"Let participants know the call is transcribed."), the model download card
(progress, first use only), then the list (title, "Today, 15:30 · 42 min",
state chip: REC red / 42 % brass / Waiting / Done / Failed red + *Retry*).
Right, in a card: the selected meeting. Done: title (click or pencil to
edit, Enter saves, Escape cancels), date · duration · app, speaker chips
(Me = brass, then green, blue, orange, lilac, teal, pink; click one to
rename it for this meeting), *Copy all* · *Export Markdown* (to
~/Downloads, never overwriting, with *Show in Finder*) · *Delete* (inline
red confirmation), then the transcript by speaker turns with timestamps.
Recording / transcribing (progress, *Cancel*) / waiting / failed (*Retry*)
show that state instead; an empty state explains the feature. Default
speaker names are shown as Me/Moi, Speaker N/Intervenant N.

**Recording elsewhere.** Tray icon: a red wave + dot (a non-template image,
so the colour stays); menu: "● Recording this call", *Stop recording*, the
consent line; otherwise *Record this call* / *Record now*. Dock bar: "● REC
12:34" + *Stop* replace the microphone name and the meter.

Why custom widgets: Fyne's `Select` has no border and draws a placeholder
"(Select one)" through its translation catalogue (which logged a
missing-translation error in French); Fyne's `Slider` thumb is the
foreground colour. `dropdown` and `slider` follow BRAND.md §8 exactly
and open a themed Fyne pop-up menu.

**Language.** `uiLang` is "fr" when the first preferred language starts
with "fr", else "en"; `SOURDINE_LANG=fr|en` overrides it. All strings are
in the `messages` table in `strings.go`; `strings_test.go` checks that
every key has both languages with the same `fmt` verbs, that every `T("…")`
call has a key and that no key is unused, and the French non-breaking
spaces.

GUI threads:

- Fyne widgets must only be touched on the Fyne goroutine.
- One background ticker calls `fyne.Do(...)` at 15 Hz. That refreshes the
  meters, but only while the window is visible. Every 8th tick it also
  rebuilds the tray menu, and only when something it shows has changed.
- Widget callbacks (toggle, selects, slider) just call controller methods.
  Those never block.

The app lives in the menu bar:

- `LSUIElement` in `Info.plist` hides the Dock icon; at start the app also
  sets `NSApplicationActivationPolicyAccessory` (and tells GLFW not to
  make it a regular app).
- Closing the window only hides it, and hands the focus back to the app
  the user was in.
- The window opens on first launch, or when setup is needed (the Sourdine
  microphone is not installed).

Icons are drawn in Go (`internal/app/icon`), so there are no binary assets:

- Tray: `icon.TraySVG(on)` wrapped in a Fyne `ThemedResource`, so macOS
  treats it as a template image. Active = the wave; bypass, error, setup =
  the slashed wave.
- App icon: `build-app.sh` draws every `.icns` size with `icon.App(size)`
  (small sizes are hinted, not scaled). The window and app icon use
  `icon.App(256)`; the header logo uses `icon.App(96)` at 28 pt.

## Dictation that learns (Dictation tab)

Contracts: `docs/dictation-learn.md`. The app side:

- Pipeline (`cmd/sourdine/learn_iface.go`): `learnTranscriber` wraps the
  transcriber. On key down (`Warm`) it captures the frontmost app's bundle
  id; on key up it transcribes with `vocab.Prompt("fr")` (when the
  transcriber has `TranscribePrompt`), then `vocab.Apply`, then
  `style.Format` with that bundle id (only when "Adapt the style" is on).
  `learnInserter` wraps the inserter: after a successful paste it calls
  `vocab.Record` and, when "Learn from my corrections" is on,
  `watchCorrection(inserted, ...)` which calls `vocab.Learn`. Both
  settings are read at each dictation.
- Config (`internal/app`): `vocab_learn` and `dictation_style`, both default
  true; `Controller.SetVocabLearn`, `SetDictationStyle`, and the same two
  fields in `Status`. The vocabulary itself (words, stats) lives in the
  `vocab.Store` held by the view (`vocabSource`), not in the controller.
- Tab: card "My vocabulary" (chips with a remove button, a dot for learned
  words, an entry + Add, an empty-state text), a "Learning" card with the
  two toggles and the stats line, "N dictations · M words · ~X min saved".
  The chips refresh on `vocab.OnChange` through `fyne.Do`.
- Minutes saved = words / 40 (typing wpm) - words / 150 (speaking wpm),
  rounded (`minutesSaved`). A rough estimate, not a measurement.
- Test hook: `SOURDINE_TEST_NO_MEETINGS=1` disables meeting recording and
  puts the vocabulary (and the config, unless `SOURDINE_CONFIG` is set) in
  a temp folder. `scripts/test-quit.sh` sets it.
- Screenshots: `go test ./cmd/sourdine -run TestLearnScreens` writes
  `build/screens/learn-{empty,words}-{default,min}-{fr,en}.png`.

## Focus: never steal the call's focus

Sourdine must not pull the focus away from Zoom, Meet or Teams.

- **Accessory app.** `NSApplicationActivationPolicyAccessory`: no Dock
  icon, no menu bar of its own (verified at runtime: policy = 1).
- **Showing the dock bar does not activate the app.** GLFW calls
  `[NSApp activateIgnoringOtherApps:YES]` + `makeKeyAndOrderFront:` on
  every window show. The dock window is created and shown with the GLFW
  hint `FOCUS_ON_SHOW = false` (restored right after), then ordered in
  with `orderFrontRegardless`.
- **Clicking the bar does not activate the app.** After the first show,
  `dock_darwin.m` makes the GLFW `NSWindow` behave like a non-activating
  `NSPanel`: `_setPreventsActivation:YES` (the window server does not
  activate the app on a click) and an `_isNonactivatingPanel` override
  that answers YES for the dock window only (AppKit's own click handling).
  Both are private AppKit selectors, checked with `respondsToSelector:` /
  `class_getInstanceMethod` and skipped if missing. The override is added
  to the `GLFWWindow` class with `class_addMethod`; switching the window's
  class to an `NSPanel` subclass was tried first and crashed on quit
  (it breaks key-value observing). An always-active tracking area keeps
  hover feedback working while the bar is not key. The launch log says
  `nonactivating="panel"` when both flags read back as YES.
- **The settings window may activate** (the user asked for it). Closing it
  calls `[NSApp deactivate]`, so the previous app gets the focus back.

## Dock at top

An optional compact bar (420×44 pt pill) docked at the top centre of the
primary screen, 6 pt below the menu bar. It shows the app icon, the noise
cancellation toggle, the microphone name (ellipsised), a mini output level
meter, a status dot with a word (green + latency when active, grey
"Bypass", amber "Setup", red "Error"), a settings button (opens the full
window) and a close button (undocks).

- **Turning it on/off**: "Dock at top" item in the tray menu, the "Dock at
  top of screen" switch in the settings window, or the bar's own × button
  / Cmd+W. All of them only call `Controller.SetDockAtTop`; the setting is
  saved as `dock_at_top` in config.json and restored at launch.
  `Status().DockAtTop` reflects it.
- **How it follows the setting**: the 15 Hz UI loop calls
  `dockWindow.sync(status)`, which creates the window lazily, shows/hides it
  and refreshes its widgets (`dockView.apply`). Nothing is created while the
  dock is off.
- **Window**: a Fyne splash window (borderless) titled "Sourdine Dock".
  Fyne cannot position windows, so after `Show` `dock_darwin.m` finds the
  NSWindow by title and, on the AppKit main queue, makes it
  non-activating (above) and sets:
  frame = top centre of `[NSScreen screens][0].visibleFrame` (recomputed on
  `NSApplicationDidChangeScreenParametersNotification`), level
  `NSStatusWindowLevel`, collection behaviour
  CanJoinAllSpaces | Stationary | FullScreenAuxiliary | IgnoresCycle,
  `canHide = NO`, `hidesOnDeactivate = NO`, shadow, clear window background
  and a rounded (continuous, radius 22) clipped content layer.
- **Dragging**: dragging an empty part of the bar slides it horizontally
  along the top edge (clamped to the screen). The offset is kept in memory
  only; the next launch starts centred again.
- **Override the config path** (tests, a throw-away second instance):
  `SOURDINE_CONFIG=/tmp/cfg.json build/Sourdine.app/Contents/MacOS/Sourdine`.

Limitations / trade-offs:

- Non-activation on click relies on two private AppKit selectors
  (guarded). If a future macOS drops them, the log says
  `nonactivating="failed"` and a click on the bar activates Sourdine
  again (showing it still does not).
- Verified on 2026-11-24: accessory policy (runtime policy = 1), both
  flags read back YES, bar at status level and visible without the app
  being active, clean quit. Whether a real click keeps Zoom frontmost was
  not observable then (the session was locked during the check).
- It sits on the primary screen (the one with the menu bar), not on the
  screen that has the focused window.
- With an auto-hiding menu bar the bar sits at the very top and is covered
  by the menu bar while that is revealed.
- On other platforms the bar is a plain borderless window placed by the
  window manager.

## Build and run

```sh
go test ./internal/app/... ./cmd/sourdine/...   # unit tests + screenshots
packaging/build-app.sh                        # -> build/Sourdine.app
TAGS=demo packaging/build-app.sh              # UI only, fake audio
open build/Sourdine.app                       # run it (menu bar icon)
go run ./cmd/sourdine                         # dev run
```

`build-app.sh` does the following:

1. Builds an arm64 cgo binary with `-s -w` and an rpath to
   `Contents/Frameworks`.
2. Draws each icon size with `packaging/icongen -size N` and makes the
   `.icns` with `iconutil`.
3. Writes `Info.plist`: name and executable "Sourdine", bundle ID from
   `brand.BundleID` (`io.sourdine.app`), version 0.1.0, LSUIElement,
   microphone usage text, macOS 14+.
4. Copies Homebrew's `libportaudio.2.dylib` into `Contents/Frameworks` and
   rewrites the reference with `install_name_tool`. It then checks with
   `otool -L` that nothing points to `/opt/homebrew`.
5. The Sourdine microphone: runs `driver/build.sh` when it exists
   (`SKIP_DRIVER_BUILD=1` to skip), then copies `build/driver/Sourdine.driver`
   and `packaging/driver/{install,uninstall}.sh` into
   `Contents/Resources` (the driver keeps its own signature; ad hoc if it
   has none). If they are missing it warns and goes on: the app works,
   its install button is unavailable.
6. Signs ad hoc with the `com.apple.security.device.audio-input`
   entitlement (sealing the driver and scripts as resources).

On first start macOS asks for microphone access. If the access is refused
later, an alert card says so and links to System Settings. The new bundle
ID means macOS asks again even if SoundWaiver had access.

**Screenshots.**

- `go test ./cmd/sourdine/` renders the settings window with Fyne's
  software renderer (at 2x) and a fake controller, in English and French.
- It writes the images to
  `build/screens/settings-{active,bypass,error,permission}-{en,fr}.png`,
  `build/screens/settings-driver-{missing,installing,starting,error,timeout,cancelled,update}-{en,fr}.png`
  and `build/screens/dock-{active,bypass,setup,error,recording}-{en,fr}.png`,
  `build/screens/settings-tabs-{en,fr}.png` and
  `build/screens/meetings-{empty,empty-off,transcript,recording,transcribing,failed,download,rename,delete,title}-{en,fr}.png`.
- `SW_SCREENS=build/screens go test ./internal/app/icon/` also writes
  `app-icon.png`.

**Using it.**

1. First launch: *Install the Sourdine microphone* (admin password once).
2. In Zoom / Meet / Teams, choose "Sourdine" as the microphone.
3. Turn off that app's own noise suppression.
