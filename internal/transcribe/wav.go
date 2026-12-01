package transcribe

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"

	"sourdine/internal/meeting"
)

// ReadWAV reads a PCM WAV file (16-bit, 24-bit, 32-bit int or 32-bit float;
// any channel count, any rate) as mono float32 at 16 kHz. A truncated file
// (recorder killed before fixing the header) is read up to EOF.
func ReadWAV(path string) ([]float32, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return DecodeWAV(bufio.NewReaderSize(f, 1<<20))
}

// DecodeWAV is ReadWAV on a stream.
func DecodeWAV(r io.Reader) ([]float32, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, fmt.Errorf("wav: %w", err)
	}
	if string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return nil, errors.New("wav: not a RIFF/WAVE file")
	}
	var (
		format, channels, bits uint16
		rate                   uint32
		gotFmt                 bool
	)
	for {
		var ch [8]byte
		if _, err := io.ReadFull(r, ch[:]); err != nil {
			return nil, errors.New("wav: no data chunk")
		}
		id, size := string(ch[0:4]), binary.LittleEndian.Uint32(ch[4:8])
		switch id {
		case "fmt ":
			b := make([]byte, size)
			if _, err := io.ReadFull(r, b); err != nil || size < 16 {
				return nil, errors.New("wav: bad fmt chunk")
			}
			format = binary.LittleEndian.Uint16(b[0:])
			channels = binary.LittleEndian.Uint16(b[2:])
			rate = binary.LittleEndian.Uint32(b[4:])
			bits = binary.LittleEndian.Uint16(b[14:])
			if format == 0xFFFE && size >= 26 { // WAVE_FORMAT_EXTENSIBLE
				format = binary.LittleEndian.Uint16(b[24:])
			}
			gotFmt = true
			if size&1 == 1 {
				io.CopyN(io.Discard, r, 1)
			}
		case "data":
			if !gotFmt {
				return nil, errors.New("wav: data before fmt")
			}
			var src io.Reader = r
			if size != 0 && size != 0xFFFFFFFF {
				src = io.LimitReader(r, int64(size))
			}
			raw, err := io.ReadAll(src)
			if err != nil {
				return nil, fmt.Errorf("wav: %w", err)
			}
			mono, err := toMono(raw, format, channels, bits)
			if err != nil {
				return nil, err
			}
			return Resample(mono, int(rate), meeting.SampleRate), nil
		default:
			if _, err := io.CopyN(io.Discard, r, int64(size)+int64(size&1)); err != nil {
				return nil, errors.New("wav: no data chunk")
			}
		}
	}
}

func toMono(raw []byte, format, channels, bits uint16) ([]float32, error) {
	if channels == 0 {
		return nil, errors.New("wav: 0 channels")
	}
	bps := int(bits) / 8
	var sample func(b []byte) float32
	switch {
	case format == 1 && bits == 16:
		sample = func(b []byte) float32 { return float32(int16(binary.LittleEndian.Uint16(b))) / 32768 }
	case format == 1 && bits == 24:
		sample = func(b []byte) float32 {
			v := int32(uint32(b[0])<<8|uint32(b[1])<<16|uint32(b[2])<<24) >> 8
			return float32(v) / (1 << 23)
		}
	case format == 1 && bits == 32:
		sample = func(b []byte) float32 { return float32(int32(binary.LittleEndian.Uint32(b))) / (1 << 31) }
	case format == 3 && bits == 32:
		sample = func(b []byte) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b)) }
	default:
		return nil, fmt.Errorf("wav: unsupported format %d/%d-bit", format, bits)
	}
	frame := bps * int(channels)
	n := len(raw) / frame
	out := make([]float32, n)
	inv := 1 / float32(channels)
	for i := 0; i < n; i++ {
		var s float32
		for c := 0; c < int(channels); c++ {
			s += sample(raw[i*frame+c*bps:])
		}
		out[i] = s * inv
	}
	return out, nil
}

// Resample converts between rates with linear interpolation (enough for
// speech recognition; the recorder already writes 16 kHz).
func Resample(in []float32, from, to int) []float32 {
	if from == to || from <= 0 || len(in) == 0 {
		return in
	}
	n := int(int64(len(in)) * int64(to) / int64(from))
	out := make([]float32, n)
	step := float64(from) / float64(to)
	for i := range out {
		x := float64(i) * step
		j := int(x)
		fr := float32(x - float64(j))
		a := in[j]
		b := a
		if j+1 < len(in) {
			b = in[j+1]
		}
		out[i] = a + (b-a)*fr
	}
	return out
}

// WriteWAV writes 16 kHz mono 16-bit PCM (used by the synthetic benchmark).
func WriteWAV(path string, samples []float32) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	n := uint32(len(samples) * 2)
	put := func(v any) { binary.Write(w, binary.LittleEndian, v) }
	w.WriteString("RIFF")
	put(36 + n)
	w.WriteString("WAVEfmt ")
	put(uint32(16))
	put(uint16(1))
	put(uint16(1))
	put(uint32(meeting.SampleRate))
	put(uint32(meeting.SampleRate * 2))
	put(uint16(2))
	put(uint16(16))
	w.WriteString("data")
	put(n)
	buf := make([]byte, 2)
	for _, s := range samples {
		v := math.Round(float64(s) * 32767)
		v = math.Max(-32768, math.Min(32767, v))
		binary.LittleEndian.PutUint16(buf, uint16(int16(v)))
		w.Write(buf)
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
