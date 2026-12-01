# Meetings & transcripts — plan and contract

Sourdine records a call, then writes down **who said what**. Everything runs
on the Mac: no audio or text leaves it.

## Flow

```
            ┌─ your voice (denoised mic, already in the engine) ──► mic.wav ─────┐
in a call ──┤                                                                   ├─► transcribe ─► transcript.json ─► "Meeting" tab
            └─ the others (system audio of Meet/Zoom, Core Audio tap) ► system.wav ┘
```

1. **Detect**: a call starts when another app opens the "Sourdine" mic
   (`kAudioDevicePropertyDeviceIsRunningSomewhere` on UID `io.sourdine.mic`).
2. **Record**: two tracks, 16 kHz mono 16-bit WAV, same start clock.
3. **Transcribe** (after the call, in the background): whisper.cpp
   (Metal) on each track, language auto (FR/EN).
4. **Who said what**: `mic.wav` = **Me**. `system.wav` is split by voice
   (speaker diarization) into **Speaker 1, Speaker 2…**, renamable in the UI.
5. **Read**: new **Meeting** tab: list of meetings → transcript view.

## Defaults (owner can change later)

| Choice | Default |
|---|---|
| Start | call detected → recording starts by itself, red dot in menu bar + dock bar, one click to stop. Setting "Transcribe calls automatically" (on). |
| Names | "Me" + "Speaker N", renamable per meeting |
| Audio files | kept 30 days, then deleted; transcript kept |
| Language | auto-detect per track |

## Storage

`~/Library/Application Support/Sourdine/meetings/<id>/`

| File | Content |
|---|---|
| `meta.json` | `meeting.Meeting` |
| `mic.wav` | your voice, 16 kHz mono s16 |
| `system.wav` | the others, 16 kHz mono s16 |
| `transcript.json` | `meeting.Transcript` |

`<id>` = start time `20261124-153000` (+ suffix if taken).
Both WAVs start at `Meeting.StartedAt`; a track that started late is
padded with silence so sample N means the same instant in both.

## Go contract (package `internal/meeting`, types only — see meeting.go)

* `meeting.Meeting`, `meeting.Transcript`, `meeting.Segment`, `meeting.Speaker`.
* Capture (`internal/meetrec`): `Start(dir string) error`, `Stop() (meeting.RecordStats, error)`, `CallActive() (bool, error)`.
* Transcription (`internal/transcribe`): `Transcribe(ctx, dir string, opts Options, progress func(stage string, frac float64)) (*meeting.Transcript, error)` + model download with progress.
* Store + UI (`internal/meeting` store, `cmd/sourdine`): list, open, rename speaker, export Markdown, delete.

## Permissions

* System audio: macOS asks once ("Sourdine wants to record system audio",
  `NSAudioCaptureUsageDescription`).
* Legal: recording others needs their consent. The UI shows a visible
  recording dot and a one-line reminder.
