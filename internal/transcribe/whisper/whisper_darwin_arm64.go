// Package whisper is a small cgo binding to the vendored whisper.cpp
// (third_party/whisper.cpp, MIT). The whole library (whisper + ggml CPU +
// ggml Metal with an embedded Metal library) is compiled by `go build`
// through the w_*.c/.cpp/.m wrappers in this directory: no cmake, no Xcode.
//
// Keep this package small and stable: any change to a .go file here makes
// cgo recompile all of ggml (~1 min).
package whisper

/*
#cgo CPPFLAGS: -I${SRCDIR}/../../../third_party/whisper.cpp/include -I${SRCDIR}/../../../third_party/whisper.cpp/src
#cgo CPPFLAGS: -I${SRCDIR}/../../../third_party/whisper.cpp/ggml/include -I${SRCDIR}/../../../third_party/whisper.cpp/ggml/src
#cgo CPPFLAGS: -I${SRCDIR}/../../../third_party/whisper.cpp/ggml/src/ggml-cpu
#cgo CPPFLAGS: -DNDEBUG -DGGML_SCHED_MAX_COPIES=4 -D_DARWIN_C_SOURCE -D_XOPEN_SOURCE=600
#cgo CPPFLAGS: -DGGML_USE_CPU -DGGML_USE_METAL -DGGML_METAL_EMBED_LIBRARY -DGGML_USE_CPU_REPACK
#cgo CPPFLAGS: -DGGML_USE_ACCELERATE -DACCELERATE_NEW_LAPACK -DACCELERATE_LAPACK_ILP64
#cgo CFLAGS: -O3 -std=gnu11 -w
#cgo CXXFLAGS: -O3 -std=gnu++17 -w
#cgo LDFLAGS: -framework Accelerate -framework Foundation -framework Metal -framework MetalKit

#include <stdlib.h>
#include <stdio.h>
#include <stdbool.h>
#include "whisper.h"
#include "ggml-backend.h"

static int sw_log_enabled = 0;
static void sw_log_cb(enum ggml_log_level level, const char * text, void * ud) {
	if (sw_log_enabled) fputs(text, stderr);
}
static void sw_set_log(int on) {
	sw_log_enabled = on;
	whisper_log_set(sw_log_cb, NULL);
}
static bool sw_abort_cb(void * ud) {
	return __atomic_load_n((int *)ud, __ATOMIC_RELAXED) != 0;
}
static void sw_set_abort(struct whisper_full_params * p, int * flag) {
	p->abort_callback = sw_abort_cb;
	p->abort_callback_user_data = flag;
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// Supported reports whether this build has a real whisper.cpp.
const Supported = true

var logOnce sync.Once

func initLog() {
	logOnce.Do(func() {
		on := 0
		if os.Getenv("SOURDINE_WHISPER_LOG") != "" {
			on = 1
		}
		C.sw_set_log(C.int(on))
	})
}

// Devices lists the ggml compute devices, e.g. "MTL0 (Apple M1 Pro)", "CPU (...)".
func Devices() []string {
	initLog()
	n := int(C.ggml_backend_dev_count())
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		d := C.ggml_backend_dev_get(C.size_t(i))
		out = append(out, fmt.Sprintf("%s (%s)", C.GoString(C.ggml_backend_dev_name(d)), C.GoString(C.ggml_backend_dev_description(d))))
	}
	return out
}

// SystemInfo is whisper_print_system_info (CPU features).
func SystemInfo() string { return C.GoString(C.whisper_print_system_info()) }

// Context is a loaded whisper model. Not safe for concurrent Transcribe calls.
type Context struct {
	mu  sync.Mutex
	c   *C.struct_whisper_context
	dtw bool
}

// Alignment-head presets for DTW token timestamps (see LoadDTW).
const (
	AheadsNone         = int(C.WHISPER_AHEADS_NONE)
	AheadsNTopMost     = int(C.WHISPER_AHEADS_N_TOP_MOST)
	AheadsBase         = int(C.WHISPER_AHEADS_BASE)
	AheadsSmall        = int(C.WHISPER_AHEADS_SMALL)
	AheadsMedium       = int(C.WHISPER_AHEADS_MEDIUM)
	AheadsLargeV3      = int(C.WHISPER_AHEADS_LARGE_V3)
	AheadsLargeV3Turbo = int(C.WHISPER_AHEADS_LARGE_V3_TURBO)
)

// Load reads a ggml model file. useGPU selects Metal when available.
func Load(path string, useGPU bool) (*Context, error) { return LoadDTW(path, useGPU, AheadsNone) }

// LoadDTW is Load with DTW token timestamps (Token.DTW): word times
// aligned on the model's cross-attention, much more precise than the
// default heuristic. DTW needs flash attention off (a bit slower).
func LoadDTW(path string, useGPU bool, aheads int) (*Context, error) {
	initLog()
	cp := C.whisper_context_default_params()
	cp.use_gpu = C.bool(useGPU)
	cp.flash_attn = C.bool(useGPU && aheads == AheadsNone)
	if aheads != AheadsNone {
		cp.dtw_token_timestamps = true
		cp.dtw_aheads_preset = C.enum_whisper_alignment_heads_preset(aheads)
		cp.dtw_n_top = 2
	}
	cs := C.CString(path)
	defer C.free(unsafe.Pointer(cs))
	c := C.whisper_init_from_file_with_params(cs, cp)
	if c == nil {
		return nil, fmt.Errorf("whisper: cannot load model %s", path)
	}
	return &Context{c: c, dtw: aheads != AheadsNone}, nil
}

// Close frees the model.
func (c *Context) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.c != nil {
		C.whisper_free(c.c)
		c.c = nil
	}
}

// Params controls one Transcribe call.
type Params struct {
	Language      string // "" or "auto" = detect
	Threads       int    // 0 = default
	InitialPrompt string
	// TokenTimestamps computes per-token times (Token.T0/T1).
	TokenTimestamps bool
	// NoSpeechThold: segments with a higher no-speech probability (and low
	// log-prob) are treated as silence by the decoder. 0 = whisper default.
	NoSpeechThold float32
	// Fast decoding for one short utterance (push-to-talk dictation):
	// greedy instead of beam search, no timestamps, one segment. (A
	// reduced audio context makes turbo models produce garbage: not offered.)
	Fast bool
	// BeamSize > 1 uses beam search with Fast (still no timestamps, one
	// segment). Ignored without Fast (full decoding always uses beam 5).
	BeamSize int
	// AudioCtx overrides the encoder context (0 = full 30 s = 1500). The
	// encoder cost scales with it (~50 per second of audio). Measure quality before using it with turbo models.
	AudioCtx int
	// NoFallback disables the temperature fallback (one decode only).
	NoFallback bool
	// MaxTokens caps the tokens per segment (0 = no cap): stops decoding
	// loops early on short audio.
	MaxTokens int
}

// Token is one decoded token (text tokens only; specials are skipped).
type Token struct {
	Text   string
	T0, T1 time.Duration // only with Params.TokenTimestamps
	DTW    time.Duration // DTW time (LoadDTW + TokenTimestamps), else -1
	P      float32
}

// Segment is one whisper segment; times are relative to the samples given.
type Segment struct {
	T0, T1       time.Duration
	Text         string
	NoSpeechProb float32
	Tokens       []Token
}

// Result of one Transcribe call.
type Result struct {
	Language string // detected or forced, e.g. "fr"
	Segments []Segment
}

// ErrAborted is returned when ctx is canceled during decoding.
var ErrAborted = errors.New("whisper: aborted")

// Transcribe runs whisper_full on 16 kHz mono samples.
func (c *Context) Transcribe(ctx context.Context, samples []float32, p Params) (*Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.c == nil {
		return nil, errors.New("whisper: closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(samples) == 0 {
		return &Result{Language: p.Language}, nil
	}
	var fp C.struct_whisper_full_params
	if p.Fast {
		fp = C.whisper_full_default_params(C.WHISPER_SAMPLING_GREEDY)
		fp.greedy.best_of = 1
		fp.no_timestamps = true
		fp.single_segment = true
		if p.BeamSize > 1 {
			fp.strategy = C.WHISPER_SAMPLING_BEAM_SEARCH
			fp.beam_search.beam_size = C.int(p.BeamSize)
		}
	} else {
		fp = C.whisper_full_default_params(C.WHISPER_SAMPLING_BEAM_SEARCH)
		fp.beam_search.beam_size = 5
	}
	fp.print_progress = false
	fp.print_realtime = false
	fp.print_timestamps = false
	fp.print_special = false
	fp.no_context = true
	fp.suppress_nst = true
	fp.token_timestamps = C.bool(p.TokenTimestamps)
	if p.AudioCtx > 0 {
		fp.audio_ctx = C.int(min(p.AudioCtx, 1500))
	}
	if p.NoFallback {
		fp.temperature_inc = 0
	}
	if p.MaxTokens > 0 {
		fp.max_tokens = C.int(p.MaxTokens)
	}
	if p.Threads > 0 {
		fp.n_threads = C.int(p.Threads)
	}
	if p.NoSpeechThold > 0 {
		fp.no_speech_thold = C.float(p.NoSpeechThold)
	}
	lang := p.Language
	if lang == "" {
		lang = "auto"
	}
	cl := C.CString(lang)
	defer C.free(unsafe.Pointer(cl))
	fp.language = cl
	fp.detect_language = false
	if p.InitialPrompt != "" {
		cpr := C.CString(p.InitialPrompt)
		defer C.free(unsafe.Pointer(cpr))
		fp.initial_prompt = cpr
	}

	flag := (*C.int)(C.calloc(1, C.size_t(unsafe.Sizeof(C.int(0)))))
	defer C.free(unsafe.Pointer(flag))
	C.sw_set_abort(&fp, flag)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			// Atomic store through a plain write is fine for an int flag
			// polled with __atomic_load_n on arm64.
			*flag = 1
		case <-done:
		}
	}()

	rc := C.whisper_full(c.c, fp, (*C.float)(unsafe.Pointer(&samples[0])), C.int(len(samples)))
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rc != 0 {
		return nil, fmt.Errorf("whisper: whisper_full failed (%d)", int(rc))
	}
	res := &Result{Language: C.GoString(C.whisper_lang_str(C.whisper_full_lang_id(c.c)))}
	eot := C.whisper_token_eot(c.c)
	n := int(C.whisper_full_n_segments(c.c))
	for i := 0; i < n; i++ {
		ii := C.int(i)
		s := Segment{
			T0:           cs(C.whisper_full_get_segment_t0(c.c, ii)),
			T1:           cs(C.whisper_full_get_segment_t1(c.c, ii)),
			Text:         C.GoString(C.whisper_full_get_segment_text(c.c, ii)),
			NoSpeechProb: float32(C.whisper_full_get_segment_no_speech_prob(c.c, ii)),
		}
		nt := int(C.whisper_full_n_tokens(c.c, ii))
		for j := 0; j < nt; j++ {
			td := C.whisper_full_get_token_data(c.c, ii, C.int(j))
			if td.id >= eot { // special / timestamp tokens
				continue
			}
			t := Token{Text: C.GoString(C.whisper_full_get_token_text(c.c, ii, C.int(j))), P: float32(td.p), DTW: -1}
			if p.TokenTimestamps {
				t.T0, t.T1 = cs(td.t0), cs(td.t1)
				if td.t_dtw >= 0 && c.dtw {
					t.DTW = cs(td.t_dtw)
				}
			}
			s.Tokens = append(s.Tokens, t)
		}
		s.Text = strings.TrimSpace(s.Text)
		res.Segments = append(res.Segments, s)
	}
	return res, nil
}

func cs(v C.int64_t) time.Duration { return time.Duration(v) * 10 * time.Millisecond }

// VAD is the Silero voice activity detector shipped with whisper.cpp.
type VAD struct {
	mu sync.Mutex
	c  *C.struct_whisper_vad_context
}

// LoadVAD reads a ggml Silero VAD model (e.g. ggml-silero-v6.2.0.bin).
func LoadVAD(path string, threads int) (*VAD, error) {
	initLog()
	p := C.whisper_vad_default_context_params()
	p.use_gpu = false // tiny model: CPU is faster than a GPU round-trip
	if threads > 0 {
		p.n_threads = C.int(threads)
	}
	cp := C.CString(path)
	defer C.free(unsafe.Pointer(cp))
	v := C.whisper_vad_init_from_file_with_params(cp, p)
	if v == nil {
		return nil, fmt.Errorf("whisper: cannot load VAD model %s", path)
	}
	return &VAD{c: v}, nil
}

// Close frees the VAD.
func (v *VAD) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.c != nil {
		C.whisper_vad_free(v.c)
		v.c = nil
	}
}

// VADParams mirrors whisper_vad_params (zero = whisper default).
type VADParams struct {
	Threshold          float32       // speech probability threshold, default 0.5
	MinSpeech          time.Duration // default 250 ms
	MinSilence         time.Duration // default 100 ms
	SpeechPad          time.Duration // default 30 ms
	MaxSpeech          time.Duration // 0 = unlimited
	SamplesOverlapSecs float32
}

// Interval is a stretch of time.
type Interval struct{ Start, End time.Duration }

// Speech returns the speech intervals of 16 kHz mono samples.
func (v *VAD) Speech(samples []float32, vp VADParams) ([]Interval, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.c == nil {
		return nil, errors.New("whisper: VAD closed")
	}
	if len(samples) == 0 {
		return nil, nil
	}
	p := C.whisper_vad_default_params()
	if vp.Threshold > 0 {
		p.threshold = C.float(vp.Threshold)
	}
	if vp.MinSpeech > 0 {
		p.min_speech_duration_ms = C.int(vp.MinSpeech.Milliseconds())
	}
	if vp.MinSilence > 0 {
		p.min_silence_duration_ms = C.int(vp.MinSilence.Milliseconds())
	}
	if vp.SpeechPad > 0 {
		p.speech_pad_ms = C.int(vp.SpeechPad.Milliseconds())
	}
	if vp.MaxSpeech > 0 {
		p.max_speech_duration_s = C.float(vp.MaxSpeech.Seconds())
	}
	if vp.SamplesOverlapSecs > 0 {
		p.samples_overlap = C.float(vp.SamplesOverlapSecs)
	}
	segs := C.whisper_vad_segments_from_samples(v.c, p, (*C.float)(unsafe.Pointer(&samples[0])), C.int(len(samples)))
	if segs == nil {
		return nil, errors.New("whisper: VAD failed")
	}
	defer C.whisper_vad_free_segments(segs)
	n := int(C.whisper_vad_segments_n_segments(segs))
	out := make([]Interval, 0, n)
	for i := 0; i < n; i++ {
		// whisper_vad_segments_get_segment_t0/t1 are in centiseconds.
		t0 := float64(C.whisper_vad_segments_get_segment_t0(segs, C.int(i)))
		t1 := float64(C.whisper_vad_segments_get_segment_t1(segs, C.int(i)))
		out = append(out, Interval{time.Duration(t0 * 10 * float64(time.Millisecond)), time.Duration(t1 * 10 * float64(time.Millisecond))})
	}
	return out, nil
}
