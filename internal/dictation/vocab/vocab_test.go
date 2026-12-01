package vocab

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "v.json"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLearnTable(t *testing.T) {
	tests := []struct {
		name, ins, edit string
		want            []Change
	}{
		{"typo brand", "on déploie sur cubernetes demain matin", "on déploie sur Kubernetes demain matin", []Change{{"cubernetes", "Kubernetes"}}},
		{"two to one", "j'ai vu pixel store hier avec Paul", "j'ai vu Pixelstore hier avec Paul", []Change{{"pixel store", "Pixelstore"}}},
		{"kube", "il faut redémarrer le cube ce soir", "il faut redémarrer le Kube ce soir", []Change{{"cube", "Kube"}}},
		{"case only mid-sentence", "on va merger la pr demain", "on va merger la PR demain", []Change{{"pr", "PR"}}},
		{"case only sentence start", "bonjour tout le monde", "Bonjour tout le monde", nil},
		{"punctuation only", "on va merger la PR demain", "on va merger la PR, demain.", nil},
		{"no change", "le daily est à dix heures", "le daily est à dix heures", nil},
		{"deletion", "on va merger la PR demain matin", "on va merger la PR", nil},
		{"addition", "on va merger la PR", "on va merger la PR demain matin vraiment", nil},
		{"rewrite", "on va merger la PR demain", "il faut absolument relire cette demande", nil},
		{"dissimilar word", "on va merger la PR demain matin ok", "on va merger la branche demain matin ok", nil},
		{"stopwords", "il est dans la salle de réunion", "il est sur la salle de réunion", nil},
		{"more than 3 words", "on a un problème avec la base de données de prod", "on a un problème avec la maison des donuts de prod", nil},
		{"english", "we should deploy to cubernetes today please", "we should deploy to Kubernetes today please", []Change{{"cubernetes", "Kubernetes"}}},
		{"accent fix", "on va merger la branche developpeur ce soir", "on va merger la branche développeur ce soir", []Change{{"developpeur", "développeur"}}},
		{"lowercasing ignored", "on va voir Paris demain", "on va voir paris demain", nil},
		{"empty edited", "on va voir Paris demain", "", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			got := s.Learn(tc.ins, tc.edit)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %v want %v", got, tc.want)
				}
			}
			for _, c := range tc.want {
				found := false
				for _, e := range s.Words() {
					if e.Word == c.To && e.Learned {
						found = true
					}
				}
				if !found {
					t.Errorf("%q not added as learned word", c.To)
				}
			}
		})
	}
}

func TestApplyTwiceRule(t *testing.T) {
	s := newStore(t)
	// not a proper noun: lowercase target needs two sightings
	s.Learn("on va recieve le colis demain soir", "on va receive le colis demain soir")
	if got := s.Apply("on va recieve ça"); got != "on va recieve ça" {
		t.Fatalf("applied after one sighting: %q", got)
	}
	s.Learn("il va recieve le colis demain soir", "il va receive le colis demain soir")
	if got := s.Apply("on va recieve ça"); got != "on va receive ça" {
		t.Fatalf("not applied after two sightings: %q", got)
	}
}

func TestApplyProperImmediate(t *testing.T) {
	s := newStore(t)
	s.Learn("on déploie sur cubernetes demain matin", "on déploie sur Kubernetes demain matin")
	s.Learn("j'ai vu pixel store hier avec Paul", "j'ai vu Pixelstore hier avec Paul")
	s.Learn("on va merger la pr demain", "on va merger la PR demain")
	tests := []struct{ in, want string }{
		{"on utilise cubernetes ici", "on utilise Kubernetes ici"},
		{"Cubernetes est là.", "Kubernetes est là."},
		{"CUBERNETES!", "Kubernetes!"},
		{"on est chez pixel store.", "on est chez Pixelstore."},
		{"on est chez Pixel   Store", "on est chez Pixelstore"},
		{"on va merger la pr", "on va merger la PR"},
		{"la pratique du supercubernetes", "la pratique du supercubernetes"}, // whole words only
		{"express, pr.", "express, PR."},
		{"", ""},
	}
	for _, tc := range tests {
		if got := s.Apply(tc.in); got != tc.in && got != tc.want || got != tc.want {
			t.Errorf("Apply(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
}

func TestApplySentenceStartCapital(t *testing.T) {
	s := newStore(t)
	s.Learn("a b c recieve d e f", "a b c receive d e f")
	s.Learn("a b c recieve d e g", "a b c receive d e g")
	if got := s.Apply("Recieve ceci. Puis recieve cela"); got != "Receive ceci. Puis receive cela" {
		t.Fatal(got)
	}
}

func TestWordsAddRemove(t *testing.T) {
	s := newStore(t)
	if err := s.Add("  "); err == nil {
		t.Fatal("empty add must fail")
	}
	s.Add("Pixelstore")
	s.Add("pixelstore") // dup, re-spelled
	if w := s.Words(); len(w) != 1 || w[0].Word != "pixelstore" || w[0].Learned {
		t.Fatalf("%+v", w)
	}
	s.Learn("j'ai vu pixel store hier avec Paul", "j'ai vu Pixelstore hier avec Paul")
	if len(s.Words()) != 1 {
		t.Fatalf("learned dup created: %+v", s.Words())
	}
	if err := s.Remove("Pixelstore"); err != nil {
		t.Fatal(err)
	}
	if len(s.Words()) != 0 {
		t.Fatal("not removed")
	}
	s.Learn("j'ai vu pixel store hier avec Paul", "j'ai vu Pixelstore hier avec Paul")
	s.Remove("Pixelstore")
	if got := s.Apply("pixel store"); got != "pixel store" {
		t.Fatalf("replacement survived Remove: %q", got)
	}
	if err := s.Remove("nope"); err != nil {
		t.Fatal(err)
	}
}

func TestPrompt(t *testing.T) {
	s := newStore(t)
	if s.Prompt("fr") != "" || s.Prompt("en") != "" {
		t.Fatal("empty store must give empty prompt")
	}
	s.Add("Pixelstore")
	s.Add("Kubernetes")
	s.Record("on parle de Kubernetes")
	s.Record("encore Kubernetes")
	fr := s.Prompt("fr-FR")
	if !strings.HasPrefix(fr, DefaultHint) || !strings.HasSuffix(fr, "Kubernetes, Pixelstore.") {
		t.Fatalf("fr: %q", fr)
	}
	en := s.Prompt("en")
	if en != "Kubernetes, Pixelstore." {
		t.Fatalf("en: %q", en)
	}
	for i := 0; i < 300; i++ {
		s.Add(strings.Repeat("w", 10) + string(rune('a'+i%26)) + strings.Repeat("x", i/26))
	}
	if p := s.Prompt("fr"); len(p) > MaxPromptChars || !strings.HasSuffix(p, ".") {
		t.Fatalf("len %d", len(p))
	}
}

func TestRecordStats(t *testing.T) {
	s := newStore(t)
	s.Add("Kube")
	s.Add("PR")
	s.Record("la PR sur Kube")
	s.Record("une PRime") // not whole word
	s.Record("")
	st := s.Stats()
	if st.Dictations != 2 || st.Words != 6 || st.Since.IsZero() {
		t.Fatalf("%+v", st)
	}
	for _, e := range s.Words() {
		if e.Uses != 1 {
			t.Errorf("%s uses=%d", e.Word, e.Uses)
		}
	}
}

func TestPersistence(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "vocab.json")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	s.Learn("on déploie sur cubernetes demain matin", "on déploie sur Kubernetes demain matin")
	s.Record("Kubernetes")
	s2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.Apply("cubernetes"); got != "Kubernetes" {
		t.Fatal(got)
	}
	if s2.Stats().Dictations != 1 {
		t.Fatal("stats lost")
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"version": 1`) {
		t.Fatal("no version field")
	}
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Fatalf("temp files left: %v", ents)
	}
	// corrupt + future version give a usable store and an error
	os.WriteFile(p, []byte("{nope"), 0o644)
	if s3, err := Open(p); err == nil || s3 == nil {
		t.Fatal("expected error with usable store")
	}
	os.WriteFile(p, []byte(`{"version":99}`), 0o644)
	if s3, err := Open(p); err == nil || s3 == nil {
		t.Fatal("expected version error")
	}
	if _, err := Open(filepath.Join(t.TempDir(), "missing.json")); err != nil {
		t.Fatal(err)
	}
}

func TestCaps(t *testing.T) {
	s := newStore(t)
	for i := 0; i < MaxWords; i++ {
		if err := s.Add("w" + strings.Repeat("a", i%7) + string(rune('A'+i%26)) + itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Add("overflow"); err == nil {
		t.Fatal("expected cap error with only manual words")
	}
	s2 := newStore(t)
	for i := 0; i < MaxReplacements+20; i++ {
		s2.mu.Lock()
		s2.upsertReplacementLocked("f"+itoa(i), "T"+itoa(i), true, s2.d.Since)
		s2.mu.Unlock()
	}
	if len(s2.d.Replacements) != MaxReplacements {
		t.Fatal(len(s2.d.Replacements))
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

func TestOnChange(t *testing.T) {
	s := newStore(t)
	n := 0
	s.OnChange(func() { n++; _ = s.Words() }) // must not deadlock
	s.Add("Kube")
	s.Record("Kube")
	s.Remove("Kube")
	if n != 3 {
		t.Fatalf("n=%d", n)
	}
}

func TestConcurrency(t *testing.T) {
	s := newStore(t)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				s.Add("Word" + itoa(g) + "x" + itoa(i))
				s.Learn("on déploie sur cubernetes demain matin", "on déploie sur Kubernetes demain matin")
				s.Apply("cubernetes")
				s.Record("Kubernetes ici")
				s.Prompt("fr")
				s.Words()
				s.Stats()
				if i%5 == 0 {
					s.Remove("Word" + itoa(g) + "x" + itoa(i))
				}
			}
		}(g)
	}
	wg.Wait()
	if s.Stats().Dictations != 160 {
		t.Fatal(s.Stats())
	}
}

func TestHelpers(t *testing.T) {
	if lev("kitten", "sitting") != 3 || lev("", "ab") != 2 {
		t.Fatal("lev")
	}
	if phonetic("cubernetes") != phonetic("kubernetes") {
		t.Fatal(phonetic("cubernetes"), phonetic("kubernetes"))
	}
	if normalize("Développeur-é!") != "developpeure" {
		t.Fatal(normalize("Développeur-é!"))
	}
}
