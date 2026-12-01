// Package meeting holds the shared types for recorded calls and their
// transcripts. CONTRACT shared by meetrec (capture), transcribe and the UI;
// see docs/meetings.md. Add fields only; never rename.
package meeting

import "time"

// Files inside a meeting directory.
const (
	MetaFile       = "meta.json"
	MicFile        = "mic.wav"    // your voice, 16 kHz mono s16
	SystemFile     = "system.wav" // the others, 16 kHz mono s16
	TranscriptFile = "transcript.json"
	SampleRate     = 16000
)

// State of a meeting.
type State string

const (
	Recording    State = "recording"
	Transcribing State = "transcribing"
	Done         State = "done"
	Failed       State = "failed"
)

// Meeting is meta.json.
type Meeting struct {
	ID        string        `json:"id"`
	Title     string        `json:"title"`          // editable, default "Meeting 24 Nov, 15:30"
	App       string        `json:"app,omitempty"`  // e.g. "Google Chrome", "zoom.us" if known
	StartedAt time.Time     `json:"started_at"`
	Duration  time.Duration `json:"duration"`
	State     State         `json:"state"`
	Progress  float64       `json:"progress,omitempty"` // 0..1 while transcribing
	Error     string        `json:"error,omitempty"`
	Record    RecordStats   `json:"record"`
	AudioKept bool          `json:"audio_kept"` // false once WAVs are deleted
}

// RecordStats describes the captured tracks.
type RecordStats struct {
	MicSeconds    float64 `json:"mic_seconds"`
	SystemSeconds float64 `json:"system_seconds"`
	SystemOK      bool    `json:"system_ok"` // false if system audio could not be captured
	Dropped       uint64  `json:"dropped"`   // samples lost to a full buffer
	SystemError   string  `json:"system_error,omitempty"` // why SystemOK is false (e.g. permission denied)
}

// SpeakerID is "me" or "s1", "s2", ...
type SpeakerID string

// Me is the local user (the mic track).
const Me SpeakerID = "me"

// Speaker is one voice in a transcript.
type Speaker struct {
	ID   SpeakerID `json:"id"`
	Name string    `json:"name"` // "Me"/"Moi", "Speaker 1"... renamable
	IsMe bool      `json:"is_me"`
}

// Segment is one stretch of speech by one speaker.
type Segment struct {
	Start   time.Duration `json:"start"` // from Meeting.StartedAt
	End     time.Duration `json:"end"`
	Speaker SpeakerID     `json:"speaker"`
	Text    string        `json:"text"`
}

// Transcript is transcript.json.
type Transcript struct {
	Language  string    `json:"language"` // detected, e.g. "fr"
	Model     string    `json:"model"`    // e.g. "whisper large-v3-turbo q5_0"
	CreatedAt time.Time `json:"created_at"`
	Speakers  []Speaker `json:"speakers"`
	Segments  []Segment `json:"segments"` // sorted by Start
}
