// Package bench builds a synthetic meeting with macOS `say` (known text and
// speaker turns) and scores a transcript against it: word error rate per
// track, diarization error, speaker attribution, speed and memory.
package bench

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"sourdine/internal/meeting"
	"sourdine/internal/transcribe"
)

// Utterance is one line of the script.
type Utterance struct {
	Speaker string // "me" or a remote label ("A", "B", "C")
	Voice   string // macOS voice
	Text    string
	// Gap is the pause before this line starts, after the previous line
	// ended. Negative = overlap with the previous line.
	Gap time.Duration
}

// Ref is a placed utterance (the ground truth).
type Ref struct {
	Speaker    string        `json:"speaker"`
	Start, End time.Duration `json:"-"`
	StartS     float64       `json:"start"`
	EndS       float64       `json:"end"`
	Text       string        `json:"text"`
}

// Voices used by the default script.
const (
	VoiceMe = "Thomas"   // fr_FR, male (mic)
	VoiceA  = "Amélie"   // fr_CA, female
	VoiceB  = "Jacques"  // fr_FR, male
	VoiceC  = "Samantha" // en_US, female, speaks English
)

// Script is the default synthetic meeting: French with one English
// speaker, a long silence (hallucination trap) and one overlap.
func Script() []Utterance {
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	return []Utterance{
		{"A", VoiceA, "Bonjour tout le monde, merci d'être là. Aujourd'hui nous devons faire le point sur le lancement du nouveau produit.", ms(1000)},
		{"me", VoiceMe, "Bonjour Amélie. De mon côté, l'équipe technique a terminé les tests de performance la semaine dernière.", ms(800)},
		{"B", VoiceB, "Très bien. Est-ce que les résultats sont meilleurs que ceux de la version précédente ?", ms(900)},
		{"me", VoiceMe, "Oui, nettement. Le temps de réponse a été divisé par deux, et la consommation de mémoire a baissé.", ms(700)},
		{"C", VoiceC, "Sorry to jump in, I will speak English if that is okay. Our customers in London are asking for the release date.", ms(1200)},
		{"A", VoiceA, "Pas de problème. Nous visons la fin du mois prochain, si la validation se passe bien.", ms(800)},
		{"C", VoiceC, "Great, I will tell them. Do we have a marketing plan ready for the launch?", ms(1000)},
		{"B", VoiceB, "Oui, la campagne est prête, il reste seulement à valider le budget avec la direction.", ms(-800)},
		{"me", VoiceMe, "Je peux préparer une démonstration pour la direction avant vendredi.", ms(8000)},
		{"A", VoiceA, "Parfait, merci. Jacques, tu peux envoyer le compte rendu à toute l'équipe ?", ms(900)},
		{"B", VoiceB, "Bien sûr, je l'envoie cet après-midi.", ms(600)},
		{"C", VoiceC, "Thanks everyone, have a good day.", ms(1000)},
		{"me", VoiceMe, "Merci à tous, à bientôt.", ms(700)},
	}
}

// ScriptEN is a second meeting, in English, with four remote voices
// (unknown speaker count check) and one overlap.
func ScriptEN() []Utterance {
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	const me, k, r, m, t = "Daniel", "Karen", "Rishi", "Moira", "Tessa"
	return []Utterance{
		{"K", k, "Good morning everyone. Let's start with a quick update on the mobile app.", ms(800)},
		{"me", me, "Morning. The new login screen is finished and the beta testers seem happy with it.", ms(900)},
		{"R", r, "That's good news. Did we fix the crash that happened when the network was slow?", ms(700)},
		{"me", me, "Yes, we added a retry with a short timeout, and the crash reports have stopped.", ms(800)},
		{"M", m, "I have a question about the budget. Are we still on track for the end of the quarter?", ms(1100)},
		{"T", t, "We are slightly over on design costs, but the testing budget is lower than expected.", ms(900)},
		{"K", k, "Okay, let's review the numbers together on Thursday afternoon.", ms(800)},
		{"R", r, "Thursday works for me, I will book a room.", ms(-700)},
		{"M", m, "One more thing, the customer survey closes next Monday.", ms(6000)},
		{"me", me, "Great, please share the results with the whole team.", ms(700)},
		{"T", t, "Will do. Thanks, everyone.", ms(900)},
		{"K", k, "Thank you, see you on Thursday.", ms(600)},
	}
}

// Echo describes the mic picking up the loudspeakers (no headphones).
type Echo struct {
	Gain  float64       // linear, e.g. 0.35 (≈ -9 dB)
	Delay time.Duration // acoustic + device delay
}

// Build renders the script into dir (mic.wav, system.wav, ref.json).
// With echo, the remote voices also leak into mic.wav.
func Build(dir string, script []Utterance, echo *Echo) ([]Ref, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "sw-say-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	const sr = meeting.SampleRate
	var refs []Ref
	var mic, sys []float32
	cursor := time.Duration(0)
	for i, u := range script {
		pcm, err := Say(filepath.Join(tmp, fmt.Sprintf("u%02d.wav", i)), u.Voice, u.Text)
		if err != nil {
			return nil, err
		}
		pcm = trimSilence(pcm)
		start := max(cursor+u.Gap, 0)
		end := start + time.Duration(len(pcm))*time.Second/sr
		refs = append(refs, Ref{Speaker: u.Speaker, Start: start, End: end, StartS: start.Seconds(), EndS: end.Seconds(), Text: u.Text})
		dst := &sys
		if u.Speaker == "me" {
			dst = &mic
		}
		at := int(start * sr / time.Second)
		if need := at + len(pcm); len(*dst) < need {
			*dst = append(*dst, make([]float32, need-len(*dst))...)
		}
		for k, v := range pcm {
			(*dst)[at+k] += v
		}
		cursor = max(cursor, end)
	}
	tail := int(cursor*sr/time.Second) + sr // 1 s of silence at the end
	mic = pad(mic, tail)
	sys = pad(sys, tail)
	if echo != nil {
		d := int(echo.Delay * sr / time.Second)
		// direct path + two weak reflections
		taps := []struct {
			delay int
			gain  float64
		}{{d, echo.Gain}, {d + sr*7/1000, echo.Gain * 0.4}, {d + sr*19/1000, echo.Gain * 0.2}}
		for _, tp := range taps {
			for i := 0; i+tp.delay < len(mic); i++ {
				mic[i+tp.delay] += float32(tp.gain) * sys[i]
			}
		}
	}
	if err := transcribe.WriteWAV(filepath.Join(dir, meeting.MicFile), mic); err != nil {
		return nil, err
	}
	if err := transcribe.WriteWAV(filepath.Join(dir, meeting.SystemFile), sys); err != nil {
		return nil, err
	}
	b, _ := json.MarshalIndent(refs, "", "  ")
	return refs, os.WriteFile(filepath.Join(dir, "ref.json"), b, 0o644)
}

// LoadRefs reads ref.json written by Build.
func LoadRefs(dir string) ([]Ref, error) {
	b, err := os.ReadFile(filepath.Join(dir, "ref.json"))
	if err != nil {
		return nil, err
	}
	var refs []Ref
	if err := json.Unmarshal(b, &refs); err != nil {
		return nil, err
	}
	for i := range refs {
		refs[i].Start = time.Duration(refs[i].StartS * float64(time.Second))
		refs[i].End = time.Duration(refs[i].EndS * float64(time.Second))
	}
	return refs, nil
}

// Say renders text with macOS `say` as 16 kHz mono samples.
func Say(out, voice, text string) ([]float32, error) {
	cmd := exec.Command("say", "-v", voice, "-o", out, "--data-format=LEI16@16000", text)
	if b, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("say -v %s: %v %s", voice, err, b)
	}
	return transcribe.ReadWAV(out)
}

func pad(x []float32, n int) []float32 {
	if len(x) < n {
		x = append(x, make([]float32, n-len(x))...)
	}
	return x
}

// trimSilence drops leading/trailing near-silence so placement is exact.
func trimSilence(x []float32) []float32 {
	const th = 1e-3
	lo, hi := 0, len(x)
	for lo < hi && math.Abs(float64(x[lo])) < th {
		lo++
	}
	for hi > lo && math.Abs(float64(x[hi-1])) < th {
		hi--
	}
	return x[lo:hi]
}

// ---------------------------------------------------------------- scoring

// Metrics is the score of one run.
type Metrics struct {
	WERMe     float64 `json:"wer_me"`     // mic track ("Me" segments vs my lines)
	WERRemote float64 `json:"wer_remote"` // remote lines vs other segments
	// Diarization error rate of the raw sherpa-onnx turns on system.wav
	// (10 ms frames, 250 ms collar, overlap frames skipped).
	DER       float64 `json:"der"`
	Confusion float64 `json:"confusion"`
	Missed    float64 `json:"missed"`
	FalseAl   float64 `json:"false_alarm"`
	// Attribution: share of reference lines whose transcript text is
	// mostly under the right speaker label (after best label mapping).
	Attribution   float64 `json:"attribution"`
	SpeakersRef   int     `json:"speakers_ref"`
	SpeakersFound int     `json:"speakers_found"` // remote speakers in transcript
	AudioSeconds  float64 `json:"audio_s"`
	TotalSeconds  float64 `json:"total_s"`
	LoadSeconds   float64 `json:"load_s"`
	RTF           float64 `json:"rtf"` // total processing / audio
	PeakRSSMB     float64 `json:"peak_rss_mb"`
	EchoDropped   int     `json:"echo_dropped"`
	Hallucination int     `json:"hallucination_dropped"`
}

// Score compares a transcript with the reference.
func Score(t *meeting.Transcript, refs []Ref, st *transcribe.Stats) Metrics {
	var m Metrics
	var refMe, refRemote, hypMe, hypRemote []string
	remote := map[string]bool{}
	for _, r := range refs {
		w := transcribe.NormWords(r.Text)
		if r.Speaker == "me" {
			refMe = append(refMe, w...)
		} else {
			refRemote = append(refRemote, w...)
			remote[r.Speaker] = true
		}
	}
	found := map[meeting.SpeakerID]bool{}
	for _, s := range t.Segments {
		w := transcribe.NormWords(s.Text)
		if s.Speaker == meeting.Me {
			hypMe = append(hypMe, w...)
		} else {
			hypRemote = append(hypRemote, w...)
			found[s.Speaker] = true
		}
	}
	m.WERMe = WER(refMe, hypMe)
	m.WERRemote = WER(refRemote, hypRemote)
	m.SpeakersRef, m.SpeakersFound = len(remote), len(found)

	// Attribution: map hyp speaker -> ref speaker by overlapping time.
	ov := map[meeting.SpeakerID]map[string]time.Duration{}
	for _, s := range t.Segments {
		for _, r := range refs {
			o := min(s.End, r.End) - max(s.Start, r.Start)
			if o > 0 {
				if ov[s.Speaker] == nil {
					ov[s.Speaker] = map[string]time.Duration{}
				}
				ov[s.Speaker][r.Speaker] += o
			}
		}
	}
	mapping := bestMapping(ov)
	mapping[meeting.Me] = "me"
	good := 0
	for _, r := range refs {
		votes := map[string]time.Duration{}
		for _, s := range t.Segments {
			o := min(s.End, r.End) - max(s.Start, r.Start)
			if o > 0 {
				votes[mapping[s.Speaker]] += o
			}
		}
		best, bd := "", time.Duration(0)
		for k, v := range votes {
			if v > bd {
				best, bd = k, v
			}
		}
		if best == r.Speaker {
			good++
		}
	}
	if len(refs) > 0 {
		m.Attribution = float64(good) / float64(len(refs))
	}
	if st != nil {
		m.DER, m.Confusion, m.Missed, m.FalseAl = DER(refs, st.Turns)
		m.AudioSeconds = st.AudioSeconds
		m.TotalSeconds = st.Total.Seconds()
		m.LoadSeconds = st.Load.Seconds()
		if st.AudioSeconds > 0 {
			m.RTF = st.Total.Seconds() / st.AudioSeconds
		}
		m.EchoDropped, m.Hallucination = st.EchoDropped, st.Hallucination
	}
	return m
}

// bestMapping greedily maps hyp labels to ref labels by largest overlap,
// one-to-one.
func bestMapping[K comparable](ov map[K]map[string]time.Duration) map[K]string {
	type pair struct {
		h K
		r string
		d time.Duration
	}
	var ps []pair
	for h, m := range ov {
		for r, d := range m {
			ps = append(ps, pair{h, r, d})
		}
	}
	sort.Slice(ps, func(i, j int) bool {
		if ps[i].d != ps[j].d {
			return ps[i].d > ps[j].d
		}
		return fmt.Sprint(ps[i].h, ps[i].r) < fmt.Sprint(ps[j].h, ps[j].r)
	})
	out := map[K]string{}
	usedR := map[string]bool{}
	for _, p := range ps {
		if _, ok := out[p.h]; ok || usedR[p.r] {
			continue
		}
		out[p.h] = p.r
		usedR[p.r] = true
	}
	return out
}

// DER scores raw diarization turns against the remote reference lines.
func DER(refs []Ref, turns []transcribe.Turn) (der, conf, miss, fa float64) {
	const step = 10 * time.Millisecond
	const collar = 250 * time.Millisecond
	var end time.Duration
	for _, r := range refs {
		end = max(end, r.End)
	}
	for _, t := range turns {
		end = max(end, t.End)
	}
	n := int(end/step) + 1
	refAt := make([][]string, n)
	skip := make([]bool, n)
	for _, r := range refs {
		if r.Speaker == "me" {
			continue
		}
		for i := int(r.Start / step); i < int(r.End/step) && i < n; i++ {
			refAt[i] = append(refAt[i], r.Speaker)
		}
		for _, b := range []time.Duration{r.Start, r.End} {
			for i := int((b - collar) / step); i <= int((b+collar)/step); i++ {
				if i >= 0 && i < n {
					skip[i] = true
				}
			}
		}
	}
	hypAt := make([][]int, n)
	for _, t := range turns {
		for i := int(t.Start / step); i < int(t.End/step) && i < n; i++ {
			hypAt[i] = append(hypAt[i], t.Speaker)
		}
	}
	ov := map[int]map[string]time.Duration{}
	for i := 0; i < n; i++ {
		if len(refAt[i]) == 1 && len(hypAt[i]) >= 1 {
			for _, h := range hypAt[i] {
				if ov[h] == nil {
					ov[h] = map[string]time.Duration{}
				}
				ov[h][refAt[i][0]] += step
			}
		}
	}
	mp := bestMapping(ov)
	var refN, confN, missN, faN int
	for i := 0; i < n; i++ {
		if skip[i] || len(refAt[i]) > 1 {
			continue
		}
		switch {
		case len(refAt[i]) == 1:
			refN++
			if len(hypAt[i]) == 0 {
				missN++
			} else {
				ok := false
				for _, h := range hypAt[i] {
					if mp[h] == refAt[i][0] {
						ok = true
					}
				}
				if !ok {
					confN++
				}
			}
		case len(hypAt[i]) > 0:
			faN++
		}
	}
	if refN == 0 {
		return 0, 0, 0, 0
	}
	f := float64(refN)
	return float64(confN+missN+faN) / f, float64(confN) / f, float64(missN) / f, float64(faN) / f
}

// WER is the word error rate (substitutions+insertions+deletions)/len(ref).
func WER(ref, hyp []string) float64 {
	if len(ref) == 0 {
		if len(hyp) == 0 {
			return 0
		}
		return 1
	}
	prev := make([]int, len(hyp)+1)
	cur := make([]int, len(hyp)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ref); i++ {
		cur[0] = i
		for j := 1; j <= len(hyp); j++ {
			c := 1
			if ref[i-1] == hyp[j-1] {
				c = 0
			}
			cur[j] = min(prev[j-1]+c, prev[j]+1, cur[j-1]+1)
		}
		prev, cur = cur, prev
	}
	return float64(prev[len(hyp)]) / float64(len(ref))
}

// Format prints a transcript like the CLI does.
func Format(t *meeting.Transcript) string {
	names := map[meeting.SpeakerID]string{}
	for _, s := range t.Speakers {
		names[s.ID] = s.Name
	}
	var b strings.Builder
	for _, s := range t.Segments {
		fmt.Fprintf(&b, "[%s] %s: %s\n", clock(s.Start), names[s.Speaker], s.Text)
	}
	return b.String()
}

func clock(d time.Duration) string {
	s := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d:%02d", s/3600, s/60%60, s%60)
}
