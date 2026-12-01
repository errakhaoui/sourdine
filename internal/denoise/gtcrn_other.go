//go:build !darwin

package denoise

// The narrowband model runs on sherpa-onnx / ONNX Runtime, which exist for
// Windows and Linux too (sherpa-onnx-go-windows / -linux); until those are
// wired, other platforms fall back to RNNoise (see ForInput).
func newGTCRN() (nbModel, error) { return nil, ErrNoNarrowband }

func newDPDFNet(string) (nbModel, error) { return nil, ErrNoNarrowband }
