package transcribe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCatalogDefaults(t *testing.T) {
	for _, f := range []string{DefaultModel, DefaultVADModel, DefaultSegModel, DefaultEmbedModel} {
		m, ok := FindModel(f)
		if !ok || len(m.SHA256) != 64 || m.Size <= 0 || !strings.HasPrefix(m.URL, "https://") || m.License == "" {
			t.Errorf("bad catalog entry for %s: %+v", f, m)
		}
	}
}

func TestDownloadResumeAndVerify(t *testing.T) {
	body := []byte(strings.Repeat("sourdine-model-", 100000))
	sum := sha256.Sum256(body)
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ranges = append(ranges, r.Header.Get("Range"))
		http.ServeContent(w, r, "m.bin", fixedTime, strings.NewReader(string(body)))
	}))
	defer srv.Close()
	dir := t.TempDir()
	m := Model{File: "m.bin", URL: srv.URL + "/m.bin", Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}

	// a previous attempt stopped half way
	half := len(body) / 2
	if err := os.WriteFile(filepath.Join(dir, "m.bin.part"), body[:half], 0o644); err != nil {
		t.Fatal(err)
	}
	var last int64
	if err := Download(context.Background(), m, dir, func(got, total int64) { last = got }); err != nil {
		t.Fatal(err)
	}
	if len(ranges) != 1 || ranges[0] != "bytes="+itoa(half)+"-" {
		t.Errorf("ranges %v", ranges)
	}
	if last != int64(len(body)) {
		t.Errorf("progress ended at %d", last)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "m.bin"))
	if string(got) != string(body) {
		t.Error("content mismatch")
	}
	if !present(dir, m) {
		t.Error("not present")
	}

	// corrupt download: hash mismatch, nothing installed
	bad := m
	bad.File = "bad.bin"
	bad.SHA256 = strings.Repeat("0", 64)
	if err := Download(context.Background(), bad, dir, nil); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Errorf("want sha256 error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.bin")); err == nil {
		t.Error("bad file installed")
	}

	// canceled
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := m
	c.File = "c.bin"
	if err := Download(ctx, c, dir, nil); err == nil {
		t.Error("want error on canceled context")
	}
}

func TestModelsReadyCustomDir(t *testing.T) {
	dir := t.TempDir()
	o := Options{ModelsDir: dir}.withDefaults()
	if modelsReady(o) {
		t.Error("empty dir should not be ready")
	}
}

var fixedTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func itoa(n int) string { return strconv.Itoa(n) }
