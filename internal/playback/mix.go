package playback

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
)

// readWAV16 reads a 16-bit mono PCM WAV into int16 samples (tolerating a stale
// header after a crash: data runs to the end of the file).
func readWAV16(path string) ([]int16, int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, 0, errors.New("playback: not a WAV file")
	}
	rate := 0
	for off := 12; off+8 <= len(data); {
		id := string(data[off : off+4])
		size := int(binary.LittleEndian.Uint32(data[off+4:]))
		body := data[off+8:]
		switch id {
		case "fmt ":
			if len(body) < 16 || binary.LittleEndian.Uint16(body[0:]) != 1 ||
				binary.LittleEndian.Uint16(body[2:]) != 1 || binary.LittleEndian.Uint16(body[14:]) != 16 {
				return nil, 0, errors.New("playback: not 16-bit mono PCM")
			}
			rate = int(binary.LittleEndian.Uint32(body[4:]))
		case "data":
			if rate == 0 {
				return nil, 0, errors.New("playback: data before fmt")
			}
			out := make([]int16, len(body)/2)
			for i := range out {
				out[i] = int16(binary.LittleEndian.Uint16(body[2*i:]))
			}
			return out, rate, nil
		}
		off += 8 + size + size&1
	}
	return nil, 0, fmt.Errorf("playback: WAV without data chunk")
}

// softLimit passes |x| <= 0.8 unchanged and compresses the rest smoothly
// towards +-1 (continuous with continuous slope at the knee).
func softLimit(x float32) float32 {
	const knee = 0.8
	a := x
	if a < 0 {
		a = -a
	}
	if a <= knee {
		return x
	}
	y := float32(knee + (1-knee)*math.Tanh(float64(a-knee)/(1-knee)))
	if x < 0 {
		return -y
	}
	return y
}

// mix sums the tracks (either may be nil) with the soft limiter. The result
// is as long as the longest track.
func mix(a, b []int16) []int16 {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	out := make([]int16, n)
	for i := range out {
		var s float32
		if i < len(a) {
			s += float32(a[i]) / 32768
		}
		if i < len(b) {
			s += float32(b[i]) / 32768
		}
		out[i] = int16(math.Round(float64(softLimit(s)) * 32767))
	}
	return out
}
