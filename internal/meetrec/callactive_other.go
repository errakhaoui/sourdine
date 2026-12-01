//go:build !darwin

package meetrec

import "errors"

var ErrNoMic = errors.New("meetrec: the Sourdine microphone is not installed")

func CallActive() (bool, error)               { return false, ErrNoMic }
func CallApps() ([]string, error)             { return nil, ErrNoMic }
func CallApp() string                         { return "" }
func (r *Recorder) CallActive() (bool, error) { return CallActive() }
func (r *Recorder) CallApp() string           { return CallApp() }
