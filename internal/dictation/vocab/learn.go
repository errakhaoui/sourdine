package vocab

import (
	"strings"
	"time"
	"unicode"
)

const (
	maxTokens     = 2000
	maxSpan       = 3
	maxChangedPct = 0.4
	maxEditRatio  = 0.4
	minRewriteLen = 5 // the "user rewrote it" ratio only applies from this many words
)

type tok struct {
	core  string // word without edge punctuation
	start bool   // starts a sentence
}

func tokenize(s string) []tok {
	var out []tok
	start := true
	for _, f := range strings.Fields(s) {
		core := strings.TrimFunc(f, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		if core != "" {
			out = append(out, tok{core, start})
		}
		if core != "" || strings.ContainsAny(f, ".!?…") {
			switch f[len(f)-1] {
			case '.', '!', '?':
				start = true
			default:
				start = strings.HasSuffix(f, "…")
			}
		}
	}
	return out
}

type hunk struct{ a0, a1, b0, b1 int }

// diff returns the non-matching ranges between a and b (LCS on exact cores).
func diff(a, b []tok) []hunk {
	n, m := len(a), len(b)
	dp := make([]int32, (n+1)*(m+1))
	w := m + 1
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i].core == b[j].core {
				dp[i*w+j] = dp[(i+1)*w+j+1] + 1
			} else if dp[(i+1)*w+j] >= dp[i*w+j+1] {
				dp[i*w+j] = dp[(i+1)*w+j]
			} else {
				dp[i*w+j] = dp[i*w+j+1]
			}
		}
	}
	var hs []hunk
	i, j := 0, 0
	ci, cj := 0, 0 // start of current gap
	flush := func() {
		if i > ci || j > cj {
			hs = append(hs, hunk{ci, i, cj, j})
		}
	}
	for i < n && j < m {
		if a[i].core == b[j].core {
			flush()
			i++
			j++
			ci, cj = i, j
		} else if dp[(i+1)*w+j] >= dp[i*w+j+1] {
			i++
		} else {
			j++
		}
	}
	i, j = n, m
	flush()
	return hs
}

// Learn compares what was pasted with what the user left and learns plausible
// spelling fixes (see package doc). It returns the accepted changes (also the
// ones not yet trusted by Apply).
func (s *Store) Learn(inserted, edited string) []Change {
	a, b := tokenize(inserted), tokenize(edited)
	if len(a) == 0 || len(b) == 0 || len(a) > maxTokens || len(b) > maxTokens {
		return nil
	}
	hs := diff(a, b)
	if len(hs) == 0 {
		return nil
	}
	ca, cb := 0, 0
	for _, h := range hs {
		ca += h.a1 - h.a0
		cb += h.b1 - h.b0
	}
	if len(a) >= minRewriteLen &&
		(float64(ca)/float64(len(a)) > maxChangedPct || float64(cb)/float64(len(b)) > maxChangedPct) {
		return nil
	}
	type cand struct {
		from, to string
		proper   bool
	}
	var cands []cand
	for _, h := range hs {
		na, nb := h.a1-h.a0, h.b1-h.b0
		if na < 1 || na > maxSpan || nb < 1 || nb > maxSpan {
			continue
		}
		from, to, proper, ok := judge(a[h.a0:h.a1], b[h.b0:h.b1])
		if ok {
			cands = append(cands, cand{from, to, proper})
		}
	}
	if len(cands) == 0 {
		return nil
	}
	var changes []Change
	s.mu.Lock()
	now := time.Now()
	for _, c := range cands {
		if i := s.indexLocked(key(c.to)); i < 0 {
			if err := s.insertWordLocked(c.to, true); err != nil {
				continue
			}
		}
		s.upsertReplacementLocked(c.from, c.to, c.proper, now)
		changes = append(changes, Change{From: c.from, To: c.to})
	}
	err := s.saveLocked()
	s.mu.Unlock()
	_ = err
	s.fire()
	return changes
}

func (s *Store) upsertReplacementLocked(from, to string, proper bool, now time.Time) {
	for i, r := range s.d.Replacements {
		if r.From != from {
			continue
		}
		if r.To == to {
			s.d.Replacements[i].Count++
			s.d.Replacements[i].Proper = s.d.Replacements[i].Proper || proper
		} else {
			s.d.Replacements[i] = replacement{From: from, To: to, Count: 1, Proper: proper, Added: now}
		}
		return
	}
	if len(s.d.Replacements) >= MaxReplacements {
		v := 0
		for i, r := range s.d.Replacements {
			o := s.d.Replacements[v]
			if r.Count < o.Count || (r.Count == o.Count && r.Added.Before(o.Added)) {
				v = i
			}
		}
		s.d.Replacements = append(s.d.Replacements[:v], s.d.Replacements[v+1:]...)
	}
	s.d.Replacements = append(s.d.Replacements, replacement{From: from, To: to, Count: 1, Proper: proper, Added: now})
}

func join(ts []tok, lower bool) string {
	p := make([]string, len(ts))
	for i, t := range ts {
		p[i] = t.core
		if lower {
			p[i] = strings.ToLower(t.core)
		}
	}
	return strings.Join(p, " ")
}

// judge decides whether replacing a-span by b-span is a plausible spelling fix.
func judge(a, b []tok) (from, to string, proper, ok bool) {
	from, to = join(a, true), join(b, false)
	if allStop(a) || allStop(b) {
		return
	}
	if from == strings.ToLower(to) { // case-only change
		if a[0].start || b[0].start || !hasUpper(to) {
			return
		}
		return from, to, true, true
	}
	na, nb := normalize(from), normalize(to)
	longest := max(len([]rune(na)), len([]rune(nb)))
	if longest < 4 {
		return
	}
	d := lev(na, nb)
	if dp := lev(phonetic(na), phonetic(nb)); dp < d {
		d = dp
	}
	if float64(d)/float64(longest) > maxEditRatio {
		return
	}
	return from, to, looksProper(b), true
}

// looksProper: inner capital, digit, or a capital that is not just a sentence start.
func looksProper(b []tok) bool {
	for i, t := range b {
		rs := []rune(t.core)
		for k, r := range rs {
			if unicode.IsDigit(r) {
				return true
			}
			if k > 0 && unicode.IsUpper(r) {
				return true
			}
		}
		if unicode.IsUpper(rs[0]) && !(i == 0 && t.start) {
			return true
		}
	}
	return false
}

func hasUpper(s string) bool {
	for _, r := range s {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

var stop = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`le la les un une des de du et ou à a au aux en dans sur pour par avec sans que qui quoi ce cet cette ces
		je tu il elle on nous vous ils elles ne pas est sont mon ma mes ton ta tes son sa ses se si mais donc or ni y d l j m n s t c qu
		the an and of to in for with is are was be it this that i you he she we they at by as not but`) {
		m[w] = true
	}
	return m
}()

func allStop(ts []tok) bool {
	for _, t := range ts {
		if !stop[strings.ToLower(t.core)] {
			return false
		}
	}
	return true
}

var accents = strings.NewReplacer(
	"à", "a", "â", "a", "ä", "a", "á", "a", "ã", "a", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"î", "i", "ï", "i", "í", "i", "ô", "o", "ö", "o", "ó", "o", "õ", "o", "ù", "u", "û", "u",
	"ü", "u", "ú", "u", "ç", "c", "ñ", "n", "œ", "oe", "æ", "ae")

// normalize lowercases, strips accents and everything that is not a letter/digit.
func normalize(s string) string {
	s = accents.Replace(strings.ToLower(s))
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// phonetic is a rough French/English-ish key so that "cubernetes" ~ "kubernetes".
func phonetic(s string) string {
	s = strings.NewReplacer("ph", "f", "ck", "k", "ch", "k", "qu", "k", "ou", "u", "ee", "i", "ea", "i").Replace(s)
	rs := []rune(s)
	var out []rune
	for i, r := range rs {
		switch r {
		case 'c':
			if i+1 < len(rs) && strings.ContainsRune("eiy", rs[i+1]) {
				r = 's'
			} else {
				r = 'k'
			}
		case 'q':
			r = 'k'
		case 'z':
			r = 's'
		case 'y':
			r = 'i'
		case 'h':
			continue
		}
		if n := len(out); n > 0 && out[n-1] == r {
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

func lev(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			c := 1
			if ra[i-1] == rb[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}
