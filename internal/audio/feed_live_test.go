//go:build live

package audio

import (
	"math"
	"testing"
	"time"
)

// TestLiveSourdineFeed writes a 440 Hz tone to the real "Sourdine Feed"
// (raw CoreAudio, by UID) and reads it back from the "Sourdine" mic.
// It skips cleanly when the driver is not installed.
//
//	go test -tags live -v -run LiveSourdineFeed ./internal/audio/
func TestLiveSourdineFeed(t *testing.T) {
	installed, version := DriverStatus()
	if !installed {
		t.Skipf("Sourdine driver not installed (bundle version %q): run packaging/driver/install.sh", version)
	}
	t.Logf("Sourdine driver %s", version)
	if err := Init(); err != nil {
		t.Skip(err)
	}
	e := NewEngine()
	e.source = sineSource()
	if err := e.Start(Config{}, nil); err != nil {
		t.Fatalf("start on the feed: %v", err)
	}
	defer e.Stop()

	// Read the visible mic like a meeting app would (needs microphone
	// permission for this terminal: zeros are reported, not failed).
	rec, recErr := startRawIO(MicName, false, 480, 2)
	time.Sleep(2500 * time.Millisecond)
	st := e.Stats()
	t.Logf("engine: %+v", st)
	if !st.Running || e.Err() != nil {
		t.Fatalf("engine stopped: %v", e.Err())
	}
	if st.OutputDevice != FeedName || st.OutputPeak < 0.2 {
		t.Errorf("nothing played on the feed: %+v", st)
	}
	if st.Underruns > 2 {
		t.Errorf("%d underruns on the feed", st.Underruns)
	}
	if recErr != nil {
		t.Logf("cannot read %q: %v", MicName, recErr)
		return
	}
	rec.stop()
	x := rec.recording()
	var peak float64
	for _, v := range x {
		peak = math.Max(peak, math.Abs(float64(v)))
	}
	t.Logf("%q read back: %d samples, peak %.3f", MicName, len(x), peak)
	if len(x) > 0 && peak == 0 {
		t.Skip("BLOCKED: the Sourdine mic gave pure zeros to this terminal (microphone permission?)")
	}
	if peak < 0.1 {
		t.Errorf("the tone did not come through the Sourdine mic (peak %.3f)", peak)
	}
}
