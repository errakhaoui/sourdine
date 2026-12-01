//go:build live && darwin

// Live tests (real Core Audio):
//
//	go test -tags live -v -run Live ./internal/meetrec/
//
// TestLiveCallActive opens the installed "Sourdine" mic like a meeting app
// (needs microphone permission for the app running the test; checked
// first, without prompting). TestLiveRecorder taps a muted afplay: it only
// runs when "System Audio Recording" is already granted, and makes no sound.
package meetrec

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"sourdine/internal/audio"
	"sourdine/internal/meeting"
	"sourdine/internal/systap"
)

func waitFor(d time.Duration, cond func() bool) bool {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}

func TestLiveCallActive(t *testing.T) {
	if os.Getenv("SW_HOLD_MIC") == "1" { // helper: a "meeting app"
		release, err := holdDevice(audio.MicUID)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		release()
		return
	}
	if ok, v := audio.DriverStatus(); !ok {
		t.Skipf("Sourdine driver not installed (bundle %q)", v)
	}
	if p := systap.CheckMicrophonePermission(); p != systap.PermissionGranted {
		t.Skipf("BLOCKED: microphone permission is %v for the app running this test (no prompt wanted)", p)
	}
	active, err := CallActive()
	if err != nil {
		t.Fatal(err)
	}
	if active {
		apps, _ := CallApps()
		t.Skipf("the Sourdine mic is already in use by %v: cannot test the transition", apps)
	}

	// Sourdine itself reading its mic is not a call.
	release, err := holdDevice(audio.MicUID)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	self, _ := CallActive()
	release()
	if self {
		t.Error("CallActive true while only this process uses the mic")
	}

	// Another process ("meeting app") opens it.
	cmd := exec.Command(os.Args[0], "-test.run", "^TestLiveCallActive$")
	cmd.Env = append(os.Environ(), "SW_HOLD_MIC=1")
	t0 := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ok := waitFor(1500*time.Millisecond, func() bool { a, _ := CallActive(); return a })
	t.Logf("CallActive true %v after the helper started: %v", time.Since(t0).Round(time.Millisecond), ok)
	apps, err := CallApps()
	t.Logf("CallApps: %v %v; CallApp %q", apps, err, CallApp())
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper: %v", err)
	}
	if !ok {
		t.Fatal("CallActive stayed false while another process ran the Sourdine mic")
	}
	if len(apps) == 0 {
		t.Error("CallApps did not name the helper")
	}
	t1 := time.Now()
	off := waitFor(3*time.Second, func() bool { a, _ := CallActive(); return !a })
	t.Logf("CallActive false %v after the helper exited: %v", time.Since(t1).Round(time.Millisecond), off)
	if !off {
		t.Fatal("CallActive stayed true after the mic was released")
	}
}

// TestLiveRecorder records a muted afplay as the system track (plus a fake
// mic) and checks system.wav contains the speech at the right place.
func TestLiveRecorder(t *testing.T) {
	if p := systap.CheckPermission(); p != systap.PermissionGranted {
		t.Skipf("BLOCKED: System Audio Recording permission is %v (no prompt wanted)", p)
	}
	dir := t.TempDir()
	aiff := filepath.Join(dir, "s.aiff")
	if out, err := exec.Command("say", "-o", aiff, "Hello from the other side of the call. One, two, three.").CombinedOutput(); err != nil {
		t.Skipf("say: %v %s", err, out)
	}
	wav := filepath.Join(dir, "s.wav")
	if out, err := exec.Command("afconvert", "-f", "WAVE", "-d", "LEI16@16000", "-c", "1", aiff, wav).CombinedOutput(); err != nil {
		t.Skipf("afconvert: %v %s", err, out)
	}
	speech, _, err := ReadWAV(wav)
	if err != nil {
		t.Fatal(err)
	}
	// 2 s of lead silence: the muted tap must run before the speech starts.
	play := filepath.Join(dir, "play.wav")
	w, _ := createWAV(play, 16000)
	w.WriteSilence(32000)
	w.WriteFloat(speech)
	w.Close()

	eng := newFakeEngine()
	defer eng.close()
	spawned := time.Now()
	cmd := exec.Command("afplay", play)
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	if !waitFor(1200*time.Millisecond, func() bool { return systap.ProcessKnown(pid) }) {
		t.Fatal("afplay not seen by Core Audio; killed")
	}
	r := New(eng)
	r.SystemOptions = systap.Options{PID: pid, Mute: true}
	out := filepath.Join(dir, "meeting")
	if err := r.Start(out); err != nil {
		t.Fatal(err)
	}
	startOff := r.StartedAt().Sub(spawned)
	if !waitFor(1700*time.Millisecond-time.Since(spawned), func() bool { return r.SystemErr() != nil || fileSamples(filepath.Join(out, meeting.SystemFile)) > 0 }) || r.SystemErr() != nil {
		_ = cmd.Process.Kill()
		r.Stop()
		t.Fatalf("muted tap not running before the speech (afplay killed): %v", r.SystemErr())
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("afplay did not finish")
	}
	time.Sleep(200 * time.Millisecond)
	st, err := r.Stop()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("stats %+v", st)
	sys, _, _ := ReadWAV(filepath.Join(out, meeting.SystemFile))
	mic, _, _ := ReadWAV(filepath.Join(out, meeting.MicFile))
	if len(sys) != len(mic) {
		t.Fatalf("lengths differ: %d %d", len(sys), len(mic))
	}
	// Expected position of the speech in system.wav: spawn->speech is 2 s,
	// recording started startOff after spawn.
	want := (2*time.Second - startOff).Seconds() * 16000
	lag, c := xcorr16(speech, sys)
	t.Logf("speech found at %.0f ms (expected ~%.0f ms), correlation %.3f", float64(lag)/16, want/16, c)
	if c < 0.6 {
		t.Fatalf("system.wav does not contain the speech (correlation %.3f)", c)
	}
	if math.Abs(float64(lag)-want) > 0.25*16000 {
		t.Errorf("speech misplaced by %.0f ms", (float64(lag)-want)/16)
	}
}

func fileSamples(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return (st.Size() - 44) / 2
}

// xcorr16 finds where ref best matches inside got (both 16 kHz): coarse on
// 10 ms envelopes, then fine.
func xcorr16(ref, got []float32) (int, float64) {
	env := func(x []float32) []float64 {
		e := make([]float64, len(x)/160)
		for i := range e {
			for _, v := range x[i*160 : (i+1)*160] {
				e[i] += float64(v * v)
			}
			e[i] = math.Sqrt(e[i])
		}
		return e
	}
	corr := func(a []float64, b []float64, l int) float64 {
		var s, x, y float64
		for i := range a {
			if j := i + l; j >= 0 && j < len(b) {
				s += a[i] * b[j]
				x += a[i] * a[i]
				y += b[j] * b[j]
			}
		}
		if x == 0 || y == 0 {
			return -1
		}
		return s / math.Sqrt(x*y)
	}
	er, eg := env(ref), env(got)
	bl, best := 0, -1.0
	for l := 0; l < len(eg); l++ {
		if c := corr(er, eg, l); c > best {
			bl, best = l, c
		}
	}
	rf := make([]float64, len(ref))
	gf := make([]float64, len(got))
	for i, v := range ref {
		rf[i] = float64(v)
	}
	for i, v := range got {
		gf[i] = float64(v)
	}
	lag := 0
	best = -1
	for l := bl*160 - 320; l <= bl*160+320; l++ {
		if c := corr(rf, gf, l); c > best {
			lag, best = l, c
		}
	}
	return lag, best
}
