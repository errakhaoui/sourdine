# Sourdine — plan

(The project was called SoundWaiver until 2026-11-24; see [brand/naming.md](brand/naming.md).)

A macOS menu bar app, like Krisp, that removes background noise from your
microphone. Written in Go so it stays readable.

## How it works

```
real mic ──► [audio: capture 48 kHz mono] ──► [denoise: RNNoise, 10 ms frames]
         ──► [audio: play] ──► virtual device "BlackHole 2ch"
                                   └──► Zoom / Meet / Teams pick it as microphone
```

* Denoiser: RNNoise (xiph, BSD-3), a small recurrent neural net, C code
  vendored in `third_party/rnnoise`, called from Go with cgo.
  Weights (`rnnoise_data.c`) are downloaded by `scripts/fetch-model.sh`
  (sha256 checked) and git-ignored.
* Audio I/O: PortAudio (Homebrew `portaudio`) via cgo binding.
* Virtual mic: BlackHole 2ch (already installed). A dedicated
  "Sourdine Microphone" driver is a later phase.
* UI: Fyne (pure Go GUI) — menu bar icon + a small settings window.

## Packages and owners

| Path | Owner | Job |
|---|---|---|
| `internal/denoise`, `third_party/rnnoise`, `scripts/fetch-model.sh` | DSP agent | RNNoise binding, `Suppressor` |
| `internal/eval`, `cmd/sw-eval` | Eval agent | test data, metrics, quality report |
| `internal/audio` | Audio agent | devices, capture → process → playback engine |
| `internal/app`, `cmd/sourdine`, `packaging/` | UI agent | app logic, settings, UI, `.app` bundle |
| `docs/`, `Makefile`, `go.mod`, integration | Lead | plan, wiring, final tests |

Contracts live in `internal/denoise/denoise.go` and `internal/audio/audio.go`.

## Testing without a human

1. Unit tests per package (`go test ./...`).
2. Quality: speech made offline with macOS `say`, mixed with noise
   (white, pink, hum, babble, keyboard clicks, fan) at 0/5/10/20 dB SNR.
   Metrics: SNR gain, SI-SDR gain, noise-only residual level, speech
   preservation. Threshold gates in a test.
3. Real-time: engine fed by file-backed fake devices; then a live loopback
   through BlackHole when permissions allow.
4. UI: Fyne `test` driver renders the window to PNG for visual checks.

## Phases

1. MVP mic noise cancellation (this phase).
2. Own virtual driver "Sourdine Microphone" (needs one sudo install).
3. Better model (DeepFilterNet) behind the same `Processor` interface.
