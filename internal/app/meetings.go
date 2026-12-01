package app

// meetings.go: record calls and transcribe them (docs/meetings.md).
//
// A private goroutine polls CallActive about once a second. When a call
// starts (and "Transcribe calls automatically" is on) it creates a
// meeting and starts the recorder; when the call has been over for more
// than CallEndDelay, or the user clicks Stop, it stops the recorder and
// queues the meeting for transcription. A second goroutine transcribes
// the queue one meeting at a time. Everything is on disk (meta.json), so
// meetings left "recording" or "transcribing" by a crash or a quit are
// picked up again at the next launch.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"

	"sourdine/internal/meeting"
)

// Recorder captures the two tracks of a call into a meeting directory
// (internal/meetrec). Start and Stop are only called from one goroutine.
type Recorder interface {
	Start(dir string) error
	Stop() (meeting.RecordStats, error)
}

// CallDetector tells whether a call is going on (another app opened the
// Sourdine microphone).
type CallDetector interface {
	CallActive() (bool, error)
}

// Transcriber turns a meeting directory into a transcript
// (internal/transcribe). EnsureModels downloads the models on first use.
// progress may be called from any goroutine, with frac in 0..1.
type Transcriber interface {
	ModelsReady() bool
	EnsureModels(ctx context.Context, progress func(frac float64)) error
	Transcribe(ctx context.Context, dir string, progress func(stage string, frac float64)) (*meeting.Transcript, error)
}

// MeetingOptions configures call recording. Store is required; a nil
// Recorder, Calls or Transcriber disables that part.
type MeetingOptions struct {
	Store       *meeting.Store
	Recorder    Recorder
	Calls       CallDetector
	Transcriber Transcriber
	// CallPoll is how often CallActive is asked (default 1 s).
	CallPoll time.Duration
	// CallEndDelay: the call must be over for longer than this before the
	// recording stops (default 5 s), so a short glitch does not cut it.
	CallEndDelay time.Duration
	// PruneEvery: how often old audio is deleted (default 6 h; also at start).
	PruneEvery time.Duration
	// ProgressEvery: at most one meta.json write per interval while
	// transcribing (default 1 s).
	ProgressEvery time.Duration
	// Title gives the default title of a meeting (the UI localises it).
	Title func(time.Time) string
	// Now is the clock (tests).
	Now func() time.Time
}

// ModelState is the state of the transcription models.
type ModelState int

const (
	ModelsUnknown     ModelState = iota // not checked yet
	ModelsReady                         // on disk
	ModelsMissing                       // will be downloaded at the first transcription
	ModelsDownloading                   // ModelProgress says how far
	ModelsFailed                        // ModelError says why; retried with the next job
	ModelsUnavailable                   // no transcriber in this build
)

// Messages stored in Meeting.Error (the UI words its own).
const (
	CancelledMsg       = "cancelled"
	NoTranscriberMsg   = "transcription is not available in this build"
	NothingRecordedMsg = "nothing was recorded"
	ModelsFailedPrefix = "model download failed: "
)

// MeetingStatus is the call-recording part of Status.
type MeetingStatus struct {
	Enabled        bool      // meetings are available (a store is configured)
	CanRecord      bool      // a recorder is wired
	InCall         bool      // a call is going on
	Recording      bool      // the recorder runs
	RecordingID    string    // meeting being recorded
	RecordingSince time.Time // its start
	AutoStarted    bool      // started because a call was detected

	Transcribing string  // meeting being transcribed now ("" = idle)
	Stage        string  // transcriber stage ("transcribe", "diarize"...)
	Progress     float64 // 0..1 of Transcribing
	Queued       int     // meetings waiting after it

	Models        ModelState
	ModelProgress float64
	ModelError    string

	Error string // last recording error ("" when fine)
	// Version changes whenever a meeting on disk changed (state, title,
	// deletion...): the UI reloads its list when it moves.
	Version uint64
}

type meetings struct {
	o    MeetingOptions
	auto func() bool
	keep func() time.Duration

	qmu   sync.Mutex
	queue []func()
	wake  chan struct{}
	quit  chan struct{}
	done  chan struct{}
	once  sync.Once

	// loop goroutine only
	recID      string
	recStart   time.Time
	sawCall    bool // the call was seen during this recording: its end stops it
	lastActive time.Time
	suppressed bool // stopped by hand during a call: wait for that call to end
	lastPrune  time.Time

	// worker
	ctx      context.Context // cancelled at shutdown
	shutdown context.CancelFunc
	jobWake  chan struct{}
	wdone    chan struct{}

	mu         sync.Mutex // guards st and the job fields below
	st         MeetingStatus
	jobs       []string // waiting meetings, FIFO
	cancel     context.CancelFunc
	userCancel bool
	deleted    bool
	lastWrite  time.Time
}

func newMeetings(o MeetingOptions, auto func() bool, keep func() time.Duration) *meetings {
	if o.CallPoll <= 0 {
		o.CallPoll = time.Second
	}
	if o.CallEndDelay <= 0 {
		o.CallEndDelay = 5 * time.Second
	}
	if o.PruneEvery <= 0 {
		o.PruneEvery = 6 * time.Hour
	}
	if o.ProgressEvery <= 0 {
		o.ProgressEvery = time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Title == nil {
		o.Title = func(t time.Time) string { return "Meeting " + t.Format("2 Jan, 15:04") }
	}
	m := &meetings{
		o: o, auto: auto, keep: keep,
		wake:    make(chan struct{}, 1),
		quit:    make(chan struct{}),
		done:    make(chan struct{}),
		jobWake: make(chan struct{}, 1),
		wdone:   make(chan struct{}),
	}
	m.ctx, m.shutdown = context.WithCancel(context.Background())
	m.st.Enabled = true
	m.st.CanRecord = o.Recorder != nil
	m.st.Models = ModelsUnavailable
	if o.Transcriber != nil {
		m.st.Models = ModelsUnknown
	}
	m.post(m.resume)
	go m.loop()
	go m.worker()
	return m
}

// ---- public (any goroutine) ----

func (m *meetings) status() MeetingStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.st
	s.Queued = len(m.jobs)
	return s
}

func (m *meetings) bump() {
	m.mu.Lock()
	m.st.Version++
	m.mu.Unlock()
}

func (m *meetings) setErr(e string) {
	m.mu.Lock()
	m.st.Error = e
	m.mu.Unlock()
}

// post queues fn for the loop goroutine. It never blocks.
func (m *meetings) post(fn func()) {
	m.qmu.Lock()
	m.queue = append(m.queue, fn)
	m.qmu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// flush waits until every queued command has run.
func (m *meetings) flush() {
	ch := make(chan struct{})
	m.post(func() { close(ch) })
	select {
	case <-ch:
	case <-m.done:
	}
}

// close stops a running recording (the meeting is transcribed at the next
// launch), interrupts the transcription (it resumes at the next launch)
// and ends both goroutines.
func (m *meetings) close() {
	m.once.Do(func() { close(m.quit) })
	<-m.done
	m.shutdown()
	select {
	case <-m.wdone:
	case <-time.After(3 * time.Second):
		log.Printf("meetings: transcription did not stop within 3 s")
	}
}

// ---- loop goroutine: call detection and the recorder ----

func (m *meetings) loop() {
	defer close(m.done)
	t := time.NewTicker(m.o.CallPoll)
	defer t.Stop()
	for {
		select {
		case <-m.wake:
			m.qmu.Lock()
			q := m.queue
			m.queue = nil
			m.qmu.Unlock()
			for _, fn := range q {
				fn()
			}
		case <-t.C:
			m.pollCall()
			if m.o.Now().Sub(m.lastPrune) >= m.o.PruneEvery {
				m.prune()
			}
		case <-m.quit:
			if m.recID != "" {
				m.stopRecording(false) // transcribed at the next launch
			}
			return
		}
	}
}

// resume picks up meetings left half-done by a crash or a quit.
func (m *meetings) resume() {
	if tr := m.o.Transcriber; tr != nil {
		ready := tr.ModelsReady()
		m.mu.Lock()
		if m.st.Models == ModelsUnknown {
			m.st.Models = ModelsMissing
			if ready {
				m.st.Models = ModelsReady
			}
		}
		m.mu.Unlock()
	}
	ms, err := m.o.Store.List()
	if err != nil {
		log.Printf("meetings: %v", err)
		return
	}
	slices.Reverse(ms) // oldest first
	for _, mt := range ms {
		switch mt.State {
		case meeting.Recording:
			// The app ended while recording: what is on disk is all there is.
			id := mt.ID
			sec := m.o.Store.AudioSeconds(id)
			_, err := m.o.Store.Update(id, func(x *meeting.Meeting) {
				if x.Duration <= 0 {
					x.Duration = time.Duration(sec * float64(time.Second))
				}
				x.State, x.Progress = meeting.Transcribing, 0
			})
			if err == nil {
				m.enqueue(id)
			}
		case meeting.Transcribing:
			m.enqueue(mt.ID)
		}
	}
	m.prune()
	m.bump()
}

func (m *meetings) prune() {
	m.lastPrune = m.o.Now()
	pruned, err := m.o.Store.Prune(m.o.Now(), m.keep())
	if err != nil {
		log.Printf("meetings: deleting old audio: %v", err)
	}
	if len(pruned) > 0 {
		log.Printf("meetings: deleted the audio of %d meeting(s) older than %v", len(pruned), m.keep())
		m.bump()
	}
}

// pollCall follows the call state (loop goroutine).
func (m *meetings) pollCall() {
	if m.o.Calls == nil {
		return
	}
	active, err := m.o.Calls.CallActive()
	if err != nil {
		return // keep the last known state
	}
	now := m.o.Now()
	m.mu.Lock()
	m.st.InCall = active
	m.mu.Unlock()
	if active {
		m.lastActive = now
		if m.recID != "" {
			m.sawCall = true
		}
	}
	ended := !active && now.Sub(m.lastActive) > m.o.CallEndDelay
	switch {
	case active && m.recID == "" && !m.suppressed && m.auto():
		m.startRecording(true)
	case ended && m.recID != "" && m.sawCall:
		m.stopRecording(true)
	}
	if ended {
		m.suppressed = false
	}
}

func (m *meetings) startRecording(auto bool) {
	if m.recID != "" {
		return
	}
	if m.o.Recorder == nil {
		m.setErr("recording is not available in this build")
		return
	}
	start := m.o.Now()
	mt, err := m.o.Store.Create(start, m.o.Title(start))
	if err != nil {
		m.setErr("Cannot create the meeting: " + err.Error())
		m.suppressed = auto // do not retry every second
		return
	}
	if err := m.o.Recorder.Start(m.o.Store.Dir(mt.ID)); err != nil {
		m.o.Store.Delete(mt.ID)
		m.setErr("Cannot record: " + err.Error())
		m.suppressed = auto
		return
	}
	if an, ok := m.o.Calls.(interface{ CallApp() string }); ok {
		if name := an.CallApp(); name != "" {
			mt.App = name
			m.o.Store.Save(mt)
		}
	}
	m.recID, m.recStart = mt.ID, start
	m.sawCall = auto
	m.mu.Lock()
	m.st.Recording, m.st.RecordingID, m.st.RecordingSince, m.st.AutoStarted = true, mt.ID, start, auto
	m.st.Error = ""
	m.mu.Unlock()
	log.Printf("meetings: recording %s (auto=%v)", mt.ID, auto)
	m.bump()
}

// stopRecording stops the recorder and queues the meeting (transcribe now
// or, at shutdown, at the next launch).
func (m *meetings) stopRecording(transcribeNow bool) {
	id := m.recID
	if id == "" {
		return
	}
	stats, err := m.o.Recorder.Stop()
	dur := m.o.Now().Sub(m.recStart)
	m.recID, m.sawCall = "", false
	m.mu.Lock()
	m.st.Recording, m.st.RecordingID, m.st.RecordingSince, m.st.AutoStarted = false, "", time.Time{}, false
	m.mu.Unlock()
	empty := err != nil && m.o.Store.AudioSeconds(id) == 0
	_, uerr := m.o.Store.Update(id, func(x *meeting.Meeting) {
		x.Duration, x.Record, x.Progress = dur, stats, 0
		x.State = meeting.Transcribing
		if empty {
			x.State, x.Error = meeting.Failed, NothingRecordedMsg+": "+err.Error()
		}
	})
	log.Printf("meetings: stopped %s after %v (err=%v)", id, dur.Round(time.Second), err)
	m.bump()
	if uerr != nil || empty || !transcribeNow {
		return
	}
	m.enqueue(id)
}

// ---- transcription queue ----

func (m *meetings) enqueue(id string) {
	m.mu.Lock()
	if m.st.Transcribing == id || slices.Contains(m.jobs, id) {
		m.mu.Unlock()
		return
	}
	m.jobs = append(m.jobs, id)
	m.mu.Unlock()
	select {
	case m.jobWake <- struct{}{}:
	default:
	}
}

func (m *meetings) worker() {
	defer close(m.wdone)
	for {
		m.mu.Lock()
		var id string
		if len(m.jobs) > 0 {
			id, m.jobs = m.jobs[0], m.jobs[1:]
		}
		m.mu.Unlock()
		if id != "" {
			m.transcribe(id)
			continue
		}
		select {
		case <-m.jobWake:
		case <-m.ctx.Done():
			return
		}
		if m.ctx.Err() != nil {
			return
		}
	}
}

// finish records the end of a job in meta.json.
func (m *meetings) finish(id string, fn func(*meeting.Meeting)) {
	if _, err := m.o.Store.Update(id, fn); err != nil && !errors.Is(err, meeting.ErrNotFound) {
		log.Printf("meetings: %s: %v", id, err)
	}
	m.bump()
}

func (m *meetings) fail(id, msg string) {
	m.finish(id, func(x *meeting.Meeting) { x.State, x.Error = meeting.Failed, msg })
}

func (m *meetings) transcribe(id string) {
	if m.ctx.Err() != nil {
		return
	}
	mt, err := m.o.Store.Load(id)
	if err != nil || mt.State != meeting.Transcribing {
		return // deleted, or cancelled while waiting
	}
	tr := m.o.Transcriber
	if tr == nil {
		m.fail(id, NoTranscriberMsg)
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	m.mu.Lock()
	m.st.Transcribing, m.st.Stage, m.st.Progress = id, "", mt.Progress
	m.cancel, m.userCancel, m.deleted = cancel, false, false
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.st.Transcribing, m.st.Stage, m.st.Progress = "", "", 0
		m.cancel = nil
		m.mu.Unlock()
	}()
	m.bump()

	// interrupted reports how the context ended: by the user (the meeting
	// fails as "cancelled"), by a deletion, or by the app quitting (the
	// meeting stays "transcribing" and resumes at the next launch).
	interrupted := func() bool {
		if ctx.Err() == nil {
			return false
		}
		m.mu.Lock()
		user, deleted := m.userCancel, m.deleted
		m.mu.Unlock()
		switch {
		case deleted:
		case user:
			m.fail(id, CancelledMsg)
		default:
			// shutdown: keep the state, save the progress reached
		}
		return true
	}

	if !tr.ModelsReady() {
		m.mu.Lock()
		m.st.Models, m.st.ModelProgress, m.st.ModelError = ModelsDownloading, 0, ""
		m.mu.Unlock()
		err := tr.EnsureModels(ctx, func(f float64) {
			m.mu.Lock()
			m.st.ModelProgress = min(max(f, 0), 1)
			m.mu.Unlock()
		})
		if err != nil {
			m.mu.Lock()
			m.st.Models = ModelsMissing
			if ctx.Err() == nil {
				m.st.Models, m.st.ModelError = ModelsFailed, err.Error()
			}
			m.mu.Unlock()
			if !interrupted() {
				m.fail(id, ModelsFailedPrefix+err.Error())
			}
			return
		}
	}
	m.mu.Lock()
	m.st.Models, m.st.ModelProgress, m.st.ModelError = ModelsReady, 1, ""
	m.mu.Unlock()

	t, err := tr.Transcribe(ctx, m.o.Store.Dir(id), func(stage string, f float64) {
		f = min(max(f, 0), 1)
		now := m.o.Now()
		m.mu.Lock()
		m.st.Stage, m.st.Progress = stage, f
		write := now.Sub(m.lastWrite) >= m.o.ProgressEvery
		if write {
			m.lastWrite = now
		}
		m.mu.Unlock()
		if write {
			m.o.Store.Update(id, func(x *meeting.Meeting) { x.Progress = f })
		}
	})
	if err == nil && t == nil {
		err = errors.New("no transcript")
	}
	if err != nil {
		if !interrupted() {
			m.fail(id, err.Error())
		} else if ctx.Err() != nil {
			m.mu.Lock()
			p := m.st.Progress
			m.mu.Unlock()
			m.o.Store.Update(id, func(x *meeting.Meeting) {
				if x.State == meeting.Transcribing {
					x.Progress = p
				}
			})
		}
		return
	}
	if err := m.o.Store.SaveTranscript(id, t); err != nil {
		if !errors.Is(err, meeting.ErrNotFound) {
			m.fail(id, "cannot save the transcript: "+err.Error())
		}
		return
	}
	m.finish(id, func(x *meeting.Meeting) {
		x.State, x.Progress, x.Error = meeting.Done, 1, ""
	})
	log.Printf("meetings: transcribed %s (%d segments)", id, len(t.Segments))
}

// ---- commands from the UI ----

func (m *meetings) recordNow() {
	m.post(func() {
		if m.recID == "" {
			m.startRecording(false)
		}
	})
}

func (m *meetings) stopNow() {
	m.post(func() {
		if m.recID == "" {
			return
		}
		m.mu.Lock()
		inCall := m.st.InCall
		m.mu.Unlock()
		m.stopRecording(true)
		m.suppressed = inCall // do not start again until this call ends
	})
}

// retry queues a failed meeting again (its audio must still be there).
func (m *meetings) retry(id string) error {
	mt, err := m.o.Store.Load(id)
	if err != nil {
		return err
	}
	if mt.State != meeting.Failed {
		return fmt.Errorf("meeting %s is %s", id, mt.State)
	}
	if !mt.AudioKept {
		return errors.New("the audio of this meeting was deleted")
	}
	if _, err := m.o.Store.Update(id, func(x *meeting.Meeting) {
		x.State, x.Progress, x.Error = meeting.Transcribing, 0, ""
	}); err != nil {
		return err
	}
	m.bump()
	m.enqueue(id)
	return nil
}

// cancelJob stops the transcription of id (running or waiting); the
// meeting fails as "cancelled" and can be retried.
func (m *meetings) cancelJob(id string) {
	m.mu.Lock()
	if m.st.Transcribing == id && m.cancel != nil {
		m.userCancel = true
		m.cancel()
		m.mu.Unlock()
		return
	}
	i := slices.Index(m.jobs, id)
	if i >= 0 {
		m.jobs = slices.Delete(m.jobs, i, i+1)
	}
	m.mu.Unlock()
	if i >= 0 {
		m.fail(id, CancelledMsg)
	}
}

// remove deletes meeting id: stops its recording or transcription first.
func (m *meetings) remove(id string) error {
	errc := make(chan error, 1)
	m.post(func() {
		if m.recID == id {
			m.o.Recorder.Stop()
			m.recID, m.sawCall = "", false
			m.suppressed = true
			m.mu.Lock()
			m.st.Recording, m.st.RecordingID, m.st.RecordingSince, m.st.AutoStarted = false, "", time.Time{}, false
			m.mu.Unlock()
		}
		m.mu.Lock()
		if m.st.Transcribing == id && m.cancel != nil {
			m.deleted = true
			m.cancel()
		}
		if i := slices.Index(m.jobs, id); i >= 0 {
			m.jobs = slices.Delete(m.jobs, i, i+1)
		}
		m.mu.Unlock()
		err := m.o.Store.Delete(id)
		m.bump()
		errc <- err
	})
	select {
	case err := <-errc:
		return err
	case <-m.done:
		return errors.New("closed")
	}
}

// ---- Controller methods ----

// errNoMeetings is returned when the controller has no meeting store.
var errNoMeetings = errors.New("meetings are not available")

// MeetingStore is the store of recorded meetings (nil when disabled).
func (c *Controller) MeetingStore() *meeting.Store {
	if c.meet == nil {
		return nil
	}
	return c.meet.o.Store
}

// Meetings lists the meetings on disk, newest first. It reads small JSON
// files: fine from the UI goroutine.
func (c *Controller) Meetings() ([]meeting.Meeting, error) {
	if c.meet == nil {
		return nil, errNoMeetings
	}
	return c.meet.o.Store.List()
}

// Meeting loads one meeting and its transcript (nil until it is done).
func (c *Controller) Meeting(id string) (meeting.Meeting, *meeting.Transcript, error) {
	if c.meet == nil {
		return meeting.Meeting{}, nil, errNoMeetings
	}
	m, err := c.meet.o.Store.Load(id)
	if err != nil {
		return m, nil, err
	}
	t, err := c.meet.o.Store.LoadTranscript(id)
	if errors.Is(err, meeting.ErrNotFound) {
		err = nil
	}
	return m, t, err
}

// RecordNow starts recording at once (no call needed).
func (c *Controller) RecordNow() {
	if c.meet != nil {
		c.meet.recordNow()
	}
}

// StopRecording stops the recording and transcribes it. A call that is
// still going on is not recorded again.
func (c *Controller) StopRecording() {
	if c.meet != nil {
		c.meet.stopNow()
	}
}

// SetAutoTranscribe turns automatic recording of calls on or off.
func (c *Controller) SetAutoTranscribe(on bool) {
	c.mu.Lock()
	if c.cfg.AutoTranscribe != on {
		c.cfg.AutoTranscribe = on
		c.dirty = true
	}
	c.mu.Unlock()
}

// RetryMeeting transcribes a failed meeting again.
func (c *Controller) RetryMeeting(id string) error {
	if c.meet == nil {
		return errNoMeetings
	}
	return c.meet.retry(id)
}

// CancelTranscription stops transcribing meeting id.
func (c *Controller) CancelTranscription(id string) {
	if c.meet != nil {
		c.meet.cancelJob(id)
	}
}

// DeleteMeeting removes a meeting and its files.
func (c *Controller) DeleteMeeting(id string) error {
	if c.meet == nil {
		return errNoMeetings
	}
	return c.meet.remove(id)
}

// SetMeetingTitle renames a meeting.
func (c *Controller) SetMeetingTitle(id, title string) error {
	if c.meet == nil {
		return errNoMeetings
	}
	err := c.meet.o.Store.SetTitle(id, title)
	c.meet.bump()
	return err
}

// RenameSpeaker renames one speaker of one meeting.
func (c *Controller) RenameSpeaker(id string, sid meeting.SpeakerID, name string) error {
	if c.meet == nil {
		return errNoMeetings
	}
	err := c.meet.o.Store.RenameSpeaker(id, sid, name)
	c.meet.bump()
	return err
}

// MeetingMarkdown renders meeting id as Markdown; name gives the
// (localised) speaker names, nil for the stored ones.
func (c *Controller) MeetingMarkdown(id string, name func(meeting.Speaker) string) (string, error) {
	if c.meet == nil {
		return "", errNoMeetings
	}
	return c.meet.o.Store.ExportMarkdown(id, name)
}

func (c *Controller) autoTranscribe() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.AutoTranscribe
}

func (c *Controller) keepAudio() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.cfg.KeepAudioDays
	if d <= 0 {
		d = DefaultKeepAudioDays
	}
	return time.Duration(d) * 24 * time.Hour
}
