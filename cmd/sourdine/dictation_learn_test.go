package main

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func anchorFor(t *testing.T, initial, ins string) anchor {
	t.Helper()
	s, e, ok := locateInserted(initial, -1, ins)
	if !ok {
		t.Fatalf("inserted not located in %q", initial)
	}
	return newAnchor(initial, s, e)
}

func TestLearnLocateInserted(t *testing.T) {
	cases := []struct {
		name       string
		value      string
		caret      int
		ins        string
		start, end int
		ok         bool
	}{
		{"single", "hello world", -1, "world", 6, 11, true},
		{"last occurrence without caret", "ab ab ab", -1, "ab", 6, 8, true},
		{"nearest caret", "ab ab ab", 5, "ab", 3, 5, true},
		{"caret at end of first", "ab ab ab", 2, "ab", 0, 2, true},
		{"missing", "hello", -1, "xyz", 0, 0, false},
		{"empty inserted", "hello", 0, "", 0, 0, false},
		{"unicode runes", "éà bonjour ça", -1, "bonjour", 3, 10, true},
		{"emoji before", "😀😀 cube", -1, "cube", 3, 7, true},
	}
	for _, c := range cases {
		s, e, ok := locateInserted(c.value, c.caret, c.ins)
		if ok != c.ok || (ok && (s != c.start || e != c.end)) {
			t.Errorf("%s: got (%d,%d,%v) want (%d,%d,%v)", c.name, s, e, ok, c.start, c.end, c.ok)
		}
	}
}

func TestLearnNewAnchorContexts(t *testing.T) {
	long := strings.Repeat("a", 50) + "INS" + strings.Repeat("b", 50)
	a := newAnchor(long, 50, 53)
	if len([]rune(a.left)) != learnContext || len([]rune(a.right)) != learnContext {
		t.Fatalf("contexts %d/%d", len(a.left), len(a.right))
	}
	a = newAnchor("INS tail", 0, 3)
	if a.left != "" || a.right != " tail" {
		t.Fatalf("edge anchor = %+v", a)
	}
}

func TestLearnExtractSpan(t *testing.T) {
	pre := "Dear team, thanks for the call yesterday. "
	post := " Let me know what you think about the plan."
	ins := "we should deploy cube today"
	initial := pre + ins + post

	cases := []struct {
		name, edited, want string
		ok                 bool
	}{
		{"unchanged", initial, ins, true},
		{"word fixed", pre + "we should deploy kube today" + post, "we should deploy kube today", true},
		{"deleted all", pre + post, "", true},
		{"grew", pre + ins + " and also more stuff" + post, ins + " and also more stuff", true},
		{"text added before", "NEW PARAGRAPH\n" + initial, ins, true},
		{"text added after", initial + " More at the end.", ins, true},
		{"left context touched far from span", "Hi team, thanks for the call yesterday. we should deploy kube today" + post,
			"we should deploy kube today", true},
		{"left context touched at the boundary is lost (conservative)", "Dear team, thanks for the call yesterday! we should deploy kube today" + post,
			"", false},
		{"right context touched", pre + "we should deploy kube today Let me know what you think of the plan.",
			"we should deploy kube today", true},
		{"everything gone", "totally different", "", false},
		{"left gone", "xx" + ins + post, "", false},
	}
	for _, c := range cases {
		got, ok := anchorFor(t, initial, ins).extractSpan(c.edited)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("%s: got (%q,%v) want (%q,%v)", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestLearnExtractSpanDocumentEdges(t *testing.T) {
	if got, ok := anchorFor(t, "hello cube", "hello cube").extractSpan("hello kube"); !ok || got != "hello kube" {
		t.Fatalf("alone: %q %v", got, ok)
	}
	in := "cube is up. Then the rest follows here."
	if got, ok := anchorFor(t, in, "cube is up.").extractSpan("kube is up. Then the rest follows here."); !ok || got != "kube is up." {
		t.Fatalf("start: %q %v", got, ok)
	}
	initial := "Some earlier sentence that precedes. cube is up."
	a := anchorFor(t, initial, "cube is up.")
	if got, ok := a.extractSpan(initial + " Next I will keep typing a whole new paragraph of text here."); ok {
		t.Fatalf("runaway span accepted: %q", got)
	}
	if got, ok := a.extractSpan("Some earlier sentence that precedes. kube is up."); !ok || got != "kube is up." {
		t.Fatalf("end: %q %v", got, ok)
	}
}

func TestLearnExtractSpanDuplicateContext(t *testing.T) {
	initial := "note: see below. note: see below. cube here now. after the cube we stop here for real."
	ins := "cube here now."
	a := anchorFor(t, initial, ins)
	edited := strings.Replace(initial, "cube here now.", "kube here now.", 1)
	if got, ok := a.extractSpan(edited); !ok || got != "kube here now." {
		t.Fatalf("got %q %v", got, ok)
	}
}

func TestLearnContextSizes(t *testing.T) {
	if got := contextSizes(3); len(got) != 1 || got[0] != 3 {
		t.Fatalf("short: %v", got)
	}
	got := contextSizes(30)
	if got[0] != 30 || got[len(got)-1] != learnMinContext {
		t.Fatalf("sizes %v", got)
	}
	for i := 1; i < len(got); i++ {
		if got[i] >= got[i-1] {
			t.Fatalf("not decreasing %v", got)
		}
	}
}

// ---- watcher lifecycle with a fake source ----

type fakeSource struct {
	mu        sync.Mutex
	snaps     []string // successive Snapshot values (the last repeats)
	snapOK    bool
	value     string
	valueOK   bool
	sameFocus bool
	reads     int
	closed    int
}

func (f *fakeSource) Snapshot() (string, int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.snapOK {
		return "", -1, false
	}
	if len(f.snaps) > 1 {
		v := f.snaps[0]
		f.snaps = f.snaps[1:]
		return v, -1, true
	}
	return f.snaps[0], -1, true
}

func (f *fakeSource) Read() (string, bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.value, f.valueOK, f.sameFocus
}

func (f *fakeSource) Close() { f.mu.Lock(); f.closed++; f.mu.Unlock() }

func fastLearn(t *testing.T) {
	op, om := learnPollEvery, learnMaxWatch
	learnPollEvery, learnMaxWatch = 5*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { learnPollEvery, learnMaxWatch = op, om })
}

func runWatch(src learnSource, ins string) (chan struct{}, chan string) {
	cancel := make(chan struct{})
	res := make(chan string, 4)
	go runLearnWatch(src, ins, cancel, func(s string) { res <- s })
	return cancel, res
}

func wantResult(t *testing.T, res chan string, want string) {
	t.Helper()
	select {
	case got := <-res:
		if got != want {
			t.Fatalf("done(%q), want %q", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("done not called")
	}
}

func noMoreResults(t *testing.T, res chan string) {
	t.Helper()
	select {
	case got := <-res:
		t.Fatalf("done called again with %q", got)
	case <-time.After(60 * time.Millisecond):
	}
}

const (
	lcPre  = "Hello there, this is the beginning. "
	lcPost = " And here is the ending of the text."
)

func TestLearnWatchTimeoutReportsEdit(t *testing.T) {
	fastLearn(t)
	f := &fakeSource{snapOK: true, snaps: []string{lcPre + "use cube now" + lcPost},
		value: lcPre + "use kube now" + lcPost, valueOK: true, sameFocus: true}
	_, res := runWatch(f, "use cube now")
	wantResult(t, res, "use kube now")
	noMoreResults(t, res)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed != 1 {
		t.Fatalf("closed %d", f.closed)
	}
}

func TestLearnWatchWaitsForPasteToLand(t *testing.T) {
	fastLearn(t)
	f := &fakeSource{snapOK: true, snaps: []string{lcPre + lcPost, lcPre + "use cube now" + lcPost},
		value: lcPre + "use cube now" + lcPost, valueOK: true, sameFocus: true}
	_, res := runWatch(f, "use cube now")
	wantResult(t, res, "use cube now")
}

func TestLearnWatchFocusChangeReportsLastSpan(t *testing.T) {
	fastLearn(t)
	f := &fakeSource{snapOK: true, snaps: []string{lcPre + "use cube now" + lcPost},
		value: lcPre + "use kube now" + lcPost, valueOK: true, sameFocus: false}
	_, res := runWatch(f, "use cube now")
	wantResult(t, res, "use kube now")
	noMoreResults(t, res)
}

func TestLearnWatchUnreadableAndLost(t *testing.T) {
	fastLearn(t)
	f := &fakeSource{snapOK: true, snaps: []string{lcPre + "use cube now" + lcPost}, valueOK: false, sameFocus: true}
	_, res := runWatch(f, "use cube now")
	wantResult(t, res, "")

	f = &fakeSource{snapOK: true, snaps: []string{lcPre + "use cube now" + lcPost},
		value: "something completely unrelated", valueOK: true, sameFocus: true}
	_, res = runWatch(f, "use cube now")
	wantResult(t, res, "")
}

func TestLearnWatchSnapshotUnavailable(t *testing.T) {
	fastLearn(t)
	f := &fakeSource{snapOK: false}
	_, res := runWatch(f, "x y z")
	wantResult(t, res, "")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reads != 0 {
		t.Fatal("must not read when the snapshot is refused (secure field)")
	}
}

func TestLearnWatchCancelReportsCurrentState(t *testing.T) {
	op, om := learnPollEvery, learnMaxWatch
	learnPollEvery, learnMaxWatch = 20*time.Millisecond, 30*time.Second
	defer func() { learnPollEvery, learnMaxWatch = op, om }()
	f := &fakeSource{snapOK: true, snaps: []string{lcPre + "use cube now" + lcPost},
		value: lcPre + "use kube now" + lcPost, valueOK: true, sameFocus: true}
	cancel, res := runWatch(f, "use cube now")
	time.Sleep(60 * time.Millisecond)
	close(cancel)
	wantResult(t, res, "use kube now")
	noMoreResults(t, res)
}

func TestLearnWatchInsertedNeverAppears(t *testing.T) {
	fastLearn(t)
	f := &fakeSource{snapOK: true, snaps: []string{"nothing here"}}
	cancel, res := runWatch(f, "absent text")
	close(cancel) // cancel during capture
	wantResult(t, res, "")
}

func TestLearnWatchOneActive(t *testing.T) {
	op, om := learnPollEvery, learnMaxWatch
	of := learnSourceFactory
	learnPollEvery, learnMaxWatch = 10*time.Millisecond, 30*time.Second
	defer func() { learnPollEvery, learnMaxWatch, learnSourceFactory = op, om, of }()

	srcs := []*fakeSource{
		{snapOK: true, snaps: []string{lcPre + "first one" + lcPost}, value: lcPre + "first won" + lcPost, valueOK: true, sameFocus: true},
		{snapOK: true, snaps: []string{lcPre + "second one" + lcPost}, value: lcPre + "second one" + lcPost, valueOK: true, sameFocus: true},
	}
	var n int
	learnSourceFactory = func() learnSource { s := srcs[n]; n++; return s }

	res1 := make(chan string, 2)
	res2 := make(chan string, 2)
	start := time.Now()
	watchCorrection("first one", func(s string) { res1 <- s })
	watchCorrection("second one", func(s string) { res2 <- s })
	if time.Since(start) > 50*time.Millisecond {
		t.Fatal("watchCorrection blocked")
	}
	wantResult(t, res1, "first won") // superseded: reports current state
	noMoreResults(t, res1)

	learnMu.Lock()
	cur := learnActive
	learnMu.Unlock()
	if cur == nil {
		t.Fatal("second watcher should be active")
	}
	cur.stop()
	wantResult(t, res2, "second one")
}

func TestLearnWatchNilSourceNoop(t *testing.T) {
	of := learnSourceFactory
	defer func() { learnSourceFactory = of }()
	learnSourceFactory = func() learnSource { return nil }
	called := false
	watchCorrection("hello", func(string) { called = true })
	watchCorrection("", func(string) { called = true })
	time.Sleep(20 * time.Millisecond)
	if called {
		t.Fatal("done must not be called for unsupported platforms / empty input")
	}
}
