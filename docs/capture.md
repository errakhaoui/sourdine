# Call capture: how the two tracks are recorded

This is the "Record" step of [meetings.md](meetings.md). It produces, in a
meeting folder, two files that line up sample for sample:

| File | Who | Where it comes from |
|---|---|---|
| `mic.wav` | you | the denoised audio Sourdine sends to the "Sourdine" mic |
| `system.wav` | the others | what other apps (Meet, Zoom...) play, via a Core Audio tap |

Both are 16 kHz, mono, 16-bit WAV (what whisper wants).

```
real mic ─► engine worker (denoise) ─► Sourdine Feed ─► "Sourdine" mic ─► Zoom
                    │ copy (audio.Sink)
                    ▼
              micRing (lock-free) ─► meetrec goroutine ─► 48k→16k ─► mic.wav

Zoom/Chrome output ─► process tap ─► private aggregate device ─► C IOProc
                                         ─► C ring ─► meetrec goroutine ─► 48k→16k ─► system.wav
```

## The three Go packages

**`internal/audio` (one small hook).** `(*Engine).SetSink(s audio.Sink)`
installs a listener that receives every processed 10 ms block (48 kHz). It
is called from the engine's worker goroutine (a real-time thread), never
from the C callbacks. The sink must not block or allocate: it only copies.
`SetSink(nil)` removes it; it can be called while the engine runs and it
survives Stop/Start. The engine's resampler is exported as
`audio.NewResampler(in, out)`.

**`internal/systap` (system audio).** Uses the macOS 14.2+ "process tap" API:

1. `CATapDescription` describes what to capture: by default *every process
   except Sourdine itself*, mixed down to mono (so your own voice, which
   Sourdine writes to its feed, is never in `system.wav`). Tests can tap a
   single PID and mute it (`CATapMutedWhenTapped`): captured, but silent on
   the speakers.
2. `AudioHardwareCreateProcessTap` creates the tap.
3. A *private* aggregate device (invisible to other apps) contains only
   the tap (`kAudioAggregateDeviceTapListKey`, `TapAutoStart`).
4. `AudioDeviceCreateIOProcID` + `AudioDeviceStart`: Core Audio calls a C
   function on its real-time thread; it mixes to mono and copies into a
   ring. No Go code runs there (same rule as the engine, see audio.md).
5. Go reads the ring with `Tap.Read` (non-blocking).
6. `Tap.Close` stops and destroys, in order: IOProc, aggregate, tap.

```go
tap, err := systap.Open(systap.Options{})     // or {PID: pid, Mute: true}
err = tap.Start()
n := tap.Read(buf)                            // mono float32 at tap.Rate()
tap.Close()
```

**`internal/meetrec` (the recorder).**

```go
rec := meetrec.New(engine)            // *audio.Engine (nil = no mic track)
err := rec.Start(dir)                 // creates dir/mic.wav and dir/system.wav
started := rec.StartedAt()            // = Meeting.StartedAt
if err := rec.SystemErr(); err != nil { /* e.g. systap.ErrPermission */ }
stats, err := rec.Stop()              // meeting.RecordStats
active, err := meetrec.CallActive()   // another app is using the Sourdine mic
app := meetrec.CallApp()              // "Google Chrome", "zoom.us", ... or ""
```

`Start` returns at once; the tap opens in the background. If system audio
cannot be recorded, the mic is still recorded, `system.wav` is silence, and
`Stop` reports `SystemOK=false` with the reason in `SystemError`. Only file
errors make `Start`/`Stop` fail. `Start` twice gives `ErrRecording`, `Stop`
when idle gives `ErrNotRecording`; all methods are safe from any goroutine.

## How the pieces work

**Rings.** A ring is a fixed array used in a circle, with a write counter
(only the producer changes it) and a read counter (only the consumer changes
it). Atomic loads/stores of those counters are enough: no locks, no waiting,
no allocation. If the reader is too slow and the ring is full, new samples
are dropped and counted (`RecordStats.Dropped`). The mic ring holds 5.4 s,
the tap ring 4 s; the recorder empties them every 20 ms.

**Resampling.** Both sources run at 48 kHz (the tap uses the output
device's rate, whatever it is). The engine's windowed-sinc resampler
converts to 16 kHz and filters out everything above 8 kHz first (no
aliasing).

**Alignment.** Both files start at the instant `Start` was called. Each time
the recorder writes a chunk, it computes where that chunk belongs:
`(now - start) × 16000 - chunk length`. If the file is more than 100 ms
behind that point (the tap started late, the engine was off or restarted),
the hole is filled with silence first. At `Stop` the shorter file is padded
so both have the same length. So sample N is the same instant in both files
(within a few tens of ms).

**Crash-safe WAV.** A WAV header stores the data size. The recorder
rewrites it every second while recording, so after a crash the file is still
a valid WAV, missing at most the last second in its header.
`meetrec.RepairWAV(path)` fixes the header from the real file size (call it
on meetings found in state "recording" at launch). `meetrec.ReadWAV` reads
these files and trusts the file size over the header.

## Detecting a call

`CallActive()` asks Core Audio whether the "Sourdine" mic (UID
`io.sourdine.mic`) is running in any process
(`kAudioDevicePropertyDeviceIsRunningSomewhere`). If the only process using
it is Sourdine itself (e.g. a mic test), it answers false. `CallApps()` lists
the apps reading it (macOS 14+: process objects with
`kAudioProcessPropertyIsRunningInput` whose input devices include the mic);
the name is the outer `.app` of the executable path ("Google Chrome" for a
Chrome helper process, "zoom.us"), else the bundle ID.

Driver check: each libASPL device keeps its own IO start count
(`Device::StartIO/StopIO`, `GetIsRunning() = startCount_ > 0`), and the
Sourdine driver only overrides `StartIOImpl/StopIOImpl` to start the shared
clock, calling the base class first. So the mic reports "running" only when
a client runs IO on the mic itself, not when the app writes the feed.
Verified live: false → true about 0.2 s after another process opens the mic,
→ false right after it closes it.

Limits (by design of the signal, not bugs):

* Some apps keep the mic open outside calls (settings page with a level
  meter, a browser tab that did not release it, Zoom "test mic"), or close
  it while you are muted (rare). The app layer debounces (CallEndDelay).
* Only calls using the **Sourdine** mic are detected. A call on the built-in
  mic is not.

## Permissions

* **System audio**: macOS "Screen & System Audio Recording" privacy
  (TCC service `kTCCServiceAudioCapture`). macOS asks once, the first time
  the tap is created. The app's Info.plist needs:

  ```xml
  <key>NSAudioCaptureUsageDescription</key>
  <string>Sourdine records the other people in your calls so it can write a transcript. Audio stays on this Mac.</string>
  ```

  `systap.CheckPermission()` reads the state without prompting
  (granted / denied / not decided). When it is denied, `systap.Open` returns
  `systap.ErrPermission` and nothing is created; the user must allow Sourdine
  in System Settings > Privacy & Security > Screen & System Audio Recording.
  `systap.RequestPermission(timeout)` can show the prompt on purpose (e.g.
  from an onboarding button) instead of at the first call.
* **Microphone**: already needed by the engine; nothing new.

## Tests

```sh
go test -race ./internal/meetrec/ ./internal/systap/ ./internal/audio/
go test -tags live -v -run Live ./internal/meetrec/ ./internal/systap/
```

Unit tests: rings (order, overflow counting, no allocation, concurrent
producers), mono mixdown of interleaved and planar buffers, 48k→16k
(length, frequency, anti-aliasing), WAV writing, crash-safe header and
repair, alignment padding, a full Start/Stop with fake sources (system
starting 400 ms late), system failure, Start/Stop races.

Live tests never make a sound. The system-audio ones play speech generated
by `say` with `afplay`, tap only that PID muted, and check by
cross-correlation that the speech is in the capture. The file starts with
2 s of silence and afplay is killed if the muted tap is not running before
the speech. They only run when "System Audio Recording" is already granted
to the app running the test (no prompt). `TestLiveCallActive` runs a helper
process that opens the Sourdine mic and checks the true → false transition.
