package style

import "testing"

const (
	slack = "com.tinyspeck.slackmacgap"
	mail  = "com.apple.mail"
	vsc   = "com.microsoft.VSCode"
	notes = "com.apple.Notes"
)

func TestKindOf(t *testing.T) {
	cases := map[string]Kind{
		"com.tinyspeck.slackmacgap": Chat, "com.apple.MobileSMS": Chat, "net.whatsapp.WhatsApp": Chat,
		"com.microsoft.teams2": Chat, "com.hnc.Discord": Chat, "ru.keepcoder.Telegram": Chat,
		"org.whispersystems.signal-desktop": Chat,
		"com.apple.mail":                    Mail, "com.microsoft.Outlook": Mail, "com.readdle.smartemail-Mac": Mail,
		"com.superhuman.electron": Mail,
		"com.microsoft.VSCode":    Code, "com.todesktop.230313mzl4w4u92": Code, "com.apple.dt.Xcode": Code,
		"com.jetbrains.intellij": Code, "com.jetbrains.goland": Code, "com.apple.Terminal": Code,
		"com.googlecode.iterm2": Code, "dev.warp.Warp-Stable": Code, "com.mitchellh.ghostty": Code,
		"dev.zed.Zed":     Code,
		"com.apple.Notes": Doc, "com.apple.iWork.Pages": Doc, "com.microsoft.Word": Doc,
		"notion.id": Doc, "md.obsidian": Doc, "net.shinyfrog.bear": Doc,
		"": Other, "com.apple.Safari": Other, "com.google.Chrome": Other,
	}
	for id, want := range cases {
		if got := KindOf(id); got != want {
			t.Errorf("KindOf(%q)=%v want %v", id, got, want)
		}
	}
}

func TestFormat(t *testing.T) {
	cases := []struct {
		name, in, bundle, lang, want string
	}{
		// commands FR
		{"nl fr", "Bonjour. À la ligne. Merci.", "", "fr", "Bonjour.\nMerci."},
		{"nl comma", "Bonjour, à la ligne, merci", "", "fr", "Bonjour\nmerci"},
		{"nl end", "Merci. À la ligne.", "", "fr", "Merci.\n"},
		{"para fr", "Fin. Nouveau paragraphe. Début.", "", "fr", "Fin.\n\nDébut."},
		{"nl retour", "Bonjour, retour à la ligne. Salut", "", "fr", "Bonjour\nSalut"},
		{"interrog", "Tu viens point d'interrogation", "", "fr", "Tu viens?"},
		{"interrog curly", "Tu viens point d’interrogation.", "", "fr", "Tu viens?"},
		{"excl", "Bravo point d'exclamation Merci", "", "fr", "Bravo! Merci"},
		{"virgule", "Bonjour virgule comment ça va", "", "fr", "Bonjour, comment ça va"},
		{"deux points", "Voici la liste deux points pommes", "", "fr", "Voici la liste: pommes"},
		{"point virgule", "Un point-virgule deux", "", "fr", "Un point-virgule deux"},
		{"pv", "Alpha point virgule beta", "", "fr", "Alpha; beta"},
		{"guillemets", "Il a dit ouvrez les guillemets bonjour fermez les guillemets merci", "", "fr", "Il a dit « bonjour » merci"},
		{"parenth", "Voir ouvrez la parenthèse annexe fermez la parenthèse fin", "", "fr", "Voir (annexe) fin"},
		{"tiret", "Pomme tiret poire", "", "fr", "Pomme - poire"},
		{"suspension", "Alors points de suspension", "", "fr", "Alors…"},
		// commands EN
		{"nl en", "Hello. New line. Thanks.", "", "en", "Hello.\nThanks."},
		{"para en", "End. New paragraph. Start.", "", "en", "End.\n\nStart."},
		{"qm", "Are you coming question mark", "", "en", "Are you coming?"},
		{"em", "Great exclamation mark", "", "en", "Great!"},
		{"comma en", "Hello comma world", "", "en", "Hello, world"},
		{"colon en", "Note colon this", "", "en", "Note: this"},
		{"quotes en", "He said open quote hi close quote ok", "", "en", `He said "hi" ok`},
		// false positives
		{"fp point de vue", "Le point de vue est clair.", "", "fr", "Le point de vue est clair."},
		{"fp ligne", "Il est à la ligne de départ.", "", "fr", "Il est à la ligne de départ."},
		{"fp ligne 12", "Regarde à la ligne douze du fichier.", "", "fr", "Regarde à la ligne douze du fichier."},
		{"fp new line code", "Add a new line of code to the file.", "", "en", "Add a new line of code to the file."},
		{"fp noun virgule", "Tu as oublié la virgule.", "", "fr", "Tu as oublié la virgule."},
		{"fp noun point interrog", "C'est un point d'interrogation.", "", "fr", "C'est un point d'interrogation."},
		{"fp deux points score", "Il a marqué deux points.", "", "fr", "Il a marqué deux points."},
		{"fp deux points de vue", "On a deux points de vue.", "", "fr", "On a deux points de vue."},
		{"fp 3 virgule 5", "Il y a trois virgule cinq litres.", "", "fr", "Il y a trois virgule cinq litres."},
		{"fp comma noun", "Put a comma here.", "", "en", "Put a comma here."},
		{"fp question mark noun", "The question mark is missing.", "", "en", "The question mark is missing."},
		{"fp colon start", "Colon cancer is serious.", "", "en", "Colon cancer is serious."},
		{"fp tiret du bas", "Écris tiret du bas.", "", "fr", "Écris tiret du bas."},
		{"fp nouveau paragraphe noun", "Ajoute un nouveau paragraphe au texte.", "", "fr", "Ajoute un nouveau paragraphe au texte."},
		{"fp point", "Le point est valide, voilà le point.", "", "fr", "Le point est valide, voilà le point."},
		// fillers
		{"euh mid", "Alors, euh, je pense que oui.", "", "fr", "Alors, je pense que oui."},
		{"euh plain", "Je euh pense", "", "fr", "Je pense"},
		{"euh start", "Euh, je pense", "", "fr", "Je pense"},
		{"heu hum", "Heu hum bon, bah voilà", "", "fr", "Bon, voilà"},
		{"um en", "So, um, this works", "", "en", "So, this works"},
		{"uh erm", "I uh think erm yes", "", "en", "I think yes"},
		{"euh end", "Je pense, euh.", "", "fr", "Je pense."},
		{"euh dots", "Je pense euh... oui", "", "fr", "Je pense oui"},
		{"euh multi", "euh euh euh bon", "", "fr", "bon"},
		{"filler in word", "Le humble bahut uhuru heure", "", "fr", "Le humble bahut uhuru heure"},
		{"filler hyphen", "un uh-huh sincère", "", "en", "un uh-huh sincère"},
		{"only filler", "Euh...", "", "fr", "Euh..."},
		// app styles
		{"chat drop period", "On se voit demain.", slack, "fr", "On se voit demain"},
		{"chat keep q", "Tu viens ?", slack, "fr", "Tu viens ?"},
		{"chat keep !", "Super !", slack, "fr", "Super !"},
		{"chat multi", "Salut. On se voit demain.", slack, "fr", "Salut. On se voit demain."},
		{"chat ellipsis", "Bon...", slack, "fr", "Bon..."},
		{"chat no nbsp", "Tu viens ?", slack, "fr", "Tu viens ?"},
		{"mail", "bonjour marc, je confirme", mail, "fr", "Bonjour marc, je confirme."},
		{"mail q", "est-ce que tu viens ?", mail, "fr", "Est-ce que tu viens ?"},
		{"mail en", "thanks for the update", mail, "en", "Thanks for the update."},
		{"mail trailing comma", "thanks,", mail, "en", "Thanks."},
		{"doc", "voici une note: à faire", notes, "fr", "Voici une note : à faire."},
		{"doc en no nbsp", "note: to do", notes, "en", "Note: to do."},
		{"doc ident", "iPhone est sorti", notes, "fr", "iPhone est sorti."},
		{"doc nl", "Titre. À la ligne. texte", notes, "fr", "Titre.\ntexte."},
		{"code period", "Git status.", vsc, "en", "git status"},
		{"code keeps name", "Kubernetes pods.", vsc, "en", "Kubernetes pods"},
		{"code keeps prose", "Peux-tu corriger le test qui échoue.", vsc, "fr", "Peux-tu corriger le test qui échoue"},
		{"code ident", "MyStruct.Field.", vsc, "en", "MyStruct.Field"},
		{"code camel", "getUserName.", vsc, "en", "getUserName"},
		{"code snake", "Foo_bar", vsc, "en", "Foo_bar"},
		{"code no nbsp", "Pourquoi ?", vsc, "fr", "pourquoi ?"},
		{"code multi", "Fix it. Then run it.", vsc, "en", "Fix it. Then run it."},
		{"other fr unchanged", "Tu viens ?", "com.apple.Safari", "fr", "Tu viens ?"},
		{"other period", "Hello world.", "", "en", "Hello world."},
		{"other lower", "hello world", "", "en", "hello world"},
		// trim
		{"trim", "  Bonjour   le   monde  ", "", "fr", "Bonjour le monde"},
		{"empty", "   ", "", "fr", ""},
		{"cmd only", "À la ligne.", "", "fr", "\n"},
		{"cmd then text nl kept", "Salut. Nouveau paragraphe.", slack, "fr", "Salut\n\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Format(tc.in, Context{BundleID: tc.bundle, Lang: tc.lang})
			if got != tc.want {
				t.Errorf("Format(%q)\n got  %q\n want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestNeverEmptyWithWords(t *testing.T) {
	for _, in := range []string{"euh", "Euh.", "um", "uh, erm", "bah"} {
		for _, b := range []string{"", slack, mail, vsc, notes} {
			if got := Format(in, Context{BundleID: b, Lang: "fr"}); got == "" {
				t.Errorf("Format(%q,%s) empty", in, b)
			}
		}
	}
}

func TestFrontmostBundleIDNoPanic(t *testing.T) { _ = FrontmostBundleID() }

func BenchmarkFormat(b *testing.B) {
	in := "Alors, euh, je pense que oui. À la ligne. Tu viens point d'interrogation merci beaucoup pour tout."
	for i := 0; i < b.N; i++ {
		Format(in, Context{BundleID: mail, Lang: "fr"})
	}
}
