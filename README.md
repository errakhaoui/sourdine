<p align="center">
  <img src="docs/brand/assets/lockup-dark.svg" alt="Sourdine" width="360">
</p>

<p align="center">
  <b>Only your voice gets through.</b><br>
  <i>Le bruit en sourdine. Votre voix passe.</i>
</p>

<p align="center">
  <img src="docs/images/dock.png" alt="The Sourdine bar at the top of the screen" width="448">
</p>

Sourdine is a macOS menu bar app that cleans your microphone for calls,
records and transcribes your meetings, and types what you say. Everything
runs on your Mac: no account, no cloud, no audio leaves the machine.

## Features

### Noise cancellation

<img src="docs/images/noise.png" alt="Noise cancellation settings" width="720">

- Removes fans, keyboard, street and room noise from your mic, live
  (about 30 ms added).
- Works with every call app: pick the **Sourdine** microphone in Zoom,
  Google Meet, Teams, Slack…
- Bluetooth headsets get their own model, made for their lower sound
  quality.
- **Automatic voice level**: a quiet voice (Mac far away, low mic volume)
  is brought up to a normal level. Noise and silence are never boosted.
- A safety net watches the result: if the filter ever erased your voice,
  it steps aside at once and tries again a minute later.

### Meetings

<img src="docs/images/meetings.png" alt="Meeting transcript" width="720">

- Starts recording by itself when a call uses the Sourdine microphone, or
  with **Record now** (also the ◉ button in the top bar).
- At the end of the call, writes down who said what, on your Mac.
- Rename speakers, play the audio back from any line, copy or export to
  Markdown.
- Audio is deleted after 30 days; transcripts stay. Remember to tell the
  other people that the call is transcribed.

### Dictation

<img src="docs/images/dictation.png" alt="Dictation settings" width="720">

- Hold **Right ⌥**, speak, release: your words are typed where the cursor
  is, in any app. **Esc** cancels.
- French, English, and both mixed in one sentence.
- Learns your words: add names to **My vocabulary**, and Sourdine also
  learns from the words you fix by hand.
- Adapts the style to the app: no final period in Slack, full punctuation
  in Mail, no capital in code editors.

### The top bar

- An optional compact bar that stays above every app: noise cancellation
  on/off, latency, record button, settings.
- A soft halo behind it follows your voice.
- Drag it anywhere on the screen; it remembers its place.

The app is in French when macOS' first language is French, in English
otherwise.

## Install

You need a Mac with Apple Silicon, macOS 14 or later.

**1. Get the tools** (once). In Terminal:

```sh
xcode-select --install            # Apple's command line tools
brew install go portaudio         # needs Homebrew: https://brew.sh
```

**2. Build the installer:**

```sh
git clone https://github.com/errakhaoui/sourdine.git
cd sourdine
make pkg
```

**3. Install it:**

```sh
open dist/Sourdine-*.pkg
```

The installer asks for your Mac password once: it adds the app and the
**Sourdine** microphone.

**4. First launch.** Open **Sourdine** from Applications, then:

1. Allow the **microphone** when macOS asks.
2. In Zoom / Meet / Teams, choose **Sourdine** as the microphone, and turn
   off their own noise suppression.
3. For dictation: allow Sourdine in System Settings › Privacy & Security ›
   **Accessibility**.
4. For meetings: allow **system audio recording** when macOS asks (the
   first time a call is recorded).

The speech models (about 600 MB) are downloaded once, the first time you
dictate or a meeting is transcribed.

**Update:** `git pull && make pkg && open dist/Sourdine-*.pkg`. After each
install, allow Accessibility again (the app is not signed with an Apple
certificate).

**Remove:** menu bar icon → *Uninstall the Sourdine microphone…*, then move
Sourdine.app to the Trash.

## Where things are

| What | Where |
|---|---|
| Settings | `~/Library/Application Support/Sourdine/config.json` |
| Meetings | `~/Library/Application Support/Sourdine/meetings/` |
| Your vocabulary | `~/Library/Application Support/Sourdine/vocab.json` |
| Log | `~/Library/Logs/Sourdine/sourdine.log` |

## Known limits

- Other people talking in the background are not removed well.
- Installing or updating the microphone needs your Mac password.

## For developers

| Command | What it does |
|---|---|
| `make app && open build/Sourdine.app` | build and run without installing |
| `make test` | unit tests |
| `make eval` | quality report → `eval-out/report.md` |
| `make quality` | quality gate with the real model |
| `make live` | live tests (BlackHole loopback) |
| `make demo` | UI with fake devices and sample meetings |

| Doc | Topic |
|---|---|
| `docs/PLAN.md` | architecture |
| `docs/denoise.md` | noise model, latency, CPU |
| `docs/audio.md` | audio engine |
| `docs/driver.md` | the Sourdine microphone (CoreAudio driver) |
| `docs/app.md` | controller, UI, packaging |
| `docs/meetings.md` | call recording and transcripts |
| `docs/dictation-learn.md` | dictation that learns |
| `docs/eval.md` | test data, metrics, results |
| `docs/brand/BRAND.md` | logo, colours, type, wording |
