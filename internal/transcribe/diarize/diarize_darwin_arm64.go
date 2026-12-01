package diarize

// Packaging note: sherpa-onnx links two dylibs (libsherpa-onnx-c-api,
// libonnxruntime) with an rpath into the Go module cache. A shipped .app must
// copy them to Contents/Frameworks and run
//   install_name_tool -add_rpath @executable_path/../Frameworks <binary>
// (cgo refuses '@' in LDFLAGS). See docs/transcribe.md.

import (
	"context"
	"errors"
	"os"
	"sort"
	"time"

	sherpa "github.com/k2-fsa/sherpa-onnx-go-macos"
)

// Supported reports whether diarization is available in this build.
const Supported = true

// Diarize returns the speaker turns of 16 kHz mono samples, sorted by start.
// sherpa-onnx cannot be interrupted: on cancel Diarize returns ctx.Err()
// at once and the native work finishes (and is freed) in the background.
func Diarize(ctx context.Context, samples []float32, cfg Config) ([]Turn, error) {
	for _, p := range []string{cfg.SegmentationModel, cfg.EmbeddingModel} {
		if _, err := os.Stat(p); err != nil {
			return nil, err
		}
	}
	if len(samples) == 0 {
		return nil, nil
	}
	th := cfg.Threshold
	if th <= 0 {
		th = DefaultThreshold
	}
	threads := cfg.Threads
	if threads <= 0 {
		threads = 4
	}
	on, off := float32(0.3), float32(0.5)
	if cfg.MinDurationOn > 0 {
		on = float32(cfg.MinDurationOn.Seconds())
	}
	if cfg.MinDurationOff > 0 {
		off = float32(cfg.MinDurationOff.Seconds())
	}
	sc := sherpa.OfflineSpeakerDiarizationConfig{
		Segmentation: sherpa.OfflineSpeakerSegmentationModelConfig{
			Pyannote:   sherpa.OfflineSpeakerSegmentationPyannoteModelConfig{Model: cfg.SegmentationModel},
			NumThreads: threads,
			Provider:   "cpu",
		},
		Embedding: sherpa.SpeakerEmbeddingExtractorConfig{
			Model:      cfg.EmbeddingModel,
			NumThreads: threads,
			Provider:   "cpu",
		},
		Clustering:     sherpa.FastClusteringConfig{NumClusters: cfg.NumSpeakers, Threshold: th},
		MinDurationOn:  on,
		MinDurationOff: off,
	}
	if cfg.NumSpeakers > 0 {
		sc.Clustering.Threshold = 0
	}
	type result struct {
		segs []sherpa.OfflineSpeakerDiarizationSegment
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		sd := sherpa.NewOfflineSpeakerDiarization(&sc)
		if sd == nil {
			ch <- result{err: errors.New("diarize: cannot load models")}
			return
		}
		defer sherpa.DeleteOfflineSpeakerDiarization(sd)
		ch <- result{segs: sd.Process(samples)}
	}()
	var r result
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r = <-ch:
	}
	if r.err != nil {
		return nil, r.err
	}
	turns := make([]Turn, 0, len(r.segs))
	for _, s := range r.segs {
		turns = append(turns, Turn{
			Start:   time.Duration(float64(s.Start) * float64(time.Second)),
			End:     time.Duration(float64(s.End) * float64(time.Second)),
			Speaker: s.Speaker,
		})
	}
	sort.SliceStable(turns, func(i, j int) bool { return turns[i].Start < turns[j].Start })
	turns = Renumber(turns)
	if !cfg.NoRefine && len(turns) > 0 {
		rc := cfg.Refine
		if cfg.NumSpeakers > 0 {
			rc.MergeSim, rc.MinShare = -1, -1
		}
		if emb := embedTurns(samples, turns, cfg.EmbeddingModel, threads); emb != nil {
			turns = Refine(turns, emb, rc)
		}
	}
	return turns, nil
}

// embedTurns computes one speaker embedding per turn (nil on failure).
func embedTurns(samples []float32, turns []Turn, model string, threads int) [][]float32 {
	ex := sherpa.NewSpeakerEmbeddingExtractor(&sherpa.SpeakerEmbeddingExtractorConfig{
		Model: model, NumThreads: threads, Provider: "cpu",
	})
	if ex == nil {
		return nil
	}
	defer sherpa.DeleteSpeakerEmbeddingExtractor(ex)
	const maxLen = 20 * 16000
	out := make([][]float32, len(turns))
	for i, t := range turns {
		a := int(t.Start.Seconds() * 16000)
		b := int(t.End.Seconds() * 16000)
		if b > len(samples) {
			b = len(samples)
		}
		if b-a > maxLen { // centre window of very long turns
			a += (b - a - maxLen) / 2
			b = a + maxLen
		}
		if b-a < 16000/4 {
			continue
		}
		st := ex.CreateStream()
		st.AcceptWaveform(16000, samples[a:b])
		st.InputFinished()
		if ex.IsReady(st) {
			out[i] = ex.Compute(st)
		}
		sherpa.DeleteOnlineStream(st)
	}
	return out
}
