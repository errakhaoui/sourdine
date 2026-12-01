//go:build darwin && arm64

package whisper

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func modelDir() string {
	if d := os.Getenv("SOURDINE_MODELS"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Library", "Application Support", "Sourdine", "models")
}

// sayPCM renders text with macOS `say` as 16 kHz mono float32.
func sayPCM(t *testing.T, voice, text string) []float32 {
	t.Helper()
	out := filepath.Join(t.TempDir(), "s.wav")
	if err := exec.Command("say", "-v", voice, "-o", out, "--data-format=LEI16@16000", text).Run(); err != nil {
		t.Skipf("say unavailable: %v", err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	// find "data" chunk
	i := 12
	for i+8 <= len(b) {
		id, n := string(b[i:i+4]), int(binary.LittleEndian.Uint32(b[i+4:]))
		if id == "data" {
			b = b[i+8 : i+8+n]
			break
		}
		i += 8 + n + n&1
	}
	s := make([]float32, len(b)/2)
	for k := range s {
		s[k] = float32(int16(binary.LittleEndian.Uint16(b[2*k:]))) / 32768
	}
	return s
}

func TestDevicesHasMetal(t *testing.T) {
	d := strings.Join(Devices(), ", ")
	t.Logf("devices: %s", d)
	if !strings.Contains(d, "MTL") && !strings.Contains(strings.ToLower(d), "metal") {
		t.Errorf("no Metal device in %q", d)
	}
}

func TestTranscribeSmall(t *testing.T) {
	m := filepath.Join(modelDir(), "ggml-small-q5_1.bin")
	if _, err := os.Stat(m); err != nil {
		t.Skip("model not downloaded")
	}
	c, err := Load(m, true)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	pcm := sayPCM(t, "Thomas", "Bonjour à tous, nous allons parler du budget.")
	r, err := c.Transcribe(context.Background(), pcm, Params{TokenTimestamps: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", r)
	if r.Language != "fr" || len(r.Segments) == 0 || !strings.Contains(strings.ToLower(r.Segments[0].Text), "budget") {
		t.Errorf("unexpected %+v", r)
	}
	v, err := LoadVAD(filepath.Join(modelDir(), "ggml-silero-v6.2.0.bin"), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	iv, err := v.Speech(append(make([]float32, 16000), pcm...), VADParams{})
	t.Logf("vad %v %v", iv, err)
	if err != nil || len(iv) == 0 || iv[0].Start.Seconds() < 0.8 {
		t.Errorf("vad: %v %v", iv, err)
	}
}

func TestTranscribeCancel(t *testing.T) {
	m := filepath.Join(modelDir(), "ggml-small-q5_1.bin")
	if _, err := os.Stat(m); err != nil {
		t.Skip("model not downloaded")
	}
	c, err := Load(m, true)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Transcribe(ctx, make([]float32, 16000*5), Params{}); err == nil {
		t.Fatal("want error")
	}
}
