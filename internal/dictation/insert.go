package dictation

import (
	"sync"
	"time"
)

// Pasteboard is the system clipboard, as much as the insertion needs.
type Pasteboard interface {
	// Snapshot captures the whole clipboard (every type, every item).
	Snapshot() any
	// SetText replaces the clipboard with text and returns the new change
	// count (transient: clipboard managers must ignore it).
	SetText(text string) int
	// ChangeCount identifies the clipboard contents.
	ChangeCount() int
	// Restore puts a Snapshot back.
	Restore(snap any)
}

// Keys synthesizes keystrokes into the frontmost app.
type Keys interface{ Paste() error }

// PasteInserter inserts text by borrowing the clipboard: save it, put the
// text, press Cmd+V, and restore the clipboard shortly after, unless the
// user copied something else in between.
type PasteInserter struct {
	PB   Pasteboard
	Keys Keys
	// RestoreAfter is how long the text stays on the clipboard (the target
	// app reads it asynchronously). Default 300 ms.
	RestoreAfter time.Duration

	mu      sync.Mutex
	pending *restore
}

type restore struct {
	timer *time.Timer
	snap  any
	count int
	done  bool
}

// Insert implements Inserter.
func (p *PasteInserter) Insert(text string) error {
	if text == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	// A previous restore still pending: do it now, or this snapshot would
	// capture our own text.
	p.flushLocked()
	snap := p.PB.Snapshot()
	n := p.PB.SetText(text)
	if err := p.Keys.Paste(); err != nil {
		p.restoreLocked(snap, n)
		return err
	}
	d := p.RestoreAfter
	if d <= 0 {
		d = 300 * time.Millisecond
	}
	r := &restore{snap: snap, count: n}
	r.timer = time.AfterFunc(d, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if !r.done {
			p.flushLocked()
		}
	})
	p.pending = r
	return nil
}

func (p *PasteInserter) flushLocked() {
	r := p.pending
	if r == nil {
		return
	}
	p.pending = nil
	r.done = true
	r.timer.Stop()
	p.restoreLocked(r.snap, r.count)
}

// restoreLocked puts snap back, unless the clipboard changed since we set
// it (the user copied something: theirs wins).
func (p *PasteInserter) restoreLocked(snap any, count int) {
	if p.PB.ChangeCount() == count {
		p.PB.Restore(snap)
	}
}
