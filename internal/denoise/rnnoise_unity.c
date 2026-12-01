// Unity build of the vendored RNNoise sources (third_party/rnnoise, BSD-3).
// cgo compiles every .c file of this package with the #cgo flags declared in
// rnnoise.go, so this single file pulls in the whole C library.
//
// The 78 MB weights file is NOT compiled here: we build with USE_WEIGHTS_FILE
// and load the weights at run time from an embedded binary blob (see
// scripts/fetch-model.sh). glue/rnnoise_data_init.c only holds init_rnnoise().
#include "../../third_party/rnnoise/src/denoise.c"
#include "../../third_party/rnnoise/src/rnn.c"
#include "../../third_party/rnnoise/src/pitch.c"
#include "../../third_party/rnnoise/src/kiss_fft.c"
#include "../../third_party/rnnoise/src/celt_lpc.c"
#include "../../third_party/rnnoise/src/nnet.c"
#include "../../third_party/rnnoise/src/nnet_default.c"
#include "../../third_party/rnnoise/src/parse_lpcnet_weights.c"
#include "../../third_party/rnnoise/src/rnnoise_tables.c"
#include "../../third_party/rnnoise/glue/rnnoise_data_init.c"
