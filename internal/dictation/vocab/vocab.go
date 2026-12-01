// Package vocab is the personal vocabulary of the dictation: words the user
// wants spelled a certain way (names, brands, tech terms), a whisper prompt
// built from them, and replacements learned from the user's own corrections.
//
// Learning rules (see learn.go for the implementation):
//   - the pasted text and the edited text are diffed word by word (LCS);
//   - only spans of 1-3 words replaced by 1-3 words are considered, and only
//     when they look like a spelling fix (normalized edit distance <= 0.4 on
//     the accent/punctuation-stripped text, or on a rough phonetic key), or a
//     capitalization-only fix whose target has a capital that is not merely a
//     sentence start ("pr" -> "PR");
//   - pure deletions/additions, punctuation changes, sentence-start case
//     changes, stop-word swaps and texts where more than 40 % of the words
//     changed (the user rewrote it; checked on texts of 5+ words) are ignored;
//   - every accepted fix adds the target to the vocabulary (Learned=true) and
//     records a From->To replacement with a counter;
//   - Apply uses a replacement only once the same change was seen twice,
//     UNLESS the target looks like a proper noun / brand / tech term (a capital
//     letter that is not at a sentence start, an inner capital such as
//     "GitHub" or "iOS", or a digit): those are trusted from the first time.
package vocab

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// FileVersion is the on-disk schema version.
	FileVersion = 1
	// MaxWords and MaxReplacements cap the store size.
	MaxWords        = 500
	MaxReplacements = 500
	// MaxPromptChars caps the whisper prompt (~200 tokens).
	MaxPromptChars = 800
	// DefaultHint is a franglais-flavoured sentence prepended to the French
	// prompt. Whisper imitates the style of its prompt, so showing it a
	// French sentence containing English tech terms keeps it from translating
	// or phonetically mangling "déploiement Kubernetes", "PR", "sprint".
	// It is only used for lang "fr" and only when the store has words.
	DefaultHint = "Réunion sur le déploiement Kubernetes, la PR et le sprint."
)

// Entry is a vocabulary word.
type Entry struct {
	Word    string    `json:"word"`
	Learned bool      `json:"learned,omitempty"`
	Uses    int       `json:"uses,omitempty"`
	Added   time.Time `json:"added"`
}

// Change is a learned replacement.
type Change struct{ From, To string }

// Stats are usage counters.
type Stats struct {
	Dictations, Words int
	Since             time.Time
}

type replacement struct {
	From   string    `json:"from"`
	To     string    `json:"to"`
	Count  int       `json:"count"`
	Proper bool      `json:"proper,omitempty"`
	Added  time.Time `json:"added"`
}

type fileData struct {
	Version      int           `json:"version"`
	Words        []Entry       `json:"words"`
	Replacements []replacement `json:"replacements"`
	Dictations   int           `json:"dictations"`
	TotalWords   int           `json:"total_words"`
	Since        time.Time     `json:"since"`
}

// Store is the vocabulary. Safe for concurrent use.
type Store struct {
	mu       sync.RWMutex
	path     string
	d        fileData
	onChange []func()
}

// DefaultPath is ~/Library/Application Support/Sourdine/vocab.json.
func DefaultPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, "Library", "Application Support", "Sourdine", "vocab.json")
}

// Open loads the store at path; a missing file gives an empty store. On a
// corrupt or too-new file it returns a usable empty store AND an error (the
// file is left untouched until the next change overwrites it). An empty path
// gives an in-memory store.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	s.d = fileData{Version: FileVersion, Since: time.Now()}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	var d fileData
	if err := json.Unmarshal(b, &d); err != nil {
		return s, fmt.Errorf("vocab: corrupt %s: %w", path, err)
	}
	if d.Version > FileVersion {
		return s, fmt.Errorf("vocab: %s has version %d, newer than %d", path, d.Version, FileVersion)
	}
	d.Version = FileVersion
	if d.Since.IsZero() {
		d.Since = time.Now()
	}
	if len(d.Words) > MaxWords {
		d.Words = d.Words[:MaxWords]
	}
	if len(d.Replacements) > MaxReplacements {
		d.Replacements = d.Replacements[:MaxReplacements]
	}
	s.d = d
	return s, nil
}

// OnChange registers a callback fired (outside any lock) after each change.
func (s *Store) OnChange(f func()) {
	if f == nil {
		return
	}
	s.mu.Lock()
	s.onChange = append(s.onChange, f)
	s.mu.Unlock()
}

func (s *Store) fire() {
	s.mu.RLock()
	fs := append([]func(){}, s.onChange...)
	s.mu.RUnlock()
	for _, f := range fs {
		f()
	}
}

// saveLocked writes atomically (temp + rename). Caller holds s.mu.
func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	s.d.Version = FileVersion
	b, err := json.MarshalIndent(&s.d, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".vocab-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, s.path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func key(w string) string { return strings.ToLower(strings.Join(strings.Fields(w), " ")) }

func (s *Store) indexLocked(k string) int {
	for i, e := range s.d.Words {
		if key(e.Word) == k {
			return i
		}
	}
	return -1
}

// Words returns a copy, most used then most recent first.
func (s *Store) Words() []Entry {
	s.mu.RLock()
	out := append([]Entry(nil), s.d.Words...)
	s.mu.RUnlock()
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Uses != out[j].Uses {
			return out[i].Uses > out[j].Uses
		}
		if !out[i].Added.Equal(out[j].Added) {
			return out[i].Added.After(out[j].Added)
		}
		return out[i].Word < out[j].Word
	})
	return out
}

// Add adds (or re-spells) a word. A manual add clears the Learned flag.
func (s *Store) Add(word string) error {
	word = strings.Join(strings.Fields(word), " ")
	if word == "" {
		return errors.New("vocab: empty word")
	}
	if utf8.RuneCountInString(word) > 80 {
		return errors.New("vocab: word too long")
	}
	s.mu.Lock()
	if i := s.indexLocked(key(word)); i >= 0 {
		s.d.Words[i].Word = word
		s.d.Words[i].Learned = false
	} else if err := s.insertWordLocked(word, false); err != nil {
		s.mu.Unlock()
		return err
	}
	err := s.saveLocked()
	s.mu.Unlock()
	s.fire()
	return err
}

// insertWordLocked appends a new word, evicting the least used learned word
// when full. Returns an error if full of manual words.
func (s *Store) insertWordLocked(word string, learned bool) error {
	if len(s.d.Words) >= MaxWords {
		victim := -1
		for i, e := range s.d.Words {
			if !e.Learned {
				continue
			}
			if victim < 0 || e.Uses < s.d.Words[victim].Uses ||
				(e.Uses == s.d.Words[victim].Uses && e.Added.Before(s.d.Words[victim].Added)) {
				victim = i
			}
		}
		if victim < 0 {
			return fmt.Errorf("vocab: limit of %d words reached", MaxWords)
		}
		s.d.Words = append(s.d.Words[:victim], s.d.Words[victim+1:]...)
	}
	s.d.Words = append(s.d.Words, Entry{Word: word, Learned: learned, Added: time.Now()})
	return nil
}

// Remove deletes a word and the replacements that target it.
func (s *Store) Remove(word string) error {
	k := key(word)
	s.mu.Lock()
	i := s.indexLocked(k)
	if i < 0 {
		s.mu.Unlock()
		return nil
	}
	s.d.Words = append(s.d.Words[:i], s.d.Words[i+1:]...)
	kept := s.d.Replacements[:0]
	for _, r := range s.d.Replacements {
		if key(r.To) != k {
			kept = append(kept, r)
		}
	}
	s.d.Replacements = kept
	err := s.saveLocked()
	s.mu.Unlock()
	s.fire()
	return err
}

// Prompt builds the whisper initial prompt: a short natural sentence with the
// vocabulary, most used / most recent first, capped at MaxPromptChars. It is
// "" when the store is empty. For French ("fr", "fr-FR"...) DefaultHint is
// prepended so whisper keeps franglais terms as written.
func (s *Store) Prompt(lang string) string {
	words := s.Words()
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "fr") {
		b.WriteString(DefaultHint)
		b.WriteByte(' ')
	}
	first := true
	for _, e := range words {
		add := len(e.Word)
		if !first {
			add += 2
		}
		if b.Len()+add+1 > MaxPromptChars {
			break
		}
		if !first {
			b.WriteString(", ")
		}
		b.WriteString(e.Word)
		first = false
	}
	if first { // nothing fit (absurdly long first word)
		return strings.TrimSpace(b.String())
	}
	b.WriteByte('.')
	return b.String()
}

// Record updates stats and the Uses counter of words present in text.
func (s *Store) Record(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	lower := strings.ToLower(text)
	s.mu.Lock()
	s.d.Dictations++
	s.d.TotalWords += len(strings.Fields(text))
	for i := range s.d.Words {
		if containsWhole(lower, key(s.d.Words[i].Word)) {
			s.d.Words[i].Uses++
		}
	}
	_ = s.saveLocked()
	s.mu.Unlock()
	s.fire()
}

// Stats returns usage counters.
func (s *Store) Stats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Stats{Dictations: s.d.Dictations, Words: s.d.TotalWords, Since: s.d.Since}
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

func containsWhole(lower, w string) bool {
	if w == "" {
		return false
	}
	for from := 0; from < len(lower); {
		i := strings.Index(lower[from:], w)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(w)
		okL, okR := true, true
		if r, _ := utf8.DecodeLastRuneInString(lower[:i]); i > 0 && isWordRune(r) {
			okL = false
		}
		if r, _ := utf8.DecodeRuneInString(lower[end:]); end < len(lower) && isWordRune(r) {
			okR = false
		}
		if okL && okR {
			return true
		}
		from = i + 1
	}
	return false
}
