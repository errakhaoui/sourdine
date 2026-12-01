//go:build !learnstub

package main

import (
	"sourdine/internal/dictation/style"
	"sourdine/internal/dictation/vocab"
)

// realLearn adapts internal/dictation/vocab and .../style to vocabSource.
type realLearn struct{ s *vocab.Store }

// openVocab opens the vocabulary at path ("" = the default place).
func openVocab(path string) (vocabSource, error) {
	if path == "" {
		path = vocab.DefaultPath()
	}
	s, err := vocab.Open(path)
	if err != nil {
		return nil, err
	}
	return realLearn{s}, nil
}

func (r realLearn) Words() []vocabWord {
	ws := r.s.Words()
	out := make([]vocabWord, len(ws))
	for i, w := range ws {
		out[i] = vocabWord{Word: w.Word, Learned: w.Learned}
	}
	return out
}
func (r realLearn) Add(w string) error        { return r.s.Add(w) }
func (r realLearn) Remove(w string) error     { return r.s.Remove(w) }
func (r realLearn) OnChange(f func())         { r.s.OnChange(f) }
func (r realLearn) Prompt(lang string) string { return r.s.Prompt(lang) }
func (r realLearn) Apply(text string) string  { return r.s.Apply(text) }
func (r realLearn) Learn(ins, edited string)  { r.s.Learn(ins, edited) }
func (r realLearn) Record(text string)        { r.s.Record(text) }
func (r realLearn) Frontmost() string         { return style.FrontmostBundleID() }
func (r realLearn) Stats() vocabStats {
	st := r.s.Stats()
	return vocabStats{Dictations: st.Dictations, Words: st.Words}
}
func (r realLearn) Format(text, bundleID, lang string) string {
	return style.Format(text, style.Context{BundleID: bundleID, Lang: lang})
}
