//go:build !(darwin && arm64)

package diarize

import (
	"context"
	"errors"
)

// Supported reports whether diarization is available in this build.
const Supported = false

// Diarize is unavailable on this platform.
func Diarize(context.Context, []float32, Config) ([]Turn, error) {
	return nil, errors.New("diarize: only built for macOS on Apple silicon")
}
