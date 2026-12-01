# Transcription: who said what

After a call, `internal/transcribe` turns the two recorded tracks of a meeting
directory (`mic.wav` = you, `system.wav` = everyone else, see
[meetings.md](meetings.md)) into a `meeting.Transcript`. Everything runs on the
Mac; nothing leaves it.

## API (Go)

```go
import "sourdine/internal/transcribe"

// Once (first use): download ~610 MB of models, with progress.
if !transcribe.ModelsReady() {
    err := transcribe.EnsureModels(ctx, func(stage string, frac float64) { ... })
}

// After the call (in the background):
t, err := transcribe.Transcribe(ctx, dir, transcribe.Options{}, func(stage string, frac float64) {
    // stage: "loading", "detecting speech", "identifying speakers",
    //        "transcribing", "finishing"; frac: 0..1, never goes back.
})
// write t as transcript.json
```

* `Options{}` is the recommended setup. Useful fields: `Language` (force
  "fr"/"en"; default auto), `NumSpeakers` (if you know how many remote people
  there were), `Model` (another whisper file, e.g. `ggml-small-q5_1.bin`).
* Cancel with `ctx`: Whisper is stopped inside its current call (abort
  callback, checked between GPU graph runs); measured stop ≈ 1 s.
* Errors: `ErrModelsMissing` if `EnsureModels` was not run; an error if neither
  WAV can be read. A missing/empty `system.wav` just gives a "Me"-only
  transcript; a missing `mic.wav` gives no "Me".
* Output: segments sorted by start, consecutive segments of the same speaker
  merged when the gap is < 1 s (paragraphs capped at 90 s), speakers named
  `Me` (`id "me"`) and `Speaker 1..N` (`id "s1".."sN"`, in order of first
  appearance), in English: the UI translates/renames. `Language` is the
  language with the most speech; `Model` is e.g. "whisper large-v3-turbo q5_0".
* macOS on Apple silicon only (other platforms compile, `Transcribe` returns an
  error).

CLI: `go run ./cmd/sw-transcribe <meeting-dir>` prints the transcript
(`-w` writes `transcript.json`, `-json`, `-lang fr`, `-speakers 3`, `-cpu`,
`-download`). `-eval [-docs]` runs the benchmark below.

## How it works

```
mic.wav    ─ Silero VAD ──────────────► speech turns of "me" ───┐
system.wav ─ pyannote segmentation ─► voice fingerprints ─►      │
             clustering = Speaker 1..N turns ───────────────────┤
                                                                 ▼
              packs of turns (one speaker, ≤ 28 s) ─► whisper.cpp on the GPU
              ─► drop invented text ─► drop mic echo / cross-talk ─► merge
```

1. **Find speech.** Whisper invents text on silence ("Sous-titrage ST' 501",
   "Thank you for watching"). So we never give it silence: the Silero VAD
   (voice activity detector) marks where `mic.wav` has speech; for
   `system.wav` the diarization below does the same job.
2. **Who speaks when on `system.wav`** (diarization, sherpa-onnx): a small
   network (pyannote segmentation 3.0) cuts the audio at speech and speaker
   changes; a second one (3D-Speaker CAM++) turns each piece into a "voice
   fingerprint" (a vector); pieces whose fingerprints are closer than a
   threshold (0.7, cosine distance) are the same person. The number of
   people is not needed. This runs on the CPU, at the same time as Whisper
   works on `mic.wav` on the GPU.
3. **Transcribe.** Whisper always processes a 30 s window (~0.9 s of GPU for
   large-v3-turbo on an M1 Pro), even for a 2 s "Oui". So we glue several turns
   of the *same* speaker (with 0.6 s of silence between) into one ≤ 28 s
   "pack" and transcribe it in one call. Word times come from DTW (dynamic
   time warping on Whisper's alignment attention heads, precise to ~0.1 s), so
   each word goes back to the turn, and the time, it came from. This made the
   run ~2× faster than one call per turn.
   Safety net: any stretch of detected speech (≥ 1 s) inside a pack that got
   no text is transcribed again on its own. It happens when diarization put
   an English sentence in a French speaker's pack: Whisper, decoding French,
   skipped it; the second pass writes it (under that speaker's label).
4. **Language.** Detected per pack (so an English speaker in a French meeting
   stays in English). Detection is not trusted on short packs (< 3 s) or packs
   where someone else talks over (> 30 % overlap): if Whisper picked another
   language than that speaker's usual one there, the pack is redone in the
   speaker's language (otherwise Whisper *translates*: it wrote "Yes, the
   campaign is ready" for a French line that started over an English voice).
5. **Clean-up.**
   * Invented text: known subtitle/YouTube credit phrases when they are most of
     a segment, `[Musique]`/`(rires)`/`♪`, decoding loops ("merci merci merci
     merci…"), and segments Whisper itself doubts (mean token probability
     < 0.3, or no-speech probability > 0.6 with mean < 0.55).
   * **Echo** (no headphones: the mic also hears the others). A mic segment is
     compared with the system text said within ±1.5 s. If ≥ 60 % of its words
     appear in the same order (longest common subsequence) **and** at least
     half of it overlaps system speech in time (±0.5 s), it is an echo and is
     dropped. Runs of ≥ 4 echoed words at the start or end of a mic segment
     are cut (echo just before/after you speak). Both conditions are needed:
     saying "merci à tous" a few seconds after someone else is kept.
   * **Cross-talk**: when two remote people overlap, the first one's turn
     also contains the start of the second; a short system segment whose words
     are inside a longer simultaneous segment of another speaker is dropped.
6. **Merge** consecutive same-speaker segments (gap < 1 s) and name speakers.

## Models and licenses

Downloaded on first use to `~/Library/Application Support/Sourdine/models/`
(`$SOURDINE_MODELS` overrides), from pinned Hugging Face revisions, resumable
(`*.part` + HTTP Range), sha256-checked before use. URLs and hashes:
`internal/transcribe/models.go`.

| File | Role | Size | License / source |
|---|---|---|---|
| `ggml-large-v3-turbo-q5_0.bin` | speech recognition (default) | 574 MB | MIT, OpenAI Whisper weights, ggml conversion by ggerganov/whisper.cpp |
| `ggml-silero-v6.2.0.bin` | voice activity detection | 0.9 MB | MIT, snakers4/silero-vad (ggml-org/whisper-vad) |
| `pyannote-segmentation-3.0.onnx` | speech/speaker-change segmentation | 6.0 MB | MIT, pyannote/segmentation-3.0 (CNRS), ONNX export by k2-fsa |
| `3dspeaker_campplus_sv_en_voxceleb_16k.onnx` | speaker fingerprints | 29.6 MB | Apache-2.0, modelscope/3D-Speaker CAM++ (VoxCeleb), ONNX by k2-fsa |
| `ggml-small-q5_1.bin` (optional) | smaller/faster recognition | 190 MB | MIT |

Total for the defaults: **610 MB** on disk, ~0.95 GB of RAM while running.

Code:

| Component | Version | License | How it is built |
|---|---|---|---|
| whisper.cpp + ggml | v1.9.5, `third_party/whisper.cpp` | MIT | compiled by `go build` through cgo (`internal/transcribe/whisper`, ~20 s cold, then cached); Metal shaders embedded as source and compiled by macOS at first run (no Xcode `metal` tool). Re-vendor: `scripts/fetch-asr-whisper.sh` |
| sherpa-onnx (Go bindings) | `github.com/k2-fsa/sherpa-onnx-go-macos` v1.13.8 | Apache-2.0 | prebuilt dylibs from the Go module |
| ONNX Runtime (inside sherpa-onnx) | bundled dylib | MIT | prebuilt |

GPU check: `whisper.Devices()` lists `MTL0 (Apple M1 Pro)`; the CPU-only run
below is 8× slower, so the GPU is really used.

**Packaging note:** sherpa-onnx links `libsherpa-onnx-c-api.dylib` and
`libonnxruntime.dylib` with an rpath into the Go module cache, which exists
only on a dev machine. The `.app` must copy both from
`$(go env GOMODCACHE)/github.com/k2-fsa/sherpa-onnx-go-macos@v1.13.8/lib/aarch64-apple-darwin/`
into `Contents/Frameworks/`, run
`install_name_tool -add_rpath @executable_path/../Frameworks Contents/MacOS/<binary>`
and sign them (cgo refuses `@` in `LDFLAGS`, so the code cannot add it).

## Choices

* **whisper.cpp** rather than Apple Speech or an ONNX Whisper: best open
  French accuracy, MIT, Metal GPU, no Python, compiled straight by `go build`.
* **large-v3-turbo q5_0** stays the default: on the synthetic meetings its
  remote WER is 2.3 % (FR) / 1.0 % (EN) against 3.8 % / 7.9 % for
  small-q5_1, and published results on real French speech give
  large-v3(-turbo) roughly half the errors of small. small is ~1.5-2× faster
  and uses 300 MB less RAM: `Options.Model = "ggml-small-q5_1.bin"` is the
  fast fallback.
* **sherpa-onnx** diarization (Apache-2.0, on-device, unknown speaker count).
  CAM++ was chosen over ERes2Net (same accuracy here, 2-3× faster) and over
  WeSpeaker CAM++ (merged speakers). Threshold sweep (DER on both synthetic
  meetings): CAM++ finds the right number of speakers from 0.6 to 0.75 (FR)
  and 0.55 to 0.85 (EN); 0.7 is used.
* **Real Meet audio (compressed, 3 remote voices).** Raw clustering
  over-segments: 16 speakers / 85.6% of speech in the top 3 on a 10-min
  excerpt, 42 / 83.7% on the full 31 min (a threshold sweep only reaches 5-8
  at 0.9-1.1). `diarize.Refine` runs after clustering with one CAM++
  embedding per turn: turns < 1.5 s join the nearest centroid (of turns
  >= 1.5 s), clusters with centroid cosine > 0.6 merge, clusters < 3% of
  speech are absorbed. Result: 3 speakers / 100% top 3 on the excerpt and
  the full file; synthetic benchmark unchanged (3/3, 4/4). `Options.NumSpeakers` forces the exact count when known.
* **VAD before Whisper** (Silero, inside whisper.cpp) instead of an energy
  gate: robust to hiss; the silence/noise test gives zero segments.

## Measured (synthetic benchmark)

`go run ./cmd/sw-transcribe -eval -docs` builds meetings with macOS `say`
(`internal/transcribe/bench`) and scores them:

* **FR** (75 s): you = Thomas (fr_FR) on `mic.wav`; remote = Amélie (fr_CA),
  Jacques (fr_FR) and Samantha (en_US, speaks English), turns with pauses,
  one 0.8 s overlap between two remote people, one 8 s silence.
* **FR + echo**: same, plus the remote voices leaking into `mic.wav`
  (-9 dB, 60 ms delay, two reflections), as with laptop speakers.
* **EN** (68 s): you = Daniel (en_GB); remote = Karen, Rishi, Moira, Tessa
  (4 people), one overlap, one 6 s silence.

Columns: WER = word error rate (lower is better) for your track and for the
remote track; DER = diarization error rate of the speaker turns on
`system.wav` (10 ms frames, 0.25 s collar, overlap excluded); "lines right
speaker" = share of script lines whose transcript is under the right label;
RTF = processing time / audio duration (includes model loading); peak RSS of
the process.

<!-- eval:begin -->
Measured 2026-11-24, Apple M1 Pro, `go run ./cmd/sw-transcribe -eval -docs`.

| Run | Audio | WER me | WER remote | DER (diarization) | Lines right speaker | Remote speakers found | Time | RTF | Peak RSS |
|---|---|---|---|---|---|---|---|---|---|
| FR: turbo-q5_0, Metal | 75 s | 0.0% | 2.3% | 11.6% (conf 11.6%) | 85% | 3 / 3 | 21.2 s | 0.283 | 965 MB |
| FR + echo: turbo-q5_0, Metal | 75 s | 0.0% | 2.3% | 11.6% (conf 11.6%) | 85% | 3 / 3 | 23.9 s | 0.318 | 948 MB |
| FR + echo: turbo-q5_0, echo filter OFF | 75 s | 262.0% | 2.3% | 11.6% (conf 11.6%) | 38% | 3 / 3 | 23.9 s | 0.319 | 940 MB |
| EN: turbo-q5_0, Metal | 60 s | 0.0% | 1.0% | 11.2% (conf 10.8%) | 92% | 4 / 4 | 15.9 s | 0.267 | 919 MB |
| FR: small-q5_1, Metal | 75 s | 2.0% | 3.8% | 11.6% (conf 11.6%) | 85% | 3 / 3 | 15.6 s | 0.208 | 655 MB |
| EN: small-q5_1, Metal | 60 s | 0.0% | 7.9% | 11.2% (conf 10.8%) | 92% | 4 / 4 | 8.0 s | 0.133 | 695 MB |
| FR: turbo-q5_0, CPU only | 75 s | 0.0% | 2.3% | 11.6% (conf 11.6%) | 85% | 3 / 3 | 175.2 s | 2.334 | 1033 MB |
<!-- eval:end -->

Reading the table: transcription of clear speech is near perfect; the echo
filter brings your track's WER from 262 % (every remote sentence duplicated
as "Me") back to 0 %; the main error is diarization confusing two voices of
the same gender (part of one line out of 9-10 goes to the wrong speaker:
DER 11-12 %, all of it confusion). Time includes model loading and
first-run Metal shader compilation per process.

## Limits

* Synthetic TTS voices are cleaner than real calls (codecs, crosstalk,
  accents): expect higher WER and DER on real meetings; voices that sound
  alike may be merged, or one person split in two (rename/merge in the UI).
* Overlapping speech: Whisper writes the dominant voice; the other is often
  lost.
* One language per pack and per speaker: someone switching language inside a
  turn may be translated into their usual language.
* Diarization cannot be interrupted inside sherpa-onnx: on cancel,
  `Transcribe` returns at once and the native work finishes in the background.
* Echo removal is text-based: an echo Whisper transcribes very differently
  from the original (rare) stays; your own words said exactly over the same
  words of a remote person would be dropped.
* Long meetings: memory is ~1 GB plus the audio (230 MB/hour for both tracks
  in float32); time grows about linearly (RTF ≈ 0.25-0.3 measured on short
  meetings, where fixed costs weigh more: expect ≤ 15-18 min per hour of
  call, less with `ggml-small-q5_1.bin`). Not measured on a real 1 h call.
