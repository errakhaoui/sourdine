//go:build darwin

package denoise

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	sherpa "github.com/k2-fsa/sherpa-onnx-go-macos"
)

// GTCRN (Rong et al., ICASSP 2024), MIT licence, 48k parameters, 16 kHz.
// Run by sherpa-onnx's streaming speech denoiser on ONNX Runtime (both
// already shipped for transcription). Source:
// https://github.com/k2-fsa/sherpa-onnx/releases/download/speech-enhancement-models/gtcrn_simple.onnx
//
//go:embed nbmodel/gtcrn_simple.onnx
var gtcrnONNX []byte

// GTCRNSHA256 is the sha256 of the embedded model.
const GTCRNSHA256 = "e77603ac0c23dac3227dd2d7135b3a585cbee2679048aecfa886657d3ae1b534"

// gtcrnPrime: GTCRN emits 256 samples each time its 512-sample window
// fills; fed 160 at a time it can be up to 480 samples short.
const gtcrnPrime = 480

var (
	gtcrnPathOnce sync.Once
	gtcrnPath     string
	gtcrnPathErr  error
)

// modelsDir mirrors transcribe.ModelsDir (no import: denoise stays small).
func modelsDir() string {
	if d := os.Getenv("SOURDINE_MODELS"); d != "" {
		return d
	}
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "Sourdine", "models")
	}
	return os.TempDir()
}

// gtcrnFile writes the embedded model to the models directory (sherpa-onnx
// loads models from a path) unless an identical copy is already there.
func gtcrnFile() (string, error) {
	gtcrnPathOnce.Do(func() {
		sum := sha256.Sum256(gtcrnONNX)
		if hex.EncodeToString(sum[:]) != GTCRNSHA256 {
			gtcrnPathErr = errors.New("denoise: embedded GTCRN model is corrupt")
			return
		}
		dir := modelsDir()
		p := filepath.Join(dir, "gtcrn_simple.onnx")
		if b, err := os.ReadFile(p); err == nil {
			if s := sha256.Sum256(b); s == sum {
				gtcrnPath = p
				return
			}
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			gtcrnPathErr = err
			return
		}
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, gtcrnONNX, 0o644); err != nil {
			gtcrnPathErr = err
			return
		}
		if err := os.Rename(tmp, p); err != nil {
			gtcrnPathErr = err
			return
		}
		gtcrnPath = p
	})
	return gtcrnPath, gtcrnPathErr
}

// sherpaModel adapts sherpa-onnx's OnlineSpeechDenoiser to nbModel.
type sherpaModel struct {
	sd    *sherpa.OnlineSpeechDenoiser
	prime int
	lag   int
}

func newGTCRN() (nbModel, error) {
	p, err := gtcrnFile()
	if err != nil {
		return nil, err
	}
	return newSherpaModel(sherpa.OfflineSpeechDenoiserModelConfig{
		Gtcrn: sherpa.OfflineSpeechDenoiserGtcrnModelConfig{Model: p},
	}, gtcrnPrime, 0)
}

// newDPDFNet is used by the model comparison only (latency too high for
// calls: 40 ms of look-ahead inside the model).
func newDPDFNet(path string) (nbModel, error) {
	return newSherpaModel(sherpa.OfflineSpeechDenoiserModelConfig{
		DpdfNet: sherpa.OfflineSpeechDenoiserDpdfNetModelConfig{Model: path},
	}, nbFrame, 640)
}

func newSherpaModel(cfg sherpa.OfflineSpeechDenoiserModelConfig, prime, lag int) (nbModel, error) {
	cfg.NumThreads = 1
	cfg.Provider = "cpu"
	sd := sherpa.NewOnlineSpeechDenoiser(&sherpa.OnlineSpeechDenoiserConfig{Model: cfg})
	if sd == nil {
		return nil, errors.New("denoise: cannot load the narrowband model")
	}
	if r := sd.SampleRate(); r != NarrowRate {
		sherpa.DeleteOnlineSpeechDenoiser(sd)
		return nil, fmt.Errorf("denoise: narrowband model runs at %d Hz, want %d", r, NarrowRate)
	}
	return &sherpaModel{sd: sd, prime: prime, lag: lag}, nil
}

func (s *sherpaModel) Run(in []float32) []float32 {
	return s.sd.Run(in, NarrowRate).Samples
}
func (s *sherpaModel) Prime() int { return s.prime }
func (s *sherpaModel) Lag() int   { return s.lag }
func (s *sherpaModel) Close() error {
	if s.sd != nil {
		sherpa.DeleteOnlineSpeechDenoiser(s.sd)
		s.sd = nil
	}
	return nil
}
