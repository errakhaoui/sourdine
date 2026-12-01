package transcribe

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDictParams(t *testing.T) {
	d := &Dictator{opts: Options{Threads: 4}, cfg: dictConfig{Language: "fr", Style: "style.", Beam: 1}}
	p := d.params("", 3*time.Second)
	if p.InitialPrompt != "style." || p.Language != "fr" || !p.Fast {
		t.Fatalf("empty prompt: %+v", p)
	}
	if p = d.params("Kubernetes.", 3*time.Second); p.InitialPrompt != "Kubernetes." {
		t.Fatalf("vocab prompt: %q", p.InitialPrompt)
	}
	d.cfg.StyleVocab = true
	if p = d.params("Kubernetes.", 3*time.Second); p.InitialPrompt != "style. Kubernetes." {
		t.Fatalf("style+vocab prompt: %q", p.InitialPrompt)
	}
	if p = d.params("", 40*time.Second); p.Fast {
		t.Fatal("long dictation should use full decoding")
	}
}

// needModel skips when the dictation models are not on disk (never
// downloads in tests).
func needModel(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("-short")
	}
	o := Options{}.withDefaults()
	for _, f := range []string{o.modelPath(), filepath.Join(o.ModelsDir, DefaultVADModel)} {
		if _, err := os.Stat(f); err != nil {
			t.Skipf("model missing: %s", f)
		}
	}
}

func TestTranscribePrompt(t *testing.T) {
	needModel(t)
	pcm, err := ReadWAV("../../testdata/generated/speech/amelie_00.wav")
	if err != nil {
		t.Skip(err)
	}
	d := NewDictator(Options{})
	defer d.Close()
	ctx := context.Background()
	plain, err := d.Transcribe(ctx, pcm)
	if err != nil {
		t.Fatal(err)
	}
	prompted, err := d.TranscribePrompt(ctx, pcm, "Réunion sur le déploiement Kubernetes, la PR et le sprint. Pixelstore, Datadog.")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("plain: %q\nprompt: %q", plain, prompted)
	if len(strings.Fields(plain)) < 3 || len(strings.Fields(prompted)) < 3 {
		t.Fatalf("too little text: %q / %q", plain, prompted)
	}
	// The prompt is context, never output.
	if strings.Contains(prompted, "Pixelstore, Datadog") {
		t.Fatalf("prompt leaked into the text: %q", prompted)
	}
	// Silence stays empty with a prompt (no prompt echo on silence).
	if txt, err := d.TranscribePrompt(ctx, make([]float32, 16000*2), "Kubernetes, Pixelstore."); err != nil || txt != "" {
		t.Fatalf("silence: %q %v", txt, err)
	}
}
