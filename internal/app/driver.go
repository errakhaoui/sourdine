package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// The Sourdine virtual microphone (docs/driver.md). Meeting apps list it
// as "Sourdine"; the app writes to its hidden twin "Sourdine Feed". It is
// not configurable: there is nothing to choose.
const (
	VirtualMicName   = "Sourdine"
	DriverBundleName = "Sourdine.driver"
	InstallScript    = "install.sh"
	UninstallScript  = "uninstall.sh"
)

// DriverState is where the Sourdine microphone stands.
type DriverState int

const (
	DriverUnknown      DriverState = iota // not checked yet
	DriverReady                           // installed and up to date
	DriverMissing                         // not installed: audio cannot flow
	DriverOutdated                        // installed, older than the one in the app (audio flows)
	DriverInstalling                      // installer running (macOS asks for the password)
	DriverStarting                        // installed, waiting for coreaudiod to load it
	DriverUninstalling                    // uninstaller running
	DriverFailed                          // the last install/uninstall failed (DriverError)
)

// DriverManager finds, installs and removes the Sourdine driver.
type DriverManager interface {
	// Probe reports whether the driver is loaded (its device exists) and
	// the installed bundle version ("" if absent).
	Probe() (installed bool, version string)
	// BundledVersion is the version of the driver shipped inside the app,
	// "" when this copy of the app carries no driver or no installer.
	BundledVersion() string
	// Install installs (or updates) the bundled driver with admin rights.
	// It blocks while macOS asks for the password. ErrCancelled when the
	// user closed the password window.
	Install() error
	// Uninstall removes the driver with admin rights.
	Uninstall() error
}

// ErrCancelled: the user dismissed the administrator password prompt.
var ErrCancelled = errors.New("cancelled by the user")

// CompareVersions compares dotted versions numerically ("1.10" > "1.9").
// Missing parts count as 0; a non-numeric part compares as text.
func CompareVersions(a, b string) int {
	pa, pb := strings.Split(strings.TrimSpace(a), "."), strings.Split(strings.TrimSpace(b), ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		x, y := "0", "0"
		if i < len(pa) && pa[i] != "" {
			x = pa[i]
		}
		if i < len(pb) && pb[i] != "" {
			y = pb[i]
		}
		nx, ex := strconv.Atoi(x)
		ny, ey := strconv.Atoi(y)
		switch {
		case ex == nil && ey == nil:
			if nx != ny {
				if nx < ny {
					return -1
				}
				return 1
			}
		case x != y:
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// SystemDriver is the real DriverManager. The driver bundle and the two
// scripts live in Sourdine.app/Contents/Resources (packaging/build-app.sh).
type SystemDriver struct {
	// Resources holds Sourdine.driver, install.sh and uninstall.sh.
	Resources string
	// ProbeFunc is audio.DriverStatus; VersionFunc is audio.DriverVersion.
	ProbeFunc   func() (bool, string)
	VersionFunc func(bundlePath string) string
	// Run runs a command and returns its combined output (nil = os/exec).
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ResourcesEnv overrides where the driver and its scripts are looked for.
const ResourcesEnv = "SOURDINE_RESOURCES"

// AppResourcesDir is $SOURDINE_RESOURCES, or Contents/Resources of the
// running .app bundle ("" when not running from a bundle).
func AppResourcesDir() string {
	if d := os.Getenv(ResourcesEnv); d != "" {
		return d
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	dir := filepath.Join(filepath.Dir(exe), "..", "Resources")
	if _, err := os.Stat(dir); err != nil {
		return ""
	}
	return filepath.Clean(dir)
}

func (d *SystemDriver) Probe() (bool, string) {
	if d.ProbeFunc == nil {
		return false, ""
	}
	return d.ProbeFunc()
}

func (d *SystemDriver) path(name string) string { return filepath.Join(d.Resources, name) }

func (d *SystemDriver) has(name string) bool {
	if d.Resources == "" {
		return false
	}
	_, err := os.Stat(d.path(name))
	return err == nil
}

func (d *SystemDriver) BundledVersion() string {
	if !d.has(DriverBundleName) || !d.has(InstallScript) || d.VersionFunc == nil {
		return ""
	}
	return d.VersionFunc(d.path(DriverBundleName))
}

func (d *SystemDriver) Install() error {
	if !d.has(DriverBundleName) || !d.has(InstallScript) {
		return errors.New("the installer is missing from this copy of Sourdine")
	}
	return d.admin(ShellQuote(d.path(InstallScript)) + " " + ShellQuote(d.path(DriverBundleName)))
}

func (d *SystemDriver) Uninstall() error {
	if !d.has(UninstallScript) {
		return errors.New("the uninstaller is missing from this copy of Sourdine")
	}
	return d.admin(ShellQuote(d.path(UninstallScript)))
}

// admin runs a shell command as root through osascript, which shows the
// standard macOS administrator password window.
func (d *SystemDriver) admin(cmd string) error {
	run := d.Run
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		}
	}
	out, err := run(context.Background(), "osascript", "-e", AdminScript(cmd))
	if err != nil {
		return osascriptError(out, err)
	}
	return nil
}

// ShellQuote quotes s for /bin/sh: 'it'\”s' style, safe for any byte.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// AppleScriptString makes s an AppleScript string literal.
func AppleScriptString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// AdminScript is the AppleScript that runs the (already shell-quoted)
// command with administrator privileges.
func AdminScript(cmd string) string {
	return "do shell script " + AppleScriptString(cmd) + " with administrator privileges"
}

var osaErrRE = regexp.MustCompile(`(?s)execution error: (.*?)\s*\((-?\d+)\)\s*$`)

// osascriptError turns osascript's output into a short error.
// "-128" is "User canceled.": ErrCancelled.
func osascriptError(out []byte, err error) error {
	// do shell script reports multi-line output with \r separators.
	msg := strings.TrimSpace(strings.ReplaceAll(string(out), "\r", "\n"))
	if m := osaErrRE.FindStringSubmatch(msg); m != nil {
		if m[2] == "-128" {
			return ErrCancelled
		}
		msg = strings.TrimSpace(m[1])
	}
	if msg == "" {
		return err
	}
	// Keep the last line: scripts print their progress before the error.
	if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
		msg = strings.TrimSpace(msg[i+1:])
	}
	// packaging/driver scripts say "install.sh: error: <what>".
	for _, p := range []string{InstallScript + ": error: ", UninstallScript + ": error: "} {
		msg = strings.TrimPrefix(msg, p)
	}
	return errors.New(msg)
}
