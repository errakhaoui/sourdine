package eval

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Voice is a macOS `say` voice used to make clean speech.
type Voice struct {
	Name string // `say -v` name
	Lang string // "en" or "fr"
	Sex  string // "F" or "M"
}

// Voices are the target talkers (4 English, 2 French, 3 female, 3 male).
var Voices = []Voice{
	{"Samantha", "en", "F"},
	{"Daniel", "en", "M"},
	{"Karen", "en", "F"},
	{"Rishi", "en", "M"},
	{"Thomas", "fr", "M"},
	{"Amélie", "fr", "F"},
}

// BabbleVoices are other talkers used only to make babble noise.
var BabbleVoices = []string{"Fred", "Moira", "Tessa", "Ralph", "Kathy", "Jacques"}

// Sentences per language (each 3-6 s when spoken).
var Sentences = map[string][]string{
	"en": {
		"The quick brown fox jumps over the lazy dog near the quiet river bank.",
		"Please send the quarterly report to the whole team before Friday afternoon.",
		"I think we should move the meeting to next Tuesday at half past ten.",
		"Can you hear me clearly, or is there still a lot of noise on my side?",
		"Seven bright yellow kites were flying high above the windy beach today.",
		"Our new product launch went better than anyone on the team expected.",
		"She bought fresh bread, two apples and a bottle of milk at the market.",
		"Let me share my screen so everybody can see the latest numbers.",
	},
	"fr": {
		"Le petit chat gris dort tranquillement au soleil sur le rebord de la fenêtre.",
		"Pouvez-vous m'envoyer le compte rendu de la réunion avant vendredi soir ?",
		"Je pense que nous devrions décaler l'appel à mardi prochain vers dix heures.",
		"Est-ce que vous m'entendez bien, ou y a-t-il encore du bruit de mon côté ?",
		"Les enfants ont construit un grand château de sable au bord de la mer.",
		"Notre nouvelle application fonctionne beaucoup mieux depuis la dernière mise à jour.",
		"Elle a acheté du pain frais, deux pommes et une bouteille de lait au marché.",
		"Je vais partager mon écran pour que tout le monde voie les derniers chiffres.",
	},
}

var babbleText = map[string]string{
	"en": "Well I told him the train was late again and nobody knew why. " +
		"Then we went to the little restaurant on the corner, the one with the red door. " +
		"Honestly the soup was cold but the dessert was amazing, you should try it. " +
		"Anyway, did you see the game last night? It was so close until the very end. " +
		"I have to pick up the kids at five and then go shopping for the weekend.",
	"fr": "Alors je lui ai dit que le train était encore en retard et personne ne savait pourquoi. " +
		"Ensuite nous sommes allés au petit restaurant du coin, celui avec la porte rouge. " +
		"Franchement la soupe était froide mais le dessert était délicieux, il faut essayer. " +
		"Au fait, tu as vu le match hier soir ? C'était serré jusqu'à la toute fin.",
}

// Utterance is one clean speech clip.
type Utterance struct {
	ID      string // e.g. "samantha_03"
	Voice   Voice
	Text    string
	Samples []float32 // 48 kHz mono
}

// TTSAvailable reports whether `say` and `afconvert` exist (macOS).
func TTSAvailable() bool {
	_, e1 := exec.LookPath("say")
	_, e2 := exec.LookPath("afconvert")
	return e1 == nil && e2 == nil
}

// synth renders text with `say` and converts it to a 48 kHz mono float WAV
// at path, unless path already exists (cache).
func synth(voice, text, path string) ([]float32, error) {
	if x, rate, err := ReadWAV(path); err == nil && rate == SampleRate && len(x) > 0 {
		return x, nil
	}
	if !TTSAvailable() {
		return nil, errors.New("eval: macOS `say`/`afconvert` not available")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	aiff := path + ".tmp.aiff"
	defer os.Remove(aiff)
	if out, err := exec.Command("say", "-v", voice, "-o", aiff, text).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("say -v %s: %v: %s", voice, err, out)
	}
	tmp := path + ".tmp.wav"
	if out, err := exec.Command("afconvert", "-f", "WAVE", "-d", "LEF32@48000", "-c", "1", aiff, tmp).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("afconvert: %v: %s", err, out)
	}
	x, rate, err := ReadWAV(tmp)
	if err != nil {
		return nil, err
	}
	if rate != SampleRate {
		return nil, fmt.Errorf("afconvert gave %d Hz", rate)
	}
	x = trimSilence(x)
	if err := WriteWAV(path, x, SampleRate, true); err != nil {
		return nil, err
	}
	os.Remove(tmp)
	return x, nil
}

// trimSilence removes leading/trailing samples below -60 dBFS, keeping a
// 50 ms margin.
func trimSilence(x []float32) []float32 {
	const thr = 1e-3
	const margin = SampleRate / 20
	a, b := 0, len(x)
	for a < b && math.Abs(float64(x[a])) < thr {
		a++
	}
	for b > a && math.Abs(float64(x[b-1])) < thr {
		b--
	}
	a = max(0, a-margin)
	b = min(len(x), b+margin)
	return x[a:b]
}

func fileSafe(s string) string {
	r := strings.NewReplacer("é", "e", " ", "_", "(", "", ")", "")
	return strings.ToLower(r.Replace(s))
}

// LoadCorpus synthesizes (or loads from dir, a cache) all clean utterances:
// every voice says every sentence of its language. Synthesis runs a few
// `say` processes in parallel.
func LoadCorpus(dir string) ([]Utterance, error) {
	var utts []Utterance
	for _, v := range Voices {
		for i, text := range Sentences[v.Lang] {
			id := fmt.Sprintf("%s_%02d", fileSafe(v.Name), i)
			utts = append(utts, Utterance{ID: id, Voice: v, Text: text})
		}
	}
	errs := make([]error, len(utts))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i := range utts {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			u := &utts[i]
			u.Samples, errs[i] = synth(u.Voice.Name, u.Text, filepath.Join(dir, "speech", u.ID+".wav"))
			if errs[i] != nil {
				errs[i] = fmt.Errorf("utterance %s: %w", u.ID, errs[i])
			}
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return utts, nil
}

// LoadBabble synthesizes (or loads) one long monologue per babble voice.
func LoadBabble(dir string) ([][]float64, error) {
	var tracks [][]float64
	for _, name := range BabbleVoices {
		lang := "en"
		if name == "Jacques" {
			lang = "fr"
		}
		x, err := synth(name, babbleText[lang], filepath.Join(dir, "babble", fileSafe(name)+".wav"))
		if err != nil {
			return nil, fmt.Errorf("babble %s: %w", name, err)
		}
		tracks = append(tracks, toF64(x))
	}
	return tracks, nil
}
