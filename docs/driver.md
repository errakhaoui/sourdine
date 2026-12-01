# Sourdine virtual microphone — contract

Goal: meeting apps list a microphone called **Sourdine**. Nothing to set up
in Sourdine itself.

```
real mic ──► Sourdine app (denoise) ──► "Sourdine Feed" (hidden, output only)
                                              │ shared ring buffer (driver)
Zoom / Meet ◄── "Sourdine" (visible, input only) ◄┘
```

| Item | Value |
|---|---|
| Driver bundle | `Sourdine.driver` (CoreAudio AudioServerPlugIn) |
| Bundle ID | `io.sourdine.driver` |
| Install path | `/Library/Audio/Plug-Ins/HAL/Sourdine.driver` (admin rights) |
| Visible device | name `Sourdine`, UID `io.sourdine.mic`, input only, 1 channel |
| Hidden device | name `Sourdine Feed`, UID `io.sourdine.feed`, output only, 1 channel, `kAudioDevicePropertyIsHidden = 1` |
| Sample rate | 48 000 Hz float32 (others optional) |
| Manufacturer | `Sourdine` |
| Silence | when nothing writes the feed, the mic gives silence (no stale loop) |
| Driver version | `CFBundleShortVersionString`; app compares it to install/upgrade |
| License | NOT GPL. Built on libASPL (MIT) or Apple's NullAudio sample. BlackHole may be read as reference only. |

The app opens the hidden feed by UID with raw CoreAudio (PortAudio cannot
see hidden devices). If the driver is missing, the app shows one button:
"Install the Sourdine microphone" (macOS asks for the admin password).

## Implementation

Files:

| Path | What it is |
|---|---|
| `driver/src/SourdineDriver.cpp` | The whole driver (~300 lines): two devices, shared clock, shared ring |
| `driver/Info.plist.in` | Bundle Info.plist template (`@VERSION@` filled from `driver/VERSION`) |
| `driver/VERSION` | Driver version (`1.0.0`). Bump it when the driver changes |
| `driver/build.sh` | Builds `build/driver/Sourdine.driver` (arm64 + x86_64, ad-hoc signed) |
| `driver/test/harness.cpp`, `driver/test.sh` | Test harness that plays coreaudiod (see below) |
| `packaging/driver/install.sh`, `uninstall.sh` | Run by the app with admin rights |
| `packaging/driver/test.sh` | Dry-run of install/uninstall in a temp folder |
| `third_party/libASPL/` | libASPL v3.1.2 (MIT), vendored, only `include/` + `src/` |

**Library.** [libASPL](https://github.com/gavv/libASPL) v3.1.2 (MIT), a C++17
helper that answers all the boring CoreAudio property questions for us. We
compile its sources directly with `clang++` (no cmake, no Xcode). Its
`LICENSE.apple*` files cover small parts derived from Apple sample code, under
an MIT-style license. No GPL code is used.

**Bundle facts.** `Sourdine.driver/Contents/MacOS/Sourdine`, bundle ID
`io.sourdine.driver`, factory UUID `9E410523-C4F4-4106-99E9-003533A0C605`,
entry point `SourdineDriverEntryPoint`, plug-in type
`443ABAB8-E7B3-491A-B985-BEB9187030DB` (AudioServerPlugIn). macOS 11+.

**The two devices.**

| | Sourdine (mic) | Sourdine Feed |
|---|---|---|
| UID | `io.sourdine.mic` | `io.sourdine.feed` |
| Streams | 1 input stream, 1 channel | 1 output stream, 1 channel |
| Format | float32, 48 000 Hz, mono | same |
| Hidden | no | yes (`kAudioDevicePropertyIsHidden = 1`) |
| Can be default | yes (as input), not for system sounds | no |
| Transport type | virtual | virtual |
| Clock domain | `0x53524454` | same value |
| Volume/mute controls | none (audio passes bit-exact) | none |

**How sound gets from the feed to the mic.** Both devices use one clock
(the Mac's host clock, started when the first of the two devices starts) and
report exactly the same zero timestamps, so sample number N on the feed is
sample number N on the mic. The driver keeps one ring of 65 536 samples
(1.37 s). When the app writes sample N to the feed, the driver stores it in
slot `N mod 65536` **and writes down "this slot holds sample N"**. When Zoom
reads sample N from the mic, it gets the value only if the slot still says
"sample N"; otherwise it gets 0 (silence).

That one rule gives all the safety we need:

* app not running, or it stopped writing: slots hold old sample numbers, so
  the mic gives silence. No old audio ever loops back.
* several apps read the mic at the same time: reading changes nothing, so they
  all get the same sound.
* both devices stopped then started again (the clock restarts at 0): the ring
  is wiped at that moment, so nothing from before can match.

Reading and writing never lock (atomic slot tags, seqlock-style check), so
they are safe on the real-time audio threads.

**Latency.** The driver adds no buffering of its own. Delay through the
driver = the feed's IO buffer + the mic's IO buffer (for example 2 × 480
frames = 20 ms at 48 kHz). The 1.37 s ring is only room, not delay.

**For the app.**

* Open the feed by UID `io.sourdine.feed` with raw CoreAudio (an AudioDeviceIOProc
  writing 1 channel float32 at 48 kHz). PortAudio will not list it (hidden).
* Feed and mic share a clock: no drift between them. The app still has to
  handle drift between the *real* mic and the feed (as it does today).
* Installed version: read `CFBundleShortVersionString` from
  `/Library/Audio/Plug-Ins/HAL/Sourdine.driver/Contents/Info.plist`
  (world-readable) and compare with the version of the bundle shipped inside
  the app (`driver/VERSION`). Missing file = not installed; lower = upgrade.
* Driver actually loaded: `kAudioHardwarePropertyTranslateUIDToDevice` with
  `io.sourdine.mic` returns a device (only after coreaudiod restarted).
* Install: `do shell script "'<Resources>/install.sh' '<Resources>/Sourdine.driver'" with administrator privileges`.
  Uninstall: same with `uninstall.sh` and no argument. Both restart
  coreaudiod (all audio stops for about a second). Exit code 0 = success;
  the error text is on stderr.
* `packaging/build-app.sh` should run `driver/build.sh` and copy
  `build/driver/Sourdine.driver`, `packaging/driver/install.sh` and
  `packaging/driver/uninstall.sh` into `Sourdine.app/Contents/Resources/`.

**install.sh in short.** Checks the source is our signed bundle
(`io.sourdine.driver`, named `Sourdine.driver`, not a symlink, signature
valid), copies it next to the target as `.Sourdine.driver.new.<pid>`, sets
owner `root:wheel` and modes 755/644, moves the old version aside, moves the
new one in, deletes the old one, then restarts coreaudiod
(`launchctl kickstart -k system/com.apple.audio.coreaudiod`, or
`killall coreaudiod` if that is refused). If anything fails half-way, the old
version is put back. It only ever deletes `<HAL>/Sourdine.driver` and its own
`.Sourdine.driver.*` temp folders. `uninstall.sh` removes only
`<HAL>/Sourdine.driver`, and refuses if that folder is not `io.sourdine.driver`.

## How to test

Everything below works without admin rights and without touching the real
audio system.

```sh
driver/build.sh              # -> build/driver/Sourdine.driver
driver/test.sh               # build + all tests below (~40 s)
packaging/driver/test.sh     # only the install/uninstall dry-run
```

`driver/test.sh` builds the driver three times (normal, AddressSanitizer,
ThreadSanitizer) and runs the harness on each. The harness
(`driver/test/harness.cpp`) acts like coreaudiod:

1. loads the bundle as a CFPlugIn, finds the factory for the AudioServerPlugIn
   type, gets the driver interface, calls `Initialize` with a fake host;
2. checks the devices: names, UIDs, manufacturer, hidden flags, stream
   directions, 1 channel, float32 48 kHz, transport "virtual", alive,
   can-be-default (mic yes, feed no), same clock domain, identical zero
   timestamps;
3. runs simulated IO cycles (the same calls coreaudiod makes: GetZeroTimeStamp,
   WillDo/Begin/Do/EndIOOperation) writing a 440 Hz sine into the feed and
   reading the mic, for every pair of buffer sizes 128/480/512/1024, with a
   new StopIO/StartIO session each time. Each read sample must be exactly
   (bit for bit) the sine sample with the same sample number, or exactly 0
   where nothing was written (including a 2 s gap, longer than the ring);
4. mic alone (no writer) = silence; two readers get the same sound; writer
   stops while the mic keeps running = silence, then sound again when it
   comes back; a two-thread stress run (writer thread + reader thread).

`packaging/driver/test.sh` runs install/uninstall against a temp folder with
`SOURDINE_HAL_DIR=<tmp> SOURDINE_SKIP_RESTART=1 SOURDINE_SKIP_CHOWN=1`:
fresh install, reinstall, upgrade, refusals (wrong ID, wrong name, symlink,
broken signature, not root), leftover cleanup, uninstall, foreign bundle
protection, and that other files in the folder are never touched.

**Trying it for real** (needs an admin password, interrupts audio for ~1 s):

```sh
sudo packaging/driver/install.sh build/driver/Sourdine.driver
system_profiler SPAudioDataType | grep -A3 Sourdine   # "Sourdine" input should be listed
sudo packaging/driver/uninstall.sh
```
