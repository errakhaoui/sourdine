# Measuring the denoiser (sw-eval)

## In one paragraph

We cannot ask a human to listen after every change, so we test the denoiser
like a lab would: take **clean speech**, add a **known noise** at a known
loudness, run the mix through the denoiser, and **compare the output with the
clean speech** we started from. Because we know exactly what the "right
answer" is, we can put numbers on how much noise was removed and how much of
the voice was damaged.

```
clean speech ──┐
               ├─(+)─► noisy ──► denoiser ──► output ──► compare with clean ──► numbers
noise (scaled) ┘
```

Everything is generated on this Mac (no big dataset download):

* **Speech**: 6 macOS `say` voices (Samantha F, Daniel M, Karen F, Rishi M in
  English; Thomas M, Amélie F in French) × 8 sentences = 48 clips of 3.5–4.5 s,
  converted with `afconvert` to 48 kHz mono float WAV.
* **Noise**: 10 synthetic noise types plus (optionally) 4 real recordings:

| Name | What it is | Kind |
|---|---|---|
| white | white Gaussian noise (flat hiss) | stationary |
| pink | pink noise, -3 dB/octave (rain, room hiss) | stationary |
| brown | brown noise, -6 dB/octave (rumble) | stationary |
| hum | 50 Hz mains hum + 20 harmonics | stationary |
| fan | fan / HVAC: low-passed noise, slow modulation, blade tone | stationary |
| keyboard | typing: random click transients in bursts | impulsive |
| babble | 6 other `say` voices talking at once | voices |
| cafe | babble + room rumble + dish clinks | voices |
| bark | dog-bark-like harmonic bursts, intermittent | intermittent |
| siren | siren wail sweeping 500–1400 Hz | tonal, moving |
| demand_pcafeter | DEMAND real recording: office cafeteria | real |
| demand_ooffice | DEMAND real recording: small office | real |
| demand_dkitchen | DEMAND real recording: kitchen | real |
| demand_straffic | DEMAND real recording: street traffic | real |

All generators use fixed seeds: every run produces the same audio.

* **Mixing**: each test case is `2.0 s noise only` + `speech + noise` +
  `1.5 s noise only`. The noise is scaled to an input SNR of **0, 5, 10 or
  20 dB** (0 dB = noise as loud as the voice; 20 dB = noise 10× quieter in
  amplitude). Speech is normalized to -26 dBFS.
  SNR definition: `10·log10(P_speech / P_noise)`, P_speech = mean power of
  the clean speech over its active 20 ms frames (pauses ignored), P_noise =
  mean noise power over the whole case.
* **Systems**: `passthrough` (Suppressor around a copy processor — it must score
  exactly "no change", a sanity check of the harness) and `rnnoise`
  (`denoise.NewSuppressor(denoise.NewRNNoise())`). Audio is fed in 512-sample
  blocks (not a multiple of the 480-sample frame, like a real audio callback).

## The numbers, explained

`s` = clean speech, `x` = noisy input, `y` = denoiser output (aligned).
"In" compares `x` with `s` (before), "Out" compares `y` with `s` (after).
For all of them except LSD: **higher is better**.

| Metric | Plain meaning | Formula |
|---|---|---|
| **SI-SDR** (dB) | "How much does the output look like the clean voice?" The main score. Ignores overall volume. | α = ⟨y,s⟩/⟨s,s⟩; SI-SDR = 10·log10(‖αs‖² / ‖y−αs‖²) (zero-mean signals) |
| **ΔSI-SDR** (dB) | Improvement: SI-SDR out − SI-SDR in. **> 0 means the denoiser helped.** | |
| SNR (dB) | Like SI-SDR but volume changes count as errors. | 10·log10(Σs² / Σ(s−y)²) |
| SegSNR (dB) | SNR computed per 20 ms frame on speech frames only, each clamped to [-10, 35], then averaged. Closer to perception than global SNR. | mean of clamp(SNR_frame) |
| **Noise-only attenuation** (dB) | In the parts where nobody talks: how much quieter did the noise get? 20 dB = 10× quieter amplitude; 40 dB = almost silent. | 10·log10(Σx² / Σy²) over the noise-only parts (first 0.5 s = warm-up and 0.25 s around the speech excluded) |
| **Speech gain** (dB) | "Did the voice keep its volume?" Least-squares gain of the clean voice inside the output, on speech frames. 0 dB = kept; -6 dB = voice halved. Ignores leftover noise. | 20·log10(⟨y,s⟩/⟨s,s⟩) |
| Speech level (dB) | Energy of the output on speech frames vs clean speech (includes leftover noise, so a passthrough at 0 dB SNR shows ≈ +3 dB). | 10·log10(Σy²/Σs²) on speech frames |
| LSD (dB, lower = better) | Log-spectral distance: average difference between the clean and output spectra (50 Hz–8 kHz, speech frames). Detects muffled / metallic sound. | mean_frames √(mean_bins (10log10\|S\|² − 10log10\|Y\|²)²) |
| STOI (0–1) | Short-time objective intelligibility (Taal et al. 2011): how understandable the speech is. ≈1 = perfect. Our Go implementation follows the reference (10 kHz, 15 third-octave bands, 384 ms segments, -15 dB clipping, 40 dB silent-frame removal). | see `internal/eval/stoi.go` |
| Residual lag (samples) | After shifting the output back by `LatencySamples()`, the cross-correlation peak with the clean speech should be at 0. Checks the latency the denoiser reports. | argmax_l Σ s[i]·y[i+l] |

PESQ is deliberately not implemented (ITU licensing). "Speech-active frames" =
20 ms frames within 40 dB of the loudest clean frame.

## How to run

```sh
bash scripts/fetch-model.sh                 # once: RNNoise weights (DSP agent's script)
go run ./cmd/sw-eval -out eval-out          # full run: 14 noises × 4 SNRs × 6 voices (+12 clean clips)
go run ./cmd/sw-eval -out eval-out -quick   # quick: 3 utterances per condition (~20 s)
go run ./cmd/sw-eval -strength 0.5          # wet/dry strength passed to Suppressor.SetStrength
go run ./cmd/sw-eval -h                     # all flags (-wavs all|sample|none, -stoi, -demand, -fetch, -utts, -systems, -channel, -v)
# Bluetooth headset (HFP) channel, RNNoise vs the 16 kHz narrowband model:
go run ./cmd/sw-eval -channel bt16 -systems passthrough,rnnoise,narrowband -out eval-out/bt16
```

**Bluetooth HFP channel** (`-channel bt16|bt8`, `internal/eval/bluetooth.go`):
after mixing, each case goes through what a headset in a call does to the
mic: a slow ±4 dB level drift (AGC), down to 16 kHz (mSBC) or 8 kHz (CVSD),
8-bit μ-law companding (codec-like quantization), 2% of 7.5 ms packets lost
and concealed (previous packet repeated, fading), then back up to 48 kHz like
CoreAudio does. The clean and noise references get only the linear part
(drift + band limit): nobody can restore the missing band, so it is not
counted as damage; codec noise and lost packets are. Gate:
`go test -run SyntheticBluetooth ./internal/denoise/` (narrowband ΔSI-SDR > 0,
noise-only attenuation ≥ 10 dB, residual lag 0).

Outputs (git-ignored):

* `eval-out/report.md` – tables per noise type, per SNR, and noise × SNR.
* `eval-out/report.json` – every case with all metrics, plus the summaries.
* `eval-out/wav/<case>/{clean,noisy,passthrough,rnnoise}.wav` – one example per
  noise × SNR. **Listen to them**: numbers do not tell everything.

The first run synthesizes the speech with `say` (~1 min) and downloads the
DEMAND excerpts; both are cached in `testdata/generated/` (git-ignored).

Tests:

```sh
go test ./internal/eval/                     # metric unit tests (synthetic signals, fast)
go test -tags quality ./cmd/sw-eval/         # quality gate with the real RNNoise (~20 s)
```

The **quality gate** (`cmd/sw-eval/gate_test.go`) runs the quick mode and checks
(thresholds set from the measured results below, with margin):

* passthrough: ΔSI-SDR, attenuation and speech gain exactly 0, residual lag 0;
* RNNoise residual lag ≤ 1 sample (measured 0 or -1, a sub-sample phase
  shift; strength 0 gives lag 0 and a bit-exact dry path);
* clean speech: speech gain within ±1 dB, STOI ≥ 0.95, SI-SDR ≥ 12 dB;
* stationary noises (white, pink, brown, hum, fan): noise-only attenuation
  ≥ 20 dB in every condition (measured ≥ 34 dB);
* non-voice noises (stationary + keyboard, bark, siren) at 0–10 dB SNR:
  ΔSI-SDR ≥ +2 dB (measured ≥ +4.7 dB); speech gain within ±3 dB at all SNRs
  (measured worst -2.4 dB, fan at 0 dB); STOI not lower than input − 0.03;
* real DEMAND noises at 0–10 dB: ΔSI-SDR > 0;
* babble / cafe are a **known weakness**: reported, and only guarded against
  getting worse than measured (ΔSI-SDR ≥ -9 dB, speech gain ≥ -14 dB on average).

## Real noise recordings (DEMAND)

DEMAND (Diverse Environments Multichannel Acoustic Noise Database, J. Thiemann,
N. Ito, E. Vincent, 2013), Zenodo record 1227121,
<https://zenodo.org/records/1227121>. License shown on the record: **CC BY 4.0**
(older mirrors list CC BY-SA 3.0); attribution: Thiemann, Ito, Vincent,
"The Diverse Environments Multi-channel Acoustic Noise Database (DEMAND)", 2013.
Each environment is a 250–370 MB zip, so `sw-eval` reads the zip index with
HTTP range requests and downloads only the first ~3 MB of channel 1
(`<ENV>/ch01.wav`), keeping a 30 s mono excerpt per environment
(≈ 12 MB total download, stored in `testdata/generated/demand/`, not committed).
Use `-demand=false` to skip, `-fetch=false` to use only what is cached. Zenodo is
slow (~1–4 min per file); failures are listed in the report and skipped.

## Latest results (full run, 2026-11-24, strength 1.0)

`go run ./cmd/sw-eval -out eval-out` — 14 noise types × 4 SNRs × 6 utterances
(one per voice) + 12 clean clips, 696 result rows, 3 min on an M-series Mac.
RNNoise `LatencySamples()` = 1440 (30 ms); passthrough = 480.

**RNNoise, averages per noise type over the 4 SNRs:**

| Noise | SI-SDR in | SI-SDR out | ΔSI-SDR | ΔSNR | ΔSegSNR | Noise-only atten. | Speech gain | Speech level | LSD in→out | STOI in→out |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| white | 5.7 | 13.3 | +7.6 | +7.8 | +5.7 | 47.6 | -0.5 | -0.3 | 26.1→14.6 | 0.91→0.95 |
| pink | 5.7 | 11.4 | +5.7 | +6.1 | +3.6 | 62.3 | -0.7 | -0.4 | 24.7→13.4 | 0.87→0.93 |
| brown | 5.7 | 11.6 | +5.9 | +6.3 | +3.9 | 61.5 | -0.7 | -0.3 | 16.3→9.9 | 0.94→0.97 |
| hum | 5.7 | 11.5 | +5.7 | +6.1 | +5.1 | 62.2 | -0.7 | -0.3 | 5.3→3.8 | 0.96→0.98 |
| fan | 5.7 | 9.9 | +4.2 | +4.7 | +2.7 | 54.3 | -1.2 | -0.6 | 21.0→12.1 | 0.88→0.93 |
| keyboard | 5.7 | 14.9 | +9.2 | +9.4 | -12.1 | 57.4 | -0.2 | -0.1 | 7.6→4.6 | 0.87→0.98 |
| babble | 5.7 | 0.9 | -4.8 | -1.4 | -1.1 | 12.2 | -7.1 | -4.4 | 14.8→14.5 | 0.85→0.71 |
| cafe | 5.7 | 0.5 | -5.1 | -1.2 | -1.1 | 13.4 | -8.8 | -5.7 | 16.2→17.3 | 0.86→0.67 |
| bark | 5.7 | 12.1 | +6.5 | +6.7 | -13.5 | 51.3 | -0.5 | -0.2 | 5.0→4.4 | 0.89→0.96 |
| siren | 5.7 | 11.1 | +5.3 | +5.7 | +5.6 | 58.6 | -0.7 | -0.3 | 9.4→8.5 | 0.87→0.94 |
| demand_pcafeter | 5.7 | 9.6 | +3.9 | +4.5 | +2.4 | 23.0 | -1.3 | -0.7 | 17.6→11.8 | 0.89→0.93 |
| demand_ooffice | 5.7 | 14.0 | +8.3 | +8.5 | +4.6 | 67.8 | -0.3 | -0.1 | 10.8→7.7 | 0.99→0.99 |
| demand_dkitchen | 5.7 | 13.2 | +7.5 | +7.7 | +4.8 | 62.9 | -0.4 | -0.2 | 20.9→12.3 | 0.97→0.98 |
| demand_straffic | 5.7 | 11.5 | +5.9 | +6.2 | +3.3 | 51.7 | -0.7 | -0.3 | 16.0→10.3 | 0.94→0.97 |
| **all noisy** | 5.7 | 10.4 | +4.7 | +5.5 | +1.0 | 49.0 | -1.7 | -1.0 | 15.1→10.4 | 0.91→0.92 |

Clean speech, no noise (12 clips): speech gain -0.1 dB, SI-SDR 16.6 dB, LSD 0.9 dB, STOI 1.00.
Passthrough: every Δ is 0.0 and the residual lag is 0 (harness sanity OK).

**RNNoise, averages per input SNR (over all noise types):**

| Input SNR | SI-SDR in | SI-SDR out | ΔSI-SDR | Noise-only atten. | Speech gain | STOI in→out |
|---:|---:|---:|---:|---:|---:|---:|
| 0 dB | -3.0 | 6.4 | +9.4 | 47.0 | -3.2 | 0.81→0.86 |
| 5 dB | 2.0 | 9.2 | +7.3 | 48.1 | -2.0 | 0.89→0.90 |
| 10 dB | 6.9 | 11.7 | +4.8 | 50.5 | -1.2 | 0.94→0.94 |
| 20 dB | 16.9 | 14.2 | -2.7 | 50.5 | -0.5 | 0.99→0.98 |

The full noise × SNR table is in `eval-out/report.md`.

## Observations

* **Steady and non-speech noises are handled very well.** White, pink, brown,
  hum, fan, siren and the real office / kitchen / street recordings: noise in
  the pauses is attenuated by **45–70 dB** (essentially silence), ΔSI-SDR is
  **+4 to +8 dB** on average (+7 to +17 dB at 0 dB input SNR), the voice keeps
  its level (speech gain -0.2 to -1.2 dB) and STOI goes up.
* **Keyboard and bark (impulsive / intermittent) are handled well too**:
  ΔSI-SDR +9.2 and +6.5 dB, STOI 0.87→0.98 for keyboard. (Their SegSNR "goes
  down" only because the clicks fall mostly between speech frames, so the input
  SegSNR is already ~25–30 dB and the output is capped by RNNoise's own
  distortion, ~15 dB.)
* **Background voices are the weak spot.** Babble and cafe (other people
  talking): only 12–13 dB attenuation in the pauses, ΔSI-SDR **-5 dB**, the
  talker is attenuated too (speech gain -7 to -9 dB on average, **-15 dB at
  0 dB SNR**) and intelligibility drops (STOI 0.85→0.71). RNNoise cannot tell
  "my voice" from "other voices": it either lets them through or cuts the
  speech with them. The real cafeteria recording (demand_pcafeter, with
  voices) shows the same trend in a milder form: only 23 dB attenuation and
  speech gain -2.8 dB at 0 dB SNR. Krisp's "background voice cancellation" is a
  separate, speaker-aware model; we do not have that.
* **Small distortion ceiling.** On clean speech (no noise) RNNoise output has
  SI-SDR ≈ 16.6 dB (band gains + pitch filter slightly change the sound, LSD
  0.9 dB, inaudible in practice; STOI 1.00). Consequence: at 20 dB input SNR the
  SI-SDR *drops* by 1–2 dB on every noise type even though the noise is removed
  (noise-only attenuation is still ~50 dB). Not a bug, but it means the
  metric gain is concentrated at 0–10 dB SNR.
* **Fan at 0 dB** is the stationary case closest to the limit: speech gain
  -2.5 dB (the low-frequency fan masks the voice's fundamental, so RNNoise
  removes some of it).
* **Latency is honest.** After removing `LatencySamples()` the cross-correlation
  peak is at 0 or -1 sample: a sub-sample phase shift (SI-SDR is best at shift 0,
  verified), not a latency error. With `-strength 0` the output is bit-exact with
  the passthrough (dry path aligned).
* Limits of this test set: `say` voices are synthetic and very clean, the
  "babble" is made of the same kind of voices as the target (worst case for
  RNNoise), and there is no room reverberation. Real-microphone checks
  (e.g. DNSMOS) are still useful later.
