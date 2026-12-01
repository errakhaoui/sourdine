package meetrec

import "strings"

// procInfo is what Core Audio tells about one audio process.
type procInfo struct {
	PID       int
	Bundle    string
	InMic     bool // runs input on the "Sourdine" microphone
	RunsInput bool
	RunsOut   bool
}

// selectCallPIDs picks the processes of the call: the ones reading the
// Sourdine mic, plus every process playing audio whose bundle ID is the
// call app's (or starts with it + "."): Chrome plays from "Google Chrome
// Helper" while the page itself reads the mic. self is excluded.
func selectCallPIDs(procs []procInfo, self int) []int {
	var apps []string
	for _, p := range procs {
		if p.InMic && p.PID != self && p.Bundle != "" {
			apps = append(apps, p.Bundle)
		}
	}
	var out []int
	seen := map[int]bool{}
	add := func(pid int) {
		if pid > 0 && pid != self && !seen[pid] {
			seen[pid] = true
			out = append(out, pid)
		}
	}
	for _, p := range procs {
		if p.InMic {
			add(p.PID)
		}
	}
	for _, p := range procs {
		if !p.RunsOut {
			continue
		}
		for _, a := range apps {
			if p.Bundle == a || strings.HasPrefix(p.Bundle, a+".") || sameApp(p.Bundle, a) {
				add(p.PID)
				break
			}
		}
	}
	return out
}

// sameApp: Chrome's mic reader has bundle "com.google.Chrome" and its
// helpers "com.google.Chrome.helper..." (covered by the prefix rule); some
// apps give the helper a longer family name, so also compare the first
// three labels when the bundle ID has at least three.
func sameApp(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	if len(pa) < 3 || len(pb) < 3 {
		return false
	}
	return pa[0] == pb[0] && pa[1] == pb[1] && pa[2] == pb[2]
}
