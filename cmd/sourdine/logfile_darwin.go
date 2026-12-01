//go:build darwin

package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"syscall"
)

// logToFile sends the log and stderr (Go panics, fatal errors) to
// ~/Library/Logs/Sourdine/sourdine.log, so a crash of the app started from
// Finder leaves a trace. The file restarts above 5 MB (previous kept as .1).
func logToFile() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dir := filepath.Join(home, "Library", "Logs", "Sourdine")
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	path := filepath.Join(dir, "sourdine.log")
	if st, err := os.Stat(path); err == nil && st.Size() > 5<<20 {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	// stderr -> file: the Go runtime writes panics and fatal errors there.
	if syscall.Dup2(int(f.Fd()), 2) == nil {
		log.SetOutput(os.Stderr)
	} else {
		log.SetOutput(io.MultiWriter(os.Stderr, f))
	}
	log.Printf("---- Sourdine started (pid %d) ----", os.Getpid())
}
