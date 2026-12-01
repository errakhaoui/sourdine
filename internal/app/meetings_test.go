package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"sourdine/internal/meeting"
)

// ---- fakes ----

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type fakeCalls struct {
	mu     sync.Mutex
	active bool
	err    error
}

func (f *fakeCalls) CallActive() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active, f.err
}
func (f *fakeCalls) set(on bool) { f.mu.Lock(); f.active = on; f.mu.Unlock() }

type fakeRecorder struct {
	mu       sync.Mutex
	dir      string
	starts   int
	stops    int
	startErr error
	stopErr  error
	noAudio  bool
}

func (r *fakeRecorder) Start(dir string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.starts++
	if r.startErr != nil {
		return r.startErr
	}
	r.dir = dir
	if !r.noAudio {
		// 2 s of "audio" so the duration can be recovered after a crash.
		os.WriteFile(filepath.Join(dir, meeting.MicFile), make([]byte, 44+2*meeting.SampleRate*2), 0o644)
		os.WriteFile(filepath.Join(dir, meeting.SystemFile), make([]byte, 44+2*meeting.SampleRate*2), 0o644)
	}
	return nil
}

func (r *fakeRecorder) Stop() (meeting.RecordStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stops++
	return meeting.RecordStats{MicSeconds: 2, SystemSeconds: 2, SystemOK: true}, r.stopErr
}

func (r *fakeRecorder) counts() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.starts, r.stops
}

// fakeTranscriber: each Transcribe reports 0.5 progress, then waits on
// gate (if set) or ctx, then returns err or a transcript.
type fakeTranscriber struct {
	mu        sync.Mutex
	ready     bool
	modelErr  error
	err       error
	gate      chan struct{}
	modelGate chan struct{}
	dirs      []string
	ensures   int
	running   int
	maxRun    int
}

func (f *fakeTranscriber) ModelsReady() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.ready }

func (f *fakeTranscriber) EnsureModels(ctx context.Context, progress func(float64)) error {
	f.mu.Lock()
	f.ensures++
	gate, err := f.modelGate, f.modelErr
	f.mu.Unlock()
	progress(0.25)
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.ready = true
	f.mu.Unlock()
	return nil
}

func (f *fakeTranscriber) Transcribe(ctx context.Context, dir string, progress func(string, float64)) (*meeting.Transcript, error) {
	f.mu.Lock()
	f.dirs = append(f.dirs, filepath.Base(dir))
	f.running++
	f.maxRun = max(f.maxRun, f.running)
	gate, err := f.gate, f.err
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.running--; f.mu.Unlock() }()
	progress("transcribe", 0.5)
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	return &meeting.Transcript{
		Language: "en",
		Speakers: []meeting.Speaker{{ID: meeting.Me, Name: "Me", IsMe: true}, {ID: "s1", Name: "Speaker 1"}},
		Segments: []meeting.Segment{{Start: time.Second, End: 2 * time.Second, Speaker: meeting.Me, Text: "Hello."}},
	}, nil
}

func (f *fakeTranscriber) jobs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dirs...)
}

// ---- harness ----

type meetEnv struct {
	t     *testing.T
	store *meeting.Store
	clock *fakeClock
	calls *fakeCalls
	rec   *fakeRecorder
	tr    *fakeTranscriber
	auto  bool
	m     *meetings
}

func newMeetEnv(t *testing.T) *meetEnv {
	e := &meetEnv{
		t:     t,
		store: meeting.NewStore(filepath.Join(t.TempDir(), "meetings")),
		clock: &fakeClock{t: time.Date(2026, 11, 24, 15, 30, 0, 0, time.Local)},
		calls: &fakeCalls{},
		rec:   &fakeRecorder{},
		tr:    &fakeTranscriber{ready: true},
		auto:  true,
	}
	return e
}

func (e *meetEnv) opts() MeetingOptions {
	return MeetingOptions{
		Store: e.store, Recorder: e.rec, Calls: e.calls, Transcriber: e.tr,
		CallPoll: time.Hour, // the tests drive polling by hand
		Now:      e.clock.Now,
	}
}

func (e *meetEnv) start() *meetings {
	e.t.Helper()
	e.m = newMeetings(e.opts(), func() bool { return e.auto }, func() time.Duration { return 30 * 24 * time.Hour })
	e.t.Cleanup(e.m.close)
	e.m.flush()
	return e.m
}

// poll runs one call poll after advancing the clock by d.
func (e *meetEnv) poll(d time.Duration) {
	e.clock.Add(d)
	e.m.post(e.m.pollCall)
	e.m.flush()
}

func (e *meetEnv) only() meeting.Meeting {
	e.t.Helper()
	ms, err := e.store.List()
	if err != nil || len(ms) != 1 {
		e.t.Fatalf("want one meeting, got %d (%v)", len(ms), err)
	}
	return ms[0]
}

func (e *meetEnv) waitState(id string, want meeting.State) meeting.Meeting {
	e.t.Helper()
	var m meeting.Meeting
	waitFor(e.t, string(want), func() bool {
		m, _ = e.store.Load(id)
		return m.State == want && e.m.status().Transcribing != id
	})
	return m
}

// ---- tests ----

func TestCallStartsAndStopsRecording(t *testing.T) {
	e := newMeetEnv(t)
	e.start()
	e.poll(time.Second)
	if s := e.m.status(); s.Recording || s.InCall {
		t.Fatalf("recording without a call: %+v", s)
	}
	v0 := e.m.status().Version

	e.calls.set(true)
	e.poll(time.Second)
	s := e.m.status()
	if !s.Recording || !s.AutoStarted || !s.InCall || s.RecordingID == "" || !s.RecordingSince.Equal(e.clock.Now()) {
		t.Fatalf("call did not start a recording: %+v", s)
	}
	if s.Version == v0 {
		t.Error("version did not move")
	}
	mt := e.only()
	if mt.State != meeting.Recording || mt.Title != "Meeting 24 Nov, 15:30" || mt.ID != "20261124-153002" {
		t.Errorf("meta while recording: %+v", mt)
	}
	if starts, _ := e.rec.counts(); starts != 1 {
		t.Errorf("recorder starts %d", starts)
	}

	// 10 minutes of call; a 3 s blip of "no call" does not cut it.
	e.poll(10 * time.Minute)
	e.calls.set(false)
	e.poll(3 * time.Second)
	e.calls.set(true)
	e.poll(time.Second)
	if !e.m.status().Recording {
		t.Fatal("a short blip stopped the recording")
	}
	// Call over: still recording for 5 s, then stopped.
	e.calls.set(false)
	e.poll(time.Second)
	e.poll(4 * time.Second)
	if !e.m.status().Recording {
		t.Fatal("stopped before the 5 s debounce")
	}
	e.poll(2 * time.Second)
	if e.m.status().Recording {
		t.Fatal("still recording 7 s after the call")
	}
	if _, stops := e.rec.counts(); stops != 1 {
		t.Errorf("recorder stops %d", stops)
	}
	done := e.waitState(mt.ID, meeting.Done)
	if done.Duration < 10*time.Minute || done.Record.MicSeconds != 2 || done.Progress != 1 {
		t.Errorf("done meta %+v", done)
	}
	if tr, err := e.store.LoadTranscript(mt.ID); err != nil || len(tr.Segments) != 1 {
		t.Errorf("transcript %v %v", tr, err)
	}
	// No new recording while there is no call.
	e.poll(time.Minute)
	if len(mustList(t, e.store)) != 1 {
		t.Error("extra meeting")
	}
}

func mustList(t *testing.T, s *meeting.Store) []meeting.Meeting {
	t.Helper()
	ms, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func TestAutoOffAndManualRecording(t *testing.T) {
	e := newMeetEnv(t)
	e.auto = false
	e.start()
	e.calls.set(true)
	e.poll(time.Second)
	if e.m.status().Recording {
		t.Fatal("auto off but recording started")
	}
	if !e.m.status().InCall {
		t.Error("InCall not reported")
	}
	// "Record this call": manual, then the call ends -> stops by itself.
	e.m.recordNow()
	e.m.flush()
	s := e.m.status()
	if !s.Recording || s.AutoStarted {
		t.Fatalf("manual recording: %+v", s)
	}
	e.poll(time.Second) // call seen during the recording
	e.calls.set(false)
	e.poll(6 * time.Second)
	if e.m.status().Recording {
		t.Fatal("manual recording of a call did not stop at its end")
	}
	e.waitState(e.only().ID, meeting.Done)

	// "Record now" without any call: only the user stops it.
	e.clock.Add(time.Hour)
	e.m.recordNow()
	e.m.recordNow() // twice: one recording
	e.m.flush()
	e.poll(time.Minute)
	if !e.m.status().Recording {
		t.Fatal("manual recording stopped without a call")
	}
	id := e.m.status().RecordingID
	e.m.stopNow()
	e.m.flush()
	if e.m.status().Recording {
		t.Fatal("stop ignored")
	}
	e.waitState(id, meeting.Done)
	if starts, stops := e.rec.counts(); starts != 2 || stops != 2 {
		t.Errorf("recorder starts/stops %d/%d", starts, stops)
	}
}

func TestStopDuringCallDoesNotRestart(t *testing.T) {
	e := newMeetEnv(t)
	e.start()
	e.calls.set(true)
	e.poll(time.Second)
	e.m.stopNow()
	e.m.flush()
	for i := 0; i < 5; i++ {
		e.poll(time.Second)
	}
	if e.m.status().Recording {
		t.Fatal("restarted during the call the user stopped")
	}
	// The call ends; the next one is recorded again.
	e.calls.set(false)
	e.poll(10 * time.Second)
	e.calls.set(true)
	e.poll(time.Second)
	if !e.m.status().Recording {
		t.Fatal("next call not recorded")
	}
	if starts, _ := e.rec.counts(); starts != 2 {
		t.Errorf("starts %d", starts)
	}
}

func TestRecorderStartFails(t *testing.T) {
	e := newMeetEnv(t)
	e.rec.startErr = errors.New("system audio capture denied")
	e.start()
	e.calls.set(true)
	e.poll(time.Second)
	s := e.m.status()
	if s.Recording || !strings.Contains(s.Error, "system audio capture denied") {
		t.Fatalf("status %+v", s)
	}
	if len(mustList(t, e.store)) != 0 {
		t.Error("empty meeting left behind")
	}
	// Not retried every second during the same call.
	e.poll(time.Second)
	e.poll(time.Second)
	if starts, _ := e.rec.counts(); starts != 1 {
		t.Errorf("retried %d times", starts)
	}
	// A manual try clears the error once it works.
	e.rec.startErr = nil
	e.m.recordNow()
	e.m.flush()
	if s := e.m.status(); !s.Recording || s.Error != "" {
		t.Errorf("manual retry %+v", s)
	}
}

func TestNothingRecorded(t *testing.T) {
	e := newMeetEnv(t)
	e.rec.noAudio = true
	e.rec.stopErr = errors.New("no input")
	e.start()
	e.m.recordNow()
	e.m.flush()
	e.m.stopNow()
	e.m.flush()
	mt := e.only()
	if mt.State != meeting.Failed || !strings.HasPrefix(mt.Error, NothingRecordedMsg) {
		t.Errorf("meta %+v", mt)
	}
	if len(e.tr.jobs()) != 0 {
		t.Error("transcribed an empty recording")
	}
}

func TestTranscriptionFailureAndRetry(t *testing.T) {
	e := newMeetEnv(t)
	e.tr.err = errors.New("whisper crashed")
	e.start()
	e.m.recordNow()
	e.m.flush()
	id := e.m.status().RecordingID
	e.clock.Add(90 * time.Second)
	e.m.stopNow()
	e.m.flush()
	mt := e.waitState(id, meeting.Failed)
	if mt.Error != "whisper crashed" || mt.Duration != 90*time.Second {
		t.Errorf("failed meta %+v", mt)
	}
	e.tr.mu.Lock()
	e.tr.err = nil
	e.tr.mu.Unlock()
	if err := e.m.retry(id); err != nil {
		t.Fatal(err)
	}
	mt = e.waitState(id, meeting.Done)
	if mt.Error != "" {
		t.Errorf("error kept after retry: %q", mt.Error)
	}
	if err := e.m.retry(id); err == nil {
		t.Error("retry of a done meeting accepted")
	}
	// No retry once the audio is gone.
	e.store.Update(id, func(m *meeting.Meeting) { m.State = meeting.Failed })
	e.store.DeleteAudio(id)
	if err := e.m.retry(id); err == nil {
		t.Error("retry without audio accepted")
	}
}

func TestQueueOneAtATimeAndCancel(t *testing.T) {
	e := newMeetEnv(t)
	e.tr.gate = make(chan struct{})
	e.start()
	var ids []string
	for i := 0; i < 3; i++ {
		e.m.recordNow()
		e.m.flush()
		ids = append(ids, e.m.status().RecordingID)
		e.clock.Add(time.Minute)
		e.m.stopNow()
		e.m.flush()
	}
	waitFor(t, "first job", func() bool { return e.m.status().Transcribing == ids[0] })
	waitFor(t, "progress", func() bool { return e.m.status().Progress == 0.5 })
	s := e.m.status()
	if s.Queued != 2 || s.Stage != "transcribe" {
		t.Errorf("status %+v", s)
	}
	// Progress reaches meta.json.
	waitFor(t, "progress on disk", func() bool { m, _ := e.store.Load(ids[0]); return m.Progress == 0.5 })

	// Cancel a waiting job, then the running one.
	e.m.cancelJob(ids[2])
	if m, _ := e.store.Load(ids[2]); m.State != meeting.Failed || m.Error != CancelledMsg {
		t.Errorf("cancelled waiting job %+v", m)
	}
	e.m.cancelJob(ids[0])
	e.waitState(ids[0], meeting.Failed)
	if m, _ := e.store.Load(ids[0]); m.Error != CancelledMsg {
		t.Errorf("cancelled job error %q", m.Error)
	}
	waitFor(t, "second job", func() bool { return e.m.status().Transcribing == ids[1] })
	close(e.tr.gate)
	e.waitState(ids[1], meeting.Done)
	if e.tr.maxRun != 1 {
		t.Errorf("%d transcriptions ran at once", e.tr.maxRun)
	}
	if got := e.tr.jobs(); len(got) != 2 || got[0] != ids[0] || got[1] != ids[1] {
		t.Errorf("jobs %v", got)
	}
}

func TestModelDownload(t *testing.T) {
	e := newMeetEnv(t)
	e.tr.ready = false
	e.tr.modelGate = make(chan struct{})
	e.start()
	if s := e.m.status(); s.Models != ModelsMissing {
		t.Errorf("models %v", s.Models)
	}
	e.m.recordNow()
	e.m.flush()
	id := e.m.status().RecordingID
	e.m.stopNow()
	e.m.flush()
	waitFor(t, "download", func() bool {
		s := e.m.status()
		return s.Models == ModelsDownloading && s.ModelProgress == 0.25
	})
	close(e.tr.modelGate)
	e.waitState(id, meeting.Done)
	if s := e.m.status(); s.Models != ModelsReady {
		t.Errorf("models after download %v", s.Models)
	}

	// A failed download fails the meeting, and the next job tries again.
	e2 := newMeetEnv(t)
	e2.tr.ready = false
	e2.tr.modelErr = errors.New("offline")
	e2.start()
	e2.m.recordNow()
	e2.m.flush()
	id = e2.m.status().RecordingID
	e2.m.stopNow()
	e2.m.flush()
	mt := e2.waitState(id, meeting.Failed)
	if mt.Error != ModelsFailedPrefix+"offline" {
		t.Errorf("error %q", mt.Error)
	}
	if s := e2.m.status(); s.Models != ModelsFailed || s.ModelError != "offline" {
		t.Errorf("status %+v", s)
	}
	e2.tr.mu.Lock()
	e2.tr.modelErr = nil
	e2.tr.mu.Unlock()
	e2.m.retry(id)
	e2.waitState(id, meeting.Done)
	if e2.tr.ensures != 2 {
		t.Errorf("ensures %d", e2.tr.ensures)
	}
}

func TestResumeAfterCrashAndQuit(t *testing.T) {
	e := newMeetEnv(t)
	// A previous run crashed while recording (meta says recording, 2 s of
	// audio on disk), and quit while transcribing another meeting.
	crashed, _ := e.store.Create(e.clock.Now().Add(-time.Hour), "crashed")
	os.WriteFile(filepath.Join(e.store.Dir(crashed.ID), meeting.MicFile), make([]byte, 44+3*meeting.SampleRate*2), 0o644)
	busy, _ := e.store.Create(e.clock.Now().Add(-2*time.Hour), "busy")
	busy.State, busy.Progress, busy.Duration = meeting.Transcribing, 0.4, time.Minute
	e.store.Save(busy)
	finished, _ := e.store.Create(e.clock.Now().Add(-3*time.Hour), "done")
	finished.State = meeting.Done
	e.store.Save(finished)

	e.start()
	e.waitState(crashed.ID, meeting.Done)
	e.waitState(busy.ID, meeting.Done)
	if got := e.tr.jobs(); len(got) != 2 || got[0] != busy.ID {
		t.Errorf("resumed jobs %v (oldest first)", got)
	}
	if m, _ := e.store.Load(crashed.ID); m.Duration != 3*time.Second {
		t.Errorf("recovered duration %v", m.Duration)
	}
	if m, _ := e.store.Load(finished.ID); m.State != meeting.Done {
		t.Error("done meeting touched")
	}
}

func TestQuitWhileRecordingAndTranscribing(t *testing.T) {
	e := newMeetEnv(t)
	e.tr.gate = make(chan struct{}) // never opens: the app quits mid-way
	e.start()
	e.m.recordNow()
	e.m.flush()
	first := e.m.status().RecordingID
	e.clock.Add(time.Minute)
	e.m.stopNow()
	e.m.flush()
	waitFor(t, "transcribing", func() bool { return e.m.status().Progress == 0.5 })
	e.clock.Add(time.Minute)
	e.m.recordNow()
	e.m.flush()
	second := e.m.status().RecordingID

	e.m.close()
	if _, stops := e.rec.counts(); stops != 2 {
		t.Errorf("recorder not stopped at quit (%d stops)", stops)
	}
	for _, id := range []string{first, second} {
		m, _ := e.store.Load(id)
		if m.State != meeting.Transcribing {
			t.Errorf("%s: state %s after quit, want transcribing", id, m.State)
		}
	}
	if m, _ := e.store.Load(first); m.Progress != 0.5 {
		t.Errorf("progress not saved at quit: %v", m.Progress)
	}

	// Next launch: both are transcribed.
	e.tr.gate = nil
	e.start()
	e.waitState(first, meeting.Done)
	e.waitState(second, meeting.Done)
}

func TestDeleteWhileBusy(t *testing.T) {
	e := newMeetEnv(t)
	e.tr.gate = make(chan struct{})
	e.start()
	e.m.recordNow()
	e.m.flush()
	a := e.m.status().RecordingID
	e.m.stopNow()
	e.m.flush()
	waitFor(t, "transcribing", func() bool { return e.m.status().Transcribing == a })
	if err := e.m.remove(a); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "idle", func() bool { return e.m.status().Transcribing == "" })
	if _, err := e.store.Load(a); !errors.Is(err, meeting.ErrNotFound) {
		t.Errorf("deleted meeting still there: %v", err)
	}
	// Deleting the meeting being recorded stops the recorder.
	e.clock.Add(time.Minute)
	e.m.recordNow()
	e.m.flush()
	b := e.m.status().RecordingID
	if err := e.m.remove(b); err != nil {
		t.Fatal(err)
	}
	if e.m.status().Recording {
		t.Error("still recording a deleted meeting")
	}
	if len(mustList(t, e.store)) != 0 {
		t.Error("meetings left")
	}
}

func TestNoTranscriber(t *testing.T) {
	e := newMeetEnv(t)
	o := e.opts()
	o.Transcriber = nil
	e.m = newMeetings(o, func() bool { return true }, func() time.Duration { return time.Hour })
	t.Cleanup(e.m.close)
	if e.m.status().Models != ModelsUnavailable {
		t.Error("models state")
	}
	e.m.recordNow()
	e.m.flush()
	id := e.m.status().RecordingID
	e.m.stopNow()
	e.m.flush()
	mt := e.waitState(id, meeting.Failed)
	if mt.Error != NoTranscriberMsg {
		t.Errorf("error %q", mt.Error)
	}
}

func TestControllerMeetings(t *testing.T) {
	e := newMeetEnv(t)
	path := filepath.Join(t.TempDir(), "config.json")
	o := e.opts()
	c, err := New(Options{
		ConfigPath: path,
		Devices:    &fakeDevices{}, Engine: &fakeEngine{}, Suppressor: &fakeSuppressor{},
		Meetings: &o,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s := c.Status()
	if !s.AutoTranscribe || !s.Meeting.Enabled || !s.Meeting.CanRecord {
		t.Errorf("defaults %+v", s.Meeting)
	}
	if cfg := c.Config(); cfg.KeepAudioDays != 30 {
		t.Errorf("keep days %d", cfg.KeepAudioDays)
	}
	c.SetAutoTranscribe(false)
	c.Flush()
	if cfg, _ := LoadConfig(path); cfg.AutoTranscribe {
		t.Error("auto_transcribe not saved")
	}

	c.RecordNow()
	c.meet.flush()
	id := c.Status().Meeting.RecordingID
	if id == "" {
		t.Fatal("RecordNow did nothing")
	}
	c.StopRecording()
	c.meet.flush()
	waitFor(t, "done", func() bool {
		m, _, _ := c.Meeting(id)
		return m.State == meeting.Done
	})
	v := c.Status().Meeting.Version
	if err := c.SetMeetingTitle(id, "Weekly"); err != nil {
		t.Fatal(err)
	}
	if err := c.RenameSpeaker(id, "s1", "Alice"); err != nil {
		t.Fatal(err)
	}
	if c.Status().Meeting.Version == v {
		t.Error("version did not move after edits")
	}
	m, tr, err := c.Meeting(id)
	if err != nil || m.Title != "Weekly" || tr.SpeakerName("s1") != "Alice" {
		t.Errorf("Meeting %+v %+v %v", m, tr, err)
	}
	md, err := c.MeetingMarkdown(id, nil)
	if err != nil || !strings.HasPrefix(md, "# Weekly") || !strings.Contains(md, "**Me** [00:01] Hello.") {
		t.Errorf("markdown %q %v", md, err)
	}
	if ms, _ := c.Meetings(); len(ms) != 1 {
		t.Errorf("Meetings %d", len(ms))
	}
	if err := c.DeleteMeeting(id); err != nil {
		t.Fatal(err)
	}
	if ms, _ := c.Meetings(); len(ms) != 0 {
		t.Error("not deleted")
	}

	// Without meetings everything is a no-op.
	c2, _ := New(Options{Devices: &fakeDevices{}, Engine: &fakeEngine{}, Suppressor: &fakeSuppressor{}})
	defer c2.Close()
	c2.RecordNow()
	c2.StopRecording()
	c2.CancelTranscription("x")
	if c2.Status().Meeting.Enabled {
		t.Error("meetings enabled without a store")
	}
	if _, err := c2.Meetings(); err == nil {
		t.Error("Meetings without a store")
	}
}

func TestPruneAtStart(t *testing.T) {
	e := newMeetEnv(t)
	old, _ := e.store.Create(e.clock.Now().Add(-31*24*time.Hour), "old")
	old.State = meeting.Done
	e.store.Save(old)
	os.WriteFile(filepath.Join(e.store.Dir(old.ID), meeting.MicFile), make([]byte, 100), 0o644)
	e.start()
	if m, _ := e.store.Load(old.ID); m.AudioKept {
		t.Error("old audio kept")
	}
}

func TestConfigMeetingDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	// An old config without the meeting fields gets the defaults.
	os.WriteFile(path, []byte(`{"noise_cancellation":false,"strength":0.5}`), 0o644)
	cfg, err := LoadConfig(path)
	if err != nil || !cfg.AutoTranscribe || cfg.KeepAudioDays != 30 {
		t.Errorf("%+v %v", cfg, err)
	}
	os.WriteFile(path, []byte(`{"auto_transcribe":false,"keep_audio_days":-3}`), 0o644)
	cfg, _ = LoadConfig(path)
	if cfg.AutoTranscribe || cfg.KeepAudioDays != 30 {
		t.Errorf("%+v", cfg)
	}
}
