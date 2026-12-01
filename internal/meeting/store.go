package meeting

// store.go: the meetings on disk, one directory per meeting under
// ~/Library/Application Support/Sourdine/meetings (docs/meetings.md).
// Every write goes through a temp file + rename, so a crash never leaves
// a half-written meta.json or transcript.json behind.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// RootEnv overrides the meetings directory (tests, throw-away instances).
const RootEnv = "SOURDINE_MEETINGS"

// IDLayout is the time layout of a meeting ID (its start time).
const IDLayout = "20060102-150405"

// DefaultKeepAudio is how long the WAV files are kept (the transcript stays).
const DefaultKeepAudio = 30 * 24 * time.Hour

// ErrNotFound is returned for an unknown meeting or a missing transcript.
var ErrNotFound = errors.New("meeting not found")

// DefaultRoot returns $SOURDINE_MEETINGS when set, else
// ~/Library/Application Support/Sourdine/meetings.
func DefaultRoot() (string, error) {
	if p := os.Getenv(RootEnv); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Sourdine", "meetings"), nil
}

// Store reads and writes meetings under Root. It is safe for concurrent
// use: read-modify-write operations are serialised by a mutex.
type Store struct {
	Root string
	mu   sync.Mutex
}

// NewStore returns a store rooted at root (created on first write).
func NewStore(root string) *Store { return &Store{Root: root} }

// Dir is the directory of meeting id.
func (s *Store) Dir(id string) string { return filepath.Join(s.Root, id) }

// validID rejects anything that could leave Root.
func validID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
		return fmt.Errorf("invalid meeting id %q", id)
	}
	return nil
}

// newID picks "<start>" or "<start>-2", "-3"... when taken. s.mu held.
func (s *Store) newID(t time.Time) string {
	base := t.Format(IDLayout)
	id := base
	for n := 2; ; n++ {
		if _, err := os.Stat(s.Dir(id)); errors.Is(err, fs.ErrNotExist) {
			return id
		}
		id = fmt.Sprintf("%s-%d", base, n)
	}
}

// NewID returns a free ID for a meeting that starts at t.
func (s *Store) NewID(t time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.newID(t)
}

// Create makes the directory of a new meeting that starts at startedAt and
// writes its meta.json (state Recording, audio kept).
func (s *Store) Create(startedAt time.Time, title string) (Meeting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := Meeting{
		ID:        s.newID(startedAt),
		Title:     title,
		StartedAt: startedAt,
		State:     Recording,
		AudioKept: true,
	}
	if err := os.MkdirAll(s.Dir(m.ID), 0o755); err != nil {
		return Meeting{}, err
	}
	if err := s.save(m); err != nil {
		os.RemoveAll(s.Dir(m.ID))
		return Meeting{}, err
	}
	return m, nil
}

// List returns every readable meeting, newest first. Directories without
// a valid meta.json are skipped.
func (s *Store) List() ([]Meeting, error) {
	ents, err := os.ReadDir(s.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Meeting
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		m, err := s.Load(e.Name())
		if err != nil {
			continue
		}
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b Meeting) int {
		if c := b.StartedAt.Compare(a.StartedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	return out, nil
}

// Load reads meta.json of meeting id.
func (s *Store) Load(id string) (Meeting, error) {
	var m Meeting
	if err := validID(id); err != nil {
		return m, err
	}
	if err := readJSON(filepath.Join(s.Dir(id), MetaFile), &m); err != nil {
		return m, err
	}
	m.ID = id // the directory name wins
	return m, nil
}

// LoadTranscript reads transcript.json of meeting id (ErrNotFound if
// there is none yet).
func (s *Store) LoadTranscript(id string) (*Transcript, error) {
	if err := validID(id); err != nil {
		return nil, err
	}
	var t Transcript
	if err := readJSON(filepath.Join(s.Dir(id), TranscriptFile), &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// Save writes meta.json of m (atomically).
func (s *Store) Save(m Meeting) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(m)
}

func (s *Store) save(m Meeting) error {
	if err := validID(m.ID); err != nil {
		return err
	}
	if _, err := os.Stat(s.Dir(m.ID)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNotFound // deleted meanwhile: do not resurrect it
		}
		return err
	}
	return writeJSON(filepath.Join(s.Dir(m.ID), MetaFile), m)
}

// SaveTranscript writes transcript.json of meeting id (atomically).
func (s *Store) SaveTranscript(id string, t *Transcript) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := validID(id); err != nil {
		return err
	}
	if _, err := os.Stat(s.Dir(id)); err != nil {
		return ErrNotFound
	}
	return writeJSON(filepath.Join(s.Dir(id), TranscriptFile), t)
}

// Update loads meeting id, lets fn change it and saves it, under the lock.
func (s *Store) Update(id string, fn func(*Meeting)) (Meeting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.Load(id)
	if err != nil {
		return m, err
	}
	fn(&m)
	m.ID = id
	return m, s.save(m)
}

// SetTitle renames meeting id. An empty (or blank) title is refused.
func (s *Store) SetTitle(id, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return errors.New("empty title")
	}
	_, err := s.Update(id, func(m *Meeting) { m.Title = title })
	return err
}

// RenameSpeaker gives speaker sid of meeting id a new name (this meeting
// only). A blank name is refused.
func (s *Store) RenameSpeaker(id string, sid SpeakerID, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("empty name")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := validID(id); err != nil {
		return err
	}
	var t Transcript
	path := filepath.Join(s.Dir(id), TranscriptFile)
	if err := readJSON(path, &t); err != nil {
		return err
	}
	for i := range t.Speakers {
		if t.Speakers[i].ID == sid {
			t.Speakers[i].Name = name
			return writeJSON(path, &t)
		}
	}
	return fmt.Errorf("no speaker %q in meeting %s", sid, id)
}

// Delete removes meeting id and all its files.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := validID(id); err != nil {
		return err
	}
	if _, err := os.Stat(s.Dir(id)); errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	return os.RemoveAll(s.Dir(id))
}

// DeleteAudio removes the WAV files of meeting id and sets AudioKept=false.
func (s *Store) DeleteAudio(id string) error {
	_, err := s.Update(id, func(m *Meeting) {
		for _, f := range []string{MicFile, SystemFile} {
			os.Remove(filepath.Join(s.Dir(id), f))
		}
		m.AudioKept = false
	})
	return err
}

// Prune deletes the audio of finished meetings (done or failed) that
// started more than keep ago. Transcripts stay. It returns the IDs pruned.
func (s *Store) Prune(now time.Time, keep time.Duration) ([]string, error) {
	if keep <= 0 {
		keep = DefaultKeepAudio
	}
	ms, err := s.List()
	if err != nil {
		return nil, err
	}
	var pruned []string
	var errs []error
	for _, m := range ms {
		if m.State != Done && m.State != Failed {
			continue // still in use
		}
		if !m.AudioKept && !s.hasAudio(m.ID) {
			continue
		}
		if now.Sub(m.StartedAt) < keep {
			continue
		}
		if err := s.DeleteAudio(m.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		pruned = append(pruned, m.ID)
	}
	return pruned, errors.Join(errs...)
}

func (s *Store) hasAudio(id string) bool {
	for _, f := range []string{MicFile, SystemFile} {
		if _, err := os.Stat(filepath.Join(s.Dir(id), f)); err == nil {
			return true
		}
	}
	return false
}

// AudioSeconds estimates the length of the longest WAV of meeting id from
// the file sizes (16 kHz mono s16, 44-byte header). Used to recover the
// duration of a recording cut short by a crash.
func (s *Store) AudioSeconds(id string) float64 {
	best := 0.0
	for _, f := range []string{MicFile, SystemFile} {
		if st, err := os.Stat(filepath.Join(s.Dir(id), f)); err == nil && st.Size() > 44 {
			best = max(best, float64(st.Size()-44)/2/SampleRate)
		}
	}
	return best
}

// ExportMarkdown loads meeting id and its transcript and renders them as
// Markdown (see MarkdownOf). name may be nil.
func (s *Store) ExportMarkdown(id string, name func(Speaker) string) (string, error) {
	m, err := s.Load(id)
	if err != nil {
		return "", err
	}
	t, err := s.LoadTranscript(id)
	if err != nil {
		return "", err
	}
	return MarkdownOf(m, t, name), nil
}

// ---- turns and Markdown -----------------------------------------------------

// Turn is a run of consecutive segments by the same speaker.
type Turn struct {
	Speaker SpeakerID
	Start   time.Duration
	End     time.Duration
	Text    string
}

// Turns groups consecutive segments of the same speaker (segments are
// sorted by Start first). Empty segments are dropped.
func Turns(segs []Segment) []Turn {
	segs = slices.Clone(segs)
	slices.SortStableFunc(segs, func(a, b Segment) int { return int(a.Start - b.Start) })
	var out []Turn
	for _, sg := range segs {
		txt := strings.TrimSpace(sg.Text)
		if txt == "" {
			continue
		}
		if n := len(out); n > 0 && out[n-1].Speaker == sg.Speaker {
			out[n-1].Text += " " + txt
			out[n-1].End = max(out[n-1].End, sg.End)
			continue
		}
		out = append(out, Turn{Speaker: sg.Speaker, Start: sg.Start, End: sg.End, Text: txt})
	}
	return out
}

// Clock formats d as "mm:ss", or "h:mm:ss" from one hour on.
func Clock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int(d / time.Second)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

// SpeakerName returns the speaker's name, or a default ("Me", "Speaker N")
// when it is blank.
func (t *Transcript) SpeakerName(id SpeakerID) string {
	for _, sp := range t.Speakers {
		if sp.ID == id && strings.TrimSpace(sp.Name) != "" {
			return sp.Name
		}
	}
	if id == Me {
		return "Me"
	}
	if n, ok := strings.CutPrefix(string(id), "s"); ok {
		return "Speaker " + n
	}
	return string(id)
}

// MarkdownOf renders a transcript:
//
//	# Title
//
//	2026-11-24 15:30 · 42:10
//
//	**Me** [00:03] Hello everyone.
//
// name gives the display name of a speaker (nil: the stored names).
func MarkdownOf(m Meeting, t *Transcript, name func(Speaker) string) string {
	var b strings.Builder
	title := strings.TrimSpace(m.Title)
	if title == "" {
		title = m.ID
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	meta := []string{m.StartedAt.Format("2006-01-02 15:04"), Clock(m.Duration)}
	if m.App != "" {
		meta = append(meta, m.App)
	}
	b.WriteString(strings.Join(meta, " · ") + "\n\n")
	if t == nil {
		return b.String()
	}
	byID := map[SpeakerID]Speaker{}
	for _, sp := range t.Speakers {
		byID[sp.ID] = sp
	}
	for _, tu := range Turns(t.Segments) {
		sp, ok := byID[tu.Speaker]
		if !ok {
			sp = Speaker{ID: tu.Speaker, IsMe: tu.Speaker == Me}
		}
		n := t.SpeakerName(tu.Speaker)
		if name != nil {
			n = name(sp)
		}
		fmt.Fprintf(&b, "**%s** [%s] %s\n\n", n, Clock(tu.Start), tu.Text)
	}
	return b.String()
}

// ---- files ------------------------------------------------------------------

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, append(data, '\n'))
}

// WriteFileAtomic writes data to path through a temp file in the same
// directory + rename.
func WriteFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}
