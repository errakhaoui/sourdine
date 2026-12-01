# Denoiser (`internal/denoise`)

## What RNNoise does

RNNoise (xiph, BSD-3) is a small hybrid of classic DSP and a neural net.
Every 10 ms it:

1. takes a 20 ms window (this frame + the previous one) and runs an FFT;
2. squeezes the spectrum into 32 bands, plus pitch features (42 numbers);
3. feeds them to a small recurrent net (conv + 3 GRU layers) that outputs
   one gain per band (0 = noise, 1 = voice) and a voice probability (VAD);
4. multiplies the spectrum by those gains, applies a pitch comb filter, and
   turns it back into audio with an inverse FFT and overlap-add.

It does not generate speech; it only turns bands down. That is why it is
cheap and why it is weaker on noise that looks like speech (babble).

## Files

| File | What it is |
|---|---|
| `denoise.go` | The contract: `Processor`, `Stats`, `FrameSize`, `SampleRate` |
| `rnnoise.go` | cgo binding: `NewRNNoise()`, embedded weights |
| `rnnoise_unity.c` | `#include`s all vendored C sources, so cgo compiles them |
| `narrowband.go` | `Narrowband` (16 kHz model for Bluetooth / narrow-band mics), `ForInput`, `IsNarrowband`, `Bandwidth` |
| `gtcrn_darwin.go`, `nbmodel/gtcrn_simple.onnx` | GTCRN via sherpa-onnx (embedded model, MIT) |
| `suppressor.go` | `Suppressor` (any buffer size, bypass, strength, stats), `NewPassthrough()` |
| `denoise_test.go` | tests + benchmarks |
| `model/rnnoise_weights.bin` | weights blob, made by `scripts/fetch-model.sh` (git-ignored) |
| `third_party/rnnoise/glue/` | tiny generated `rnnoise_data.h` + `init_rnnoise()` for the model |

## Frame flow

```
host buffer (any size, e.g. 512)          Suppressor.ProcessBuffer(out, in)
   │ sample by sample
   ├──────────────► dry ring buffer (delay = LatencySamples) ──► dry ─┐
   │                                                                  │
   └─► inFrame[480] ── full? ──► Processor.Process ──► wetFrame[480] ─┤
                                 (RNNoise, cgo)        read next 10 ms │
                                                                      ▼
                       out = mix*wet + (1-mix)*dry      mix ramps towards
                                                        strength (on) or 0 (off)
```

* Each input sample goes into `inFrame`; at the same position we read the
  sample of `wetFrame` computed from the previous frame. When `inFrame` is
  full (480 samples) we call the Processor. This makes the latency constant
  whatever the host buffer size.
* The dry path is the same input delayed by exactly the same amount, so
  bypass and the strength mix never shift timing or comb-filter.
* `mix` moves by 1/480 per sample: switching on/off or changing strength is
  a 10 ms linear crossfade, no clicks. The Processor keeps running while
  bypassed so its state is warm when you switch back on.
* `ProcessBuffer` allocates nothing, takes no lock and makes no syscall.
  Settings are `atomic` values; stats are published once per frame with a
  seqlock (the audio thread never waits).

## Scaling

The app uses floats in [-1, 1]. RNNoise expects floats in int16 range.
`rnnoise.Process` multiplies by 32768 into a C buffer, calls
`rnnoise_process_frame`, and multiplies the result by 1/32768 (clamped to
[-1, 1]). The two C buffers are allocated once per Processor, so `Process`
never allocates.

## Latency

| Part | Samples | ms |
|---|---|---|
| Frame buffering in `Suppressor` | 480 | 10 |
| RNNoise itself (window overlap + 1 frame look-ahead) | 960 | 20 |
| **Total `LatencySamples()` with RNNoise** | **1440** | **30** |
| Total with `NewPassthrough()` | 480 | 10 |

A Processor reports its own delay through the optional `Delayer` interface;
the Suppressor adds it to the dry path. Tests check the delay by
cross-correlation (the peak is within 1 sample of 960; the offset comes from
RNNoise's input high-pass filter).

## Weights: blob instead of a 78 MB C file

Upstream ships the weights as `rnnoise_data.c` (78 MB of C). Compiling it is
slow and memory-hungry in every cold cgo build. `scripts/fetch-model.sh`:

1. downloads `rnnoise_data-<hash>.tar.gz` (hash = `third_party/rnnoise/model_version`)
   into `build/rnnoise/`, checks its sha256;
2. extracts `rnnoise_data*.c/h` into `third_party/rnnoise/src/` (git-ignored);
3. syncs the tiny `third_party/rnnoise/glue/` (header + `init_rnnoise`);
4. compiles upstream `write_weights.c` once (`-DDUMP_BINARY_WEIGHTS
   -DDISABLE_DEBUG_FLOAT`, the float copies of int8 layers are unused) and
   writes the blob to `internal/denoise/model/rnnoise_weights.bin`.

Go embeds the blob (`//go:embed model`); `NewRNNoise` copies it once into C
memory and calls `rnnoise_model_from_buffer`. The C code is built with
`USE_WEIGHTS_FILE`. If the blob is missing the package still compiles and
`NewRNNoise` returns an error telling you to run the script.

Measured (Apple M1 Pro, clang 21, user CPU time):

| Compile | Time | Peak RAM |
|---|---|---|
| upstream `rnnoise_data.c` (default, with debug floats) | 5.9 s | 1.07 GB |
| same, `-DDISABLE_DEBUG_FLOAT` | 1.9 s | 438 MB |
| **our cgo unity file (blob approach)** | **0.7 s** | **85 MB** |

`fetch-model.sh` takes ~13 s the first time (download), ~0.04 s when up to
date. The blob adds 3.5 MB to the binary.

### Full or little model?

Both blobs are built (`build/rnnoise/`); `TestCompareModels` compares them
on the synthetic test (speech-like signal + white noise at 5 dB SNR):

| Model | Blob | Noise-only attenuation | Speech level change | CPU (one core) |
|---|---|---|---|---|
| **full** (embedded) | 3.5 MB | **66.0 dB** | -0.5 dB | ~1.2 % |
| little | 1.6 MB | 49.3 dB | -0.3 dB | ~0.8 % |

The full model removes clearly more noise and its CPU cost is far below the
5 % budget, so we embed **full**. `RNNOISE_MODEL=little bash scripts/fetch-model.sh`
switches the embedded model.

## C build flags

`-O3`, NEON on arm64 is automatic (`vec_neon.h` is picked when `__ARM_NEON`
is defined; Apple clang also defines `__ARM_FEATURE_DOTPROD`, so the int8
layers use `vdotq_s32`). x86 RTCD code is not compiled.

## Run tests and benchmarks

```sh
bash scripts/fetch-model.sh          # once (idempotent)
go vet ./internal/denoise/
go test ./internal/denoise/ -race     # all tests
go test ./internal/denoise/ -v -run 'Quality|Compare'   # quality numbers
go test ./internal/denoise/ -run XXX -bench . -benchtime 3s
```

Measured (Apple M1 Pro, machine busy with other builds):

| Benchmark | Result |
|---|---|
| `BenchmarkRNNoiseFrame` | ~116–130 µs per 10 ms frame = **~1.2–1.3 % of one core**, ~80× real time, 0 allocs |
| `BenchmarkSuppressor512` | ~1.3–1.4 % of one core, 0 allocs |
| `BenchmarkSuppressorOverhead512` (Go framing/mix only) | 0.03 % of one core |
| Quality test (full model) | noise-only segments -66 dB (gate: ≥ 15 dB) |

Tests cover: chunking with buffer sizes 1/7/480/1000/4096 is bit-identical
to frame-by-frame; exact latency; `out` aliasing `in`; crossfade has no
jump above the sine's own slope; strength 0 = delayed input exactly;
concurrent control/stats under `-race`; zero allocations.

## Bluetooth headsets: the narrow-band model

**The bug.** In a call, a Bluetooth headset switches to the "hands-free"
profile (HFP): its mic sends 16 kHz (mSBC) or 8 kHz (CVSD) compressed audio,
so there is nothing above 8 kHz, and the stream is noise-gated (true digital
silence between words). RNNoise is trained on full-band 48 kHz speech; for it,
a voice with an empty top half of the spectrum does not look like a voice,
so it turns whole stretches of it down. On the owner's real recording
(Bluetooth headset, denoise off, last 50 s of meeting 20261125-113300),
**11 of 33 clear-speech 300 ms windows lost 22 to 43 dB** (output 1/100 of the
input energy or less). The guard (`internal/guard`) is the safety net; this
section is the fix.

**The fix.** `denoise.ForInput(rate, bandwidthHz)` picks the model when the
engine starts: a mic whose native rate is ≤ 24 kHz, or which is Bluetooth
(bandwidth hint 8 kHz, see `cmd/sourdine/wire.go`), or whose measured
bandwidth (`denoise.Bandwidth`) is ≤ 8.5 kHz, gets `NewNarrowband()`;
everything else keeps RNNoise, unchanged. Switching mic switches model (the
Suppressor is swapped while the audio thread is stopped; on/off and strength
are kept).

`Narrowband` (`narrowband.go`) is a normal `Processor`:

```
480 @48k ─► low-pass 7.2 kHz + keep 1 in 3 ─► 160 @16k ─► GTCRN (streaming)
        ─► FIFO ─► 160 @16k ─► insert zeros + low-pass ─► 480 @48k
```

GTCRN (MIT, 48 k parameters, 0.5 MB, embedded and written to the models dir
on first use; sha256 `e77603ac…b534`) runs through sherpa-onnx's streaming
denoiser on ONNX Runtime, the same libraries the app already ships for
transcription, and both exist for Windows and Linux. It works on 32 ms windows
every 16 ms, so its output comes in 256-sample chunks; a FIFO pre-filled with
480 zeros always has a 10 ms frame ready. Delay is exact:
72 + 3·480 + 72 = **1584 samples (33 ms)**, plus the Suppressor's 10 ms frame
= **2064 samples, 43 ms** (RNNoise: 30 ms). Residual lag measured: 0.

**Why GTCRN** (real clip = owner's Bluetooth voice; synthetic = eval `bt16`
channel, 6 noises × 0/5/10 dB):

| Model | Real clip: speech level | Real clip: erased windows | Synthetic ΔSI-SDR / noise atten. | Latency | CPU (M1 Pro, 1 core) |
|---|---:|---:|---:|---:|---:|
| RNNoise (48 kHz) | −5.0 dB | 11/33 | +2.9 / 35 dB | 30 ms | 1.2% |
| **GTCRN (16 kHz)** | **−0.1 dB** | **0/33** | **+5.9 / 27 dB** | **43 ms** | **≈6%** |
| DPDFNet baseline (16 kHz) | −0.6 dB | 14/33 | not run | 63 ms (40 ms look-ahead) | ≈7% |
| DTLN, DeepFilterNet3 | not run: need their own ONNX Runtime binding and DSP (DFN3: 3 models + ERB/deep-filter stages at 48 kHz); GTCRN already met the gates | | | | |

On the 8 kHz (`bt8`) channel: GTCRN +4.9 dB / 24 dB, RNNoise +2.2 dB / 32 dB.
Babble and café are much better than with RNNoise on Bluetooth (quick run:
ΔSI-SDR −0.3 / +1.8 dB vs −7.9 / −5.1 dB). Weak spots: quiet steady noises
(DEMAND kitchen/office: 2–9 dB removed), and GTCRN also removes a quiet
voiced sound 24 dB under the owner's voice level (likely the far end leaking
into the headset).

Cost: ≈0.6 ms per 10 ms frame (6% of one core; the resampling is 0.4% of it),
a little above the 5% target. `Process` allocates a small slice per call
(sherpa-onnx's Go wrapper); fine because the processing runs on the audio
Go worker, not inside the CoreAudio callback.

Gates (`go test ./internal/denoise/`): `TestNarrowbandLatency` (exact
latency, ≤ 45 ms), `TestNarrowbandResamplerExact`, `TestSyntheticBluetoothGate`
(ΔSI-SDR > 0, attenuation ≥ 10 dB on bt16 and bt8),
`TestRealBluetoothSpeechPreserved` (owner's recordings, private, so only when
`SOURDINE_BT_CLIPS=file.wav@300,...` is set: speech level change ≥ −6 dB, no
erased clear-speech window), `BenchmarkNarrowbandFrame`.
