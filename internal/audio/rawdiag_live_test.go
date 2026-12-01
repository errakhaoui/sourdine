//go:build live

package audio

import (
	"cmp"
	"encoding/json"
	"github.com/gordonklaus/portaudio"
	"math"
	"os"
	"strconv"
	"testing"
	"time"
)

// TestLiveRawDiag finds where BlackHole dropouts come from. Default: raw
// CoreAudio IOProc sine writer (this process) -> BlackHole -> raw CoreAudio
// reader (child process): no PortAudio, no Go on any real-time thread.
// Env: SW_PA_WRITER=1 (PortAudio writer, Go callback), SW_PAC_WRITER=1
// (PortAudio writer, C callback), SW_PA_READER=1 (PortAudio reader, Go
// callback), SW_WITH_MIC=name (also run a mic stream), SW_RAW_W / SW_RECN
// (writer / reader buffer frames), SW_RUNS (runs). Logs dropouts per run.
func TestLiveRawDiag(t *testing.T) {
	props, err := blackHoleProps(bhName)
	if err != nil {
		t.Skip(err)
	}
	t.Logf("BlackHole props (this process, before start): %v", props)
	wN, _ := strconv.Atoi(os.Getenv("SW_RAW_W"))
	runs, _ := strconv.Atoi(os.Getenv("SW_RUNS"))
	runs = cmp.Or(runs, 1)
	if os.Getenv("SW_PA_READER") == "" {
		os.Setenv("SW_RAW_READER", "1")
		defer os.Unsetenv("SW_RAW_READER")
	}
	paWriter := os.Getenv("SW_PA_WRITER") != ""
	pacWriter := os.Getenv("SW_PAC_WRITER") != ""
	paWriter = paWriter || pacWriter
	if paWriter {
		if err := Init(); err != nil {
			t.Skip(err)
		}
		defer Terminate()
	}
	if m := os.Getenv("SW_WITH_MIC"); m != "" {
		if err := Init(); err != nil {
			t.Skip(err)
		}
		defer Terminate()
		info, err := findPA(m)
		if err != nil {
			t.Fatal(err)
		}
		prm := portaudio.LowLatencyParameters(info, nil)
		prm.Input.Channels = 1
		prm.SampleRate = 48000
		prm.FramesPerBuffer = 480
		ms, err := portaudio.OpenStream(prm, func(in [][]float32) {})
		if err != nil {
			t.Fatal(err)
		}
		if err := ms.Start(); err != nil {
			t.Fatal(err)
		}
		defer closeStream(ms)
		t.Logf("mic stream %q open in the writer process", m)
	}
	total := 0
	for run := 0; run < runs; run++ {
		var rec *recorder
		finish := startChildRecorder(t, &rec)
		var wc []rawCycle
		if paWriter {
			start := func(n int) (func(), error) { return startPAWriter(n, os.Getenv("SW_PA_LAT")) }
			if pacWriter {
				start = startPACWriter
			}
			stop, err := start(cmp.Or(wN, 480))
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(2 * time.Second)
			stop()
		} else {
			w, err := startRawIO(bhName, true, wN, 0)
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(2 * time.Second)
			w.stop()
			wc = w.cycles()
		}
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		x := rec.buf[:rec.n.Load()]
		g, gs, span := dropouts(x)
		total += g
		var rc []rawCycle
		if b, err := os.ReadFile(lastChildRecording + ".cyc.json"); err == nil {
			_ = json.Unmarshal(b, &rc)
		}
		line := ""
		if len(wc) > 5 && len(rc) > 5 {
			c, r := wc[5], rc[5]
			line = "writer now=" + strconv.FormatFloat(c.Now, 'f', 0, 64) +
				" out-now=" + strconv.FormatFloat(c.Out-c.Now, 'f', 0, 64) +
				" frames=" + strconv.Itoa(c.Frames) +
				" | reader now-in=" + strconv.FormatFloat(r.Now-r.In, 'f', 0, 64) +
				" frames=" + strconv.Itoa(r.Frames)
		}
		t.Logf("run %d: w=%d r=%s: signal %d samples, dropouts %d (%d samples); %s",
			run, wN, os.Getenv("SW_RECN"), span, g, gs, line)
	}
	t.Logf("TOTAL dropouts over %d runs: %d", runs, total)
}

// startPAWriter: bare PortAudio sine writer on BlackHole (Go callback).
// lat: "" = LowLatencyParameters default, "high" = high latency, or ms.
func startPAWriter(n int, lat string) (func(), error) {
	info, err := findPA(bhName)
	if err != nil {
		return nil, err
	}
	ph := 0.0
	cb := func(out [][]float32) {
		for i := range out[0] {
			v := float32(0.3 * math.Sin(ph))
			ph += 2 * math.Pi * 440 / 48000
			for _, ch := range out {
				ch[i] = v
			}
		}
	}
	prm := portaudio.LowLatencyParameters(nil, info)
	if lat == "high" {
		prm = portaudio.HighLatencyParameters(nil, info)
	} else if ms, err := strconv.Atoi(lat); err == nil {
		prm.Output.Latency = time.Duration(ms) * time.Millisecond
	}
	prm.Output.Channels = 2
	prm.SampleRate = 48000
	prm.FramesPerBuffer = n
	s, err := portaudio.OpenStream(prm, cb)
	if err != nil {
		return nil, err
	}
	if err := s.Start(); err != nil {
		return nil, err
	}
	return func() { _ = closeStream(s) }, nil
}
