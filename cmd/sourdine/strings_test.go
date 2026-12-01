package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var verbRE = regexp.MustCompile(`%[-+# 0]*[0-9]*(\.[0-9]+)?[a-zA-Z]`)

// verbs lists the fmt verbs of s (%% excluded).
func verbs(s string) []string {
	return verbRE.FindAllString(strings.ReplaceAll(s, "%%", ""), -1)
}

func TestMessagesComplete(t *testing.T) {
	for key, m := range messages {
		if strings.TrimSpace(m.en) == "" || strings.TrimSpace(m.fr) == "" {
			t.Errorf("%s: empty translation (en %q, fr %q)", key, m.en, m.fr)
		}
		if !slices.Equal(verbs(m.en), verbs(m.fr)) {
			t.Errorf("%s: verbs differ: en %v, fr %v", key, verbs(m.en), verbs(m.fr))
		}
		if strings.Contains(m.en, "!") || strings.Contains(m.fr, "!") {
			t.Errorf("%s: no exclamation marks (BRAND.md §9)", key)
		}
		if strings.Contains(m.en, "SoundWaiver") || strings.Contains(m.fr, "SoundWaiver") {
			t.Errorf("%s: old name", key)
		}
		// French typography: non-breaking space before : and inside « ».
		for _, bad := range []string{" :", "« ", " »", "%s :"} {
			if strings.Contains(m.fr, bad) {
				t.Errorf("%s: French text needs a non-breaking space in %q", key, bad)
			}
		}
	}
}

// TestMessageKeysUsed checks that every T("key") in the code exists in
// the table, and that the table has no unused entries.
func TestMessageKeysUsed(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	callRE := regexp.MustCompile(`\bT\("([^"]+)"`)
	used := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range callRE.FindAllStringSubmatch(string(src), -1) {
			used[m[1]] = true
			if _, ok := messages[m[1]]; !ok {
				t.Errorf("%s: T(%q) has no translation", f, m[1])
			}
		}
	}
	for key := range messages {
		if !used[key] {
			t.Errorf("message %q is never used", key)
		}
	}
}

func TestLangFor(t *testing.T) {
	for in, want := range map[string]string{
		"fr-FR": "fr", "fr": "fr", "fr_CA.UTF-8": "fr", "FR-be": "fr",
		"en-US": "en", "de-DE": "en", "": "en", "frisian": "fr",
	} {
		if got := langFor(in); got != want {
			t.Errorf("langFor(%q) = %q, want %q", in, got, want)
		}
	}
	t.Setenv("SOURDINE_LANG", "fr-CH")
	if detectLang() != "fr" {
		t.Error("SOURDINE_LANG ignored")
	}
}

func TestT(t *testing.T) {
	withLang(t, "en")
	if got := T("status.active", 31.4); got != "Active · 31 ms added latency" {
		t.Errorf("en: %q", got)
	}
	withLang(t, "fr")
	if got := T("status.active", 31.4); got != "Actif · 31 ms de latence ajoutée" {
		t.Errorf("fr: %q", got)
	}
	if got := T("nc.percent", 85.0); got != "85 %" {
		t.Errorf("fr percent: %q", got)
	}
	if quote("BlackHole 2ch") != "« BlackHole 2ch »" {
		t.Error("fr quotes")
	}
}
