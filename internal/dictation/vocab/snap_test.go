package vocab

import "testing"

func TestSnapVocab(t *testing.T) {
	s, _ := Open("")
	for _, w := range []string{"Pixelstore", "Kubernetes", "DHL", "PR", "sprint"} {
		s.Add(w)
	}
	for in, want := range map[string]string{
		"Je travaille chez Pixelstor depuis un an.": "Je travaille chez Pixelstore depuis un an.",
		"On a migré Pixel store sur le cluster.":    "On a migré Pixelstore sur le cluster.",
		"pixelstore, c'est top":                     "Pixelstore, c'est top",
		"Le déploiement cubernetes est fini.":       "Le déploiement Kubernetes est fini.",
		"Envoie-le par des HL demain.":              "Envoie-le par des HL demain.", // short names never snapped
		"Le sprint commence.":                       "Le sprint commence.",          // not name-like
		"Il faut ancrer le store.":                  "Il faut ancrer le store.",
		"Pixelstore est déjà bien écrit.":           "Pixelstore est déjà bien écrit.",
	} {
		if got := s.Apply(in); got != want {
			t.Errorf("Apply(%q) = %q, want %q", in, got, want)
		}
	}
}
