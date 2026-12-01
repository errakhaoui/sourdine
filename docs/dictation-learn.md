# Dictée qui apprend — contracts (v0.7)

Goal: push-to-talk dictation (hold Right ⌥, whisper large-v3-turbo, paste) that
gets better for each user, Wispr Flow-like, 100 % local, no Apple speech APIs,
no added latency over ~150 ms.

Flow after this feature:

```
KeyUp ─► pcm ─► Transcriber.TranscribePrompt(pcm, vocab.Prompt(...)) ─► vocab.Apply(text)
       ─► style.Format(text, Context{BundleID: frontmost app}) ─► Inserter.Insert
       ─► watchCorrection(inserted, func(edited) { vocab.Learn(inserted, edited) })
```

## Package `internal/dictation/vocab` (owner: vocab agent)

```go
type Entry struct {
    Word    string    // as it must be written ("Kubernetes", "Pixelstore")
    Learned bool      // added automatically from a correction
    Uses    int       // times it appeared in a dictation
    Added   time.Time
}
type Change struct{ From, To string } // a learned replacement ("cube", "Kube")
type Stats struct{ Dictations, Words int; Since time.Time }

func Open(path string) (*Store, error) // JSON file; missing file = empty store
func DefaultPath() string              // ~/Library/Application Support/Sourdine/vocab.json
func (s *Store) Words() []Entry
func (s *Store) Add(word string) error
func (s *Store) Remove(word string) error   // also drops replacements to it
func (s *Store) Prompt(lang string) string  // whisper initial prompt (≤ ~200 tokens), "" if empty
func (s *Store) Apply(text string) string   // learned replacements, case-aware, whole words
func (s *Store) Learn(inserted, edited string) []Change
func (s *Store) Record(text string)         // stats + Uses
func (s *Store) Stats() Stats
func (s *Store) OnChange(f func())          // UI refresh
```
All methods safe for concurrent use; saves are atomic (temp + rename).

## Package `internal/dictation/style` (owner: style agent)

```go
type Kind int // Other, Chat, Mail, Code, Doc
type Context struct{ BundleID string; Lang string }
func KindOf(bundleID string) Kind
func Format(text string, c Context) string // spoken punctuation/commands, fillers, app style
func FrontmostBundleID() string            // darwin; "" elsewhere
```

## Transcriber (owner: ASR agent, internal/transcribe)

```go
func (d *Dictator) TranscribePrompt(ctx context.Context, pcm []float32, prompt string) (string, error)
```
`Transcribe(ctx, pcm)` keeps working (= empty prompt).

## Correction watcher (owner: watcher agent, cmd/sourdine/dictation_learn*)

```go
// watchCorrection follows the focused text field after a paste for up to
// 60 s (or until focus leaves it) and calls done once with the final text
// of the span that was inserted ("" if it can't be read). Read-only
// Accessibility; never sends keys. No-op on other OSes.
func watchCorrection(inserted string, done func(edited string))
```

## Config (owner: UI agent)

`internal/app` config: `vocab_learn` (bool, default true), `dictation_style` (bool, default true).
