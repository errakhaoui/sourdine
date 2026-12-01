package vocab

import (
	"regexp"
	"strings"
	"unicode"
)

// wordRe finds word tokens (letters, digits, inner ' and -).
var wordRe = regexp.MustCompile(`[\p{L}\p{N}]+(?:['’-][\p{L}\p{N}]+)*`)

// snapVocab replaces a near-miss of a vocabulary name with the name itself:
// whisper often hears "Pixelstore" as "Pixelstor" or "Pixel store" even
// with the word in its prompt. Only "name-like" entries (a capital or a
// digit, ≥ 5 letters) are snapped, so common words are never pulled toward
// the vocabulary; a 1–3 word window matches when its letters (accents,
// spaces and case ignored) are within 1 edit (≤ 7 letters) or 2 edits
// (longer) of the name, or have the same rough phonetic key, and start
// with the same sound.
func (s *Store) snapVocab(text string) string {
	s.mu.RLock()
	var names []string
	for _, e := range s.d.Words {
		if nameLike(e.Word) && len([]rune(normalize(e.Word))) >= 5 {
			names = append(names, e.Word)
		}
	}
	s.mu.RUnlock()
	if len(names) == 0 || text == "" {
		return text
	}
	locs := wordRe.FindAllStringIndex(text, -1)
	var b strings.Builder
	pos := 0
	for i := 0; i < len(locs); {
		best, bestN := "", 0
		for n := 3; n >= 1 && best == ""; n-- {
			if i+n > len(locs) {
				continue
			}
			win := locs[i : i+n]
			// Only spaces between the words of a window.
			if n > 1 && !onlySpaces(text, win) {
				continue
			}
			words := make([]string, n)
			for k, l := range win {
				words[k] = text[l[0]:l[1]]
			}
			if n > 1 && anyStop(words) {
				continue
			}
			got := strings.Join(words, " ")
			for _, name := range names {
				if got != name && near(normalize(got), normalize(name)) {
					best, bestN = name, n
					break
				}
			}
		}
		if best == "" {
			i++
			continue
		}
		start, end := locs[i][0], locs[i+bestN-1][1]
		b.WriteString(text[pos:start])
		b.WriteString(best)
		pos = end
		i += bestN
	}
	b.WriteString(text[pos:])
	return b.String()
}

func nameLike(w string) bool {
	for _, r := range w {
		if unicode.IsUpper(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func onlySpaces(text string, win [][]int) bool {
	for k := 1; k < len(win); k++ {
		if strings.TrimSpace(text[win[k-1][1]:win[k][0]]) != "" {
			return false
		}
	}
	return true
}

func anyStop(words []string) bool {
	for _, w := range words {
		if stop[strings.ToLower(w)] {
			return true
		}
	}
	return false
}

// near: a and b are normalized (lowercase letters/digits only).
func near(a, b string) bool {
	if a == b {
		return true
	}
	pa, pb := phonetic(a), phonetic(b)
	if a == "" || b == "" || pa == "" || pb == "" || pa[0] != pb[0] {
		return false
	}
	max := 1
	if len([]rune(b)) >= 8 {
		max = 2
	}
	return lev(a, b) <= max || pa == pb
}
