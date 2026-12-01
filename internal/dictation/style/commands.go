package style

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type cmdKind int

const (
	cmdNewline cmdKind = iota // out = "\n" or "\n\n"
	cmdMark                   // punctuation glued to the previous word
	cmdOpen                   // opening quote/bracket: space before, glued after
	cmdClose                  // closing quote/bracket: glued before
	cmdDash                   // spaced dash
)

type command struct {
	re         *regexp.Regexp
	kind       cmdKind
	out        string
	needPunct  bool // newline-like: must touch punctuation or text edge
	guardDet   bool // skip after a determiner ("le point d'interrogation")
	needBefore bool // skip when nothing precedes
	guardNum   bool // skip next to numbers ("trois virgule cinq")
	badNext    map[string]bool
	badPrev    map[string]bool
}

func set(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

var determiners = set("le", "la", "les", "l", "un", "une", "ce", "cet", "cette", "ces",
	"du", "des", "au", "aux", "mon", "ma", "mes", "ton", "ta", "tes", "son", "sa", "ses",
	"notre", "votre", "leur", "de", "d", "the", "a", "an", "this", "that", "my", "your",
	"his", "her", "our", "their", "any", "each", "every", "no", "of", "to")

var numberWords = set("zéro", "zero", "un", "deux", "trois", "quatre", "cinq", "six", "sept",
	"huit", "neuf", "dix", "one", "two", "three", "four", "five", "seven", "eight", "nine", "ten")

func c(pat string, k cmdKind, out string) *command {
	return &command{re: regexp.MustCompile(`(?i)` + pat), kind: k, out: out}
}

// Order matters: longer / more specific phrases first.
var commands = func() []*command {
	cs := []*command{
		c(`(?:retour\s+)?à\s+la\s+ligne`, cmdNewline, "\n"),
		c(`new\s+line`, cmdNewline, "\n"),
		c(`nouveau\s+paragraphe`, cmdNewline, "\n\n"),
		c(`new\s+paragraph`, cmdNewline, "\n\n"),

		c(`ouvrez\s+les\s+guillemets`, cmdOpen, "«"),
		c(`fermez\s+les\s+guillemets`, cmdClose, "»"),
		c(`open\s+quotes?`, cmdOpen, `"`),
		c(`close\s+quotes?`, cmdClose, `"`),
		c(`ouvrez\s+la\s+parenth[èe]se`, cmdOpen, "("),
		c(`fermez\s+la\s+parenth[èe]se`, cmdClose, ")"),

		c(`points?\s+d['’]interrogation`, cmdMark, "?"),
		c(`points?\s+d['’]exclamation`, cmdMark, "!"),
		c(`points?[\s-]virgule`, cmdMark, ";"),
		c(`points\s+de\s+suspension`, cmdMark, "…"),
		c(`deux[\s-]points`, cmdMark, ":"),
		c(`question\s+mark`, cmdMark, "?"),
		c(`exclamation\s+(?:mark|point)`, cmdMark, "!"),
		c(`semi-?colon`, cmdMark, ";"),
		c(`colon`, cmdMark, ":"),
		c(`virgule`, cmdMark, ","),
		c(`comma`, cmdMark, ","),
		c(`tiret`, cmdDash, "-"),
	}
	for _, x := range cs {
		switch x.kind {
		case cmdNewline:
			x.needPunct, x.guardDet = true, true
		case cmdMark, cmdDash:
			x.guardDet = true
		}
		switch x.out {
		case ":", ",", ";":
			x.needBefore = true
		}
		if x.out == "," {
			x.guardNum = true
		}
		if x.kind == cmdDash {
			x.badNext = set("du", "bas", "haut", "de")
		}
	}
	// "deux points": must not be a score/quantity.
	dp := cs[14]
	dp.badPrev = set("marqué", "marque", "gagné", "gagne", "perdu", "ajouté", "retiré",
		"avec", "pour", "plus", "moins", "que", "et", "ou", "environ", "seulement", "encore",
		"vaut", "valent", "font", "obtenu", "pris", "perd", "gagner", "perdre")
	dp.badNext = set("de", "du", "des", "d", "à", "au", "aux", "en", "sur", "dans",
		"partout", "d'écart", "pour", "chacun")
	return cs
}()

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '\'' || r == '’' || r == '-'
}

func boundaryOK(s string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:start])
		if isWordRune(r) {
			return false
		}
	}
	if end < len(s) {
		r, _ := utf8.DecodeRuneInString(s[end:])
		if isWordRune(r) {
			return false
		}
	}
	return true
}

func prevWord(before string) string {
	b := strings.TrimRight(before, " \t")
	i := len(b)
	for i > 0 {
		r, sz := utf8.DecodeLastRuneInString(b[:i])
		if !isWordRune(r) {
			break
		}
		i -= sz
	}
	w := strings.ToLower(b[i:])
	if j := strings.LastIndexAny(w, "'’"); j >= 0 && j == len(w)-len("'") {
		w = w[:j]
	}
	return w
}

func nextWord(after string) string {
	a := strings.TrimLeft(after, " \t")
	i := 0
	for i < len(a) {
		r, sz := utf8.DecodeRuneInString(a[i:])
		if !isWordRune(r) {
			break
		}
		i += sz
	}
	return strings.ToLower(a[:i])
}

func isNumber(w string) bool {
	if w == "" {
		return false
	}
	if numberWords[w] {
		return true
	}
	r, _ := utf8.DecodeRuneInString(w)
	return unicode.IsDigit(r)
}

const punctSet = ",.;:!?…\n"

func endsWithPunct(s string) bool {
	s = strings.TrimRight(s, " \t")
	if s == "" {
		return true
	}
	return strings.ContainsRune(punctSet, rune(s[len(s)-1])) || strings.HasSuffix(s, "…")
}

func startsWithPunct(s string) bool {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(s)
	return strings.ContainsRune(punctSet, r)
}

// stripLead drops spaces and one whisper-added "." or "," (never "...").
func stripLead(s string) string {
	s = strings.TrimLeft(s, " \t")
	if len(s) > 0 && (s[0] == '.' || s[0] == ',') && !strings.HasPrefix(s, "..") {
		s = s[1:]
	}
	return strings.TrimLeft(s, " \t")
}

func startsWordish(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func applyCommands(text string) string {
	for _, cm := range commands {
		for iter := 0; iter < 64; iter++ {
			next, ok := applyOne(text, cm)
			if !ok {
				break
			}
			text = next
		}
	}
	return text
}

func applyOne(text string, cm *command) (string, bool) {
	for _, m := range cm.re.FindAllStringIndex(text, -1) {
		s, e := m[0], m[1]
		if !boundaryOK(text, s, e) {
			continue
		}
		before, after := text[:s], text[e:]
		bt := strings.TrimRight(before, " \t")
		if cm.needBefore && strings.TrimSpace(bt) == "" {
			continue
		}
		if cm.needPunct && !endsWithPunct(before) && !startsWithPunct(after) {
			continue
		}
		pw, nw := prevWord(before), nextWord(after)
		if cm.guardDet && determiners[pw] {
			continue
		}
		if cm.badPrev[pw] || cm.badNext[nw] {
			continue
		}
		if cm.guardNum && (isNumber(pw) || isNumber(nw)) {
			continue
		}
		return rewrite(cm, bt, after), true
	}
	return text, false
}

func rewrite(cm *command, bt, after string) string {
	switch cm.kind {
	case cmdNewline:
		bt = strings.TrimRight(bt, ",;")
		return bt + cm.out + stripLead(after)
	case cmdMark:
		bt = strings.TrimRight(bt, ".,")
		a := strings.TrimLeft(after, " \t")
		if strings.HasPrefix(a, cm.out) {
			a = a[len(cm.out):]
		}
		a = stripLead(a)
		if a != "" && startsWordish(a) || strings.HasPrefix(a, "«") || strings.HasPrefix(a, `"`) {
			a = " " + a
		}
		return bt + cm.out + a
	case cmdOpen:
		bt = strings.TrimRight(bt, ",")
		a := strings.TrimLeft(after, " \t")
		sp := " "
		if bt == "" {
			sp = ""
		}
		if cm.out == "(" || cm.out == `"` {
			return bt + sp + cm.out + a
		}
		return bt + sp + cm.out + " " + a
	case cmdClose:
		a := after
		if a != "" && startsWordish(strings.TrimLeft(a, " \t")) {
			a = " " + strings.TrimLeft(a, " \t")
		}
		if cm.out == "»" {
			return bt + " " + cm.out + a
		}
		return bt + cm.out + a
	default: // dash
		a := strings.TrimLeft(after, " \t")
		return bt + " " + cm.out + " " + a
	}
}
