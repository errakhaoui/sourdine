package vocab

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// active reports whether a replacement may be used by Apply: seen twice, or
// the target is a proper noun / brand / tech term.
func (r replacement) active() bool { return r.Count >= 2 || r.Proper }

type match struct {
	start, end int
	to         string
}

// Apply rewrites text with the active learned replacements: whole words,
// case-insensitive on From, output To. If the match starts a sentence in
// capitalized form and To is all lowercase at its start, To is capitalized.
func (s *Store) Apply(text string) string {
	return s.snapVocab(s.applyReplacements(text))
}

func (s *Store) applyReplacements(text string) string {
	if text == "" {
		return text
	}
	s.mu.RLock()
	var reps []replacement
	for _, r := range s.d.Replacements {
		if r.active() {
			reps = append(reps, r)
		}
	}
	s.mu.RUnlock()
	if len(reps) == 0 {
		return text
	}
	lower := strings.ToLower(text)
	var ms []match
	for _, r := range reps {
		first := strings.Fields(r.From)
		if len(first) == 0 || !strings.Contains(lower, first[0]) {
			continue
		}
		parts := make([]string, len(first))
		for i, p := range first {
			parts[i] = regexp.QuoteMeta(p)
		}
		re, err := regexp.Compile(`(?i)` + strings.Join(parts, `\s+`))
		if err != nil {
			continue
		}
		for _, loc := range re.FindAllStringIndex(text, -1) {
			if !wholeAt(text, loc[0], loc[1]) {
				continue
			}
			to := r.To
			if startsSentence(text, loc[0]) {
				if f, _ := utf8.DecodeRuneInString(text[loc[0]:]); unicode.IsUpper(f) {
					to = upperFirst(to)
				}
			}
			ms = append(ms, match{loc[0], loc[1], to})
		}
	}
	if len(ms) == 0 {
		return text
	}
	sort.SliceStable(ms, func(i, j int) bool {
		if ms[i].start != ms[j].start {
			return ms[i].start < ms[j].start
		}
		return ms[i].end > ms[j].end
	})
	var b strings.Builder
	pos := 0
	for _, m := range ms {
		if m.start < pos {
			continue // overlaps a longer/earlier match
		}
		b.WriteString(text[pos:m.start])
		b.WriteString(m.to)
		pos = m.end
	}
	b.WriteString(text[pos:])
	return b.String()
}

func wholeAt(text string, start, end int) bool {
	if start > 0 {
		if r, _ := utf8.DecodeLastRuneInString(text[:start]); isWordRune(r) {
			return false
		}
	}
	if end < len(text) {
		if r, _ := utf8.DecodeRuneInString(text[end:]); isWordRune(r) {
			return false
		}
	}
	return true
}

func startsSentence(text string, i int) bool {
	for i > 0 {
		r, sz := utf8.DecodeLastRuneInString(text[:i])
		if r == '\n' || r == '.' || r == '!' || r == '?' || r == '…' {
			return true
		}
		if !unicode.IsSpace(r) {
			return false
		}
		i -= sz
	}
	return true
}

func upperFirst(s string) string {
	r, sz := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError || unicode.IsUpper(r) {
		return s
	}
	return string(unicode.ToUpper(r)) + s[sz:]
}
