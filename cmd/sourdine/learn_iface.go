package main

// learn_iface.go: what the Dictation tab and the dictation pipeline need
// from the learning stack (docs/dictation-learn.md). The real
// implementation, over internal/dictation/vocab and .../style, is in
// learn_wire.go; tests use a fake.

import (
	"context"
	"sync"

	"sourdine/internal/dictation"
)

// vocabWord is one word of "Mon vocabulaire".
type vocabWord struct {
	Word    string
	Learned bool // added from a correction (shown with a marker)
}

// vocabStats are the dictation totals behind the stats line.
type vocabStats struct{ Dictations, Words int }

// vocabSource is the personal vocabulary plus the text pipeline around it.
type vocabSource interface {
	Words() []vocabWord
	Add(word string) error
	Remove(word string) error
	Stats() vocabStats
	OnChange(f func())
	Prompt(lang string) string
	Apply(text string) string
	Learn(inserted, edited string)
	Record(text string)
	// Format applies spoken punctuation and the style of the app with
	// this bundle id; "" bundle = no app known.
	Format(text, bundleID, lang string) string
	// Frontmost is the bundle id of the app the user is in.
	Frontmost() string
}

// promptTranscriber is a Transcriber that accepts a whisper initial prompt
// (transcribe.Dictator).
type promptTranscriber interface {
	TranscribePrompt(ctx context.Context, pcm []float32, prompt string) (string, error)
}

// learnFlags tells, at the time of each dictation, which parts are on.
type learnFlags struct {
	learn func() bool // learn from corrections
	style func() bool // adapt the style to the app
}

const dictLang = "fr"

// Typing speed vs dictation speed (words per minute) behind "minutes
// gagnées": typing 40 wpm, speaking 150 wpm.
const (
	typingWPM = 40.0
	speechWPM = 150.0
)

// minutesSaved estimates the time saved by dictating `words` words
// instead of typing them: words/40 - words/150, in whole minutes.
func minutesSaved(words int) int {
	m := float64(words)/typingWPM - float64(words)/speechWPM
	if m < 0 {
		return 0
	}
	return int(m + 0.5)
}

// learnTranscriber adds the vocabulary prompt before whisper and the
// replacements + style after it. The frontmost app is captured when the
// key goes down (Warm), not when the text is ready.
type learnTranscriber struct {
	next  dictation.Transcriber
	src   vocabSource
	flags learnFlags

	mu     sync.Mutex
	bundle string
}

func (t *learnTranscriber) Warm() {
	b := t.src.Frontmost()
	t.mu.Lock()
	t.bundle = b
	t.mu.Unlock()
	t.next.Warm()
}

func (t *learnTranscriber) Transcribe(ctx context.Context, pcm []float32) (string, error) {
	var text string
	var err error
	prompt := t.src.Prompt(dictLang)
	if pt, ok := t.next.(promptTranscriber); ok && prompt != "" {
		text, err = pt.TranscribePrompt(ctx, pcm, prompt)
	} else {
		text, err = t.next.Transcribe(ctx, pcm)
	}
	if err != nil || text == "" {
		return text, err
	}
	text = t.src.Apply(text)
	if t.flags.style == nil || t.flags.style() {
		t.mu.Lock()
		b := t.bundle
		t.mu.Unlock()
		text = t.src.Format(text, b, dictLang)
	}
	return text, nil
}

// learnInserter records the dictation and, when learning is on, watches
// the field for the user's corrections after the paste.
type learnInserter struct {
	next  dictation.Inserter
	src   vocabSource
	flags learnFlags
}

func (i *learnInserter) Insert(text string) error {
	if err := i.next.Insert(text); err != nil {
		return err
	}
	i.src.Record(text)
	if i.flags.learn == nil || i.flags.learn() {
		go watchCorrection(text, func(edited string) {
			if edited != "" {
				i.src.Learn(text, edited)
			}
		})
	}
	return nil
}
