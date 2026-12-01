package transcribe

import (
	"bytes"
	"encoding/binary"
	"math"
	"path/filepath"
	"testing"
)

func TestWAVRoundTrip(t *testing.T) {
	in := make([]float32, 16000)
	for i := range in {
		in[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/16000))
	}
	p := filepath.Join(t.TempDir(), "a.wav")
	if err := WriteWAV(p, in); err != nil {
		t.Fatal(err)
	}
	out, err := ReadWAV(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in) {
		t.Fatalf("len %d", len(out))
	}
	for i := range in {
		if math.Abs(float64(in[i]-out[i])) > 1e-4 {
			t.Fatalf("sample %d: %v vs %v", i, in[i], out[i])
		}
	}
}

// stereo 48 kHz float with a LIST chunk and a "streaming" data size.
func TestDecodeWAVStereoFloatResample(t *testing.T) {
	var b bytes.Buffer
	n := 4800
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(0))
	b.WriteString("WAVE")
	b.WriteString("LIST")
	binary.Write(&b, binary.LittleEndian, uint32(3))
	b.WriteString("abc\x00") // odd size + pad byte
	b.WriteString("fmt ")
	for _, v := range []any{uint32(16), uint16(3), uint16(2), uint32(48000), uint32(48000 * 8), uint16(8), uint16(32)} {
		binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(0xFFFFFFFF))
	for i := 0; i < n; i++ {
		binary.Write(&b, binary.LittleEndian, float32(0.25))
		binary.Write(&b, binary.LittleEndian, float32(0.75))
	}
	out, err := DecodeWAV(&b)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1600 {
		t.Fatalf("len %d", len(out))
	}
	if math.Abs(float64(out[100])-0.5) > 1e-6 {
		t.Errorf("mono mix %v", out[100])
	}
}

func TestDecodeWAVErrors(t *testing.T) {
	if _, err := DecodeWAV(bytes.NewReader([]byte("nope"))); err == nil {
		t.Error("want error")
	}
	if _, err := DecodeWAV(bytes.NewReader([]byte("RIFF\x00\x00\x00\x00WAVE"))); err == nil {
		t.Error("want error")
	}
}
