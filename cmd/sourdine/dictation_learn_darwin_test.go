//go:build darwin

package main

import (
	"os"
	"runtime"
	"testing"
	"time"
)

// AX reads of our own process need the main thread to service the run loop,
// so in learn mode (SOURDINE_TEST_LEARN=1 or -run Learn) the tests run on a
// goroutine while the main thread runs NSApp.
func init() { runtime.LockOSThread() }

func TestMain(m *testing.M) {
	if !learnTestWanted() {
		os.Exit(m.Run())
	}
	go func() { os.Exit(m.Run()) }()
	learnTestRunLoop()
}

func learnTestSpeed(t *testing.T) {
	oldP, oldM := learnPollEvery, learnMaxWatch
	learnPollEvery, learnMaxWatch = 100*time.Millisecond, 1200*time.Millisecond
	t.Cleanup(func() { learnPollEvery, learnMaxWatch = oldP, oldM })
}

func TestLearnAXRealField(t *testing.T) {
	if !learnTestWanted() {
		t.Skip("AX test needs SOURDINE_TEST_LEARN=1 (or -run Learn) to run NSApp on the main thread")
	}
	learnTestSpeed(t)
	win := learnTestNewWindow(false)
	defer learnTestClose(win)
	time.Sleep(300 * time.Millisecond)

	src := &axLearnSource{pid: os.Getpid()}
	if _, _, ok := src.Snapshot(); !ok {
		src.Close()
		t.Skip("cannot read our own focused text view via Accessibility (permission missing or app not active)")
	}
	src.Close()

	learnTestInsert(win, "Intro words before. ")
	inserted := "we use cube ctl daily"
	learnTestInsert(win, inserted)
	learnTestReplace(win, len("Intro words before. ")+len(inserted), 0, " and trailing words after it.")

	src = &axLearnSource{pid: os.Getpid()}
	res := make(chan string, 2)
	cancel := make(chan struct{})
	go runLearnWatch(src, inserted, cancel, func(s string) { res <- s })

	time.Sleep(350 * time.Millisecond)
	learnTestReplace(win, len("Intro words before. we use "), 4, "kube")

	select {
	case got := <-res:
		if got != "we use kube ctl daily" {
			t.Fatalf("edited span = %q", got)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("done not called")
	}
	select {
	case <-res:
		t.Fatal("done called twice")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestLearnAXSecureFieldNeverRead(t *testing.T) {
	if !learnTestWanted() {
		t.Skip("AX test needs SOURDINE_TEST_LEARN=1 (or -run Learn)")
	}
	learnTestSpeed(t)
	win := learnTestNewWindow(true)
	defer learnTestClose(win)
	time.Sleep(300 * time.Millisecond)
	learnTestInsert(win, "hunter2 secret")

	src := &axLearnSource{pid: os.Getpid()}
	res := make(chan string, 1)
	go runLearnWatch(src, "hunter2 secret", make(chan struct{}), func(s string) { res <- s })
	select {
	case got := <-res:
		if got != "" {
			t.Fatalf("secure field leaked %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("done not called")
	}
}
