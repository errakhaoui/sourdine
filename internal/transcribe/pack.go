package transcribe

import (
	"strings"
	"time"
	"unicode/utf8"

	"sourdine/internal/meeting"
	"sourdine/internal/transcribe/whisper"
)

// A Whisper call always encodes a 30 s window (~0.9 s for large-v3-turbo on
// an M1 Pro), so sending each short turn alone wastes most of it. A pack
// glues several spans of ONE speaker (in time order, possibly far apart)
// with short silences, up to packMaxLen. Whisper's token times then tell
// which span each word came from, so speaker attribution stays exact and
// times map back to the track.
type pack struct {
	Speaker meeting.SpeakerID
	Spans   []chunk
	Speech  time.Duration // sum of span lengths
	Overlap time.Duration // other speakers talking inside the spans
}

const (
	packGap    = 600 * time.Millisecond // silence between glued spans
	packMaxLen = 28 * time.Second       // one Whisper window, with margin
)

// length is the duration of the glued audio.
func (p *pack) length() time.Duration {
	return p.Speech + time.Duration(max(len(p.Spans)-1, 0))*packGap
}

// makePacks groups spans per speaker into packs of at most maxLen.
// turns (all speakers of the track) measure overlap; may be nil.
func makePacks(spans []chunk, turns []turn, maxLen time.Duration) []pack {
	open := map[meeting.SpeakerID]int{} // speaker -> index of its open pack
	var out []pack
	for _, s := range spans {
		l := s.End - s.Start
		if l <= 0 {
			continue
		}
		i, ok := open[s.Speaker]
		if !ok || out[i].length()+packGap+l > maxLen {
			out = append(out, pack{Speaker: s.Speaker})
			i = len(out) - 1
			open[s.Speaker] = i
		}
		out[i].Spans = append(out[i].Spans, s)
		out[i].Speech += l
		for _, t := range turns {
			if t.Speaker != s.Speaker {
				out[i].Overlap += maxDur(0, minDur(t.End, s.End)-maxDur(t.Start, s.Start))
			}
		}
	}
	return out
}

// audio glues the spans' samples with silence.
func (p *pack) audio(pcm []float32) []float32 {
	gap := int(packGap * meeting.SampleRate / time.Second)
	var out []float32
	for i, s := range p.Spans {
		if i > 0 {
			out = append(out, make([]float32, gap)...)
		}
		out = append(out, pcm[sampleIdx(s.Start, len(pcm)):sampleIdx(s.End, len(pcm))]...)
	}
	return out
}

// at maps a time in the glued audio to (span index, track time). Times in
// a gap go to the nearest span edge.
func (p *pack) at(t time.Duration) (int, time.Duration) {
	off := time.Duration(0)
	for i, s := range p.Spans {
		l := s.End - s.Start
		if t < off+l || i == len(p.Spans)-1 {
			return i, s.Start + min(max(t-off, 0), l)
		}
		if t < off+l+packGap/2 {
			return i, s.End
		}
		if t < off+l+packGap {
			return i + 1, p.Spans[i+1].Start
		}
		off += l + packGap
	}
	return 0, 0
}

// split turns one Whisper segment into pieces, one per span it covers,
// using token times. Without usable token times the whole segment goes to
// the span holding its middle.
func (p *pack) split(seg whisper.Segment, lang string) []piece {
	mk := func(i int, a, b time.Duration, text string) piece {
		sp := p.Spans[i]
		a, b = min(max(a, sp.Start), sp.End), min(max(b, sp.Start), sp.End)
		if b <= a {
			b = a + 10*time.Millisecond
		}
		return piece{Start: a, End: b, Speaker: p.Speaker, Text: strings.TrimSpace(text), Lang: lang}
	}
	timed := len(seg.Tokens) > 0
	for _, t := range seg.Tokens {
		if t.T1 < t.T0 {
			timed = false
		}
	}
	if len(p.Spans) == 1 || !timed {
		i, _ := p.at((seg.T0 + seg.T1) / 2)
		_, a := p.at(seg.T0)
		_, b := p.at(seg.T1)
		return []piece{mk(i, a, b, seg.Text)}
	}
	var out []piece
	cur, start, end := -1, time.Duration(0), time.Duration(0)
	var text strings.Builder
	flush := func() {
		if cur >= 0 && strings.TrimSpace(text.String()) != "" {
			out = append(out, mk(cur, start, end, text.String()))
		}
		text.Reset()
	}
	for _, tk := range seg.Tokens {
		if tk.DTW >= 0 { // precise DTW time when available
			tk.T0, tk.T1 = tk.DTW, tk.DTW
		}
		i, a := p.at((tk.T0 + tk.T1) / 2)
		_, t0 := p.at(tk.T0)
		_, t1 := p.at(tk.T1)
		// never cut inside a UTF-8 character (byte-level BPE tokens)
		cont := len(tk.Text) > 0 && !utf8.RuneStart(tk.Text[0])
		if i != cur && !cont {
			flush()
			cur, start = i, minDur(t0, a)
		}
		if cur < 0 {
			cur, start = i, t0
		}
		end = maxDur(t1, a)
		text.WriteString(tk.Text)
	}
	flush()
	return out
}

// uncovered returns the speech (VAD intervals) inside span that no piece
// covers, merged across gaps < 500 ms and kept if >= minLen. Whisper
// sometimes skips audio (another language than the pack's, a jump of its
// timestamp after a pause): these stretches are transcribed again alone.
func uncovered(speech []turn, span chunk, ps []piece, minLen time.Duration) []turn {
	const slack = 300 * time.Millisecond
	var out []turn
	for _, sp := range speech {
		a, b := maxDur(sp.Start, span.Start), minDur(sp.End, span.End)
		if b <= a {
			continue
		}
		// subtract covered intervals from [a, b)
		segs := []turn{{Start: a, End: b}}
		for _, p := range ps {
			ca, cb := p.Start-slack, p.End+slack
			var next []turn
			for _, x := range segs {
				if cb <= x.Start || ca >= x.End {
					next = append(next, x)
					continue
				}
				if ca > x.Start {
					next = append(next, turn{Start: x.Start, End: ca})
				}
				if cb < x.End {
					next = append(next, turn{Start: cb, End: x.End})
				}
			}
			segs = next
		}
		out = append(out, segs...)
	}
	var keep []turn
	for _, x := range mergeIntervals(out, 500*time.Millisecond) {
		if x.End-x.Start >= minLen {
			x.Speaker = span.Speaker
			keep = append(keep, x)
		}
	}
	return keep
}
