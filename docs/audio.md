# Audio engine (`internal/audio`)

This package moves sound from your real microphone, through the denoiser,
into the hidden "Sourdine Feed" device of Sourdine's own driver
(docs/driver.md). Zoom, Meet or Teams pick its visible twin, "Sourdine", as
their microphone. There is no output to choose.

## The flow

```
 real mic (its own clock)                                "Sourdine Feed" (its own clock)
 ───────────────────────                                 ─────────────────────────────
 C input callback (rt.c, PortAudio)                      C IOProc (feed.c, raw CoreAudio)
   every 10 ms: channel 0 (or average)                     every 2.7 ms (128 frames):
   ──► input ring ──► wakes the worker                     output ring ──► every channel
                          │                                       ▲
                          ▼                                       │
             Go worker thread (pipeline.go, real-time priority)   │
               [resample to 48 kHz if needed]                     │
               480-sample blocks ──► BufferProcessor (denoiser)   │
               drift resampler (ratio ±1000 ppm) ──► output ring ─┘
                                           └──► 2nd ring ──► monitor (headphones, optional)
```

Files:

| File | What it does |
|---|---|
| `audio.go` | The contract: `Device`, `Config`, `EngineStats`, `BufferProcessor` |
| `devices.go` | `Init`, `Terminate`, `Rescan`, `ListDevices`, `PhysicalInputs` (`PickVirtualOutput`: developer tools only) |
| `engine.go` | `Engine`: opens the streams, safety checks, worker, watchdog, stats |
| `pipeline.go` | Processing and drift control, no devices needed (tests drive it) |
| `drift_test.go` | Bluetooth regression tests: bursty mic clock, 10 simulated minutes, radio gaps |
| `rt.c`, `rt.h` | The real-time part in C: ring buffers and the two device callbacks |
| `feed.c`, `feed.h`, `feed_darwin.go` | The Sourdine feed: found by UID, raw CoreAudio IOProc; `DriverStatus`, `DriverVersion`; CoreAudio virtual-device list |
| `ring.go` | Go view of the C ring buffers |
| `recorder.go` | `StartRecorder`: record an input device (used by `cmd/sw-e2e`) |
| `resample.go` | Windowed-sinc resampler: follows clock drift (every output), and converts when a device refuses 48 kHz |
| `coreaudio_darwin.go` | `DeviceInUse(name)`: is any app using a device right now (read-only) |

## Using it

```go
audio.Init()
defer audio.Terminate()
devs, _ := audio.ListDevices()
mics := audio.PhysicalInputs(devs)          // for the input picker (never "Sourdine")
installed, version := audio.DriverStatus()   // is the Sourdine microphone there?

e := audio.NewEngine()
err := e.Start(audio.Config{InputDevice: mics[0].Name}, suppressor) // -> Sourdine Feed
// ... e.Stats() for the UI (levels, latency, underruns), e.Err() for async errors
e.Stop()
```

Empty `InputDevice` means "system default mic if it is physical, else the
first physical mic". Empty `OutputDevice` (the app) means the Sourdine
feed; developer tools may name a visible PortAudio output instead
(`cmd/sw-e2e -out "BlackHole 2ch"`). `Start` refuses, with errors you can
test with `errors.Is`:

* `ErrNoDriver` (alias `ErrNoOutput`): the feed `io.sourdine.feed` is not
  in CoreAudio. Checked before the mic is opened (no privacy dot for
  nothing);
* `ErrFeedbackLoop`: input is the output device (it would hear itself);
* `ErrSameDevice`: input == output, or monitor == output;
* `ErrVirtualInput`: input is a virtual device (Krisp has the same rule;
  `Config.AllowVirtualInput` overrides it for special setups);
* `ErrNoInput`, `ErrRunning`.

## The Sourdine feed (raw CoreAudio)

PortAudio cannot see hidden devices, so the feed is opened directly:

* `kAudioHardwarePropertyTranslateUIDToDevice` with `io.sourdine.feed`
  gives the `AudioDeviceID` (works for hidden devices; a device that is
  not alive counts as missing).
* Checks: it has output channels; its virtual format is 32-bit float. Its
  nominal rate is set to 48 kHz when it differs (it is our own device);
  any other rate is resampled like a PortAudio output.
* `AudioDeviceCreateIOProcID` with a C IOProc (`sw_feed_render`): it reads
  the mono output ring with the same `sw_consume` as the PortAudio path
  (priming, skip requests, underrun count, peak, callback gaps) and copies
  it into every channel of every buffer the device hands over, whatever
  the layout (1 channel per the contract, but 2, 6 or split buffers work).
  No allocation, no lock, no Go on the real-time thread.
* The per-process IO buffer is 128 frames (clamped to the device range).
  Output latency = device latency + safety offset + buffer size.
* The drift controller, stats and the stall watchdog are unchanged: if
  coreaudiod restarts (driver install/update) the IOProc stops, the
  watchdog reports `ErrStalled` and the app restarts audio.

`DriverStatus()` = (feed device found, `CFBundleShortVersionString` of
`/Library/Audio/Plug-Ins/HAL/Sourdine.driver`, XML or binary plist).
`ListDevices` also flags as virtual every device whose CoreAudio transport
type is virtual or aggregate, so "Sourdine" (and Teams/Zoom/BlackHole
devices) are never offered as the microphone. Devices whose transport is
Bluetooth (classic or LE) get `Device.IsBluetooth`: the settings window
then says that the Mac's own mic sounds better (`Status.InputBluetooth`).

Tests: `feed_test.go` drives the IOProc body on fake buffer lists and runs
the engine against a fake feed (48 and 44.1 kHz, no driver, stall).
`feed_live_test.go` (`-tags live`) plays a tone into the real feed and
reads it back from the "Sourdine" mic; it skips when the driver is not
installed.

## Why C callbacks (the dropout bug)

The first version ran Go code directly in the PortAudio callbacks. In
tests, the virtual mic then lost whole 10 ms blocks now and then (0 to 23
per 2 s run), audible as clicks. We measured each part separately (20+
runs per setup, `TestLiveRawDiag`):

| Writer into BlackHole | Reader of BlackHole | Dropouts |
|---|---|---|
| raw CoreAudio IOProc in C | raw CoreAudio IOProc in C (other process) | 0 in 36 runs, any buffer sizes |
| PortAudio, **C** callback | raw C reader | 0 in 20 runs |
| PortAudio, **Go** callback | raw C reader | 10–23 per bad run |
| PortAudio, Go callback | PortAudio, Go callback | 16–25 per bad run |

So BlackHole and PortAudio are fine; **Go code on the CoreAudio real-time
thread is the cause**. To run Go there, the thread must get a Go "P" from
the Go scheduler, and sometimes wait for a garbage-collection pause. On a
busy machine that can take longer than the 10 ms deadline. Our callback
timing still looked regular. But the block arrived after BlackHole's deadline, and BlackHole
discards a late write and hands the reader silence.

The fix:

* Both device callbacks are C (`rt.c`). They only copy samples between the
  device and lock-free ring buffers. They never allocate, lock or call Go.
* The denoising runs in one Go **worker** goroutine, locked to its own OS
  thread. That thread gets the macOS real-time "time constraint" policy
  that CoreAudio's own threads use. The input callback wakes it with a
  semaphore. Measured wake-up delay: ~0.1–0.5 ms, even on a busy machine
  (it was up to 9 ms at normal priority).
* The output ring holds a **margin** (7.5 ms by default) so a late worker
  never starves the device. If an underrun still happens, the margin grows
  by 2.5 ms, up to 30 ms.

Result: 20/20 loopback runs and 12/12 `sw-e2e` runs with zero dropouts.
This held with output buffers of 128 or 480 frames and readers of
128–1024 frames.

The one risk left is a long Go garbage-collection pause *during*
processing. One run saw a single 46 ms `ProcessBuffer` call while the
machine had a load average around 25. With `GOGC=off` the worst call was
2 ms. That gives one dropout, then the margin grows. The app should keep
allocation low while running. `EngineStats.MaxProcessMs` and
`MaxWorkerDelayMs` show it.

## Two streams, ring buffers, clock drift

The mic and BlackHole are two devices, each with its own crystal, so there
are **two independent streams**, each calling us when *its* hardware wants
data. A ring buffer between each pair of threads has exactly one writer
and one reader, so two atomic counters are enough.

"48 kHz" is never exactly 48 kHz (e.g. 48 004 vs 47 998 Hz). Left alone,
the output ring would slowly fill up or run dry. So the worker keeps the
ring level steady.

### Why Bluetooth crackled (fixed in 0.2.1)

In a Google Meet, colleagues said "ça grésille bizarre" when the mic was a
Bluetooth headset (Urbanista Buenos Aires). Such a headset (HFP, 16 kHz)
does not hand over 10 ms every 10 ms like the Mac's mic: it hands over
**20 ms at once, every 20 ms**, on its own clock. So the ring level jumps
up by 20 ms, then drains, then jumps again: a saw-tooth.

The old drift controller looked at the level after every 10 ms block and
took that saw-tooth for clock drift. It "corrected" it about 26 times a
second by squeezing or stretching blocks (dropping or repeating samples,
up to 1 %), sometimes by skipping or padding. Each correction is a tiny
click. With noise cancellation on, the background is silent, so the clicks
were easy to hear. Measured with `cmd/sw-e2e` (7.3 s of speech, Urbanista
as the clock): ~210 corrections, ~160 of 725 blocks different from the
offline result, 1 dropped block, 3-4 timeline shifts. The Mac's mic: 0
corrections, bit-exact. The real drift of the headset was tiny: 8 ppm.

### What the controller does now

* **It looks at the lowest level, over a long time.** The level is still
  measured just before each write, as of the mic callback that delivered
  the audio (a late worker does not look like a change), and as if the
  output read continuously (its 128-frame reads would otherwise look like
  jumps). But only the
  *lowest* level of each window of at least 100 ms (and 4 bursts) counts:
  that is the safety margin right before the next burst arrives. The
  median of the last 5 window minimums (one late burst is ignored) is
  smoothed over ~2 s.
* **The target fits the mic.** The engine measures how the mic delivers
  (`EngineStats.InputBurstMs`: 10 ms for the Mac's mic, 20 ms for
  Bluetooth; the median of recent intervals, so a radio hiccup does not
  change it). The lowest level is kept at 7.5 ms plus half of the burst
  beyond 10 ms: 7.5 ms for the Mac's mic, 12.5 ms for Bluetooth (the
  average wait is then ~25 ms: 20 ms of burst plus jitter).
* **A dead band.** Level errors under 1 ms are ignored: jitter never moves
  anything.
* **No more dropped or repeated samples.** Real drift is followed by the
  windowed-sinc resampler of every output, whose ratio is moved by a few
  ppm. A PI controller (time constant 15 s, critically damped) sets the
  ratio, within ±1000 ppm, and it glides at most 100 ppm/s (1 ppm per
  block). A 100 ppm pitch change is 0.17 cent: nobody hears it, and the
  waveform never jumps (`EngineStats.DriftPPM`). The integral (the learned
  drift) only learns from small errors, so a radio gap does not wind it up.
* **Bit-exact when the clocks agree.** At a ratio of exactly 1 the
  resampler copies samples (same delay as the filter, so moving in or out
  of that path is seamless). The ratio only leaves 1 when the level has
  drifted by more than 1 ms, i.e. after minutes with a real clock
  difference.

Rare cases that are not drift keep a fix, made as gentle as possible:

* **Start.** The output waits until it knows how the mic delivers (5
  deliveries; for a bursty mic 1 s, because a Bluetooth headset often
  stalls once for 60-150 ms right after it starts). Then the C consumer
  drops the excess and starts playing in the same callback, exactly at the
  target, with a 1 ms fade-in.
* **A radio gap** (the headset sends nothing for longer than the margin):
  the ring runs dry. The C consumer fades the last 1 ms out (no click),
  waits, and restarts at the target with a 1 ms fade-in (`Underruns`, the
  margin then grows by 2.5 ms, up to 30 ms). If the headset later catches
  up with the audio it held back (seen live: a 40 ms gap, then 40 ms extra
  a few hundred ms later), the excess (over 5 ms) is dropped in one 1 ms
  crossfaded splice instead of being drained for many seconds.
* **The output stalls** (over 100 ms too much audio): the excess is
  dropped with a 1 ms crossfade when it resumes.

These fixes are counted in `EngineStats.DriftCorrections`: normally 0.

Result with the Urbanista as clock: 0 corrections, 0 glitch blocks, 0
dropped blocks, 0 timeline shifts, bit-exact, over 7.3 s and 71 s runs.

## Sample rates and channels

We ask PortAudio for 48 kHz float32. CoreAudio converts by itself when the
hardware runs at another rate (Bluetooth headsets: 16 or 24 kHz). If a
device still refuses 48 kHz, we open it at its own rate and use our own
resampler (`resample.go`: 32-tap Kaiser-windowed sinc, THD+N below -95 dB in
tests). A mic with several channels gives channel 0 (`MixFirstChannel`) or
the average (`MixAverage`). BlackHole 2ch gets the mono signal on both
channels.

## Latency

Measured with `cmd/sw-e2e` (processor output -> BlackHole input, read back):
**median 13.6 ms** (ring ~11 ms + one 2.7 ms output callback).

| Stage | Added |
|---|---|
| Mic block: one 10 ms block must be complete before processing | 10 ms |
| Denoiser (`Suppressor.LatencySamples()` = 1440) | 30 ms |
| Ring margin + output callback (measured) | ~14 ms |
| BlackHole | 0 ms |
| **Total added by Sourdine** | **~54 ms** |

On top of that comes the latency CoreAudio reports for the mic itself (61 ms
built-in, 53 ms Bluetooth). Any app pays that. It is in
`EngineStats.InputLatencyMs`.

A Bluetooth mic adds ~10 ms more in our ring (it delivers 20 ms at once,
see "Clock drift"): `sw-e2e` measures a median of 19-28 ms processor ->
read-back with the Urbanista, 13 ms with the Mac's mic. The drift
resampler holds back 16 samples (0.3 ms).

The audio path is now ~24 ms (mic block + ring + output). The 30 ms
target is exceeded because of the denoiser's 30 ms. To get closer:
reduce the denoiser's latency (owned by `internal/denoise`), or lower
`Config.TargetBufferedFrames` (smaller margin, more risk of dropouts on a
busy machine).

## Hot-plug and errors

CoreAudio does not tell PortAudio's callback API that a device vanished: the
callbacks just stop. A **watchdog** goroutine checks that every stream keeps
calling back. If one is silent for 2 s (8 s before its first callback, since
Bluetooth mics take ~1.5 s to switch profile), `Err()` returns
`ErrStalled`, the engine stops cleanly, `Stats().Running` becomes false.
Every CoreAudio open/start/stop call runs with a timeout, so nothing hangs.
PortAudio only sees devices that existed at `Init`: call `Rescan()` (while
stopped) after a device was plugged in.

`Stats().InputSilent` is true after 1 s of exact digital zeros. That almost
always means macOS microphone privacy (TCC) denied access. Ask the user to
allow the app in System Settings > Privacy & Security > Microphone.

Opening a Bluetooth headset's mic switches it to the "headset" profile,
which lowers its playback quality (Krisp has the same effect).

## Tests

```sh
go vet ./internal/audio/
go test -race ./internal/audio/                     # no devices needed
go test -tags live -v -run Live ./internal/audio/   # real CoreAudio devices
go run ./cmd/sw-e2e                                 # full chain with the real denoiser
```

Unit tests drive the **real C callback code** with simulated clocks:

* `ring_test.go`: wrap-around, overflow/underrun counters, 2 M samples
  through a concurrent producer/consumer.
* `resample_test.go`: sine in -> sine out (16/24/44.1/8 kHz <-> 48 kHz),
  frequency within 0.1 %, THD+N < -70 dB (measured -95 to -140 dB).
* `pipeline_test.go`: 60 s with two clocks (48 000 vs 48 010 Hz, both
  directions, 500 ppm, callback and worker jitter, output callbacks of 480
  and 128 frames). Checks: bounded latency, the resampler ratio learns the
  real mismatch (-208 ppm for 48 000/48 010, within 10 %), no discontinuous
  correction, no underruns or overruns after warm-up. Also gain x0.5,
  channel mapping, 44.1 kHz paths, no allocation, silence detection,
  device rules.
* `drift_test.go` (the Bluetooth bug must never come back): a pure 997 Hz
  sine through a mic that delivers 20 ms bursts (two callbacks at once,
  |N(0, 0.3 ms)| jitter plus 4 ms hiccups on 1 % of bursts), ±100 ppm
  both ways, 48 kHz or 16 kHz (our own input resampler), output callbacks
  of 128 or 480, **10 simulated minutes** (90 s with `-short`). A sine
  obeys y[n] = 2cos(w)y[n-1] - y[n-2]; checks: worst prediction error
  < 1e-3 (a dropped/repeated sample is ~0.06; measured 3e-6), error energy
  < -80 dB (THD+N-like, measured -108 to -146 dB), pitch per 10 ms within
  the clock error and never jumping by more than 5 ppm between blocks
  (measured 1.5), ratio = the clock error, no underrun/overrun/
  discontinuity/zero after warm-up, ring latency bounded. Also: target
  margin per burst size, bit-exact output at equal clocks, and radio gaps
  (120 ms with catch-up at once, 40 ms with a late catch-up): one faded
  dropout, at most one crossfaded splice, no jump, drift estimate intact.
* `devices_test.go`: virtual-name detection, de-duplication, output
  preference, real device listing, `DeviceInUse`, simulated unplug
  (watchdog -> `ErrStalled`).

Live tests (`-tags live`, never change system settings or volumes):

* `TestLiveBlackHoleLoopback`: a real mic is the clock, a processor emits
  300 ms of silence then 440 Hz. A child process (like Zoom) records
  BlackHole. Fails on any dropout or if fewer than 95 % of 10 ms blocks are
  a clean sine.
* `TestLiveMicCapture`: default physical mic -> engine -> BlackHole; reports
  TCC problems; no underruns after warm-up.
* `TestLiveRawDiag`, `TestLiveBarePortAudioWriter`: the diagnostics behind
  the table above.

`cmd/sw-e2e` streams a noisy speech WAV (from `eval-out/` or
`testdata/generated/`, else synthetic) through the real
`denoise.Suppressor` inside the engine. The real mic is only the clock.
The command records the output (`-out "" -read Sourdine`: the Sourdine
mic, like a meeting app) and compares the recording with the same WAV
denoised offline: alignment, residual, dropped blocks, glitch blocks,
timeline shifts and latency. `-mic bluetooth` / `-mic builtin` pick the
first mic of that kind (exit 4 = none, skip).

When the clocks differ for long enough, the drift resampler makes the
recording a slowly, smoothly time-stretched copy of the offline result,
so it cannot be bit-exact. The comparison follows a sub-sample alignment
track instead (one point per 250 ms, refined with the local slope,
smoothed by a local quadratic fit, linear in between, read with a sinc
interpolator). Smooth drift then costs nothing (-45 to -50 dB residual in
`cmd/sw-e2e/main_test.go`), while a jump of the track is a timeline shift
and a dropped/repeated sample or silence shows up in the residual, glitch
or dropped blocks. At a ratio of exactly 1 the track is an integer and the
result is bit-exact. The latency limit is 20 ms plus the mic's burst
beyond 10 ms (30 ms for Bluetooth). The silence pad is 1.5 s (a
Bluetooth mic's output starts after 1 s).

Typical results (0.2.1): bit-exact, 0 dropped, 0 glitch blocks, 0
timeline shifts, 0 underruns, with the Mac's mic and with the Urbanista
headset as the clock, on 7.3 s and 71 s inputs.

`make e2e-bt` (`scripts/e2e-bluetooth.sh`, `RUNS=3 WAV=long.wav`) runs it
with the first Bluetooth mic (skips when there is none), then with the
Mac's mic. Before each run it waits while an app uses the "Sourdine" mic
(`sw-e2e -idle Sourdine`, re-checked every 2 min: the owner may be in a
call), stops the installed app for the run and always restarts it.
