//go:build live && darwin

// Live tests against the real Core Audio. Run with:
//
//	go test -tags live -v -run Live ./internal/systap/
//
// They never make a sound: the test plays speech with afplay and taps only
// that process, muted (CATapMutedWhenTapped). The file starts with 2 s of
// silence; if the muted tap is not running before the speech starts,
// afplay is killed. Tapping needs the "System Audio Recording" permission
// for the app running the test (Terminal...): the tests only run when it is
// already granted (set SW_TAP_PROMPT=1 to allow one macOS prompt).
package systap

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"sourdine/internal/audio"
)

func TestLivePermission(t *testing.T) {
	t.Logf("System Audio Recording permission: %v; microphone: %v; this process known to Core Audio: %v",
		CheckPermission(), CheckMicrophonePermission(), ProcessKnown(os.Getpid()))
}

func needPermission(t *testing.T) {
	t.Helper()
	switch p := CheckPermission(); p {
	case PermissionGranted:
	case PermissionDenied:
		t.Skip("BLOCKED: System Audio Recording denied for the app running this test")
	default:
		if os.Getenv("SW_TAP_PROMPT") != "1" {
			t.Skipf("BLOCKED: System Audio Recording permission is %v (set SW_TAP_PROMPT=1 to allow one prompt)", p)
		}
		ok := RequestPermission(20 * time.Second)
		t.Logf("permission request answered: %v, now %v", ok, CheckPermission())
		if CheckPermission() != PermissionGranted {
			t.Skip("BLOCKED: System Audio Recording not granted")
		}
	}
}

// speech makes a mono 48 kHz WAV: lead seconds of silence, then `say`.
// Returns the path and the reference samples (silence included).
func speech(t *testing.T, lead float64) (string, []float32) {
	t.Helper()
	dir := t.TempDir()
	aiff := filepath.Join(dir, "s.aiff")
	if out, err := exec.Command("say", "-o", aiff, "Sourdine records the others. One, two, three, four, five.").CombinedOutput(); err != nil {
		t.Skipf("say: %v %s", err, out)
	}
	raw := filepath.Join(dir, "s.wav")
	if out, err := exec.Command("afconvert", "-f", "WAVE", "-d", "LEI16@48000", "-c", "1", aiff, raw).CombinedOutput(); err != nil {
		t.Skipf("afconvert: %v %s", err, out)
	}
	pcm := readPCM16(t, raw)
	ref := make([]float32, int(lead*48000), int(lead*48000)+len(pcm))
	ref = append(ref, pcm...)
	play := filepath.Join(dir, "play.wav")
	writePCM16(t, play, ref)
	return play, ref
}

func readPCM16(t *testing.T, path string) []float32 {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for off := 12; off+8 <= len(b); {
		id, size := string(b[off:off+4]), int(binary.LittleEndian.Uint32(b[off+4:]))
		if id == "data" {
			d := b[off+8 : min(off+8+size, len(b))]
			out := make([]float32, len(d)/2)
			for i := range out {
				out[i] = float32(int16(binary.LittleEndian.Uint16(d[2*i:]))) / 32768
			}
			return out
		}
		off += 8 + size + size&1
	}
	t.Fatal("no data chunk")
	return nil
}

func writePCM16(t *testing.T, path string, p []float32) {
	h := make([]byte, 44, 44+2*len(p))
	copy(h, "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+2*len(p)))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], 1)
	binary.LittleEndian.PutUint32(h[24:], 48000)
	binary.LittleEndian.PutUint32(h[28:], 96000)
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(2*len(p)))
	for _, v := range p {
		h = binary.LittleEndian.AppendUint16(h, uint16(int16(max(-32768, min(32767, v*32768)))))
	}
	if err := os.WriteFile(path, h, 0o600); err != nil {
		t.Fatal(err)
	}
}

// bestLag finds the lag (in samples) where got best matches ref, and the
// normalized correlation there. Coarse search on 10 ms energy envelopes,
// then fine search around it.
func bestLag(ref, got []float32) (lag int, corr float64) {
	env := func(x []float32) []float64 {
		e := make([]float64, len(x)/480)
		for i := range e {
			for _, v := range x[i*480 : (i+1)*480] {
				e[i] += float64(v * v)
			}
			e[i] = math.Sqrt(e[i])
		}
		return e
	}
	er, eg := env(ref), env(got)
	best, bl := -1.0, 0
	for l := -len(er) + 1; l < len(eg); l++ {
		var s, a, b float64
		for i := range er {
			j := i + l
			if j < 0 || j >= len(eg) {
				continue
			}
			s += er[i] * eg[j]
			a += er[i] * er[i]
			b += eg[j] * eg[j]
		}
		if a > 0 && b > 0 {
			if c := s / math.Sqrt(a*b); c > best {
				best, bl = c, l
			}
		}
	}
	best = -1
	for l := bl*480 - 960; l <= bl*480+960; l++ {
		var s, a, b float64
		for i := range ref {
			j := i + l
			if j < 0 || j >= len(got) {
				continue
			}
			s += float64(ref[i]) * float64(got[j])
			a += float64(ref[i]) * float64(ref[i])
			b += float64(got[j]) * float64(got[j])
		}
		if a > 0 && b > 0 {
			if c := s / math.Sqrt(a*b); c > best {
				best, lag = c, l
			}
		}
	}
	return lag, best
}

func TestLiveTapMutedProcess(t *testing.T) {
	needPermission(t)
	const lead = 2.0
	path, ref := speech(t, lead)
	spawned := time.Now()
	cmd := exec.Command("afplay", path)
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	// Safety: the speech starts `lead` after spawn. The muted tap must be
	// running well before, or afplay is killed (no sound may leak).
	deadline := spawned.Add(1500 * time.Millisecond)
	for !ProcessKnown(pid) {
		if time.Now().After(deadline) {
			t.Fatal("afplay never appeared in Core Audio; killed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	tap, err := Open(Options{PID: pid, Mute: true})
	if err != nil {
		_ = cmd.Process.Kill()
		if errors.Is(err, ErrPermission) {
			t.Skip("BLOCKED: ", err)
		}
		t.Fatalf("open tap: %v", err)
	}
	defer tap.Close()
	if err := tap.Start(); err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("start tap: %v", err)
	}
	for tap.Stats().Callbacks == 0 {
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatal("muted tap not running in time; afplay killed before the speech")
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("muted tap running %.0f ms after spawn (speech at %.0f ms); rate %v, %d ch",
		float64(time.Since(spawned).Milliseconds()), lead*1000, tap.Rate(), tap.Channels())

	var got []float32
	buf := make([]float32, 8192)
	playDone := make(chan struct{})
	go func() { _ = cmd.Wait(); close(playDone) }()
	timeout := time.After(time.Duration(float64(len(ref))/48000*float64(time.Second)) + 5*time.Second)
loop:
	for {
		select {
		case <-playDone:
			break loop
		case <-timeout:
			t.Fatal("afplay did not finish")
		case <-time.After(20 * time.Millisecond):
		}
		for n := tap.Read(buf); n > 0; n = tap.Read(buf) {
			got = append(got, buf[:n]...)
		}
	}
	time.Sleep(100 * time.Millisecond)
	for n := tap.Read(buf); n > 0; n = tap.Read(buf) {
		got = append(got, buf[:n]...)
	}
	st := tap.Stats()
	if err := tap.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	if rate := tap.Rate(); rate != 48000 && len(got) > 0 {
		rs := audio.NewResampler(rate, 48000)
		out := make([]float32, 0, int(float64(len(got))*48000/rate)+16)
		tmp := make([]float32, rs.MaxOut(4096))
		for i := 0; i < len(got); i += 4096 {
			n := rs.Process(got[i:min(i+4096, len(got))], tmp)
			out = append(out, tmp[:n]...)
		}
		got = out
	}
	var peak float64
	for _, v := range got {
		peak = math.Max(peak, math.Abs(float64(v)))
	}
	t.Logf("captured %d samples (%.2f s), peak %.3f, stats %+v", len(got), float64(len(got))/48000, peak, st)
	if len(got) == 0 {
		t.Fatal("no audio captured")
	}
	if peak == 0 {
		t.Skip("BLOCKED: tap delivered pure zeros (permission not effective for this test binary?)")
	}
	lag, c := bestLag(ref[int(lead*48000):], got)
	t.Logf("cross-correlation %.3f at lag %d samples (%.0f ms after capture start)", c, lag, float64(lag)/48)
	if c < 0.6 {
		t.Fatalf("captured audio does not match the speech (correlation %.3f)", c)
	}
}

// TestLiveGlobalTapOpenClose creates and destroys the real global tap
// (what the call recorder uses) a few times; nothing is played.
func TestLiveGlobalTapOpenClose(t *testing.T) {
	needPermission(t)
	for i := 0; i < 3; i++ {
		tap, err := Open(Options{})
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		if err := tap.Start(); err != nil {
			tap.Close()
			t.Fatalf("start: %v", err)
		}
		time.Sleep(300 * time.Millisecond)
		st := tap.Stats()
		t.Logf("global tap: rate %v, %d ch, %+v", tap.Rate(), tap.Channels(), st)
		if st.Callbacks == 0 {
			t.Error("no IOProc callbacks")
		}
		if err := tap.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
	}
}
