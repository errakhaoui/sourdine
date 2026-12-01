package dictation

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeRec struct {
	started, stopped, aborted int
	pcm                       []float32
}

func (r *fakeRec) Start()          { r.started++ }
func (r *fakeRec) Stop() []float32 { r.stopped++; return r.pcm }
func (r *fakeRec) Abort()          { r.aborted++ }
func (r *fakeRec) Level() float32  { return 0.5 }

type fakeTr struct {
	text    string
	err     error
	warm    int
	release chan struct{} // if set, Transcribe waits on it (or ctx)
	got     chan struct{}
}

func (t *fakeTr) Warm() { t.warm++ }
func (t *fakeTr) Transcribe(ctx context.Context, pcm []float32) (string, error) {
	if t.got != nil {
		t.got <- struct{}{}
	}
	if t.release != nil {
		select {
		case <-t.release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return t.text, t.err
}

type fakeIns struct {
	texts []string
	err   error
}

func (i *fakeIns) Insert(s string) error { i.texts = append(i.texts, s); return i.err }

type rig struct {
	m      *Machine
	rec    *fakeRec
	tr     *fakeTr
	ins    *fakeIns
	now    time.Time
	mu     sync.Mutex
	events []Event
}

func newRig() *rig {
	r := &rig{rec: &fakeRec{pcm: make([]float32, 16000)}, tr: &fakeTr{text: "bonjour"}, ins: &fakeIns{}, now: time.Unix(1000, 0)}
	r.m = New(Config{Recorder: r.rec, Transcriber: r.tr, Inserter: r.ins,
		Now: func() time.Time { return r.now },
		OnEvent: func(e Event) {
			r.mu.Lock()
			r.events = append(r.events, e)
			r.mu.Unlock()
		}})
	return r
}

func (r *rig) last() Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.events[len(r.events)-1]
}

func (r *rig) hold(d time.Duration) {
	r.m.KeyDown()
	r.now = r.now.Add(d)
	r.m.KeyUp()
}

func TestInserted(t *testing.T) {
	r := newRig()
	r.m.KeyDown()
	if r.m.State() != Listening || r.rec.started != 1 || r.tr.warm != 1 {
		t.Fatalf("after KeyDown: %v started=%d warm=%d", r.m.State(), r.rec.started, r.tr.warm)
	}
	if r.m.Level() != 0.5 {
		t.Error("level not forwarded while listening")
	}
	r.now = r.now.Add(2 * time.Second)
	r.m.KeyUp()
	r.m.Wait()
	if r.m.State() != Idle {
		t.Fatalf("state %v", r.m.State())
	}
	if e := r.last(); e.Outcome != Inserted || e.Text != "bonjour" {
		t.Errorf("last %+v", e)
	}
	if len(r.ins.texts) != 1 || r.ins.texts[0] != "bonjour" {
		t.Errorf("inserted %v", r.ins.texts)
	}
	// listening, transcribing, idle+inserted
	if len(r.events) != 3 || r.events[1].State != Transcribing {
		t.Errorf("events %+v", r.events)
	}
	if r.m.Level() != 0 {
		t.Error("level must be 0 when idle")
	}
}

func TestTooShort(t *testing.T) {
	r := newRig()
	r.hold(200 * time.Millisecond)
	r.m.Wait()
	if e := r.last(); e.Outcome != TooShort || e.State != Idle {
		t.Errorf("last %+v", e)
	}
	if r.rec.aborted != 1 || r.rec.stopped != 0 || len(r.ins.texts) != 0 {
		t.Errorf("rec %+v ins %v", r.rec, r.ins.texts)
	}
	// Exactly at the threshold counts.
	r.hold(300 * time.Millisecond)
	r.m.Wait()
	if r.last().Outcome != Inserted {
		t.Errorf("300 ms hold: %+v", r.last())
	}
}

func TestCancelWhileListening(t *testing.T) {
	r := newRig()
	r.m.KeyDown()
	r.m.Cancel()
	if e := r.last(); e.Outcome != Cancelled || r.m.State() != Idle || r.rec.aborted != 1 {
		t.Errorf("last %+v state %v", e, r.m.State())
	}
	r.m.KeyUp() // the release after Esc is ignored
	if len(r.events) != 2 {
		t.Errorf("events %+v", r.events)
	}
}

func TestCancelWhileTranscribing(t *testing.T) {
	r := newRig()
	r.tr.release = make(chan struct{})
	r.tr.got = make(chan struct{}, 1)
	r.hold(time.Second)
	<-r.tr.got
	r.m.Cancel()
	r.m.Wait()
	if e := r.last(); e.Outcome != Cancelled || len(r.ins.texts) != 0 {
		t.Errorf("last %+v inserted %v", e, r.ins.texts)
	}
	for _, e := range r.events {
		if e.Outcome == Inserted || e.Outcome == Failed {
			t.Errorf("unexpected %+v", e)
		}
	}
}

func TestNoSpeech(t *testing.T) {
	r := newRig()
	r.tr.text = ""
	r.hold(time.Second)
	r.m.Wait()
	if r.last().Outcome != NoSpeech || len(r.ins.texts) != 0 {
		t.Errorf("last %+v", r.last())
	}
}

func TestErrors(t *testing.T) {
	boom := errors.New("boom")
	r := newRig()
	r.tr.err = boom
	r.hold(time.Second)
	r.m.Wait()
	if e := r.last(); e.Outcome != Failed || !errors.Is(e.Err, boom) {
		t.Errorf("transcribe error: %+v", e)
	}

	r = newRig()
	r.ins.err = boom
	r.hold(time.Second)
	r.m.Wait()
	if e := r.last(); e.Outcome != Failed || !errors.Is(e.Err, boom) {
		t.Errorf("insert error: %+v", e)
	}

	r = newRig()
	r.rec.pcm = nil // engine not running
	r.hold(time.Second)
	r.m.Wait()
	if e := r.last(); e.Outcome != Failed || !errors.Is(e.Err, ErrNoAudio) {
		t.Errorf("no audio: %+v", e)
	}
}

func TestIgnoredWhileBusy(t *testing.T) {
	r := newRig()
	r.tr.release = make(chan struct{})
	r.tr.got = make(chan struct{}, 1)
	r.hold(time.Second)
	<-r.tr.got
	r.m.KeyDown() // still transcribing: ignored
	if r.rec.started != 1 || r.m.State() != Transcribing {
		t.Errorf("started %d state %v", r.rec.started, r.m.State())
	}
	close(r.tr.release)
	r.m.Wait()
	if r.last().Outcome != Inserted {
		t.Errorf("last %+v", r.last())
	}
	r.m.KeyUp() // stray release when idle
	r.m.Cancel()
	if r.m.State() != Idle {
		t.Error("not idle")
	}
}

// --- clipboard ---

type fakePB struct {
	content string
	count   int
	log     []string
}

func (p *fakePB) Snapshot() any { p.log = append(p.log, "snap"); return p.content }
func (p *fakePB) SetText(s string) int {
	p.content = s
	p.count++
	p.log = append(p.log, "set")
	return p.count
}
func (p *fakePB) ChangeCount() int { return p.count }
func (p *fakePB) Restore(s any) {
	p.content = s.(string)
	p.count++
	p.log = append(p.log, "restore")
}

type fakeKeys struct {
	pb  *fakePB
	got []string
	err error
}

func (k *fakeKeys) Paste() error { k.got = append(k.got, k.pb.content); return k.err }

func TestPasteRestoresClipboard(t *testing.T) {
	pb := &fakePB{content: "mine"}
	k := &fakeKeys{pb: pb}
	ins := &PasteInserter{PB: pb, Keys: k, RestoreAfter: 20 * time.Millisecond}
	if err := ins.Insert("hello"); err != nil {
		t.Fatal(err)
	}
	if len(k.got) != 1 || k.got[0] != "hello" {
		t.Fatalf("pasted %v", k.got)
	}
	time.Sleep(120 * time.Millisecond)
	ins.mu.Lock()
	defer ins.mu.Unlock()
	if pb.content != "mine" {
		t.Errorf("clipboard %q, want restored", pb.content)
	}
}

func TestPasteKeepsNewerCopy(t *testing.T) {
	pb := &fakePB{content: "mine"}
	ins := &PasteInserter{PB: pb, Keys: &fakeKeys{pb: pb}, RestoreAfter: 30 * time.Millisecond}
	ins.Insert("hello")
	ins.mu.Lock()
	pb.content, pb.count = "user copied this", pb.count+1 // the user copies meanwhile
	ins.mu.Unlock()
	time.Sleep(120 * time.Millisecond)
	ins.mu.Lock()
	defer ins.mu.Unlock()
	if pb.content != "user copied this" {
		t.Errorf("clipboard %q: the user's copy was overwritten", pb.content)
	}
}

func TestPasteBackToBack(t *testing.T) {
	pb := &fakePB{content: "mine"}
	k := &fakeKeys{pb: pb}
	ins := &PasteInserter{PB: pb, Keys: k, RestoreAfter: time.Hour}
	ins.Insert("one")
	ins.Insert("two") // restores "mine" first, so it is "mine" that gets saved again
	if k.got[1] != "two" {
		t.Fatalf("pasted %v", k.got)
	}
	ins.mu.Lock()
	ins.flushLocked()
	ins.mu.Unlock()
	if pb.content != "mine" {
		t.Errorf("clipboard %q after two dictations, want the original", pb.content)
	}
}

func TestPasteFailureRestoresAtOnce(t *testing.T) {
	pb := &fakePB{content: "mine"}
	boom := errors.New("no accessibility")
	ins := &PasteInserter{PB: pb, Keys: &fakeKeys{pb: pb, err: boom}}
	if err := ins.Insert("x"); !errors.Is(err, boom) {
		t.Fatalf("err %v", err)
	}
	if pb.content != "mine" {
		t.Errorf("clipboard %q", pb.content)
	}
}

func TestLevelOf(t *testing.T) {
	if levelOf(0) != 0 || levelOf(1) != 1 {
		t.Error("bounds")
	}
	if l := levelOf(1e-3 * 1e-3 * 10); l <= 0 || l >= 1 { // about -50 dBFS
		t.Errorf("mid level %v", l)
	}
}

func TestMicRecorder(t *testing.T) {
	var r MicRecorder
	blk := make([]float32, 480)
	for i := range blk {
		blk[i] = 0.1
	}
	r.WriteProcessed(blk, 48000) // not recording: dropped
	r.Start()
	for i := 0; i < 100; i++ { // 1 s
		r.WriteProcessed(blk, 48000)
	}
	if r.Level() <= 0 {
		t.Error("level")
	}
	pcm := r.Stop()
	if n := len(pcm); n < 15500 || n > 16100 {
		t.Errorf("1 s at 48 kHz gave %d samples at 16 kHz", n)
	}
	r.WriteProcessed(blk, 48000)
	if r.Stop() != nil {
		t.Error("Stop after Stop must be empty")
	}
}
