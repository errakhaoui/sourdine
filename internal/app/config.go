package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
)

// Config is what Sourdine remembers between launches. It is stored as
// JSON in ~/Library/Application Support/Sourdine/config.json.
//
// There is no output setting: audio always goes to the Sourdine
// microphone. An "output_device" left by older versions is ignored.
type Config struct {
	// InputDevice is the physical microphone chosen by the user.
	// Empty means "system default microphone".
	InputDevice string `json:"input_device"`
	// NoiseCancellation false means audio passes through untouched.
	NoiseCancellation bool `json:"noise_cancellation"`
	// Strength is the wet/dry mix of the denoiser, 0..1.
	Strength float32 `json:"strength"`
	// StartAtLogin is a placeholder: stored but not acted upon yet.
	StartAtLogin bool `json:"start_at_login"`
	// DockAtTop shows the compact bar docked at the top centre of the
	// screen, below the menu bar.
	DockAtTop bool `json:"dock_at_top"`
	// AutoTranscribe starts recording by itself when a call starts, and
	// transcribes it when the call ends (docs/meetings.md).
	AutoTranscribe bool `json:"auto_transcribe"`
	// KeepAudioDays: the WAV files of a meeting are deleted after this
	// many days (the transcript stays). <= 0 means the default, 30.
	KeepAudioDays int `json:"keep_audio_days"`
	// DictationEnabled turns push-to-talk dictation on: hold Right Option,
	// speak, release, and the text is typed where the cursor is.
	DictationEnabled bool `json:"dictation_enabled"`
	// VocabLearn: dictation learns words from the corrections the user
	// makes right after a paste (docs/dictation-learn.md). Default true.
	VocabLearn bool `json:"vocab_learn"`
	// DictationStyle: dictated text is adapted to the app it goes into
	// (no final period in a chat, no capital in a code editor...).
	// Default true.
	DictationStyle bool `json:"dictation_style"`
	// VoiceLevel: automatic voice level (AGC) after the denoiser: a
	// quiet voice is brought up to a normal level. Default true.
	VoiceLevel bool `json:"voice_level"`
}

// DefaultKeepAudioDays is how long meeting audio is kept by default.
const DefaultKeepAudioDays = 30

// DefaultConfig is used on first launch.
func DefaultConfig() Config {
	return Config{NoiseCancellation: true, Strength: 1, AutoTranscribe: true, KeepAudioDays: DefaultKeepAudioDays, DictationEnabled: true, VocabLearn: true, DictationStyle: true, VoiceLevel: true}
}

// ConfigEnv names an environment variable that overrides the config path
// (handy for tests and for running a second, throw-away instance).
const ConfigEnv = "SOURDINE_CONFIG"

// LegacyConfigEnv is the variable used before the rename to Sourdine. It
// is still honoured when ConfigEnv is not set.
const LegacyConfigEnv = "SOUNDWAIVER_CONFIG"

// Config directory names under os.UserConfigDir. The app was called
// SoundWaiver before it became Sourdine.
const (
	configDirName       = "Sourdine"
	legacyConfigDirName = "SoundWaiver"
)

// DefaultConfigPath returns $SOURDINE_CONFIG (or $SOUNDWAIVER_CONFIG) when
// set, otherwise ~/Library/Application Support/Sourdine/config.json on
// macOS (os.UserConfigDir elsewhere). The first time, a config left by
// SoundWaiver is copied there (see MigrateConfig).
func DefaultConfigPath() (string, error) {
	for _, env := range []string{ConfigEnv, LegacyConfigEnv} {
		if p := os.Getenv(env); p != "" {
			return p, nil
		}
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, configDirName, "config.json")
	if _, err := MigrateConfig(filepath.Join(dir, legacyConfigDirName, "config.json"), p); err != nil {
		// Not fatal: the app starts with defaults and the old file stays.
		log.Printf("config: migration from %s: %v", legacyConfigDirName, err)
	}
	return p, nil
}

// MigrateConfig copies the config at oldPath to newPath when newPath does
// not exist yet and oldPath does. It reports whether it copied. The old
// file is left in place (the copy makes the migration one-time: once
// newPath exists it is never overwritten).
func MigrateConfig(oldPath, newPath string) (bool, error) {
	if _, err := os.Stat(newPath); !errors.Is(err, fs.ErrNotExist) {
		return false, nil // already there (or unreadable: leave it alone)
	}
	data, err := os.ReadFile(oldPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := writeFileAtomic(newPath, data); err != nil {
		return false, err
	}
	return true, nil
}

// LoadConfig reads path. A missing file gives DefaultConfig and no error.
// A broken file gives DefaultConfig and an error (the caller may show it).
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	// Unmarshal over the defaults so fields missing in old files keep
	// their default value.
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DefaultConfig(), fmt.Errorf("config %s is invalid, using defaults: %w", path, err)
	}
	cfg.Strength = clamp01(cfg.Strength)
	if cfg.KeepAudioDays <= 0 {
		cfg.KeepAudioDays = DefaultKeepAudioDays
	}
	return cfg, nil
}

// SaveConfig writes cfg to path atomically (temp file + rename).
func SaveConfig(path string, cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'))
}

// writeFileAtomic writes data to path through a temp file + rename,
// creating the directory if needed.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.json")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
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

func clamp01(v float32) float32 {
	if v != v || v < 0 { // NaN or negative
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
