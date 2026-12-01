// Package transcribe turns a recorded meeting (mic.wav + system.wav, see
// docs/meetings.md) into a meeting.Transcript: who said what, and when.
//
// Pipeline (all on device, see docs/transcribe.md):
//
//	mic.wav    ─ Silero VAD ─► speech turns ("me") ─┐
//	system.wav ─ sherpa-onnx diarization ─► turns ──┼─► chunks ─► whisper.cpp (Metal)
//	                                                │       ─► clean / drop hallucinations
//	                                                └─► drop mic echo of system speech
//	                                                    ─► merge ─► Transcript
package transcribe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"sourdine/internal/meeting"
	"sourdine/internal/transcribe/diarize"
	"sourdine/internal/transcribe/whisper"
)

// Options tunes Transcribe. The zero value is the recommended setup.
type Options struct {
	// Model is the whisper model file in ModelsDir (or an absolute path).
	// "" = DefaultModel.
	Model string
	// ModelsDir defaults to ModelsDir().
	ModelsDir string
	// Language forces a language ("fr", "en"...). "" = detect per chunk.
	Language string
	// NumSpeakers forces the number of remote speakers. 0 = automatic.
	NumSpeakers int
	// ClusterThreshold overrides the diarization threshold (larger =
	// fewer speakers). 0 = diarize.DefaultThreshold.
	ClusterThreshold float32
	// Threads for CPU work. 0 = automatic.
	Threads int
	// CPUOnly disables Metal (for tests/benchmarks).
	CPUOnly bool
	// NoDiarize puts all remote speech under one "Speaker 1".
	NoDiarize bool
	// NoEchoFilter keeps mic segments that duplicate system speech.
	NoEchoFilter bool
	// Stats, if non-nil, is filled with timings and intermediate results.
	Stats *Stats
}

// Stats describes one Transcribe run (for benchmarks and logs).
type Stats struct {
	AudioSeconds  float64 // longest track
	Load          time.Duration
	VAD           time.Duration
	Diarize       time.Duration
	ASR           time.Duration // whisper time, both tracks
	Total         time.Duration
	Chunks        int
	EchoDropped   int
	Hallucination int // segments dropped as invented text
	GapsFilled    int // skipped stretches transcribed again
	Turns         []Turn
	Devices       []string
}

// Turn is a raw diarization turn of system.wav (Speaker 0-based).
type Turn = diarize.Turn

func (o Options) withDefaults() Options {
	if o.Model == "" {
		o.Model = DefaultModel
	}
	if o.ModelsDir == "" {
		o.ModelsDir = ModelsDir()
	}
	if o.Threads <= 0 {
		o.Threads = min(max(runtime.NumCPU()/2, 2), 8)
	}
	if o.Language == "auto" {
		o.Language = ""
	}
	return o
}

func (o Options) modelPath() string {
	if filepath.IsAbs(o.Model) {
		return o.Model
	}
	return filepath.Join(o.ModelsDir, o.Model)
}

// ModelTitle is a human name for a model file ("whisper large-v3-turbo q5_0").
func ModelTitle(file string) string {
	if m, ok := FindModel(filepath.Base(file)); ok {
		return m.Title
	}
	return strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
}

// Chunking and VAD settings (measured on the synthetic meeting).
const (
	chunkMaxGap  = 1500 * time.Millisecond // join same-speaker turns closer than this
	chunkMaxLen  = 25 * time.Second        // whisper window is 30 s
	chunkPad     = 200 * time.Millisecond
	minChunk     = 300 * time.Millisecond
	langMinSpeak = 3 * time.Second // shorter chunks: language detection not trusted
	gapMinLen    = time.Second     // skipped speech shorter than this is ignored
)

// Transcribe transcribes the meeting in dir. progress (may be nil) gets a
// stage name ("loading", "detecting speech", "identifying speakers",
// "transcribing", "finishing") and the overall fraction 0..1 (monotonic).
// It honors ctx cancellation between and inside Whisper calls.
func Transcribe(ctx context.Context, dir string, opts Options, progress func(stage string, frac float64)) (*meeting.Transcript, error) {
	t0 := time.Now()
	opts = opts.withDefaults()
	st := opts.Stats
	if st == nil {
		st = &Stats{}
	}
	var pmu sync.Mutex
	last := 0.0
	report := func(stage string, f float64) {
		if progress == nil {
			return
		}
		pmu.Lock()
		defer pmu.Unlock()
		f = min(max(f, last), 1)
		last = f
		progress(stage, f)
	}
	if !whisper.Supported {
		return nil, errors.New("transcribe: needs macOS on Apple silicon")
	}
	if !modelsReady(opts) {
		return nil, ErrModelsMissing
	}
	report("loading", 0)

	mic, micErr := ReadWAV(filepath.Join(dir, meeting.MicFile))
	sys, sysErr := ReadWAV(filepath.Join(dir, meeting.SystemFile))
	if micErr != nil && sysErr != nil {
		return nil, fmt.Errorf("transcribe: no readable track: %v; %v", micErr, sysErr)
	}
	hasMic := micErr == nil && len(mic) > 0
	st.AudioSeconds = float64(max(len(mic), len(sys))) / meeting.SampleRate

	tl := time.Now()
	model, err := whisper.LoadDTW(opts.modelPath(), !opts.CPUOnly, aheadsFor(opts.Model))
	if err != nil {
		return nil, err
	}
	defer model.Close()
	vad, err := whisper.LoadVAD(filepath.Join(opts.ModelsDir, DefaultVADModel), opts.Threads)
	if err != nil {
		return nil, err
	}
	defer vad.Close()
	st.Load = time.Since(tl)
	st.Devices = whisper.Devices()
	if opts.CPUOnly {
		st.Devices = []string{"CPU"}
	}
	report("detecting speech", 0.04)

	// 1. Speech detection (mic turns; system speech estimate for progress).
	tv := time.Now()
	micSpeech, err := speech(vad, mic)
	if err != nil {
		return nil, err
	}
	sysSpeech, err := speech(vad, sys)
	if err != nil {
		return nil, err
	}
	st.VAD = time.Since(tv)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var micTurns []turn
	for _, iv := range mergeIntervals(micSpeech, 300*time.Millisecond) {
		micTurns = append(micTurns, turn{iv.Start, iv.End, meeting.Me})
	}

	// 2. Diarization of system.wav runs on the CPU while Whisper (GPU)
	// transcribes the mic.
	type diaRes struct {
		turns []turn
		raw   []Turn
		err   error
		took  time.Duration
	}
	diaCh := make(chan diaRes, 1)
	go func() {
		td := time.Now()
		r := diaRes{}
		switch {
		case len(sysSpeech) == 0:
		case opts.NoDiarize || !diarize.Supported:
			for _, iv := range mergeIntervals(sysSpeech, 300*time.Millisecond) {
				r.turns = append(r.turns, turn{iv.Start, iv.End, "c0"})
			}
		default:
			raw, err := diarize.Diarize(ctx, sys, diarize.Config{
				SegmentationModel: filepath.Join(opts.ModelsDir, DefaultSegModel),
				EmbeddingModel:    filepath.Join(opts.ModelsDir, DefaultEmbedModel),
				NumSpeakers:       opts.NumSpeakers,
				Threshold:         opts.ClusterThreshold,
				Threads:           opts.Threads,
			})
			r.raw, r.err = raw, err
			for _, t := range raw {
				r.turns = append(r.turns, turn{t.Start, t.End, meeting.SpeakerID(fmt.Sprintf("c%d", t.Speaker))})
			}
		}
		r.took = time.Since(td)
		diaCh <- r
	}()

	// Progress budget: ASR share proportional to speech per track.
	micDur, sysDur := total(micSpeech), total(sysSpeech)
	const asrLo, asrHi = 0.06, 0.97
	all := float64(micDur + sysDur)
	if all == 0 {
		all = 1
	}
	micEnd := asrLo + (asrHi-asrLo)*float64(micDur)/all

	tr := &asr{ctx: ctx, model: model, opts: opts, st: st}
	micSpans := packChunks(micTurns, chunkMaxGap, chunkMaxLen, chunkPad, dur(len(mic)))
	micRes, err := tr.run(mic, makePacks(micSpans, nil, packMaxLen), func(f float64) {
		report("transcribing", asrLo+(micEnd-asrLo)*f)
	})
	if err != nil {
		return nil, err
	}

	report("identifying speakers", micEnd)
	var dr diaRes
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case dr = <-diaCh:
	}
	st.Diarize = dr.took
	st.Turns = dr.raw
	if dr.err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Degrade gracefully: one remote speaker.
		dr.turns = nil
		for _, iv := range mergeIntervals(sysSpeech, 300*time.Millisecond) {
			dr.turns = append(dr.turns, turn{iv.Start, iv.End, "c0"})
		}
	}
	sysSpans := packChunks(dr.turns, chunkMaxGap, chunkMaxLen, chunkPad, dur(len(sys)))
	sysRes, err := tr.run(sys, makePacks(sysSpans, dr.turns, packMaxLen), func(f float64) {
		report("transcribing", micEnd+(asrHi-micEnd)*f)
	})
	if err != nil {
		return nil, err
	}
	if opts.Language == "" {
		if err := tr.fixLanguages(append(micRes, sysRes...)); err != nil {
			return nil, err
		}
	}
	if micRes, err = tr.fillGaps(mic, micRes, micSpeech); err != nil {
		return nil, err
	}
	if sysRes, err = tr.fillGaps(sys, sysRes, sysSpeech); err != nil {
		return nil, err
	}

	report("finishing", asrHi)
	micPieces, sysPieces := pieces(micRes), pieces(sysRes)
	sysPieces = dropCrossTalk(sysPieces)
	if !opts.NoEchoFilter {
		micPieces, st.EchoDropped = dropEcho(micPieces, sysPieces)
	}
	all2 := append(micPieces, sysPieces...)
	t := buildTranscript(mergePieces(all2, MergeGap), hasMic)
	t.Language = opts.Language
	if t.Language == "" {
		t.Language = dominantLang(all2)
	}
	t.Model = ModelTitle(opts.Model)
	t.CreatedAt = time.Now()
	st.Total = time.Since(t0)
	report("finishing", 1)
	return t, nil
}

// asr runs Whisper on chunks.
type asr struct {
	ctx   context.Context
	model *whisper.Context
	opts  Options
	st    *Stats
}

// chunkResult is one Whisper call (one pack).
type chunkResult struct {
	pack
	pcm    []float32 // the whole track
	lang   string
	pieces []piece
	// reliable: enough speech and little overlap with other speakers, so
	// the language Whisper detected on it can be trusted.
	reliable bool
}

func pieces(rs []*chunkResult) []piece {
	var out []piece
	for _, r := range rs {
		out = append(out, r.pieces...)
	}
	return out
}

// run transcribes the packs of one track (language auto unless forced).
func (a *asr) run(pcm []float32, packs []pack, progress func(float64)) ([]*chunkResult, error) {
	var totalLen, doneLen time.Duration
	for _, p := range packs {
		totalLen += p.length()
	}
	var out []*chunkResult
	for _, p := range packs {
		if err := a.ctx.Err(); err != nil {
			return nil, err
		}
		doneLen += p.length()
		if p.Speech < minChunk {
			continue
		}
		r := &chunkResult{pack: p, pcm: pcm,
			reliable: p.Speech >= langMinSpeak && p.Overlap*10 < p.Speech*3}
		if err := a.transcribe(r, a.opts.Language); err != nil {
			return nil, err
		}
		out = append(out, r)
		if totalLen > 0 {
			progress(float64(doneLen) / float64(totalLen))
		}
	}
	progress(1)
	return out, nil
}

func (a *asr) transcribe(r *chunkResult, lang string) error {
	ta := time.Now()
	res, err := a.model.Transcribe(a.ctx, r.audio(r.pcm), whisper.Params{
		Language: lang, Threads: a.opts.Threads, TokenTimestamps: len(r.Spans) > 1})
	a.st.ASR += time.Since(ta)
	a.st.Chunks++
	if err != nil {
		if a.ctx.Err() != nil {
			return a.ctx.Err()
		}
		return err
	}
	r.lang = res.Language
	r.pieces = r.pieces[:0]
	for _, s := range res.Segments {
		if text := cleanText(s.Text); text == "" || isHallucination(text) || lowConfidence(s) {
			if strings.TrimSpace(s.Text) != "" {
				a.st.Hallucination++
			}
			continue
		}
		for _, p := range r.split(s, res.Language) {
			if p.Text = cleanText(p.Text); p.Text != "" {
				r.pieces = append(r.pieces, p)
			}
		}
	}
	return nil
}

// fillGaps transcribes alone (language auto) the speech Whisper skipped
// inside a pack. Typical case: diarization put an English sentence in a
// French speaker's pack, and Whisper, decoding French, left it out.
func (a *asr) fillGaps(pcm []float32, rs []*chunkResult, speech []turn) ([]*chunkResult, error) {
	var extra []*chunkResult
	for _, r := range rs {
		if len(r.Spans) == 1 && len(r.pieces) == 0 {
			continue // already alone and Whisper heard nothing: leave it
		}
		for _, sp := range r.Spans {
			for _, g := range uncovered(speech, sp, r.pieces, gapMinLen) {
				c := chunk{Start: maxDur(g.Start-chunkPad, sp.Start), End: minDur(g.End+chunkPad, sp.End),
					Speaker: r.Speaker, Speech: g.End - g.Start}
				x := &chunkResult{pack: pack{Speaker: r.Speaker, Spans: []chunk{c}, Speech: c.Speech}, pcm: pcm}
				if err := a.transcribe(x, a.opts.Language); err != nil {
					return nil, err
				}
				a.st.GapsFilled++
				extra = append(extra, x)
			}
		}
	}
	return append(rs, extra...), nil
}

// fixLanguages re-runs chunks whose language detection is not trustworthy
// (short, or starting over someone else's voice) when Whisper picked a
// language other than the speaker's usual one: Whisper would otherwise
// *translate* them. The speaker's language comes from their reliable
// chunks; failing that, from the whole meeting.
func (a *asr) fixLanguages(rs []*chunkResult) error {
	bySpeaker := map[meeting.SpeakerID]map[string]time.Duration{}
	all := map[string]time.Duration{}
	for _, r := range rs {
		if !r.reliable || len(r.pieces) == 0 {
			continue
		}
		if bySpeaker[r.Speaker] == nil {
			bySpeaker[r.Speaker] = map[string]time.Duration{}
		}
		bySpeaker[r.Speaker][r.lang] += r.Speech
		all[r.lang] += r.Speech
	}
	for _, r := range rs {
		if r.reliable {
			continue
		}
		want := dominant(bySpeaker[r.Speaker], 0.6)
		if want == "" {
			want = dominant(all, 0.6)
		}
		if want == "" || want == r.lang {
			continue
		}
		if err := a.transcribe(r, want); err != nil {
			return err
		}
	}
	return nil
}

// dominant returns the language holding at least share of the time.
func dominant(m map[string]time.Duration, share float64) string {
	var sum time.Duration
	l, d := "", time.Duration(0)
	for k, v := range m {
		sum += v
		if v > d || (v == d && k < l) {
			l, d = k, v
		}
	}
	if sum == 0 || float64(d) < share*float64(sum) {
		return ""
	}
	return l
}

// lowConfidence flags segments Whisper itself doubts: very low mean token
// probability, or likely silence with mediocre tokens.
func lowConfidence(s whisper.Segment) bool {
	if len(s.Tokens) == 0 {
		return false
	}
	var sum float32
	for _, t := range s.Tokens {
		sum += t.P
	}
	avg := sum / float32(len(s.Tokens))
	return avg < 0.3 || (s.NoSpeechProb > 0.6 && avg < 0.55)
}

func dominantLang(ps []piece) string {
	m := map[string]time.Duration{}
	for _, p := range ps {
		if p.Lang != "" {
			m[p.Lang] += p.End - p.Start
		}
	}
	return dominant(m, 0)
}

func speech(v *whisper.VAD, pcm []float32) ([]turn, error) {
	if len(pcm) < meeting.SampleRate/10 {
		return nil, nil
	}
	iv, err := v.Speech(pcm, whisper.VADParams{
		Threshold:  0.5,
		MinSpeech:  200 * time.Millisecond,
		MinSilence: 300 * time.Millisecond,
		SpeechPad:  100 * time.Millisecond,
	})
	if err != nil {
		return nil, err
	}
	out := make([]turn, len(iv))
	for i, x := range iv {
		out[i] = turn{Start: x.Start, End: x.End}
	}
	return out, nil
}

func total(ts []turn) time.Duration {
	var d time.Duration
	for _, t := range ts {
		d += t.End - t.Start
	}
	return d
}

func dur(samples int) time.Duration {
	return time.Duration(samples) * time.Second / meeting.SampleRate
}

func sampleIdx(d time.Duration, n int) int {
	i := int(d * meeting.SampleRate / time.Second)
	return min(max(i, 0), n)
}

// aheadsFor picks the DTW alignment heads for a model file (SW_DTW=0
// disables DTW).
func aheadsFor(model string) int {
	if os.Getenv("SW_DTW") == "0" {
		return whisper.AheadsNone
	}
	m := strings.ToLower(filepath.Base(model))
	switch {
	case strings.Contains(m, "large-v3-turbo"):
		return whisper.AheadsLargeV3Turbo
	case strings.Contains(m, "large-v3"):
		return whisper.AheadsLargeV3
	case strings.Contains(m, "medium") && !strings.Contains(m, ".en"):
		return whisper.AheadsMedium
	case strings.Contains(m, "small") && !strings.Contains(m, ".en"):
		return whisper.AheadsSmall
	case strings.Contains(m, "base") && !strings.Contains(m, ".en"):
		return whisper.AheadsBase
	}
	return whisper.AheadsNTopMost
}
