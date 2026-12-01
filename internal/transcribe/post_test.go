package transcribe

import (
	"math"
	"reflect"
	"testing"
	"time"

	"sourdine/internal/meeting"
	"sourdine/internal/transcribe/whisper"
)

func s(sec float64) time.Duration { return time.Duration(math.Round(sec*1000)) * time.Millisecond }

func TestIsHallucination(t *testing.T) {
	bad := []string{
		"Sous-titrage ST' 501",
		"Sous-titres réalisés par la communauté d'Amara.org",
		"Thank you for watching!",
		"Merci d'avoir regardé cette vidéo.",
		"...",
		"",
	}
	for _, x := range bad {
		if !isHallucination(x) {
			t.Errorf("%q should be flagged", x)
		}
	}
	good := []string{
		"Merci à tous, à bientôt.",
		"Thanks everyone, have a good day.",
		"On regarde le titrage du document ensemble ?",
		"Sous-titrage : il faut vérifier les délais de livraison avec le prestataire avant vendredi.",
	}
	for _, x := range good {
		if isHallucination(x) {
			t.Errorf("%q flagged by mistake", x)
		}
	}
}

func TestCleanText(t *testing.T) {
	cases := map[string]string{
		"  [Musique]  ":                      "",
		"(rires) Oui, bien sûr.":             "Oui, bien sûr.",
		"♪ ♪":                                "",
		"C’est   parti.":                     "C'est parti.",
		"Merci. Merci. Merci. Merci. Merci.": "Merci.",
		"Oui oui, d'accord.":                 "Oui oui, d'accord.",
		"on y va on y va on y va on y va":    "on y va",
		" - ":                                "",
	}
	for in, want := range cases {
		if got := cleanText(in); got != want {
			t.Errorf("cleanText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormWords(t *testing.T) {
	got := normWords("L'équipe, c'est TOP ! Ready?")
	want := []string{"l", "équipe", "c", "est", "top", "ready"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestDropEcho(t *testing.T) {
	sys := []piece{
		{Start: s(10), End: s(15), Speaker: "c0", Text: "Nous visons la fin du mois prochain, si la validation se passe bien."},
		{Start: s(30), End: s(31), Speaker: "c1", Text: "Merci à tous."},
	}
	mic := []piece{
		// pure echo, slightly delayed, one word misheard
		{Start: s(10.1), End: s(15.1), Speaker: meeting.Me, Text: "Nous visons la fin du mois prochain si la validation se passe bien"},
		// echo then my own answer in the same segment: the echo is trimmed
		{Start: s(11), End: s(20), Speaker: meeting.Me, Text: "si la validation se passe bien. Parfait, je prépare la démo."},
		// same words, but said later by me: kept
		{Start: s(33), End: s(34), Speaker: meeting.Me, Text: "Merci à tous, à bientôt."},
		// unrelated, simultaneous (double talk): kept
		{Start: s(12), End: s(14), Speaker: meeting.Me, Text: "Attends, je ne t'entends pas bien."},
	}
	kept, dropped := dropEcho(mic, sys)
	if dropped != 1 {
		t.Fatalf("dropped %d, want 1: %+v", dropped, kept)
	}
	var texts []string
	for _, k := range kept {
		texts = append(texts, k.Text)
	}
	want := []string{"Parfait, je prépare la démo.", "Merci à tous, à bientôt.", "Attends, je ne t'entends pas bien."}
	if !reflect.DeepEqual(texts, want) {
		t.Errorf("kept %q, want %q", texts, want)
	}
	if kept[0].Start <= s(11) {
		t.Errorf("trimmed piece should start later, got %v", kept[0].Start)
	}
}

func TestDropCrossTalk(t *testing.T) {
	sys := []piece{
		{Start: s(40), End: s(44), Speaker: "c2", Text: "Do we have a marketing plan ready for the launch?"},
		{Start: s(43.5), End: s(44.4), Speaker: "c2", Text: "Oui, la campagne."},
		{Start: s(43.5), End: s(48), Speaker: "c1", Text: "Oui, la campagne est prête, il reste seulement à valider le budget."},
	}
	got := dropCrossTalk(sys)
	if len(got) != 2 || got[1].Speaker != "c1" {
		t.Errorf("got %+v", got)
	}
}

func TestMergePieces(t *testing.T) {
	ps := []piece{
		{Start: s(5), End: s(6), Speaker: "c0", Text: "Deux."},
		{Start: s(0), End: s(2), Speaker: "c0", Text: "Un,"},
		{Start: s(2.5), End: s(4.5), Speaker: "c0", Text: "et"},
		{Start: s(6.2), End: s(7), Speaker: meeting.Me, Text: "Oui."},
		{Start: s(7.5), End: s(8), Speaker: "c0", Text: "Trois."},
		{Start: s(10), End: s(11), Speaker: "c0", Text: "Quatre."}, // gap 2 s: new paragraph
		{Start: s(11), End: s(11), Speaker: "c0", Text: ""},
	}
	got := mergePieces(ps, MergeGap)
	want := []piece{
		{Start: s(0), End: s(6), Speaker: "c0", Text: "Un, et Deux."},
		{Start: s(6.2), End: s(7), Speaker: meeting.Me, Text: "Oui."},
		{Start: s(7.5), End: s(8), Speaker: "c0", Text: "Trois."},
		{Start: s(10), End: s(11), Speaker: "c0", Text: "Quatre."},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestBuildTranscript(t *testing.T) {
	ps := []piece{
		{Start: s(0), End: s(1), Speaker: "c3", Text: "Bonjour."},
		{Start: s(1), End: s(2), Speaker: meeting.Me, Text: "Salut."},
		{Start: s(2), End: s(3), Speaker: "c0", Text: "Hello."},
		{Start: s(3), End: s(4), Speaker: "c3", Text: "Ça va ?"},
	}
	tr := buildTranscript(ps, true)
	wantSp := []meeting.Speaker{
		{ID: "me", Name: "Me", IsMe: true},
		{ID: "s1", Name: "Speaker 1"},
		{ID: "s2", Name: "Speaker 2"},
	}
	if !reflect.DeepEqual(tr.Speakers, wantSp) {
		t.Errorf("speakers %+v", tr.Speakers)
	}
	var ids []meeting.SpeakerID
	for _, sg := range tr.Segments {
		ids = append(ids, sg.Speaker)
	}
	if !reflect.DeepEqual(ids, []meeting.SpeakerID{"s1", "me", "s2", "s1"}) {
		t.Errorf("ids %v", ids)
	}
	// no mic track, no "Me"
	tr = buildTranscript(ps[2:3], false)
	if len(tr.Speakers) != 1 || tr.Speakers[0].ID != "s1" {
		t.Errorf("speakers %+v", tr.Speakers)
	}
	// empty transcript still has non-nil slices (JSON [] not null)
	tr = buildTranscript(nil, false)
	if tr.Segments == nil || tr.Speakers == nil {
		t.Error("nil slices")
	}
}

func TestPackChunks(t *testing.T) {
	turns := []turn{
		{s(0), s(2), "c0"},
		{s(2.5), s(4), "c0"},   // gap 0.5: same chunk
		{s(4.1), s(6), "c1"},   // other speaker: no padding into it
		{s(9), s(10), "c0"},    // gap 3 s after c0's last
		{s(10.5), s(40), "c0"}, // would exceed max len: new chunk
	}
	got := packChunks(turns, 1500*time.Millisecond, 25*time.Second, 200*time.Millisecond, s(41))
	want := []chunk{
		{Start: 0, End: s(4.1), Speaker: "c0", Speech: s(3.5)},
		{Start: s(4), End: s(6.2), Speaker: "c1", Speech: s(1.9)},
		{Start: s(8.8), End: s(10.2), Speaker: "c0", Speech: s(1)},
		{Start: s(10.3), End: s(40.2), Speaker: "c0", Speech: s(29.5)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestPacks(t *testing.T) {
	spans := []chunk{
		{Start: s(0), End: s(5), Speaker: "c0"},
		{Start: s(5), End: s(8), Speaker: "c1"},
		{Start: s(8), End: s(10), Speaker: "c0"},
		{Start: s(10), End: s(30), Speaker: "c0"}, // does not fit with the first two
	}
	turns := []turn{{s(0), s(5), "c0"}, {s(4.5), s(8), "c1"}}
	ps := makePacks(spans, turns, 28*time.Second)
	if len(ps) != 3 {
		t.Fatalf("got %d packs: %+v", len(ps), ps)
	}
	p := ps[0]
	if p.Speaker != "c0" || len(p.Spans) != 2 || p.Speech != s(7) || p.Overlap != s(0.5) {
		t.Errorf("pack0 %+v", p)
	}
	if p.length() != s(7.6) {
		t.Errorf("length %v", p.length())
	}
	pcm := make([]float32, int(s(10).Seconds()*meeting.SampleRate))
	if n := len(p.audio(pcm)); n != int(7.6*meeting.SampleRate) {
		t.Errorf("audio len %d", n)
	}
	// glued time -> track time
	for _, c := range []struct {
		in   time.Duration
		span int
		out  time.Duration
	}{
		{s(1), 0, s(1)},
		{s(5.1), 0, s(5)},   // early in the gap: end of span 0
		{s(5.5), 1, s(8)},   // late in the gap: start of span 1
		{s(6.0), 1, s(8.4)}, // 5 + 0.6 gap = 5.6 -> span 1 at +0.4
		{s(99), 1, s(10)},
	} {
		i, tt := p.at(c.in)
		if i != c.span || tt != c.out {
			t.Errorf("at(%v) = %d,%v want %d,%v", c.in, i, tt, c.span, c.out)
		}
	}
	// a Whisper segment spanning both spans is split by token times
	seg := whisper.Segment{T0: s(3), T1: s(7), Text: " fin. Début", Tokens: []whisper.Token{
		{Text: " fin", T0: s(3), T1: s(4), DTW: -1},
		{Text: ".", T0: s(4), T1: s(4.2), DTW: -1},
		{Text: " D", T0: s(5.7), T1: s(6), DTW: -1},
		{Text: "\xc3", T0: s(6), T1: s(6.1), DTW: -1}, // first byte of "é"
		{Text: "\xa9but", T0: s(6.1), T1: s(7), DTW: -1},
	}}
	got := p.split(seg, "fr")
	if len(got) != 2 || got[0].Text != "fin." || got[1].Text != "Début" ||
		got[0].Start != s(3) || got[0].End != s(4.2) || got[1].Start != s(8.1) || got[1].End != s(9.4) {
		t.Errorf("split %+v", got)
	}
}

func TestDominant(t *testing.T) {
	m := map[string]time.Duration{"fr": s(10), "en": s(3)}
	if dominant(m, 0.6) != "fr" {
		t.Error("fr")
	}
	m["en"] = s(9)
	if dominant(m, 0.6) != "" {
		t.Error("no majority")
	}
	if dominant(nil, 0) != "" {
		t.Error("empty")
	}
}

func TestUncovered(t *testing.T) {
	speech := []turn{{s(10), s(14), ""}, {s(14.3), s(16), ""}, {s(20), s(20.5), ""}, {s(30), s(31), ""}}
	span := chunk{Start: s(9), End: s(25), Speaker: "c0"}
	ps := []piece{{Start: s(10), End: s(12)}}
	got := uncovered(speech, span, ps, time.Second)
	// [12.3,14] + [14.3,16] merged; [20,20.5] too short; [30,31] outside span
	want := []turn{{s(12.3), s(16), "c0"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	if g := uncovered(speech[:1], span, []piece{{Start: s(9), End: s(15)}}, time.Second); len(g) != 0 {
		t.Errorf("fully covered: %+v", g)
	}
}
