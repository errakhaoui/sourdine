// Package eval measures how well a denoiser removes noise from speech.
//
// It holds everything needed for an offline quality report, using only the
// Go standard library: a WAV reader/writer, a synthetic speech corpus made
// with macOS `say`, deterministic noise generators, a mixer, objective
// metrics (SNR, segmental SNR, SI-SDR, noise attenuation, speech level,
// log-spectral distance, STOI) and a report writer. See docs/eval.md.
package eval

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

// SampleRate is the sample rate used everywhere in the evaluation (48 kHz,
// the only rate the denoiser accepts).
const SampleRate = 48000

const (
	wavFormatPCM        = 1
	wavFormatFloat      = 3
	wavFormatExtensible = 0xFFFE
)

// ReadWAV reads a RIFF/WAVE file and returns its samples as mono float32 in
// [-1, 1] plus the sample rate. Multi-channel files are averaged to mono.
// Supported encodings: PCM 8/16/24/32-bit and IEEE float 32/64-bit,
// including WAVE_FORMAT_EXTENSIBLE. Unknown chunks (LIST, FLLR, ...) are
// skipped.
func ReadWAV(path string) ([]float32, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	return DecodeWAV(bufio.NewReader(f))
}

// DecodeWAV is ReadWAV for an io.Reader. A truncated data chunk is accepted
// (whatever complete frames were read are returned).
func DecodeWAV(r io.Reader) ([]float32, int, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, 0, fmt.Errorf("wav: header: %w", err)
	}
	if string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return nil, 0, errors.New("wav: not a RIFF/WAVE file")
	}
	var (
		format, channels, bits uint16
		rate                   uint32
		haveFmt                bool
	)
	for {
		var ch [8]byte
		if _, err := io.ReadFull(r, ch[:]); err != nil {
			return nil, 0, errors.New("wav: no data chunk")
		}
		id := string(ch[0:4])
		size := binary.LittleEndian.Uint32(ch[4:8])
		switch id {
		case "fmt ":
			buf := make([]byte, size)
			if _, err := io.ReadFull(r, buf); err != nil {
				return nil, 0, fmt.Errorf("wav: fmt chunk: %w", err)
			}
			if size < 16 {
				return nil, 0, errors.New("wav: fmt chunk too small")
			}
			format = binary.LittleEndian.Uint16(buf[0:2])
			channels = binary.LittleEndian.Uint16(buf[2:4])
			rate = binary.LittleEndian.Uint32(buf[4:8])
			bits = binary.LittleEndian.Uint16(buf[14:16])
			if format == wavFormatExtensible {
				if size < 26 {
					return nil, 0, errors.New("wav: extensible fmt chunk too small")
				}
				// First two bytes of the SubFormat GUID hold the format code.
				format = binary.LittleEndian.Uint16(buf[24:26])
			}
			haveFmt = true
			if size%2 == 1 {
				io.CopyN(io.Discard, r, 1)
			}
		case "data":
			if !haveFmt {
				return nil, 0, errors.New("wav: data before fmt chunk")
			}
			return decodeSamples(io.LimitReader(r, int64(size)), format, channels, bits, int(rate))
		default:
			skip := int64(size) + int64(size%2)
			if _, err := io.CopyN(io.Discard, r, skip); err != nil {
				return nil, 0, fmt.Errorf("wav: skipping %q: %w", id, err)
			}
		}
	}
}

func decodeSamples(r io.Reader, format, channels, bits uint16, rate int) ([]float32, int, error) {
	if channels == 0 {
		return nil, 0, errors.New("wav: zero channels")
	}
	bps := int(bits) / 8
	var conv func(b []byte) float64
	switch {
	case format == wavFormatPCM && bits == 8:
		conv = func(b []byte) float64 { return (float64(b[0]) - 128) / 128 }
	case format == wavFormatPCM && bits == 16:
		conv = func(b []byte) float64 { return float64(int16(binary.LittleEndian.Uint16(b))) / 32768 }
	case format == wavFormatPCM && bits == 24:
		conv = func(b []byte) float64 {
			v := int32(uint32(b[0])<<8|uint32(b[1])<<16|uint32(b[2])<<24) >> 8
			return float64(v) / 8388608
		}
	case format == wavFormatPCM && bits == 32:
		conv = func(b []byte) float64 { return float64(int32(binary.LittleEndian.Uint32(b))) / 2147483648 }
	case format == wavFormatFloat && bits == 32:
		conv = func(b []byte) float64 { return float64(math.Float32frombits(binary.LittleEndian.Uint32(b))) }
	case format == wavFormatFloat && bits == 64:
		conv = func(b []byte) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(b)) }
	default:
		return nil, 0, fmt.Errorf("wav: unsupported format %d with %d bits", format, bits)
	}
	data, err := io.ReadAll(r)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, err
	}
	frame := bps * int(channels)
	n := len(data) / frame
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		var sum float64
		for c := 0; c < int(channels); c++ {
			off := i*frame + c*bps
			sum += conv(data[off : off+bps])
		}
		out[i] = float32(sum / float64(channels))
	}
	return out, rate, nil
}

// WriteWAV writes mono samples as 16-bit PCM (asFloat false) or 32-bit
// IEEE float (asFloat true). Values are clipped to [-1, 1] for PCM.
// Parent directories are created.
func WriteWAV(path string, samples []float32, rate int, asFloat bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	if err := EncodeWAV(w, samples, rate, asFloat); err != nil {
		f.Close()
		return err
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// EncodeWAV is WriteWAV for an io.Writer.
func EncodeWAV(w io.Writer, samples []float32, rate int, asFloat bool) error {
	bits, format := uint16(16), uint16(wavFormatPCM)
	if asFloat {
		bits, format = 32, wavFormatFloat
	}
	bps := uint32(bits / 8)
	dataSize := uint32(len(samples)) * bps
	hdr := make([]byte, 44)
	copy(hdr[0:], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:], 36+dataSize)
	copy(hdr[8:], "WAVE")
	copy(hdr[12:], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:], 16)
	binary.LittleEndian.PutUint16(hdr[20:], format)
	binary.LittleEndian.PutUint16(hdr[22:], 1)
	binary.LittleEndian.PutUint32(hdr[24:], uint32(rate))
	binary.LittleEndian.PutUint32(hdr[28:], uint32(rate)*bps)
	binary.LittleEndian.PutUint16(hdr[32:], uint16(bps))
	binary.LittleEndian.PutUint16(hdr[34:], bits)
	copy(hdr[36:], "data")
	binary.LittleEndian.PutUint32(hdr[40:], dataSize)
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	buf := make([]byte, int(bps)*len(samples))
	for i, s := range samples {
		if asFloat {
			binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(s))
			continue
		}
		v := math.Round(float64(s) * 32767)
		v = math.Max(-32768, math.Min(32767, v))
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(int16(v)))
	}
	_, err := w.Write(buf)
	return err
}
