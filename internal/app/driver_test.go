package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOldOutputDeviceIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"input_device":"USB Mic","output_device":"BlackHole 2ch","strength":0.5}`), 0o644)
	cfg, err := LoadConfig(path)
	if err != nil || cfg.InputDevice != "USB Mic" || cfg.Strength != 0.5 {
		t.Fatalf("%+v %v", cfg, err)
	}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "output_device") || strings.Contains(string(data), "BlackHole") {
		t.Errorf("output choice written back: %s", data)
	}
}

// nasty paths: spaces, both quotes, backslash, $, backtick, accents.
var nastyPaths = []string{
	"/Applications/Sourdine.app/Contents/Resources/install.sh",
	`/Users/Jo O'Neil/My "Apps"/Sour dine.app/Contents/Resources`,
	`/tmp/a\b $HOME ` + "`id`" + ` ; rm -rf x & é`,
}

func TestShellQuoteRoundTrip(t *testing.T) {
	for _, p := range nastyPaths {
		out, err := exec.Command("/bin/sh", "-c", "printf '%s' "+ShellQuote(p)).Output()
		if err != nil || string(out) != p {
			t.Errorf("sh: %q -> %q (%v)", p, out, err)
		}
	}
}

// TestAdminScriptQuoting runs the generated AppleScript for real, minus
// "with administrator privileges" (no password prompt), and checks that
// every argument reaches the shell intact.
func TestAdminScriptQuoting(t *testing.T) {
	if _, err := exec.LookPath("osascript"); err != nil {
		t.Skip("no osascript")
	}
	cmd := "printf '%s\\n' " + ShellQuote(nastyPaths[1]) + " " + ShellQuote(nastyPaths[2])
	script := AdminScript(cmd)
	if !strings.HasPrefix(script, `do shell script "`) || !strings.HasSuffix(script, `" with administrator privileges`) {
		t.Fatalf("script %s", script)
	}
	plain := strings.TrimSuffix(script, " with administrator privileges")
	out, err := exec.Command("osascript", "-e", plain).CombinedOutput()
	if err != nil {
		t.Fatalf("osascript: %v: %s", err, out)
	}
	// do shell script turns \n into \r in its result.
	got := strings.Split(strings.ReplaceAll(strings.TrimRight(string(out), "\n"), "\r", "\n"), "\n")
	if len(got) != 2 || got[0] != nastyPaths[1] || got[1] != nastyPaths[2] {
		t.Fatalf("got %q", got)
	}
}

func TestOsascriptError(t *testing.T) {
	base := errors.New("exit status 1")
	if err := osascriptError([]byte("0:120: execution error: User canceled. (-128)\n"), base); !errors.Is(err, ErrCancelled) {
		t.Errorf("cancel: %v", err)
	}
	err := osascriptError([]byte("0:99: execution error: copying driver\rinstall.sh: cannot write /Library (1)\n"), base)
	if err == nil || err.Error() != "install.sh: cannot write /Library" {
		t.Errorf("script error: %v", err)
	}
	err = osascriptError([]byte("execution error: install.sh: error: source is not signed (1)"), base)
	if err == nil || err.Error() != "source is not signed" {
		t.Errorf("script prefix: %v", err)
	}
	if err := osascriptError(nil, base); err != base {
		t.Errorf("empty: %v", err)
	}
}

func fakeResources(t *testing.T, withDriver bool) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Sour dine.app", "Contents", "Resources")
	os.MkdirAll(dir, 0o755)
	if withDriver {
		os.MkdirAll(filepath.Join(dir, DriverBundleName, "Contents"), 0o755)
		os.WriteFile(filepath.Join(dir, InstallScript), []byte("#!/bin/sh\n"), 0o755)
		os.WriteFile(filepath.Join(dir, UninstallScript), []byte("#!/bin/sh\n"), 0o755)
	}
	return dir
}

func TestSystemDriver(t *testing.T) {
	res := fakeResources(t, true)
	var ran []string
	var reply []byte
	var replyErr error
	d := &SystemDriver{
		Resources:   res,
		ProbeFunc:   func() (bool, string) { return true, "1.0" },
		VersionFunc: func(p string) string { return "2.0 for " + filepath.Base(p) },
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			ran = append([]string{name}, args...)
			return reply, replyErr
		},
	}
	if v := d.BundledVersion(); v != "2.0 for Sourdine.driver" {
		t.Fatalf("bundled %q", v)
	}
	if ok, v := d.Probe(); !ok || v != "1.0" {
		t.Fatal("probe")
	}
	if err := d.Install(); err != nil {
		t.Fatal(err)
	}
	want := AdminScript(ShellQuote(filepath.Join(res, InstallScript)) + " " + ShellQuote(filepath.Join(res, DriverBundleName)))
	if len(ran) != 3 || ran[0] != "osascript" || ran[1] != "-e" || ran[2] != want {
		t.Fatalf("ran %q", ran)
	}
	if !strings.Contains(ran[2], `'`+res+`/install.sh'`) {
		t.Errorf("path not quoted: %s", ran[2])
	}
	if err := d.Uninstall(); err != nil || !strings.Contains(ran[2], "uninstall.sh") {
		t.Fatalf("uninstall %v %q", err, ran)
	}
	reply, replyErr = []byte("execution error: User canceled. (-128)"), errors.New("exit 1")
	if err := d.Install(); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancel: %v", err)
	}

	// An app built without the driver: nothing to install, clear error.
	bare := &SystemDriver{Resources: fakeResources(t, false), VersionFunc: d.VersionFunc}
	if bare.BundledVersion() != "" || bare.Install() == nil || bare.Uninstall() == nil {
		t.Error("app without driver must not claim it can install")
	}
	if (&SystemDriver{}).BundledVersion() != "" {
		t.Error("no resources dir")
	}
}

func TestAppResourcesDir(t *testing.T) {
	t.Setenv(ResourcesEnv, "/x/Resources")
	if d := AppResourcesDir(); d != "/x/Resources" {
		t.Fatal(d)
	}
	t.Setenv(ResourcesEnv, "")
	_ = AppResourcesDir() // a test binary has no bundle: "" or a real dir, no panic
}
