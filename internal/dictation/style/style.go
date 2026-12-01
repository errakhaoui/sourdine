package style

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	fillerRe  = regexp.MustCompile(`(?i)(?:euh+|heu+|hum+|hmm+|bah|um+|uh+|erm+)`)
	multiSp   = regexp.MustCompile(`[ \t]{2,}`)
	spBeforeN = regexp.MustCompile(`[ \t]+\n`)
	spAfterN  = regexp.MustCompile(`\n[ \t]+`)
	frPunct   = regexp.MustCompile(`([\p{L}\p{N})\]"»])[ \t]?([?!:;]+)(\s|$)`)
	frOpen    = regexp.MustCompile(`« `)
	frClose   = regexp.MustCompile(` »`)
	spBefPunc = regexp.MustCompile(`[ \t]+([,.])`)
)

// Format applies spoken commands, filler removal and the style of the
// target application. It never returns "" when the input had words.
func Format(text string, c Context) string {
	orig := strings.TrimSpace(text)
	if orig == "" {
		return ""
	}
	t := applyCommands(orig)
	t = removeFillers(t)
	t = multiSp.ReplaceAllString(t, " ")
	t = spBeforeN.ReplaceAllString(t, "\n")
	t = spAfterN.ReplaceAllString(t, "\n")
	t = strings.Trim(t, " \t")

	// Style only the body; keep newlines produced by commands at the edges.
	lead := t[:len(t)-len(strings.TrimLeft(t, "\n"))]
	t = t[len(lead):]
	core := strings.TrimRight(t, "\n")
	trail := t[len(core):]

	k := KindOf(c.BundleID)
	core = applyKind(core, k)
	if isFrench(c.Lang) && (k == Doc || k == Mail) {
		core = frenchTypography(core)
	}
	out := strings.Trim(lead+core+trail, " \t")
	if strings.TrimSpace(out) == "" && !strings.Contains(out, "\n") {
		return orig
	}
	return out
}

func isFrench(lang string) bool {
	l := strings.ToLower(strings.TrimSpace(lang))
	return l == "fr" || strings.HasPrefix(l, "fr-") || strings.HasPrefix(l, "fr_")
}

func removeFillers(text string) string {
	for iter := 0; iter < 64; iter++ {
		done := true
		for _, m := range fillerRe.FindAllStringIndex(text, -1) {
			s, e := m[0], m[1]
			if !boundaryOK(text, s, e) {
				continue
			}
			text = dropFiller(text, s, e)
			done = false
			break
		}
		if done {
			break
		}
	}
	return text
}

func dropFiller(text string, s, e int) string {
	left := strings.TrimRight(text[:s], " \t")
	right := strings.TrimLeft(text[e:], " \t")
	upper := false
	if r, _ := utf8.DecodeRuneInString(text[s:]); unicode.IsUpper(r) {
		upper = true
	}
	switch {
	case strings.HasPrefix(right, "..."):
		right = strings.TrimLeft(right[3:], " \t")
	case strings.HasPrefix(right, "…"):
		right = strings.TrimLeft(right[len("…"):], " \t")
	}
	if strings.HasPrefix(right, ",") {
		if left == "" || strings.HasSuffix(left, ",") {
			right = strings.TrimLeft(right[1:], " \t")
		}
	}
	if strings.HasSuffix(left, ",") && right != "" && strings.ContainsRune(".?!…;:", rune(right[0])) {
		left = strings.TrimRight(left[:len(left)-1], " \t")
	}
	atStart := left == "" || strings.HasSuffix(left, ".") || strings.HasSuffix(left, "?") ||
		strings.HasSuffix(left, "!") || strings.HasSuffix(left, "\n")
	if upper && atStart {
		right = upperFirst(right)
	}
	switch {
	case left == "":
		return right
	case right == "":
		return left
	case strings.ContainsRune(",.;:!?…", rune(right[0])):
		return left + right
	case strings.HasSuffix(left, "\n"):
		return left + right
	default:
		return left + " " + right
	}
}

func upperFirst(s string) string {
	r, sz := utf8.DecodeRuneInString(s)
	if sz == 0 || !unicode.IsLower(r) {
		return s
	}
	return string(unicode.ToUpper(r)) + s[sz:]
}

func lowerFirst(s string) string {
	r, sz := utf8.DecodeRuneInString(s)
	if sz == 0 || !unicode.IsUpper(r) {
		return s
	}
	return string(unicode.ToLower(r)) + s[sz:]
}

// looksLikeIdent reports whether the first word should not be re-cased.
func looksLikeIdent(s string) bool {
	w := s
	if i := strings.IndexAny(w, " \t\n"); i >= 0 {
		w = w[:i]
	}
	w = strings.TrimRight(w, ".,;:!?…")
	if strings.ContainsAny(w, "._/@#\\") {
		return true
	}
	for i, r := range w {
		if i > 0 && unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// singleSentence: no newline and no inner sentence terminator.
func singleSentence(s string) bool {
	if strings.Contains(s, "\n") {
		return false
	}
	body := strings.TrimRight(s, ".?!… ")
	for i, r := range body {
		if !strings.ContainsRune(".?!…", r) {
			continue
		}
		if i+1 >= len(body) || body[i+1] == ' ' || body[i+1] == '\t' {
			return false
		}
	}
	return true
}

func dropFinalPeriod(s string) string {
	if strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "..") {
		return strings.TrimRight(s[:len(s)-1], " \t")
	}
	return s
}

func applyKind(s string, k Kind) string {
	if s == "" {
		return s
	}
	switch k {
	case Chat:
		if singleSentence(s) {
			s = dropFinalPeriod(s)
		}
	case Code:
		if singleSentence(s) {
			s = dropFinalPeriod(s)
			// Only short command-like dictations ("Git status.") lose their
			// capital: a prose prompt (e.g. to an AI in a terminal) or a
			// name like "Kubernetes deploy failed" keeps it.
			if !looksLikeIdent(s) && lowerableWord(s) && len(strings.Fields(s)) <= 3 && !properNoun(s) {
				s = lowerFirst(s)
			}
		}
	case Mail, Doc:
		if !looksLikeIdent(s) {
			s = upperFirst(s)
		}
		s = ensureFinalPunct(s)
	}
	return s
}

// properNoun: first word is a known name that must keep its capital.
func properNoun(s string) bool {
	w := strings.ToLower(strings.TrimRight(strings.Fields(s)[0], ",;:!?"))
	switch w {
	case "kubernetes", "docker", "github", "gitlab", "slack", "figma", "notion", "postgres", "postgresql", "python", "go", "java", "linux", "macos", "windows", "google", "claude":
		return true
	}
	return false
}

// lowerableWord: first word is Capitalized + lowercase only ("Git", "Hello").
func lowerableWord(s string) bool {
	w := s
	if i := strings.IndexAny(w, " \t"); i >= 0 {
		w = w[:i]
	}
	w = strings.TrimRight(w, ",;:!?")
	if utf8.RuneCountInString(w) < 2 {
		return false
	}
	for i, r := range w {
		if i == 0 {
			if !unicode.IsUpper(r) {
				return false
			}
		} else if !unicode.IsLower(r) {
			return false
		}
	}
	return true
}

func ensureFinalPunct(s string) string {
	s = strings.TrimRight(s, " \t")
	if s == "" {
		return s
	}
	last, _ := utf8.DecodeLastRuneInString(s)
	switch {
	case last == ',' || last == ';':
		return s[:len(s)-1] + "."
	case unicode.IsLetter(last) || unicode.IsDigit(last):
		return s + "."
	}
	return s
}

func frenchTypography(s string) string {
	s = frPunct.ReplaceAllString(s, "$1 $2$3")
	s = frOpen.ReplaceAllString(s, "« ")
	s = frClose.ReplaceAllString(s, " »")
	return s
}
