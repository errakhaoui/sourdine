package main

import (
	"errors"
	"strings"
	"sync"
)

// memLearn is an in-memory vocabSource: tests, screenshots and the temporary
// stub build. No file, no replacements.
type memLearn struct {
	mu    sync.Mutex
	words []vocabWord
	stats vocabStats
	subs  []func()
}

func (m *memLearn) Words() []vocabWord {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]vocabWord(nil), m.words...)
}

func (m *memLearn) Add(w string) error {
	w = strings.TrimSpace(w)
	if w == "" {
		return errors.New("empty word")
	}
	m.mu.Lock()
	for _, x := range m.words {
		if strings.EqualFold(x.Word, w) {
			m.mu.Unlock()
			return nil
		}
	}
	m.words = append(m.words, vocabWord{Word: w})
	subs := m.subs
	m.mu.Unlock()
	for _, f := range subs {
		f()
	}
	return nil
}

func (m *memLearn) Remove(w string) error {
	m.mu.Lock()
	for i, x := range m.words {
		if x.Word == w {
			m.words = append(m.words[:i:i], m.words[i+1:]...)
			break
		}
	}
	subs := m.subs
	m.mu.Unlock()
	for _, f := range subs {
		f()
	}
	return nil
}

func (m *memLearn) Stats() vocabStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}
func (m *memLearn) OnChange(f func())     { m.mu.Lock(); m.subs = append(m.subs, f); m.mu.Unlock() }
func (m *memLearn) Prompt(string) string  { return "" }
func (m *memLearn) Apply(t string) string { return t }
func (m *memLearn) Learn(string, string)  {}
func (m *memLearn) Record(t string) {
	m.mu.Lock()
	m.stats.Dictations++
	m.stats.Words += len(strings.Fields(t))
	m.mu.Unlock()
}
func (m *memLearn) Format(t, _, _ string) string { return t }
func (m *memLearn) Frontmost() string            { return "" }
