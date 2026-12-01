// Package diarize splits one audio track into speakers ("who spoke when")
// with sherpa-onnx (Apache-2.0): pyannote segmentation-3.0 finds speech and
// speaker changes, a speaker-embedding network turns each piece into a voice
// fingerprint, and agglomerative clustering groups fingerprints whose cosine
// distance is under a threshold. The number of speakers is not needed.
package diarize

import "time"

// Config selects models and clustering.
type Config struct {
	SegmentationModel string // pyannote segmentation-3.0 ONNX
	EmbeddingModel    string // speaker embedding ONNX
	// NumSpeakers > 0 forces the number of clusters; 0 = use Threshold.
	NumSpeakers int
	// Threshold is the clustering distance threshold. Larger = fewer
	// speakers. 0 = DefaultThreshold.
	Threshold float32
	Threads   int
	// Refine tunes the post-clustering clean-up (short-turn reassignment,
	// centroid merge, tiny-cluster absorption). Ignored when NumSpeakers > 0
	// except for short-turn reassignment.
	Refine Refinement
	// NoRefine skips the clean-up entirely.
	NoRefine bool
	// MinDurationOn drops speech turns shorter than this; MinDurationOff
	// fills same-speaker gaps shorter than this. 0 = defaults.
	MinDurationOn, MinDurationOff time.Duration
}

// DefaultThreshold was tuned on the two synthetic meetings with the CAM++
// embedding: 0.6-0.75 finds the right number of speakers on both (see
// docs/transcribe.md); 0.7 sits in that plateau.
const DefaultThreshold = 0.7

// Turn is one stretch of speech by one speaker (0-based cluster index,
// ordered by first appearance).
type Turn struct {
	Start, End time.Duration
	Speaker    int
}

// Renumber makes speaker indexes follow order of first appearance.
func Renumber(turns []Turn) []Turn {
	m := map[int]int{}
	out := make([]Turn, len(turns))
	for i, t := range turns {
		id, ok := m[t.Speaker]
		if !ok {
			id = len(m)
			m[t.Speaker] = id
		}
		t.Speaker = id
		out[i] = t
	}
	return out
}
