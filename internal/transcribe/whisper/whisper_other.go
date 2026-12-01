//go:build !(darwin && arm64)

package whisper

import (
	"context"
	"errors"
	"time"
)

// Supported reports whether this build has a real whisper.cpp.
const Supported = false

var errUnsupported = errors.New("whisper: only built for macOS on Apple silicon")

// ErrAborted is returned when ctx is canceled during decoding.
var ErrAborted = errors.New("whisper: aborted")

type Context struct{}
type Params struct {
	Language        string
	Threads         int
	InitialPrompt   string
	TokenTimestamps bool
	NoSpeechThold   float32
	Fast            bool
	BeamSize        int
	AudioCtx        int
	NoFallback      bool
	MaxTokens       int
}
type Token struct {
	Text   string
	T0, T1 time.Duration
	DTW    time.Duration
	P      float32
}

const (
	AheadsNone = iota
	AheadsNTopMost
	AheadsBase
	AheadsSmall
	AheadsMedium
	AheadsLargeV3
	AheadsLargeV3Turbo
)

func LoadDTW(string, bool, int) (*Context, error) { return nil, errUnsupported }

type Segment struct {
	T0, T1       time.Duration
	Text         string
	NoSpeechProb float32
	Tokens       []Token
}
type Result struct {
	Language string
	Segments []Segment
}
type VAD struct{}
type VADParams struct {
	Threshold          float32
	MinSpeech          time.Duration
	MinSilence         time.Duration
	SpeechPad          time.Duration
	MaxSpeech          time.Duration
	SamplesOverlapSecs float32
}
type Interval struct{ Start, End time.Duration }

func Devices() []string                   { return nil }
func SystemInfo() string                  { return "" }
func Load(string, bool) (*Context, error) { return nil, errUnsupported }
func (c *Context) Close()                 {}
func (c *Context) Transcribe(context.Context, []float32, Params) (*Result, error) {
	return nil, errUnsupported
}
func LoadVAD(string, int) (*VAD, error)                        { return nil, errUnsupported }
func (v *VAD) Close()                                          {}
func (v *VAD) Speech([]float32, VADParams) ([]Interval, error) { return nil, errUnsupported }
