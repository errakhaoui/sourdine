package meetrec

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"time"
)

// WAV files: 16-bit PCM, mono, canonical 44-byte header.
//
// Crash safety: the two size fields of the header are rewritten every
// headerEvery while recording, so after a crash the file is still a valid
// WAV holding everything but the last second at most. RepairWAV fixes the
// sizes from the real file length.

const wavHeaderSize = 44

// headerEvery is how often the header sizes are rewritten (var for tests).
var headerEvery = time.Second

type wavWriter struct {
	f       *os.File
	rate    int
	n       int64 // samples written
	lastHdr time.Time
	buf     []byte
	err     error // first write error (sticky)
}

func wavHeader(rate int, samples int64) []byte {
	h := make([]byte, wavHeaderSize)
	data := uint32(min(samples*2, math.MaxUint32-36))
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], 36+data)
	copy(h[8:], "WAVE")
	copy(h[12:], "fmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1) // PCM
	binary.LittleEndian.PutUint16(h[22:], 1) // mono
	binary.LittleEndian.PutUint32(h[24:], uint32(rate))
	binary.LittleEndian.PutUint32(h[28:], uint32(rate*2))
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], data)
	return h
}

// createWAV creates (or truncates) path with an empty, valid WAV.
func createWAV(path string, rate int) (*wavWriter, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(wavHeader(rate, 0)); err != nil {
		f.Close()
		return nil, err
	}
	return &wavWriter{f: f, rate: rate, lastHdr: time.Now()}, nil
}

// Samples is the number of samples written so far.
func (w *wavWriter) Samples() int64 { return w.n }

// WriteFloat converts [-1, 1] floats to s16 and appends them.
func (w *wavWriter) WriteFloat(p []float32) error {
	if w.err != nil {
		return w.err
	}
	need := 2 * len(p)
	if cap(w.buf) < need {
		w.buf = make([]byte, need)
	}
	b := w.buf[:need]
	for i, v := range p {
		x := float64(v) * 32767
		switch {
		case x > 32767:
			x = 32767
		case x < -32768:
			x = -32768
		case x != x: // NaN
			x = 0
		}
		binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(math.Round(x))))
	}
	return w.write(b, int64(len(p)))
}

// WriteSilence appends n zero samples.
func (w *wavWriter) WriteSilence(n int64) error {
	if w.err != nil {
		return w.err
	}
	const chunk = 16000
	if cap(w.buf) < 2*chunk {
		w.buf = make([]byte, 2*chunk)
	}
	for n > 0 {
		k := min(n, chunk)
		b := w.buf[:2*k]
		clear(b)
		if err := w.write(b, k); err != nil {
			return err
		}
		n -= k
	}
	return nil
}

func (w *wavWriter) write(b []byte, samples int64) error {
	if _, err := w.f.Write(b); err != nil {
		w.err = err
		return err
	}
	w.n += samples
	if time.Since(w.lastHdr) >= headerEvery {
		return w.Flush()
	}
	return nil
}

// Flush rewrites the header sizes for what has been written so far.
func (w *wavWriter) Flush() error {
	w.lastHdr = time.Now()
	if _, err := w.f.WriteAt(wavHeader(w.rate, w.n)[:wavHeaderSize], 0); err != nil {
		if w.err == nil {
			w.err = err
		}
		return err
	}
	return w.err
}

// Close finalizes the header, syncs and closes the file.
func (w *wavWriter) Close() error {
	err := w.Flush()
	if e := w.f.Sync(); err == nil {
		err = e
	}
	if e := w.f.Close(); err == nil {
		err = e
	}
	return err
}

// RepairWAV fixes the header sizes of a WAV written by this package after
// a crash (the last second may not be counted in the header). Harmless on
// a good file.
func RepairWAV(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	h := make([]byte, wavHeaderSize)
	if _, err := io.ReadFull(f, h); err != nil {
		return fmt.Errorf("meetrec: %s: %w", path, err)
	}
	if string(h[0:4]) != "RIFF" || string(h[8:12]) != "WAVE" || string(h[36:40]) != "data" {
		return fmt.Errorf("meetrec: %s: not a WAV written by Sourdine", path)
	}
	st, err := f.Stat()
	if err != nil {
		return err
	}
	samples := (st.Size() - wavHeaderSize) / 2
	rate := int(binary.LittleEndian.Uint32(h[24:]))
	if _, err := f.WriteAt(wavHeader(rate, samples), 0); err != nil {
		return err
	}
	return f.Sync()
}

// ReadWAV reads a 16-bit mono PCM WAV into floats in [-1, 1). For the
// data chunk it trusts the file length over the header (crash-safe).
func ReadWAV(path string) (samples []float32, rate int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, 0, errors.New("meetrec: not a WAV file")
	}
	var pcm []byte
	gotFmt := false
	for off := 12; off+8 <= len(data); {
		id := string(data[off : off+4])
		size := int(binary.LittleEndian.Uint32(data[off+4:]))
		body := data[off+8:]
		switch id {
		case "fmt ":
			if len(body) < 16 {
				return nil, 0, errors.New("meetrec: short fmt chunk")
			}
			if binary.LittleEndian.Uint16(body[0:]) != 1 || binary.LittleEndian.Uint16(body[2:]) != 1 || binary.LittleEndian.Uint16(body[14:]) != 16 {
				return nil, 0, errors.New("meetrec: not 16-bit mono PCM")
			}
			rate = int(binary.LittleEndian.Uint32(body[4:]))
			gotFmt = true
		case "data":
			pcm = body // to the end of the file: the header may lag after a crash
		}
		if id == "data" {
			break
		}
		off += 8 + size + size&1
	}
	if !gotFmt || pcm == nil {
		return nil, 0, errors.New("meetrec: WAV without fmt or data chunk")
	}
	samples = make([]float32, len(pcm)/2)
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
	}
	return samples, rate, nil
}
