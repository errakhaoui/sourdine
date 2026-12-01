package main

import (
	"log"
	"sync"
	"time"
)

// Correction watcher: after a dictation is pasted, follow the focused text
// field (read-only, via Accessibility) and report what the span we inserted
// finally looks like, so the vocabulary can learn from the user's edits.
// Field contents are never logged: only lengths and outcomes.

const (
	learnContext    = 30 // runes of left/right context kept around the span
	learnMinContext = 6  // smallest context we still trust after shrinking
	learnSpanSlack  = 40 // allowed growth of the span beyond 2x the inserted text
	learnSnapTries  = 15 // initial capture attempts (the paste lands async)
	learnSnapEvery  = 100 * time.Millisecond
)

// Tunable for tests.
var (
	learnPollEvery = time.Second
	learnMaxWatch  = 60 * time.Second
	// learnSourceFactory builds the field reader; nil result = unsupported.
	learnSourceFactory = newLearnSource
)

// learnSource reads the focused text field. Implementations must be safe to
// use from one background goroutine.
type learnSource interface {
	// Snapshot captures the focused field. ok=false when there is no focused
	// text element, it is a secure field, or its value is unreadable.
	// caret is the caret position in runes, or -1 if unknown.
	Snapshot() (value string, caret int, ok bool)
	// Read re-reads the captured field. valueOK=false when unreadable;
	// sameFocus=false when focus moved to another element or app.
	Read() (value string, valueOK bool, sameFocus bool)
	Close()
}

// anchor remembers the text around the inserted span.
type anchor struct {
	left, right string // contexts (may be empty at document edges)
	start       int    // rune index of the span in the initial value
	insLen      int    // rune length of the inserted text
}

// locateInserted finds where inserted landed in value (rune indices). It
// prefers the occurrence ending closest to the caret, else the last one.
func locateInserted(value string, caret int, inserted string) (start, end int, ok bool) {
	if inserted == "" {
		return 0, 0, false
	}
	v := []rune(value)
	ins := []rune(inserted)
	best := -1
	bestDist := 0
	for i := 0; i+len(ins) <= len(v); i++ {
		if !runesEqual(v[i:i+len(ins)], ins) {
			continue
		}
		if caret < 0 {
			best = i // last occurrence wins
			continue
		}
		d := i + len(ins) - caret
		if d < 0 {
			d = -d
		}
		if best < 0 || d <= bestDist { // ties: later occurrence
			best, bestDist = i, d
		}
	}
	if best < 0 {
		return 0, 0, false
	}
	return best, best + len(ins), true
}

func runesEqual(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// newAnchor builds the anchor for the span [start,end) of value.
func newAnchor(value string, start, end int) anchor {
	v := []rune(value)
	l := start - learnContext
	if l < 0 {
		l = 0
	}
	r := end + learnContext
	if r > len(v) {
		r = len(v)
	}
	return anchor{left: string(v[l:start]), right: string(v[end:r]), start: start, insLen: end - start}
}

// extractSpan returns the current text between the anchor contexts in value.
// Contexts that were touched by the edit are shrunk (down to learnMinContext
// runes) before giving up. ok=false when the span cannot be located or grew
// implausibly (e.g. the user kept typing at the end of the document).
func (a anchor) extractSpan(value string) (string, bool) {
	v := []rune(value)
	lEnd, ok := a.findLeft(v)
	if !ok {
		return "", false
	}
	rStart, ok := a.findRight(v, lEnd)
	if !ok {
		return "", false
	}
	if rStart-lEnd > a.insLen*2+learnSpanSlack {
		return "", false
	}
	return string(v[lEnd:rStart]), true
}

// findLeft returns the rune index where the span begins.
func (a anchor) findLeft(v []rune) (int, bool) {
	left := []rune(a.left)
	if len(left) == 0 {
		return 0, true // span began at the start of the document
	}
	for _, n := range contextSizes(len(left)) {
		ctx := left[len(left)-n:]
		best, bestDist := -1, 0
		for i := 0; i+n <= len(v); i++ {
			if !runesEqual(v[i:i+n], ctx) {
				continue
			}
			d := i + n - a.start
			if d < 0 {
				d = -d
			}
			if best < 0 || d < bestDist {
				best, bestDist = i+n, d
			}
		}
		if best >= 0 {
			return best, true
		}
	}
	return 0, false
}

// findRight returns the rune index where the span ends (first match of the
// right context at or after from).
func (a anchor) findRight(v []rune, from int) (int, bool) {
	right := []rune(a.right)
	if len(right) == 0 {
		return len(v), true // span ended at the end of the document
	}
	for _, n := range contextSizes(len(right)) {
		ctx := right[:n]
		for i := from; i+n <= len(v); i++ {
			if runesEqual(v[i:i+n], ctx) {
				return i, true
			}
		}
	}
	return 0, false
}

// contextSizes lists the context lengths to try: full, then shrinking by a
// third down to learnMinContext (or just n if it is already shorter).
func contextSizes(n int) []int {
	out := []int{n}
	for n > learnMinContext {
		m := n * 2 / 3
		if m < learnMinContext {
			m = learnMinContext
		}
		out = append(out, m)
		n = m
	}
	return out
}

// ---- watcher lifecycle ----

type learnWatcher struct {
	cancel chan struct{}
	once   sync.Once
}

func (w *learnWatcher) stop() { w.once.Do(func() { close(w.cancel) }) }

var (
	learnMu     sync.Mutex
	learnActive *learnWatcher
)

// watchCorrection follows the focused text field after a paste for up to
// 60 s (or until focus leaves it) and calls done once with the final text
// of the span that was inserted ("" if it can't be read). Read-only
// Accessibility; never sends keys. No-op on other OSes. Only one watcher is
// active at a time: a new call stops the previous one, which reports its
// current state. Never blocks the caller.
func watchCorrection(inserted string, done func(edited string)) {
	if inserted == "" || done == nil {
		return
	}
	src := learnSourceFactory()
	if src == nil {
		return
	}
	w := &learnWatcher{cancel: make(chan struct{})}
	learnMu.Lock()
	prev := learnActive
	learnActive = w
	learnMu.Unlock()
	if prev != nil {
		prev.stop()
	}
	go func() {
		defer func() {
			learnMu.Lock()
			if learnActive == w {
				learnActive = nil
			}
			learnMu.Unlock()
		}()
		runLearnWatch(src, inserted, w.cancel, done)
	}()
}

// runLearnWatch is the watcher body; it owns src and calls done exactly once.
func runLearnWatch(src learnSource, inserted string, cancel <-chan struct{}, done func(string)) {
	defer src.Close()
	finish := func(edited, why string) {
		log.Printf("dictation-learn: %s (inserted %d runes, result %d runes)",
			why, len([]rune(inserted)), len([]rune(edited)))
		defer func() { _ = recover() }()
		done(edited)
	}

	// Phase 1: capture. The paste lands asynchronously in the target app, so
	// retry briefly until the inserted text shows up in the field.
	var a anchor
	captured := false
	for try := 0; try < learnSnapTries; try++ {
		value, caret, ok := src.Snapshot()
		if !ok {
			finish("", "field unavailable")
			return
		}
		if s, e, found := locateInserted(value, caret, inserted); found {
			a = newAnchor(value, s, e)
			captured = true
			break
		}
		select {
		case <-cancel:
			finish("", "cancelled before capture")
			return
		case <-time.After(learnSnapEvery):
		}
	}
	if !captured {
		finish("", "inserted text not found")
		return
	}

	// Phase 2: poll.
	last := inserted
	deadline := time.NewTimer(learnMaxWatch)
	defer deadline.Stop()
	tick := time.NewTicker(learnPollEvery)
	defer tick.Stop()
	poll := func() (stop bool) {
		value, ok, same := src.Read()
		if !ok {
			finish("", "value unreadable")
			return true
		}
		span, found := a.extractSpan(value)
		if !found {
			finish("", "span lost")
			return true
		}
		last = span
		if !same {
			finish(last, "focus changed")
			return true
		}
		return false
	}
	for {
		select {
		case <-cancel:
			if !poll() {
				finish(last, "superseded")
			}
			return
		case <-deadline.C:
			if !poll() {
				finish(last, "timeout")
			}
			return
		case <-tick.C:
			if poll() {
				return
			}
		}
	}
}
