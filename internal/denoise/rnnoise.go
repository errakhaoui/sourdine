package denoise

/*
#cgo CFLAGS: -O3 -w -DUSE_WEIGHTS_FILE -DDISABLE_DEBUG_FLOAT
#cgo CFLAGS: -I${SRCDIR}/../../third_party/rnnoise/include
#cgo CFLAGS: -I${SRCDIR}/../../third_party/rnnoise/glue
#cgo CFLAGS: -I${SRCDIR}/../../third_party/rnnoise/src
#include <stdlib.h>
#include "rnnoise.h"
*/
import "C"

import (
	"embed"
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

// The weights blob is produced by scripts/fetch-model.sh. We embed the whole
// model directory (it always contains README.txt) so the package still builds
// when the blob is missing; NewRNNoise then returns a clear error.
//
//go:embed model
var modelFS embed.FS

const weightsPath = "model/rnnoise_weights.bin"

// rnnoiseDelay is RNNoise's own algorithmic delay: its output frame is the
// input from two calls earlier (one frame of window overlap + one frame of
// look-ahead used by the pitch filter). Measured in TestRNNoiseDelay.
const rnnoiseDelay = 2 * FrameSize

// The C model points into the weights for its whole life, so the weights live
// in C memory (Go memory may not be kept by C) and are shared by all
// processors. They are loaded once and never freed (a few MB).
var (
	modelOnce sync.Once
	model     *C.RNNModel
	modelErr  error
)

func loadModel() (*C.RNNModel, error) {
	modelOnce.Do(func() {
		blob, err := modelFS.ReadFile(weightsPath)
		if err != nil || len(blob) == 0 {
			modelErr = errors.New("denoise: RNNoise weights missing, run scripts/fetch-model.sh")
			return
		}
		model, modelErr = modelFromBlob(blob)
	})
	return model, modelErr
}

// modelFromBlob copies a weights blob into C memory and wraps it as a model.
// The copy is intentionally never freed: the model is process-wide.
func modelFromBlob(blob []byte) (*C.RNNModel, error) {
	p := C.CBytes(blob)
	m := C.rnnoise_model_from_buffer(p, C.int(len(blob)))
	if m == nil {
		C.free(p)
		return nil, errors.New("denoise: rnnoise_model_from_buffer failed")
	}
	return m, nil
}

// rnnoise is a Processor backed by the C library.
type rnnoise struct {
	st   *C.DenoiseState
	cbuf *C.float  // one C allocation: [in 480 | out 480]
	in   []float32 // views over cbuf, so Process never allocates
	out  []float32
}

// NewRNNoise returns a Processor running RNNoise with the embedded weights.
// Each Processor has its own state; the weights are shared.
func NewRNNoise() (Processor, error) {
	m, err := loadModel()
	if err != nil {
		return nil, err
	}
	return newRNNoiseWithModel(m)
}

// newRNNoiseFromBlob builds a Processor from an explicit weights blob (used by
// tests to compare models). The blob's C copy is leaked on purpose.
func newRNNoiseFromBlob(blob []byte) (Processor, error) {
	m, err := modelFromBlob(blob)
	if err != nil {
		return nil, err
	}
	return newRNNoiseWithModel(m)
}

func newRNNoiseWithModel(m *C.RNNModel) (Processor, error) {
	if n := int(C.rnnoise_get_frame_size()); n != FrameSize {
		return nil, fmt.Errorf("denoise: rnnoise frame size %d, want %d", n, FrameSize)
	}
	st := C.rnnoise_create(m)
	if st == nil {
		return nil, errors.New("denoise: rnnoise_create failed (bad weights?)")
	}
	buf := (*C.float)(C.malloc(C.size_t(2 * FrameSize * C.sizeof_float)))
	all := unsafe.Slice((*float32)(unsafe.Pointer(buf)), 2*FrameSize)
	return &rnnoise{st: st, cbuf: buf, in: all[:FrameSize], out: all[FrameSize:]}, nil
}

// Process implements Processor. RNNoise works on samples in int16 range, so
// we scale by 32768 on the way in and by 1/32768 on the way out (clamped to
// [-1, 1]). No allocation: the C buffers are reused.
func (r *rnnoise) Process(out, in []float32) float32 {
	in = in[:FrameSize]
	out = out[:FrameSize]
	dst := r.in[:FrameSize]
	for i, v := range in {
		dst[i] = v * 32768
	}
	vad := C.rnnoise_process_frame(r.st, (*C.float)(unsafe.Pointer(&r.out[0])), r.cbuf)
	src := r.out[:FrameSize]
	for i, v := range src {
		v *= 1.0 / 32768
		if v > 1 {
			v = 1
		} else if v < -1 {
			v = -1
		}
		out[i] = v
	}
	return float32(vad)
}

// DelaySamples reports RNNoise's algorithmic delay (see delayer).
func (r *rnnoise) DelaySamples() int { return rnnoiseDelay }

// Close implements Processor.
func (r *rnnoise) Close() error {
	if r.st != nil {
		C.rnnoise_destroy(r.st)
		C.free(unsafe.Pointer(r.cbuf))
		r.st, r.cbuf, r.in, r.out = nil, nil, nil, nil
	}
	return nil
}
