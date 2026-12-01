# Dictation ASR: franglais tuning

Push-to-talk dictation (`transcribe.Dictator`, whisper large-v3-turbo q5_0,
Metal) on the owner's speech: French with English work words ("on va merger
la PR", "le daily", "Kubernetes", "Pixelstore", "shipper la feature").

## API

```go
func (d *Dictator) TranscribePrompt(ctx context.Context, pcm []float32, prompt string) (string, error)
func (d *Dictator) DictatePrompt(ctx context.Context, pcm []float32, prompt string) (string, DictStats, error)
func (d *Dictator) Transcribe(ctx context.Context, pcm []float32) (string, error) // = TranscribePrompt(pcm, "")
const DictStylePrompt = "…" // used when prompt == ""
```

`prompt` is whisper's initial prompt (decoder context, never output). Pass
`vocab.Store.Prompt(lang)`; it is "" while the user has no vocabulary, and
then the Dictator uses `DictStylePrompt`. A vocabulary prompt replaces the
style hint (vocab already prepends its own `DefaultHint` for French).

`whisper.Params` gained `BeamSize` (beam search in `Fast` mode, still one
segment and no timestamps) for the eval.

## Defaults (chosen)

- Language: **auto-detect** (unchanged). Forcing `fr` changes nothing on
  French/franglais but wrecks English dictation (87 % WER: whisper
  translates/garbles English into French).
- Decoding: **greedy**, one segment, no timestamps, temperature fallback on
  (unchanged). Beam 3 costs +50–80 ms for no clear gain; no-fallback is
  identical on this set.
- Prompt: caller prompt (vocabulary) if any, else **`DictStylePrompt`**:
  vocab's `DefaultHint` sentence + a generic list of English work words
  (daily, standup, feature, deploy, merge, review, backlog, roadmap, board,
  pipeline, staging, prod, hotfix, business, retailer, shipping, remote, IA…).
  +30 ms on a 5 s clip.

A short, clean *style sentence* as prompt was rejected: whisper imitated
it by dropping disfluencies and whole clauses (real-fr WER 3 → 9 %) and
answered English speech with a French-style truncated text (69 % WER).

## Eval set

- **synthetic** (30 clips, exact references): French sentences with
  English/tech terms, `say -v Thomas` (fr_FR) / `-v Amélie` (fr_CA), 16 kHz
  mono. Text + term list in `internal/transcribe/testdata/franglais/synthetic.tsv`;
  audio regenerated into `~/Library/Caches/Sourdine-eval/franglais/synthetic/`.
  TTS voices are hard (Pixelstore, roadmap, Black Friday stay wrong in all
  configs); it measures term spelling more than real accent.
- **real** (41 owner mic clips, 2–12 s, from local meetings): 24 franglais,
  13 French-only, 4 English-only controls. **Silver** references: the
  meeting transcript (beam 5) reconciled with a beam-5 + vocabulary
  re-decode, tech terms hand-corrected from context (DHM → DHL, "l'IPS" →
  UPS). Not listened to; it slightly favours prompted decodes. Private
  audio and text stay in `~/Library/Caches/Sourdine-eval/franglais/real/`
  (`ref.tsv`: id, set, ref, terms), never in the repo.
- WER: lowercase, split on non-letters/digits. Term accuracy: share of the
  listed English/tech terms present (whole words) in the output.
- Latency: median of 5 full `DictatePrompt` calls (VAD + ASR, warm model)
  on a 5 s clip, M1 Pro, host not idle.

Run: `go test -tags asreval -run FranglaisEval -v -timeout 30m ./internal/transcribe/`
(`FG_ONLY=name,name` subset, `FG_DUMP=dir` hypotheses per config).

## Results (2026-11-25, large-v3-turbo q5_0, Metal)

"vocab" = simulated `vocab.Store.Prompt("fr")`: `DefaultHint` + 32 user
words (Pixelstore, Datadog, Grafana, Jira, UPS, DHL, CSE, …).
"style" = `"Ok, point rapide : la story est en QA, les specs sont validées, je te ping après le workshop."`

| config | synthetic WER / terms | real-franglais WER / terms | real-fr WER | real-en WER | 5 s clip latency |
|---|---|---|---|---|---|
| today (auto, greedy, no prompt) | 14.6 % / 64 % | 7.0 % / 87 % | 3.1 % | 1.4 % | 928 ms |
| fr | 14.6 % / 64 % | 7.0 % / 87 % | 3.1 % | 87.3 % | 919 ms |
| auto + style | 14.0 % / 67 % | 12.6 % / 83 % | 9.3 % | 69.0 % | 933 ms |
| fr + style | 14.0 % / 67 % | 12.6 % / 83 % | 9.3 % | 87.3 % | 932 ms |
| **auto + generic list (new default)** | 14.0 % / 67 % | 5.3 % / 87 % | 4.6 % | 1.4 % | 958 ms |
| auto + generic list; beam 3 | 14.3 % / 70 % | 5.0 % / 87 % | 3.5 % | 2.8 % | 1006 ms |
| auto + generic list; no fallback | 14.0 % / 67 % | 5.3 % / 87 % | 4.6 % | 1.4 % | 956 ms |
| auto + vocab | 12.5 % / 70 % | 4.1 % / 90 % | 3.9 % | 1.4 % | 958 ms |
| fr + vocab | 12.5 % / 70 % | 4.1 % / 90 % | 3.9 % | 1.4 % | 961 ms |
| auto + vocab; beam 3 | 12.5 % / 73 % | 3.4 % / 93 % | 4.6 % | 1.4 % | 990 ms |

(An earlier run of fr + style with beam 3 / beam 5 and auto + vocab with
beam 5 was cut short; beam 5 took ~1.6 s per clip on the loaded host,
over the +150 ms budget, and was not pursued.)

Takeaways:
- The user's vocabulary is the big lever: it fixes words whisper cannot
  guess (DHL vs "DHM", Datadog, GitHub, Google Meet, daily) — the
  `vocab.Learn` loop matters more than any decoder setting.
- Still wrong everywhere: "Pixelstore" without vocab, "qu'IPS" for UPS,
  "CSE" (CESSEU/CSO), "féature". Good candidates for learned replacements
  (`vocab.Apply`) rather than prompting.
- Vocab prompts can be over-applied: with "DHL" in the list, "des HL"
  became "DHL". Keep the list to words the user actually uses.
- Do not force `fr`: no gain on French, catastrophic on English.
