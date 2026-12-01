package transcribe

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"sourdine/internal/meeting"
)

// piece is a recognized stretch of speech before the final merge.
type piece struct {
	Start, End time.Duration
	Speaker    meeting.SpeakerID // "me" or a diarization label "c0", "c1"...
	Text       string
	Lang       string
}

// ---------------------------------------------------------------- text

var (
	// Whole-segment non-speech annotations: [Musique], (rires), *applause*, ♪...
	reBracket = regexp.MustCompile(`[\[\(\*][^\]\)\*]{0,40}[\]\)\*]`)
	reSpaces  = regexp.MustCompile(`\s+`)
)

// hallucinations are phrases Whisper invents on silence/noise (it learned
// them from subtitle credits). Matched on normalized text (see normWords).
var hallucinations = []string{
	"sous titrage", "sous titres", "sous titré", "soustitrage", "amara org",
	"réalisés par la communauté d amara org",
	"merci d avoir regardé", "abonnez vous", "n oubliez pas de vous abonner",
	"thank you for watching", "thanks for watching", "please subscribe",
	"subtitles by", "transcribed by", "transcription by", "like and subscribe",
	"see you in the next video", "untertitel",
}

// isHallucination reports whether a whole segment looks invented: empty
// of words, or mostly one of the known credit phrases (a long sentence
// that merely contains "sous-titrage" is kept).
func isHallucination(text string) bool {
	w := normWords(text)
	if len(w) == 0 {
		return true
	}
	n := " " + strings.Join(w, " ") + " "
	for _, h := range hallucinations {
		if strings.Contains(n, " "+h+" ") && len(w) <= len(strings.Fields(h))+4 {
			return true
		}
	}
	return false
}

// cleanText removes non-speech annotations and squashes loops/spaces.
func cleanText(s string) string {
	s = strings.ReplaceAll(s, "♪", " ")
	s = reBracket.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "’", "'")
	s = reSpaces.ReplaceAllString(s, " ")
	s = collapseRepeats(strings.TrimSpace(s))
	if strings.Trim(s, " .,;:!?-…\"'«»") == "" {
		return ""
	}
	return s
}

// collapseRepeats cuts a phrase repeated many times in a row (a classic
// Whisper decoding loop) down to one occurrence.
func collapseRepeats(s string) string {
	w := strings.Fields(s)
	if len(w) < 4 {
		return s
	}
	norm := make([]string, len(w))
	for i, x := range w {
		norm[i] = strings.ToLower(strings.Trim(x, ".,;:!?…"))
	}
	for n := 1; n <= 8; n++ {
		for i := 0; i+3*n <= len(w); i++ {
			reps := 1
			for j := i + n; j+n <= len(w) && eqWords(norm[i:i+n], norm[j:j+n]); j += n {
				reps++
			}
			// "non non non" is speech; 4+ single words or 3+ phrases is a loop
			if reps >= 4 || (n > 1 && reps >= 3) {
				out := append([]string{}, w[:i+n]...)
				out = append(out, w[i+reps*n:]...)
				return collapseRepeats(strings.Join(out, " "))
			}
		}
	}
	return s
}

func eqWords(a, b []string) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// normWords lowercases, unifies apostrophes/hyphens and strips punctuation,
// returning the words. Used for comparisons (echo, hallucinations, WER).
func normWords(s string) []string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	return strings.Fields(b.String())
}

// NormWords is normWords, exported for the benchmark (WER).
func NormWords(s string) []string { return normWords(s) }

// ---------------------------------------------------------------- echo

// EchoWindow is how far around a mic segment we look for the system speech
// it might be echoing (echo delay + Whisper timestamp slop).
const EchoWindow = 1500 * time.Millisecond

// echoSlack widens system pieces when measuring time overlap (Whisper
// segment times are approximate).
const echoSlack = 500 * time.Millisecond

// dropEcho removes mic pieces that repeat what the remote side said at the
// same moment (no headphones: the mic hears the speakers). A mic piece is
// compared with the system words spoken within ±EchoWindow; if most of its
// words are found in order (LCS) and at least half of it overlaps system
// speech in time, it is an echo and is dropped. Matched runs of 4+ words at
// its start or end are trimmed (echo right before/after you speak).
func dropEcho(mic, sys []piece) (kept []piece, dropped int) {
	for _, m := range mic {
		d := compare(m, sys)
		if d.words == 0 {
			continue
		}
		if d.dup {
			dropped++
			continue
		}
		// trim matched runs at the edges
		mw, mn, matched := d.raw, d.norm, d.matched
		lo, hi := 0, len(mw)
		for lo < hi && (matched[lo] || mn[lo] == "") {
			lo++
		}
		for hi > lo && (matched[hi-1] || mn[hi-1] == "") {
			hi--
		}
		if lo >= 4 || len(mw)-hi >= 4 {
			if lo < 4 {
				lo = 0
			}
			if len(mw)-hi < 4 {
				hi = len(mw)
			}
			dur := m.End - m.Start
			n := time.Duration(len(mw))
			m.Start, m.End = m.Start+dur*time.Duration(lo)/n, m.Start+dur*time.Duration(hi)/n
			m.Text = strings.Join(mw[lo:hi], " ")
		}
		kept = append(kept, m)
	}
	return kept, dropped
}

// dropCrossTalk removes, on the system track, a short piece that repeats
// words of a longer piece of another speaker at the same time: when two
// people overlap, the first speaker's audio also contains the start of the
// second one, so Whisper writes those words twice.
func dropCrossTalk(sys []piece) []piece {
	var out []piece
	for i, p := range sys {
		n := len(normWords(p.Text))
		var others []piece
		for j, q := range sys {
			if j != i && q.Speaker != p.Speaker && len(normWords(q.Text)) > n {
				others = append(others, q)
			}
		}
		if d := compare(p, others); d.words > 0 && d.dup {
			continue
		}
		out = append(out, p)
	}
	return out
}

type dupInfo struct {
	raw, norm []string // words of the piece, as written and normalized
	matched   []bool   // word found in the other pieces (LCS)
	words     int      // non-empty words
	dup       bool     // mostly the same words at the same time
}

// compare matches the words of m against pieces near it in time.
func compare(m piece, others []piece) dupInfo {
	d := dupInfo{raw: strings.Fields(m.Text)}
	d.norm = make([]string, len(d.raw))
	for i, w := range d.raw {
		d.norm[i] = strings.Join(normWords(w), "")
		if d.norm[i] != "" {
			d.words++
		}
	}
	var ow []string
	var overlap time.Duration
	for _, s := range others {
		if s.End < m.Start-EchoWindow || s.Start > m.End+EchoWindow {
			continue
		}
		ow = append(ow, normWords(s.Text)...)
		overlap += maxDur(0, minDur(s.End+echoSlack, m.End)-maxDur(s.Start-echoSlack, m.Start))
	}
	d.matched = lcsMatch(d.norm, ow)
	hits := 0
	for _, x := range d.matched {
		if x {
			hits++
		}
	}
	// An echo is heard at the same time as the original: require both the
	// words and the timing to match (you may legitimately repeat "merci à
	// tous" a second later).
	d.dup = d.words > 0 && float64(hits) >= 0.6*float64(d.words) && overlap*2 >= m.End-m.Start
	return d
}

// lcsMatch marks which words of a appear in a longest common subsequence
// with b.
func lcsMatch(a, b []string) []bool {
	n, m := len(a), len(b)
	dp := make([][]int32, n+1)
	for i := range dp {
		dp[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] != "" && a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	out := make([]bool, n)
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case a[i] != "" && a[i] == b[j]:
			out[i] = true
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			i++
		default:
			j++
		}
	}
	return out
}

// ---------------------------------------------------------------- merge

// MergeGap: consecutive pieces of one speaker closer than this are joined.
const MergeGap = time.Second

// maxMerged caps a merged paragraph so the UI stays readable.
const maxMerged = 90 * time.Second

// mergePieces sorts pieces by start and joins consecutive same-speaker
// pieces separated by less than gap.
func mergePieces(ps []piece, gap time.Duration) []piece {
	ps = append([]piece(nil), ps...)
	sort.SliceStable(ps, func(i, j int) bool {
		if ps[i].Start != ps[j].Start {
			return ps[i].Start < ps[j].Start
		}
		return ps[i].End < ps[j].End
	})
	var out []piece
	for _, p := range ps {
		if p.Text == "" {
			continue
		}
		if k := len(out) - 1; k >= 0 && out[k].Speaker == p.Speaker &&
			p.Start-out[k].End < gap && p.End-out[k].Start <= maxMerged {
			out[k].Text = joinText(out[k].Text, p.Text)
			out[k].End = maxDur(out[k].End, p.End)
			continue
		}
		out = append(out, p)
	}
	return out
}

func joinText(a, b string) string {
	if a == "" {
		return b
	}
	return a + " " + b
}

// buildTranscript names speakers and fills a meeting.Transcript.
// System clusters are renamed s1, s2... in order of first appearance.
func buildTranscript(ps []piece, withMe bool) *meeting.Transcript {
	t := &meeting.Transcript{Segments: []meeting.Segment{}, Speakers: []meeting.Speaker{}}
	if withMe {
		t.Speakers = append(t.Speakers, meeting.Speaker{ID: meeting.Me, Name: "Me", IsMe: true})
	}
	ids := map[meeting.SpeakerID]meeting.SpeakerID{meeting.Me: meeting.Me}
	for _, p := range ps {
		id, ok := ids[p.Speaker]
		if !ok {
			n := len(ids) // "me" occupies one slot
			id = meeting.SpeakerID(fmt.Sprintf("s%d", n))
			ids[p.Speaker] = id
			t.Speakers = append(t.Speakers, meeting.Speaker{ID: id, Name: fmt.Sprintf("Speaker %d", n)})
		}
		if p.Speaker == meeting.Me && !withMe {
			withMe = true
			t.Speakers = append([]meeting.Speaker{{ID: meeting.Me, Name: "Me", IsMe: true}}, t.Speakers...)
		}
		t.Segments = append(t.Segments, meeting.Segment{Start: p.Start, End: p.End, Speaker: id, Text: p.Text})
	}
	return t
}

// ---------------------------------------------------------------- chunks

// turn is a stretch of speech attributed to one speaker on one track.
type turn struct {
	Start, End time.Duration
	Speaker    meeting.SpeakerID
}

// chunk is a slice of a track sent to Whisper in one call.
type chunk struct {
	Start, End time.Duration
	Speaker    meeting.SpeakerID
	Speech     time.Duration // sum of turn durations inside
}

// packChunks groups consecutive turns of the same speaker (gap < maxGap,
// total < maxLen) into chunks, padded by pad without running into another
// speaker's turn or outside [0, trackLen].
func packChunks(turns []turn, maxGap, maxLen, pad, trackLen time.Duration) []chunk {
	turns = append([]turn(nil), turns...)
	sort.SliceStable(turns, func(i, j int) bool { return turns[i].Start < turns[j].Start })
	var cs []chunk
	for _, t := range turns {
		if t.End <= t.Start {
			continue
		}
		if k := len(cs) - 1; k >= 0 && cs[k].Speaker == t.Speaker &&
			t.Start-cs[k].End < maxGap && t.End-cs[k].Start <= maxLen {
			cs[k].End = maxDur(cs[k].End, t.End)
			cs[k].Speech += t.End - t.Start
			continue
		}
		cs = append(cs, chunk{Start: t.Start, End: t.End, Speaker: t.Speaker, Speech: t.End - t.Start})
	}
	for i := range cs {
		lo, hi := cs[i].Start-pad, cs[i].End+pad
		for _, t := range turns {
			if t.Speaker == cs[i].Speaker {
				continue
			}
			// do not pad into a neighbor's speech (but keep our own span)
			if t.End > lo && t.End <= cs[i].Start {
				lo = t.End
			}
			if t.Start < hi && t.Start >= cs[i].End {
				hi = t.Start
			}
		}
		cs[i].Start = maxDur(0, lo)
		cs[i].End = hi
		if trackLen > 0 {
			cs[i].End = minDur(cs[i].End, trackLen)
		}
	}
	return cs
}

// mergeIntervals joins speech intervals closer than gap.
func mergeIntervals(in []turn, gap time.Duration) []turn {
	var out []turn
	for _, t := range in {
		if k := len(out) - 1; k >= 0 && t.Start-out[k].End < gap {
			out[k].End = maxDur(out[k].End, t.End)
			continue
		}
		out = append(out, t)
	}
	return out
}

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func maxDur(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
