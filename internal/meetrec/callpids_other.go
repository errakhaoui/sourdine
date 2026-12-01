//go:build !darwin

package meetrec

// CallPIDs is unavailable outside macOS.
func CallPIDs() ([]int, error) { return nil, ErrNoMic }
