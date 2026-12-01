package transcribe

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"sourdine/internal/transcribe/whisper"
)

// Dictator transcribes short push-to-talk recordings (internal/dictation).
// The whisper model and the VAD are loaded on first use (or Warm) and then
// kept in memory, so the next dictation only pays for decoding.
type Dictator struct {
	opts Options
	cfg  dictConfig

	mu    sync.Mutex // guards loading and the fields below
	model *whisper.Context
	vad   *whisper.VAD
	err   error // last load error (retried on the next call)
	warm  bool  // a background load is running
}

// DictStats are the timings of one Dictate call (for logs and benchmarks).
type DictStats struct {
	Audio    time.Duration // length of the recording
	Speech   time.Duration // after VAD trimming
	Load     time.Duration // model load, 0 when already loaded
	VAD, ASR time.Duration
	Language string
}

// NewDictator uses opts.Model (default: the meeting model), Language
// ("" = auto), Threads and CPUOnly.
func NewDictator(opts Options) *Dictator {
	opts = opts.withDefaults()
	return &Dictator{opts: opts, cfg: defaultDictConfig(opts.Language)}
}

// DictStylePrompt is the initial prompt used when the caller has no
// vocabulary: the shape of vocab.Store.Prompt("fr") (a franglais sentence
// then a word list) with common English work words, spelled the way they
// should come out. A short clean sentence alone made whisper drop
// disfluencies and whole clauses, and broke English dictation; a word list
// does not (docs/dictation-asr.md).
const DictStylePrompt = "Réunion sur le déploiement Kubernetes, la PR et le sprint. " +
	"daily, standup, meeting, call, feature, release, deploy, merge, review, backlog, roadmap, " +
	"board, feedback, dashboard, pipeline, staging, prod, hotfix, business, retailer, shipping, remote, IA."

// dictConfig is the decoding setup of a dictation (tuned on the franglais
// eval set, docs/dictation-asr.md; overridden only by the eval).
type dictConfig struct {
	Language   string // "" = detect
	Style      string // prompt used when the caller gives none ("" = none)
	StyleVocab bool   // prepend Style to a caller prompt too
	Beam       int    // <= 1 = greedy
	NoFallback bool
}

func defaultDictConfig(lang string) dictConfig {
	return dictConfig{Language: lang, Style: DictStylePrompt}
}

// params is the whisper setup for one trimmed utterance.
func (d *Dictator) params(prompt string, speech time.Duration) whisper.Params {
	c := d.cfg
	p := whisper.Params{Language: c.Language, Threads: d.opts.Threads, NoFallback: c.NoFallback}
	switch {
	case prompt == "":
		p.InitialPrompt = c.Style
	case c.StyleVocab && c.Style != "":
		p.InitialPrompt = c.Style + " " + prompt
	default:
		p.InitialPrompt = prompt
	}
	if speech <= 25*time.Second {
		// One short utterance: no timestamps, one segment.
		p.Fast = true
		p.BeamSize = c.Beam
	}
	return p
}

// Warm loads the models in the background (no-op when loaded or loading).
func (d *Dictator) Warm() {
	d.mu.Lock()
	if d.model != nil || d.warm {
		d.mu.Unlock()
		return
	}
	d.warm = true
	d.mu.Unlock()
	go func() {
		_, err := d.load(context.Background())
		d.mu.Lock()
		d.warm = false
		d.mu.Unlock()
		if err != nil {
			log.Printf("dictation: warm-up: %v", err)
		}
	}()
}

// load makes sure the models are in memory; it returns the load time.
func (d *Dictator) load(ctx context.Context) (time.Duration, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.model != nil {
		return 0, nil
	}
	t0 := time.Now()
	if !whisper.Supported {
		return 0, errors.New("dictation: whisper is not available in this build")
	}
	for _, name := range []string{d.opts.Model, DefaultVADModel} {
		m, ok := FindModel(name)
		if !ok || present(d.opts.ModelsDir, m) {
			continue
		}
		// Missing (meetings never ran): fetch just these two.
		if err := Download(ctx, m, d.opts.ModelsDir, nil); err != nil {
			d.err = fmt.Errorf("dictation: model %s: %w", name, err)
			return 0, d.err
		}
	}
	model, err := whisper.Load(d.opts.modelPath(), !d.opts.CPUOnly)
	if err != nil {
		d.err = err
		return 0, err
	}
	vad, err := whisper.LoadVAD(joinModels(d.opts, DefaultVADModel), 2)
	if err != nil {
		model.Close()
		d.err = err
		return 0, err
	}
	// Compile the Metal pipelines now (the first decode otherwise pays ~1.5 s).
	if _, err := model.Transcribe(ctx, make([]float32, 16000), whisper.Params{Fast: true, Threads: d.opts.Threads}); err != nil && ctx.Err() == nil {
		log.Printf("dictation: warm-up decode: %v", err)
	}
	d.model, d.vad, d.err = model, vad, nil
	return time.Since(t0), nil
}

func joinModels(o Options, file string) string { return o.ModelsDir + "/" + file }

// Close frees the models.
func (d *Dictator) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.model != nil {
		d.model.Close()
		d.model = nil
	}
	if d.vad != nil {
		d.vad.Close()
		d.vad = nil
	}
}

// Transcribe implements dictation.Transcriber (= TranscribePrompt with no
// vocabulary prompt).
func (d *Dictator) Transcribe(ctx context.Context, pcm []float32) (string, error) {
	text, _, err := d.DictatePrompt(ctx, pcm, "")
	return text, err
}

// TranscribePrompt is Transcribe with a whisper initial prompt (the
// user's vocabulary, see vocab.Store.Prompt): words in the prompt are
// much more likely to be spelled that way. "" = the default style hint.
func (d *Dictator) TranscribePrompt(ctx context.Context, pcm []float32, prompt string) (string, error) {
	text, _, err := d.DictatePrompt(ctx, pcm, prompt)
	return text, err
}

// Dictate is DictatePrompt with no vocabulary prompt.
func (d *Dictator) Dictate(ctx context.Context, pcm []float32) (string, DictStats, error) {
	return d.DictatePrompt(ctx, pcm, "")
}

// DictatePrompt transcribes 16 kHz mono samples: silence around the
// speech is trimmed with the VAD, and Whisper's usual inventions on
// silence are dropped. "" means no speech. prompt is the whisper initial
// prompt; "" uses DictStylePrompt (see docs/dictation-asr.md).
func (d *Dictator) DictatePrompt(ctx context.Context, pcm []float32, prompt string) (string, DictStats, error) {
	st := DictStats{Audio: dur(len(pcm))}
	load, err := d.load(ctx)
	if err != nil {
		return "", st, err
	}
	st.Load = load
	d.mu.Lock()
	model, vad := d.model, d.vad
	d.mu.Unlock()

	t := time.Now()
	iv, err := vad.Speech(pcm, whisper.VADParams{MinSpeech: 150 * time.Millisecond})
	st.VAD = time.Since(t)
	if err != nil {
		return "", st, err
	}
	if len(iv) == 0 {
		return "", st, nil
	}
	a := max(0, sampleIdx(iv[0].Start-200*time.Millisecond, len(pcm)))
	b := min(len(pcm), sampleIdx(iv[len(iv)-1].End+300*time.Millisecond, len(pcm)))
	if b <= a {
		return "", st, nil
	}
	trim := pcm[a:b]
	st.Speech = dur(len(trim))

	t = time.Now()
	p := d.params(prompt, st.Speech)
	res, err := model.Transcribe(ctx, trim, p)
	st.ASR = time.Since(t)
	if err != nil {
		return "", st, err
	}
	st.Language = res.Language
	var parts []string
	for _, s := range res.Segments {
		if text := cleanText(s.Text); text != "" && !isHallucination(text) && !lowConfidence(s) {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " "), st, nil
}
