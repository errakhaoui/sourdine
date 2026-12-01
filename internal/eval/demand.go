package eval

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DEMAND (Diverse Environments Multichannel Acoustic Noise Database,
// Thiemann, Ito, Vincent 2013) real noise recordings, from Zenodo record
// 1227121 (license on the record: CC BY 4.0). Each environment is a 250-350
// MB zip of 16 channels x 5 min; we only need a short mono excerpt, so we
// read the zip's central directory with HTTP range requests and download
// just the first ~3 MB of channel 1, decompressing the deflate stream
// prefix. Total download for all environments is about 12 MB.
const demandBaseURL = "https://zenodo.org/records/1227121/files/"

// DemandEnvs are the environments used, with a description.
var DemandEnvs = []struct{ Name, Desc string }{
	{"PCAFETER", "DEMAND real recording: busy office cafeteria"},
	{"OOFFICE", "DEMAND real recording: small office (keyboard, fan)"},
	{"DKITCHEN", "DEMAND real recording: domestic kitchen"},
	{"STRAFFIC", "DEMAND real recording: busy street traffic"},
}

// DemandSeconds is the excerpt length kept per environment.
const DemandSeconds = 30

// LoadDEMAND returns the cached DEMAND excerpts from dir/demand, fetching
// missing ones if fetch is true. Environments that fail are skipped and
// reported in the error list.
func LoadDEMAND(dir string, fetch bool) ([]NoiseType, []error) {
	var out []NoiseType
	var errs []error
	for _, env := range DemandEnvs {
		path := filepath.Join(dir, "demand", env.Name+"_ch01.wav")
		x, rate, err := ReadWAV(path)
		if err != nil && fetch {
			err = fetchDemand(env.Name, path)
			if err == nil {
				x, rate, err = ReadWAV(path)
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("DEMAND %s: %w", env.Name, err))
			continue
		}
		if rate != SampleRate {
			errs = append(errs, fmt.Errorf("DEMAND %s: rate %d", env.Name, rate))
			continue
		}
		out = append(out, RecordedNoise("demand_"+lower(env.Name), env.Desc, toF64(x)))
	}
	return out, errs
}

func lower(s string) string { return string(bytes.ToLower([]byte(s))) }

var httpClient = &http.Client{Timeout: 90 * time.Second}

// demandZipSize returns the size of a file of the Zenodo record.
func demandZipSize(key string) (int64, error) {
	var rec struct {
		Files []struct {
			Key  string `json:"key"`
			Size int64  `json:"size"`
		} `json:"files"`
	}
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		var resp *http.Response
		resp, err = httpClient.Get("https://zenodo.org/api/records/1227121")
		if err != nil {
			continue
		}
		err = json.NewDecoder(resp.Body).Decode(&rec)
		resp.Body.Close()
		if err == nil {
			break
		}
	}
	if err != nil {
		return 0, err
	}
	for _, f := range rec.Files {
		if f.Key == key {
			return f.Size, nil
		}
	}
	return 0, fmt.Errorf("%s not in Zenodo record", key)
}

// getRange downloads bytes [from, to] of url, retrying a few times
// (Zenodo sometimes times out or answers 500).
func getRange(url string, from, to int64) ([]byte, int64, error) {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		b, total, err := getRangeOnce(url, from, to)
		if err == nil {
			return b, total, nil
		}
		lastErr = err
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
	}
	return nil, 0, lastErr
}

func getRangeOnce(url string, from, to int64) ([]byte, int64, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to))
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return nil, 0, fmt.Errorf("range request: HTTP %d", resp.StatusCode)
	}
	var total int64
	if cr := resp.Header.Get("Content-Range"); strings.Contains(cr, "/") {
		total, _ = strconv.ParseInt(cr[strings.LastIndex(cr, "/")+1:], 10, 64)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	return b, total, err
}

func fetchDemand(env, path string) error {
	url := demandBaseURL + env + "_48k.zip?download=1"
	// 1. End of central directory (in the last 64 KiB). Zenodo is slow to
	// answer suffix ranges, so get the size from its API first.
	total, err := demandZipSize(env + "_48k.zip")
	if err != nil {
		return err
	}
	tail, _, err := getRange(url, total-65536, total-1)
	if err != nil {
		return err
	}
	eocd := bytes.LastIndex(tail, []byte("PK\x05\x06"))
	if eocd < 0 || eocd+22 > len(tail) {
		return errors.New("no zip end-of-central-directory record")
	}
	cdSize := int64(binary.LittleEndian.Uint32(tail[eocd+12:]))
	cdOff := int64(binary.LittleEndian.Uint32(tail[eocd+16:]))
	if cdOff+cdSize > total {
		return errors.New("bad central directory offset")
	}
	// 2. Central directory: find ch01.wav.
	cd, _, err := getRange(url, cdOff, cdOff+cdSize-1)
	if err != nil {
		return err
	}
	want := env + "/ch01.wav"
	var method uint16
	var compSize, localOff int64 = 0, -1
	for p := 0; p+46 <= len(cd) && string(cd[p:p+4]) == "PK\x01\x02"; {
		nameLen := int(binary.LittleEndian.Uint16(cd[p+28:]))
		extraLen := int(binary.LittleEndian.Uint16(cd[p+30:]))
		commentLen := int(binary.LittleEndian.Uint16(cd[p+32:]))
		name := string(cd[p+46 : p+46+nameLen])
		if name == want {
			method = binary.LittleEndian.Uint16(cd[p+10:])
			compSize = int64(binary.LittleEndian.Uint32(cd[p+20:]))
			localOff = int64(binary.LittleEndian.Uint32(cd[p+42:]))
			break
		}
		p += 46 + nameLen + extraLen + commentLen
	}
	if localOff < 0 {
		return fmt.Errorf("%s not found in zip", want)
	}
	// 3. Local header, then a prefix of the compressed data.
	lh, _, err := getRange(url, localOff, localOff+29)
	if err != nil {
		return err
	}
	dataOff := localOff + 30 + int64(binary.LittleEndian.Uint16(lh[26:])) + int64(binary.LittleEndian.Uint16(lh[28:]))
	need := int64(DemandSeconds*SampleRate*2) + 4096 // 16-bit mono + header
	n := min(compSize, need*11/10)
	data, _, err := getRange(url, dataOff, dataOff+n-1)
	if err != nil {
		return err
	}
	var raw []byte
	switch method {
	case 0:
		raw = data
	case 8:
		raw, _ = io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(data)), need))
		// A truncated stream ends with an error; whatever decoded is fine.
	default:
		return fmt.Errorf("zip method %d not supported", method)
	}
	x, rate, err := DecodeWAV(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	if rate != SampleRate {
		return fmt.Errorf("unexpected rate %d", rate)
	}
	if len(x) > DemandSeconds*SampleRate {
		x = x[:DemandSeconds*SampleRate]
	}
	if len(x) < 5*SampleRate {
		return fmt.Errorf("only %d samples decoded", len(x))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return WriteWAV(path, x, SampleRate, false)
}
