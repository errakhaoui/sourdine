package app

import (
	"errors"
	"time"
)

// DriverTimeoutMsg is DriverError when the driver was installed but its
// device never appeared.
const DriverTimeoutMsg = "the Sourdine microphone did not appear"

// InstallDriver installs (or updates) the Sourdine microphone bundled with
// the app. macOS asks for the administrator password; this returns at once
// and Status().Driver follows the progress: Installing, then Starting
// (coreaudiod reloads its drivers), then Ready, when audio starts by
// itself. Cancelling the password window leaves things as they were.
func (c *Controller) InstallDriver() {
	c.runDriverJob(DriverInstalling, func(d DriverManager) error { return d.Install() })
}

// UninstallDriver removes the Sourdine microphone (admin password).
func (c *Controller) UninstallDriver() {
	c.runDriverJob(DriverUninstalling, func(d DriverManager) error { return d.Uninstall() })
}

func (c *Controller) runDriverJob(state DriverState, job func(DriverManager) error) {
	d := c.opts.Driver
	if d == nil {
		return
	}
	c.mu.Lock()
	switch c.drv {
	case DriverInstalling, DriverUninstalling, DriverStarting:
		c.mu.Unlock()
		return // one at a time
	}
	c.drv = state
	c.drvErr, c.drvCancelled = "", false
	c.mu.Unlock()
	c.post(func() {
		// Installing restarts coreaudiod, which kills our streams: stop
		// cleanly first instead of showing an "Audio stopped" error.
		c.stopEngine()
		// The password window may stay up for minutes: wait elsewhere so
		// the controller keeps polling.
		go func() {
			err := job(d)
			c.post(func() { c.driverJobDone(state, err) })
		}()
	})
}

func (c *Controller) driverJobDone(state DriverState, err error) {
	now := time.Now()
	c.mu.Lock()
	switch {
	case errors.Is(err, ErrCancelled):
		c.drv = DriverUnknown // re-probed below
		c.drvCancelled = true
	case err != nil:
		c.drv = DriverFailed
		c.drvErr = err.Error()
	case state == DriverInstalling:
		c.drv = DriverStarting
		c.drvSettle = now.Add(c.opts.DriverSettle)
		c.drvDeadline = now.Add(c.opts.DriverTimeout)
	default: // uninstalled
		c.drv = DriverMissing
		c.drvInstalled = false
		c.drvGoneUntil = now.Add(2 * c.opts.DriverSettle)
	}
	c.mu.Unlock()
	if c.checkDriver() {
		c.refreshDevices()
		c.tryStart()
	}
}

// checkDriver probes the driver and updates the state. It reports whether
// audio can flow now. Loop goroutine only (the probe talks to CoreAudio).
func (c *Controller) checkDriver() bool {
	d := c.opts.Driver
	if d == nil {
		c.mu.Lock()
		c.drv, c.drvInstalled = DriverReady, true
		c.mu.Unlock()
		return true
	}
	c.mu.Lock()
	busy := c.drv == DriverInstalling || c.drv == DriverUninstalling
	c.mu.Unlock()
	if busy {
		return false
	}
	installed, version := d.Probe()
	bundled := d.BundledVersion()
	now := time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Before(c.drvGoneUntil) {
		installed = false // just uninstalled: coreaudiod has not caught up
	}
	c.drvInstalled, c.drvVersion, c.drvBundled = installed, version, bundled
	outdated := installed && bundled != "" && version != "" && CompareVersions(version, bundled) < 0
	switch c.drv {
	case DriverStarting:
		switch {
		case now.Before(c.drvSettle):
			return false
		case installed && !outdated:
			c.drv = DriverReady
			return true
		case now.After(c.drvDeadline):
			c.drv = DriverFailed
			c.drvErr = DriverTimeoutMsg
			return installed
		}
		return false
	case DriverFailed:
		if installed && !outdated {
			c.drv, c.drvErr = DriverReady, ""
			return true
		}
		return installed // keep the card until the user tries again
	}
	switch {
	case !installed:
		c.drv = DriverMissing
	case outdated:
		c.drv = DriverOutdated
	default:
		c.drv = DriverReady
	}
	return installed
}

// driverUsable: audio can flow through the driver. c.mu must be held.
func (c *Controller) driverUsable() bool {
	if c.opts.Driver == nil {
		return true
	}
	switch c.drv {
	case DriverReady, DriverOutdated:
		return true
	case DriverFailed:
		return c.drvInstalled
	}
	return false
}

func (c *Controller) driverWaiting() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.drv == DriverStarting
}
