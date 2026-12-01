//go:build asr

package transcribe_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"sourdine/internal/transcribe"
)

// TestDictateLatency measures push-to-talk latency on 10 s of speech:
//
//	go test -tags asr -run DictateLatency -v ./internal/transcribe/
//
// DICT_WAV overrides the 16 kHz mono WAV (default: testdata/generated/speech/amelie_00.wav).
// Target: <= 2 s from key release to text on an M1 Pro (warm model).
func TestDictateLatency(t *testing.T) {
	needModels(t)
	path := os.Getenv("DICT_WAV")
	if path == "" {
		path = "../../testdata/generated/speech/amelie_00.wav"
	}
	pcm, err := transcribe.ReadWAV(path)
	if err != nil {
		t.Skip(err)
	}
	for i := 1; len(pcm) < 10*16000 && os.Getenv("DICT_WAV") == "" && i < 4; i++ {
		more, err := transcribe.ReadWAV(fmt.Sprintf("../../testdata/generated/speech/amelie_%02d.wav", i))
		if err != nil {
			break
		}
		pcm = append(pcm, more...)
	}
	if n := 10 * 16000; len(pcm) > n {
		pcm = pcm[:n]
	}
	d := transcribe.NewDictator(transcribe.Options{})
	defer d.Close()
	ctx := context.Background()

	text, st, err := d.Dictate(ctx, pcm)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("cold: load %v vad %v asr %v (speech %v of %v) lang=%s: %q", st.Load, st.VAD, st.ASR, st.Speech, st.Audio, st.Language, text)
	var best time.Duration = time.Hour
	for i := 0; i < 3; i++ {
		t0 := time.Now()
		text, st, err = d.Dictate(ctx, pcm)
		if err != nil {
			t.Fatal(err)
		}
		el := time.Since(t0)
		best = min(best, el)
		t.Logf("warm: total %v (vad %v asr %v) %q", el, st.VAD, st.ASR, text)
	}
	if best > 2*time.Second {
		t.Errorf("warm latency %v > 2 s", best)
	}
}
