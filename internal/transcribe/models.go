package transcribe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Model is one downloadable model file.
type Model struct {
	File    string // file name in ModelsDir
	Kind    string // "asr", "vad", "segmentation", "embedding"
	Title   string // human name, e.g. "whisper large-v3-turbo q5_0"
	URL     string // pinned revision
	SHA256  string
	Size    int64
	License string
}

// Pinned Hugging Face revisions (so a file never changes under a hash).
const (
	hfWhisper = "https://huggingface.co/ggerganov/whisper.cpp/resolve/5359861c739e955e79d9a303bcbc70fb988958b1/"
	hfVAD     = "https://huggingface.co/ggml-org/whisper-vad/resolve/9ffd54a1e1ee413ddf265af9913beaf518d1639b/"
	hfSeg     = "https://huggingface.co/csukuangfj/sherpa-onnx-pyannote-segmentation-3-0/resolve/9403a6902bb58e3d5ae8c7e77c3422de279db2e0/"
	hfEmb     = "https://huggingface.co/csukuangfj/speaker-embedding-models/resolve/a8055d6daef723a6a4ecf4de233708575bf4994f/"
)

// Catalog lists every model Sourdine knows. ASR alternatives are listed so
// Options.Model can pick them; only the defaults are fetched by EnsureModels.
var Catalog = []Model{
	{File: "ggml-large-v3-turbo-q5_0.bin", Kind: "asr", Title: "whisper large-v3-turbo q5_0",
		URL: hfWhisper + "ggml-large-v3-turbo-q5_0.bin", Size: 574041195,
		SHA256:  "394221709cd5ad1f40c46e6031ca61bce88931e6e088c188294c6d5a55ffa7e2",
		License: "MIT (OpenAI Whisper weights)"},
	{File: "ggml-small-q5_1.bin", Kind: "asr", Title: "whisper small q5_1",
		URL: hfWhisper + "ggml-small-q5_1.bin", Size: 190085487,
		SHA256:  "ae85e4a935d7a567bd102fe55afc16bb595bdb618e11b2fc7591bc08120411bb",
		License: "MIT (OpenAI Whisper weights)"},
	{File: "ggml-base-q5_1.bin", Kind: "asr", Title: "whisper base q5_1",
		URL: hfWhisper + "ggml-base-q5_1.bin", Size: 59707625,
		SHA256:  "422f1ae452ade6f30a004d7e5c6a43195e4433bc370bf23fac9cc591f01a8898",
		License: "MIT (OpenAI Whisper weights)"},
	{File: "ggml-silero-v6.2.0.bin", Kind: "vad", Title: "Silero VAD v6.2.0",
		URL: hfVAD + "ggml-silero-v6.2.0.bin", Size: 885098,
		SHA256:  "2aa269b785eeb53a82983a20501ddf7c1d9c48e33ab63a41391ac6c9f7fb6987",
		License: "MIT (snakers4/silero-vad)"},
	{File: "pyannote-segmentation-3.0.onnx", Kind: "segmentation", Title: "pyannote segmentation-3.0",
		URL: hfSeg + "model.onnx", Size: 5992913,
		SHA256:  "220ad67ca923bef2fa91f2390c786097bf305bceb5e261d4af67b38e938e1079",
		License: "MIT (pyannote/segmentation-3.0, CNRS)"},
	{File: "3dspeaker_campplus_sv_en_voxceleb_16k.onnx", Kind: "embedding", Title: "3D-Speaker CAM++ (VoxCeleb)",
		URL: hfEmb + "3dspeaker_speech_campplus_sv_en_voxceleb_16k.onnx", Size: 29596979,
		SHA256:  "98daf9bcf1c8abf3db374fec4c27a5eda7c58705bb3f180d057b085a72a88bb5",
		License: "Apache-2.0 (modelscope/3D-Speaker)"},
}

// Default model files.
const (
	DefaultModel        = "ggml-large-v3-turbo-q5_0.bin"
	DefaultVADModel     = "ggml-silero-v6.2.0.bin"
	DefaultSegModel     = "pyannote-segmentation-3.0.onnx"
	DefaultEmbedModel   = "3dspeaker_campplus_sv_en_voxceleb_16k.onnx"
	modelsDirEnv        = "SOURDINE_MODELS"
	downloadChunkReport = 1 << 20
)

// FindModel returns the catalog entry for a file name.
func FindModel(file string) (Model, bool) {
	for _, m := range Catalog {
		if m.File == file {
			return m, true
		}
	}
	return Model{}, false
}

// ModelsDir is ~/Library/Application Support/Sourdine/models (or
// $SOURDINE_MODELS).
func ModelsDir() string {
	if d := os.Getenv(modelsDirEnv); d != "" {
		return d
	}
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "Sourdine", "models")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Library", "Application Support", "Sourdine", "models")
}

// required returns the models a run with opts needs.
func required(opts Options) []Model {
	names := []string{opts.Model, DefaultVADModel, DefaultSegModel, DefaultEmbedModel}
	var out []Model
	for _, n := range names {
		if m, ok := FindModel(n); ok {
			out = append(out, m)
		}
	}
	return out
}

func present(dir string, m Model) bool {
	st, err := os.Stat(filepath.Join(dir, m.File))
	return err == nil && st.Size() == m.Size
}

// ModelsReady reports whether the default models are on disk (size check;
// hashes are verified when downloading).
func ModelsReady() bool { return modelsReady(Options{}.withDefaults()) }

func modelsReady(opts Options) bool {
	if _, ok := FindModel(opts.Model); !ok {
		// custom model file: just needs to exist
		if _, err := os.Stat(opts.modelPath()); err != nil {
			return false
		}
	}
	for _, m := range required(opts) {
		if !present(opts.ModelsDir, m) {
			return false
		}
	}
	return true
}

// EnsureModels downloads the default models that are missing. progress
// (may be nil) gets the file being fetched and the overall fraction 0..1.
// Downloads resume after an interruption (*.part files) and are checked
// against their sha256 before use.
func EnsureModels(ctx context.Context, progress func(stage string, frac float64)) error {
	return EnsureModelsFor(ctx, Options{}, progress)
}

// EnsureModelsFor is EnsureModels for the models opts needs.
func EnsureModelsFor(ctx context.Context, opts Options, progress func(stage string, frac float64)) error {
	opts = opts.withDefaults()
	if progress == nil {
		progress = func(string, float64) {}
	}
	var total, done int64
	var todo []Model
	for _, m := range required(opts) {
		total += m.Size
		if present(opts.ModelsDir, m) {
			done += m.Size
		} else {
			todo = append(todo, m)
		}
	}
	if len(todo) == 0 {
		progress("models ready", 1)
		return nil
	}
	if err := os.MkdirAll(opts.ModelsDir, 0o755); err != nil {
		return err
	}
	for _, m := range todo {
		base := done
		err := Download(ctx, m, opts.ModelsDir, func(got, _ int64) {
			progress("download "+m.Title, float64(base+got)/float64(total))
		})
		if err != nil {
			return fmt.Errorf("download %s: %w", m.File, err)
		}
		done += m.Size
	}
	progress("models ready", 1)
	return nil
}

// httpClient has no overall timeout (files are big) but fails on stalls
// through the request context.
var httpClient = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	ResponseHeaderTimeout: 30 * time.Second,
	IdleConnTimeout:       30 * time.Second,
}}

// Download fetches m into dir/m.File, resuming dir/m.File.part if present,
// and verifies its sha256. progress(got, total) may be nil.
func Download(ctx context.Context, m Model, dir string, progress func(got, total int64)) error {
	if progress == nil {
		progress = func(int64, int64) {}
	}
	dst := filepath.Join(dir, m.File)
	part := dst + ".part"
	var have int64
	if st, err := os.Stat(part); err == nil {
		have = st.Size()
		if m.Size > 0 && have > m.Size {
			os.Remove(part)
			have = 0
		}
	}
	if m.Size == 0 || have < m.Size {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.URL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "Sourdine-model-fetch")
		if have > 0 {
			req.Header.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		flags := os.O_CREATE | os.O_WRONLY
		switch resp.StatusCode {
		case http.StatusPartialContent:
			flags |= os.O_APPEND
		case http.StatusOK:
			flags |= os.O_TRUNC
			have = 0
		case http.StatusRequestedRangeNotSatisfiable:
			// part is probably complete; fall through to the hash check
			flags = 0
		default:
			return fmt.Errorf("HTTP %s", resp.Status)
		}
		if flags != 0 {
			f, err := os.OpenFile(part, flags, 0o644)
			if err != nil {
				return err
			}
			got := have
			buf := make([]byte, 256<<10)
			next := got + downloadChunkReport
			progress(got, m.Size)
			for {
				n, rerr := resp.Body.Read(buf)
				if n > 0 {
					if _, werr := f.Write(buf[:n]); werr != nil {
						f.Close()
						return werr
					}
					got += int64(n)
					if got >= next {
						progress(got, m.Size)
						next = got + downloadChunkReport
					}
				}
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					f.Close()
					return rerr // keep .part for resume
				}
			}
			if err := f.Close(); err != nil {
				return err
			}
			progress(got, m.Size)
		}
	}
	if m.SHA256 != "" {
		sum, err := fileSHA256(part)
		if err != nil {
			return err
		}
		if sum != m.SHA256 {
			os.Remove(part)
			return fmt.Errorf("sha256 mismatch: got %s want %s", sum, m.SHA256)
		}
	}
	return os.Rename(part, dst)
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ErrModelsMissing is returned by Transcribe when EnsureModels has not run.
var ErrModelsMissing = errors.New("transcribe: models not downloaded (call EnsureModels)")
