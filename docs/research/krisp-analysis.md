# Krisp analysis for Sourdine

(Written when the project was still called Sourdine.)

Researched 2026-11-24. Tags: **[Krisp]** means stated in Krisp's own site, help center, blog or SDK sheet.
**[3rd]** means a third-party source. **[Inference]** means my own reading and is not documented by Krisp.

## 1. Krisp features and macOS user flow

### Noise and voice features
| Feature | What it does | Source |
|---|---|---|
| Mic (outgoing) noise cancellation | Removes your background noise (traffic, AC, keyboard, dogs, fans) in real time | [Krisp] [noise-cancellation](https://krisp.ai/noise-cancellation/), [help: NC with AI Meeting Assistant](https://help.krisp.ai/hc/en-us/articles/30533083171868-Noise-Cancellation-with-Krisp-AI-Meeting-Assistant) |
| Speaker (incoming) noise cancellation | Removes noise on the other participants' side before it reaches your speakers | [Krisp] same pages |
| Voice Isolation (background voice cancellation) | Keeps only the main speaker and removes nearby voices or a TV. Older pages said it relied on "your individual voice pitch". | [Krisp] [help: Krisp Mic/Speaker](https://help.krisp.ai/hc/en-us/articles/4402174576402-How-Krisp-Microphone-and-Krisp-Speaker-work), [archived product page](https://webcf.waybackmachine.org/web/20220516044421/https://krisp.ai/product) |
| Acoustic echo cancellation | Removes your speaker output when the mic picks it up again. On by default. | [Krisp] [help: NC with AI Meeting Assistant](https://help.krisp.ai/hc/en-us/articles/30533083171868-Noise-Cancellation-with-Krisp-AI-Meeting-Assistant) |
| Room echo removal (dereverberation) | Removes reflections off walls. On by default. | [Krisp] same |
| Low Power Usage mode | For machines below spec. Krisp also switches itself off when CPU load is very high and tells the user. | [Krisp] [system requirements](https://help.krisp.ai/hc/en-us/articles/360011979299-System-requirements-for-using-Krisp), [Discord Krisp FAQ](https://support.discord.com/hc/en-us/articles/360040843952) |
| Other features (not about noise) | AI meeting notes and transcripts, Accent Conversion, Call Center AI | [Krisp] [help center](https://help.krisp.ai/hc/en-us) |

Other points:
- **Processing runs on the device** [Krisp]: "Krisp processes noise cancellation locally" ([noise-cancellation](https://krisp.ai/noise-cancellation/)).
- **Supported apps** [Krisp]: Zoom, Teams, Google Meet, Webex, Slack, RingCentral, 8x8, Dialpad, Aircall, and any app that lets you pick audio devices ([Which apps work](https://help.krisp.ai/hc/en-us/articles/5414661206556-Which-apps-work-with-Krisp)). Discord ships Krisp built in ([Discord](https://support.discord.com/hc/en-us/articles/360040843952)).
- **macOS requirements** [Krisp]: macOS 14 Sonoma or later, Intel Core i5 or Apple silicon, 8 GB RAM ([requirements](https://help.krisp.ai/hc/en-us/articles/360011979299-System-requirements-for-using-Krisp)).

### User flow on macOS
1. Install Krisp. The installer adds two virtual devices, **Krisp Microphone** and **Krisp Speaker**. The system treats them as real hardware [Krisp] ([Mic/Speaker article](https://help.krisp.ai/hc/en-us/articles/4402174576402-How-Krisp-Microphone-and-Krisp-Speaker-work)).
2. In the Krisp app, which lives in the menu bar on Mac, pick the **physical** mic and speaker and turn on the Noise Cancellation toggles. Krisp switches to newly connected devices automatically [Krisp] ([Set up any app](https://help.krisp.ai/hc/en-us/articles/360017441080-Set-up-any-app-with-Krisp), [archived Mac category](https://webcf.waybackmachine.org/web/20211116054502/https://help.krisp.ai/hc/en-us/categories/360002761700-Krisp-on-Mac)).
3. In Zoom, Meet or another call app, choose Krisp Microphone and Krisp Speaker. Turn off that app's own noise suppression and echo cancellation [Krisp] (same article).
4. Krisp devices **do not work with other virtual microphones** as their input. The input must be a physical mic [Krisp].
5. Signal path [Krisp]: physical mic -> Krisp processing -> Krisp Microphone -> call app. For incoming audio: call app -> Krisp Speaker -> Krisp processing -> physical speakers.

## 2. Technical architecture (public information)
- **Model type** [Krisp, 2018]: a single-mic DNN trained on synthetic noisy speech (clean speech mixed with noise, with clean speech as the target). It predicts a mask that keeps the voice. Classic DSP only handles steady noise well. Krisp claims the DNN raises MOS by +1.4 on noisy speech. Latency budget: the denoiser may add **20 ms at most**, and users tolerate about 200 ms end to end ([NVIDIA blog by Krisp's CEO](https://developer.nvidia.com/blog/nvidia-real-time-noise-suppression-deep-learning/)).
- **Training data** [Krisp]: more than 10,000 hours of voice and noise ([Chrome DNN blog](https://krisp.ai/blog/how-we-shrunk-dnn-to-run-inside-chrome/)).
- **Frame size and latency** [Krisp]:
  - The desktop DNN works on **30 ms frames** ([Chrome blog](https://krisp.ai/blog/how-we-shrunk-dnn-to-run-inside-chrome/)).
  - The SDK accepts 10, 20 or 30 ms PCM frames at **8 to 48 kHz**, with about **15 ms** latency impact ([2020 SDK sheet](https://webcf.waybackmachine.org/web/20200808123722/https://krisp.ai/KrispSDK.pdf)).
  - Newer SDK plugins buffer frames of any size [3rd] ([LiveKit Krisp plugin](https://docs.livekit.io/reference/python/livekit/plugins/krisp/viva_filter.html)).
  - [3rd] Other estimates: about 25 ms at 16 kHz ([forasoft](https://www.forasoft.com/learn/ai-for-video-engineering/articles-ai/real-time-noise-suppression-krisp-rnnoise-deepfilternet)); about 30 ms, with 5 to 20 MB models ([ai-coustics, a competitor](https://ai-coustics.com/blog/krisp-vs-ai-coustics)).
- **CPU engineering** [Krisp]:
  - For Chrome, the model was shrunk about 30x and a 10x smaller model was trained. It runs in WASM with XNNPACK.
  - Inference is split into 3 ms slices to avoid dropouts when the CPU is busy ([Chrome blog](https://krisp.ai/blog/how-we-shrunk-dnn-to-run-inside-chrome/)).
  - A 2024 release added a model that uses less CPU ([changelog](https://mac.softpedia.com/progChangelog/Krisp-Changelog-142852.html)).
- **Virtual device** [Inference]: on modern macOS this is almost certainly a Core Audio **AudioServerPlugIn** (HAL plug-in in `/Library/Audio/Plug-Ins/HAL`, no kext). That is the same mechanism BlackHole uses. A user-space helper process feeds and drains the plug-in's ring buffers.
- **Echo, room echo and Voice Isolation** [Inference]:
  - Echo cancellation can see the far-end signal, because Krisp Speaker sits in the playback path. It likely uses it as an AEC reference.
  - Voice Isolation is likely a speaker-conditioned (target-speaker) model.
  - No technical details are public.

## 3. Open-source building blocks
| Component | License | Fit for Sourdine |
|---|---|---|
| [RNNoise](https://github.com/xiph/rnnoise) (xiph) | BSD-3 | Hybrid DSP and small GRU model. 48 kHz mono, 10 ms frames (480 samples), tiny CPU cost, plain C, so cgo is easy. Weak on non-stationary noise and babble [Inference, from the [RNNoise paper](https://arxiv.org/abs/1709.08243)]. **Best MVP choice.** |
| [DeepFilterNet](https://github.com/Rikorose/DeepFilterNet) 2/3 | MIT or Apache-2.0 (code and weights) | Clearly better quality. 48 kHz full-band, Rust core. Ships a LADSPA plugin and a `deep-filter` CLI, and a C header is likely possible via cbindgen. The papers report about 40 ms algorithmic latency (20 ms STFT + lookahead) [Inference from [DFN2 paper](https://arxiv.org/abs/2205.05474)]. **Phase-2 upgrade.** |
| [BlackHole](https://github.com/ExistentialAudio/BlackHole) | **GPL-3.0** (commercial license otherwise) | AudioServerPlugIn loopback, 8 to 768 kHz, zero added latency. Device name and bundle ID can be changed at build time, so it can be rebuilt as "Sourdine Microphone". Fine if Sourdine itself is GPL-3.0. Otherwise write our own plug-in, for example from Apple's NullAudio sample. |
| WebRTC Audio Processing (APM) | BSD-3 | AEC3, NS, AGC and high-pass filter. A good source for echo cancellation in a later phase. |
| SpeexDSP | BSD-3 | Lightweight NS, AEC and resampler. Useful for resampling 44.1 to 48 kHz. |
| Apple Voice Processing I/O (`kAudioUnitSubType_VoiceProcessingIO`), macOS Mic Mode "Voice Isolation" | Proprietary, built into the OS | Useful as a quality baseline to compare against. We can't ship it as our pipeline, and Mic Mode only works inside apps that enable it [Inference]. |
| Core Audio Process Taps (macOS 14.2+) | Apple API | Captures app or system output without a virtual speaker. An option for phase 3 (incoming audio) [Inference]. |
| PortAudio | MIT | Cross-platform capture and playback, already in PLAN.md. |
| NVIDIA Broadcast / Maxine | Proprietary, Windows and RTX GPUs only | **Not usable** on macOS. Treat it only as a product reference, like Krisp. |

## 4. Evaluation datasets and metrics
**Datasets**
- **[Microsoft DNS Challenge](https://github.com/microsoft/DNS-Challenge)**
  - About 827 GB clean speech, 58 GB noise and 5.9 GB room impulse responses, mostly full-band (about 1 TB unpacked).
  - Code is MIT. Each subset keeps its source license: Librivox public domain, VCTK ODC-By, AudioSet CC BY 4.0, DEMAND CC BY-SA 3.0, Freesound CC0, OpenSLR RIRs Apache-2.0.
  - Includes dev and blind test sets of 10 s clips.
  - Use a **small subset** for evaluation. Don't download all of it.
- **[Valentini / VoiceBank-DEMAND](https://datashare.ed.ac.uk/handle/10283/2791)**
  - 48 kHz, 28 (or 56) training speakers and 824 test utterances, CC BY 4.0.
  - The standard benchmark (PESQ, STOI) for comparing against published numbers.
- **[DEMAND](https://zenodo.org/record/1227121)** noise (CC BY-SA 3.0) and **[MUSAN](https://www.openslr.org/17/)** (CC BY 4.0). Good mixing sources for a small local test set.
- **Synthetic local set** (already in PLAN.md): macOS `say` speech plus generated noise at 0, 5, 10 and 20 dB SNR. No downloads and fully reproducible. Synthetic speech is not natural speech, so add a few Valentini clips as well.

**Metrics**
| Metric | Needs a clean reference? | Notes |
|---|---|---|
| SI-SDR (and its gain over the noisy input) | Yes | Simple to implement in Go. Main CI gate. |
| SNR gain, residual noise level in noise-only parts | Yes / partly | Cheap sanity checks. |
| STOI / ESTOI | Yes | Intelligibility score. [pystoi](https://github.com/mpariente/pystoi) is MIT. |
| PESQ (ITU-T P.862) | Yes | Industry standard (wide-band at 16 kHz). The ITU reference code has licensing limits, so run it only as an optional Python tool, outside CI and outside the shipped app. |
| DNSMOS P.835 (SIG, BAK, OVRL) | **No** | Microsoft's MOS predictor (ONNX models in the DNS-Challenge repo, MIT). Works on real recordings with no clean reference. Good for live mic tests. |
| Latency, CPU %, real-time factor | n/a | Product metrics: measure end-to-end ms and CPU per 10 ms frame. |

## 5. Recommended MVP scope for Sourdine
Goal: match Krisp's core outgoing-mic feature on macOS, open source, running on the device.

**In scope (Phase 1)**
1. **Menu bar app**:
   - On/off toggle, input device picker (physical mics only, like Krisp)
   - Suppression strength (wet/dry mix), live input/output level meters
   - "Start at login"
2. **Pipeline**:
   - Capture the physical mic at 48 kHz mono, resampling if the device runs at 44.1 kHz.
   - Apply RNNoise on 10 ms (480-sample) frames.
   - Write to the virtual device.
   - Target: **≤ 20 ms added latency** (Krisp's own published budget) and **< 5% of one core** on Apple silicon.
3. **Virtual mic**:
   - Use BlackHole 2ch at first (the user selects "BlackHole 2ch" in Zoom or Meet).
   - Then a renamed BlackHole build, "Sourdine Microphone". This requires Sourdine to be GPL-3.0, or our own plug-in.
   - Hide or skip virtual devices in the input picker, because Krisp has the same restriction.
4. **Safety**:
   - Bypass mode passes audio through untouched.
   - On overload (process time above the frame budget), fall back to bypass and notify the user. Krisp does the same.
5. **Setup help**: a short guide like Krisp's: choose the device in Zoom, Meet or Teams, and turn off the app's own noise suppression.
6. **Evaluation gate in CI**:
   - Synthetic test set, checked on SI-SDR gain, SNR gain and residual noise.
   - Optional runs on a Valentini subset and DNSMOS.

**Out of scope for the MVP (later phases)**
- Incoming (speaker) noise cancellation via a "Sourdine Speaker" device or Process Taps.
- DeepFilterNet behind the same `Processor` interface, as a "High quality" mode.
- Echo cancellation (WebRTC AEC3, using the speaker path as reference) and room echo removal.
- Voice Isolation, which needs a target-speaker model. None of the open-source options are production-ready [Inference].
- Meeting notes and transcripts.

**Main risks**
- The GPL-3.0 BlackHole license decision.
- Microphone permission (TCC) and code signing or notarization for a HAL plug-in.
- Clock drift between the physical mic and the virtual device: needs a ring buffer with drift correction.
- RNNoise quality on babble and keyboard noise compared with Krisp. Measure it, and plan the DeepFilterNet upgrade.
