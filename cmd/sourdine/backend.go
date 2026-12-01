package main

import "sourdine/internal/app"

// backend is the real (or demo) audio stack seen through internal/app's
// interfaces. newBackend is defined in wire.go.
type backend struct {
	devices    app.DeviceLister
	engine     app.Engine
	suppressor app.Suppressor
	driver     app.DriverManager
	// Meetings: call recording and transcription. nil when the build has
	// none (the Meetings tab then only lists what is on disk).
	recorder    app.Recorder
	calls       app.CallDetector
	transcriber app.Transcriber
	// Meeting playback. nil when the build has none.
	player app.PlayerOpener
	// Dictation (push-to-talk). nil when the build has none.
	dictation *dictationBackend
	// guard: safety net around the denoiser (nil in builds without one).
	guard app.DenoiseGuard
	// voice: automatic voice level (nil in builds without one).
	voice app.VoiceLeveler
	close func()
}
