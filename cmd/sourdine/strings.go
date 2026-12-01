package main

// strings.go: every user-visible string, in English and French
// (docs/brand/BRAND.md §9). The language follows the first macOS
// preferred language: French if it starts with "fr", English otherwise.
// SOURDINE_LANG=fr|en overrides it (handy for screenshots).
//
// French typography: a non-breaking space (U+00A0) goes before « : ; ? ! »
// and inside « », and between a number and its unit.

import (
	"fmt"
	"os"
	"strings"
)

// msg is one string in both languages. Values may hold fmt verbs; both
// languages must use the same verbs in the same order (strings_test.go).
type msg struct{ en, fr string }

var messages = map[string]msg{
	// Status pill and short states.
	"state.active":   {"Active", "Actif"},
	"state.bypass":   {"Bypass", "Contourné"},
	"state.setup":    {"Setup", "À configurer"},
	"state.error":    {"Error", "Erreur"},
	"state.starting": {"Starting", "Démarrage"},
	"state.install":  {"Installing", "Installation"},
	"state.off":      {"Off", "Arrêté"},

	// Noise cancellation card.
	"nc.title":       {"Noise cancellation", "Réduction du bruit"},
	"nc.on":          {"Your voice only. Fans, keys and street are removed.", "Seule votre voix passe. Ventilateur, clavier et rue sont retirés."},
	"nc.off":         {"Off. Your microphone goes through unchanged.", "Désactivée. Votre micro passe tel quel."},
	"nc.strength":    {"Strength", "Intensité"},
	"nc.percent":     {"%.0f%%", "%.0f %%"},
	"devices.mic":    {"Microphone", "Micro"},
	"devices.noMic":  {"No microphone found", "Aucun micro trouvé"},
	"devices.btNote": {"Bluetooth mic: phone quality. Your Mac’s mic sounds better — keep the headset for listening.", "Micro Bluetooth : qualité téléphone. Le micro du Mac sonne mieux — gardez le casque pour écouter."},
	"devices.meet":   {"In your meeting app", "Dans votre app de réunion"},
	"dock.title":     {"Dock at top of screen", "Barre en haut de l’écran"},
	"dock.sub":       {"A compact bar under the menu bar, over every app.", "Une barre compacte sous la barre des menus, sur toutes les apps."},

	// Dictation card (push-to-talk).
	"dict.title":    {"Dictation", "Dictée"},
	"dict.sub":      {"Hold the key, speak, release: your words are typed where the cursor is. Runs on your Mac.", "Maintenez la touche, parlez, relâchez\u00a0: vos mots s’écrivent là où se trouve le curseur. Tout reste sur votre Mac."},
	"dict.key":      {"Right ⌥ held", "⌥ droite maintenue"},
	"dict.axOK":     {"Accessibility allowed", "Accessibilité autorisée"},
	"dict.axNeed":   {"Allow Sourdine in Accessibility so it can see the key and type for you.", "Autorisez Sourdine dans Accessibilité pour qu’elle voie la touche et saisisse le texte."},
	"dict.axButton": {"Open Accessibility settings", "Ouvrir les réglages d’accessibilité"},

	// Safety net: the denoiser was erasing the voice.
	"guard.msg":   {"Noise cancellation paused: it was erasing your voice. Your mic is passing through.", "Réduction coupée automatiquement\u00a0: elle effaçait votre voix. Votre micro passe sans traitement."},
	"guard.retry": {"Try again", "Réessayer"},

	// Status line.
	"status.active":   {"Active · %.0f ms added latency", "Actif · %.0f ms de latence ajoutée"},
	"status.bypass":   {"Bypass · calls hear your raw microphone", "Contourné · les appels entendent votre micro brut"},
	"status.noMic":    {"Setup · no microphone connected", "À configurer · aucun micro branché"},
	"status.error":    {"Error · Sourdine retries on its own", "Erreur · Sourdine réessaie tout seul"},
	"status.starting": {"Starting audio…", "Démarrage de l’audio…"},
	"status.setup":    {"Setup · the Sourdine microphone is not installed", "À configurer · le micro Sourdine n’est pas installé"},
	"status.install":  {"Installing the Sourdine microphone…", "Installation du micro Sourdine…"},
	"status.update":   {" · update available", " · mise à jour disponible"},
	"status.off":      {"Off", "Arrêté"},
	"status.dropouts": {" · %d dropouts", " · %d coupures"},
	"status.missing":  {"%s is not connected. Using %s.", "%s n’est pas branché. Sourdine utilise %s."},

	// Alert cards.
	"setup.title": {"One step left", "Plus qu’une étape"},
	"setup.check": {"Check again", "Vérifier à nouveau"},

	// The Sourdine microphone (driver): install, update, errors.
	"drv.body":         {"Install the Sourdine microphone so Zoom, Meet and Teams can hear you. macOS asks for your password once.", "Installez le micro Sourdine pour que Zoom, Meet et Teams vous entendent. macOS demande votre mot de passe une fois."},
	"drv.install":      {"Install the Sourdine microphone", "Installer le micro Sourdine"},
	"drv.installTitle": {"Installing the Sourdine microphone…", "Installation du micro Sourdine…"},
	"drv.installBody":  {"Enter your Mac password in the window macOS opens.", "Saisissez le mot de passe de votre Mac dans la fenêtre ouverte par macOS."},
	"drv.installBusy":  {"Waiting for your password…", "En attente du mot de passe…"},
	"drv.startTitle":   {"Starting the Sourdine microphone…", "Démarrage du micro Sourdine…"},
	"drv.startBody":    {"macOS is reloading its audio. This takes a few seconds.", "macOS recharge son audio. Cela prend quelques secondes."},
	"drv.startBusy":    {"Starting…", "Démarrage…"},
	"drv.removeTitle":  {"Removing the Sourdine microphone…", "Suppression du micro Sourdine…"},
	"drv.removeBody":   {"Enter your Mac password in the window macOS opens.", "Saisissez le mot de passe de votre Mac dans la fenêtre ouverte par macOS."},
	"drv.removeBusy":   {"Removing…", "Suppression…"},
	"drv.cancelled":    {"The password window was closed. Nothing was changed.", "La fenêtre du mot de passe a été fermée. Rien n’a été modifié."},
	"drv.failTitle":    {"The Sourdine microphone is not ready", "Le micro Sourdine n’est pas prêt"},
	"drv.timeout":      {"It did not appear after the installation. Restart your Mac, then try again.", "Il n’est pas apparu après l’installation. Redémarrez votre Mac, puis réessayez."},
	"drv.updateTitle":  {"Update the Sourdine microphone", "Mettez à jour le micro Sourdine"},
	"drv.updateBody":   {"Version %s comes with this app (you have %s). Audio pauses for a few seconds.", "La version %s est fournie avec l’app (vous avez la %s). L’audio s’interrompt quelques secondes."},
	"drv.update":       {"Update", "Mettre à jour"},
	"drv.later":        {"Later", "Plus tard"},
	"drv.noInstaller":  {"This copy of Sourdine does not include the microphone. Download Sourdine again.", "Cette copie de Sourdine ne contient pas le micro. Téléchargez Sourdine à nouveau."},
	"nomic.title":      {"No microphone found", "Aucun micro trouvé"},
	"nomic.body":       {"Connect a microphone, then check again.", "Branchez un micro, puis vérifiez à nouveau."},
	"perm.title":       {"Sourdine can’t hear your microphone", "Sourdine n’entend pas votre micro"},
	"perm.body":        {"Allow it in System Settings › Privacy & Security › Microphone, then come back.", "Autorisez-le dans Réglages Système › Confidentialité et sécurité › Micro, puis revenez."},
	"perm.action":      {"Open System Settings", "Ouvrir les Réglages Système"},
	"error.title":      {"Audio stopped", "L’audio s’est arrêté"},
	"error.action":     {"Try again", "Réessayer"},

	// How to use.
	"howto.title": {"How to use", "Mode d’emploi"},
	"howto.body":  {"In Zoom / Meet / Teams, choose %s as the microphone.", "Dans Zoom / Meet / Teams, choisissez %s comme micro."},
	"howto.tip":   {"Then turn off their own noise suppression: Sourdine already does it.", "Désactivez ensuite leur propre réduction de bruit : Sourdine s’en charge déjà."},

	// Tabs of the window.
	"tab.noise":     {"Noise cancellation", "Réduction du bruit"},
	"tab.dictation": {"Dictation", "Dictée"},
	"tab.meetings":  {"Meetings", "Réunions"},

	// Noise tab: section captions.
	"sec.you":     {"Your voice", "Votre voix"},
	"sec.display": {"Display", "Affichage"},

	// Dictation tab.
	"dict.shortcut":    {"Shortcut", "Raccourci"},
	"dict.esc":         {"Esc cancels while you speak.", "Échap annule pendant que vous parlez."},
	"dict.access":      {"Permission", "Autorisation"},
	"dict.howTitle":    {"How it works", "Comment ça marche"},
	"dict.step1":       {"Put the cursor where the text should go: a mail, a chat, a document.", "Placez le curseur là où le texte doit aller : un mail, un chat, un document."},
	"dict.step2":       {"Hold Right ⌥ and speak. A small pill shows that Sourdine listens.", "Maintenez ⌥ droite et parlez. Une petite pastille montre que Sourdine écoute."},
	"dict.step3":       {"Release the key: your words are typed in a second or two.", "Relâchez la touche : vos mots s’écrivent en une ou deux secondes."},
	"dict.private":     {"Speech is turned into text on your Mac. Nothing is sent anywhere.", "La voix est transcrite sur votre Mac. Rien n’est envoyé ailleurs."},
	"dict.recent":      {"Recent dictations", "Dictées récentes"},
	"dict.recentEmpty": {"What you dictate appears here until you quit Sourdine. Nothing is saved.", "Ce que vous dictez s’affiche ici jusqu’à ce que vous quittiez Sourdine. Rien n’est enregistré."},
	"dict.off":         {"Dictation is off. Turn it on to use the shortcut.", "La dictée est désactivée. Activez-la pour utiliser le raccourci."},

	// Dictation tab: "Mon vocabulaire" and learning.
	"vocab.title":       {"My vocabulary", "Mon vocabulaire"},
	"vocab.empty":       {"Sourdine learns from your corrections. Add names, brands and technical terms so they are always written right.", "Sourdine apprend de vos corrections\u00a0; ajoutez noms, marques, termes tech pour qu’ils s’écrivent toujours bien."},
	"vocab.placeholder": {"Add a word…", "Ajouter un mot…"},
	"vocab.add":         {"Add", "Ajouter"},
	"voice.level":       {"Automatic voice level", "Volume de voix automatique"},
	"voice.levelSub":    {"Brings a quiet voice up to a normal level.", "Remonte une voix trop faible à un volume normal."},
	"vocab.learned":     {"learned from your corrections", "appris de vos corrections"},
	"vocab.learn":       {"Learn from my corrections", "Apprendre de mes corrections"},
	"vocab.learnSub":    {"After a dictation, Sourdine notices the words you fix by hand.", "Après une dictée, Sourdine repère les mots que vous corrigez à la main."},
	"vocab.style":       {"Adapt the style to the app", "Adapter le style à l’app"},
	"vocab.styleSub":    {"No final period in Slack, full punctuation in Mail, no capital in code editors.", "Sans point final dans Slack, ponctuation complète dans Mail, sans majuscule dans le code."},
	"vocab.dict.1":      {"%d dictation", "%d dictée"},
	"vocab.dict.n":      {"%d dictations", "%d dictées"},
	"vocab.word.1":      {"%d word", "%d mot"},
	"vocab.word.n":      {"%d words", "%d mots"},
	"vocab.min.1":       {"~%d min saved", "~%d min gagnée"},
	"vocab.min.n":       {"~%d min saved", "~%d min gagnées"},

	// Meeting playback.
	"play.gone":    {"The audio was deleted after %d days. The transcript stays.", "L’audio a été supprimé après %d jours. La transcription reste."},
	"play.unavail": {"Playback is not available in this version of Sourdine.", "La lecture n’est pas disponible dans cette version de Sourdine."},
	"play.fail":    {"Could not play the audio: %s", "Impossible de lire l’audio : %s"},
	"play.speed":   {"%s×", "%s×"},

	// Meetings: recording.
	"meet.recordNow":  {"Record now", "Enregistrer maintenant"},
	"meet.recordCall": {"Record this call", "Enregistrer cet appel"},
	"meet.stop":       {"Stop", "Arrêter"},
	"meet.rec":        {"REC %s", "REC %s"},
	"meet.consent":    {"Let participants know the call is transcribed.", "Prévenez les participants que l’appel est transcrit."},
	"meet.auto":       {"Transcribe calls automatically", "Transcrire les appels automatiquement"},
	"meet.autoSub":    {"Recording starts when Zoom, Meet or Teams uses the Sourdine microphone.", "L’enregistrement démarre quand Zoom, Meet ou Teams utilise le micro Sourdine."},
	"meet.recFail":    {"Recording could not start", "L’enregistrement n’a pas démarré"},

	// Meetings: list.
	"meet.list":      {"Recent", "Récentes"},
	"meet.today":     {"Today, %s", "Aujourd’hui, %s"},
	"meet.yesterday": {"Yesterday, %s", "Hier, %s"},
	"meet.min":       {"%d min", "%d min"},
	"meet.hmin":      {"%d h %02d", "%d h %02d"},
	"meet.lessMin":   {"< 1 min", "< 1 min"},
	"chip.rec":       {"Rec", "Rec"},
	"chip.done":      {"Done", "Prêt"},
	"chip.failed":    {"Failed", "Échec"},
	"chip.waiting":   {"Waiting", "En attente"},
	"meet.retry":     {"Retry", "Réessayer"},

	// Meetings: empty and model states.
	"meet.emptyTitle":    {"No meetings yet", "Aucune réunion pour l’instant"},
	"meet.emptyBody":     {"When a call starts in Zoom, Meet or Teams, Sourdine records it and writes down who said what. Everything stays on your Mac.", "Quand un appel démarre dans Zoom, Meet ou Teams, Sourdine l’enregistre et note qui a dit quoi. Tout reste sur votre Mac."},
	"meet.emptyOff":      {"Automatic transcription is off: use Record now during a call.", "La transcription automatique est désactivée : utilisez Enregistrer maintenant pendant un appel."},
	"meet.select":        {"Select a meeting to read its transcript.", "Choisissez une réunion pour lire sa transcription."},
	"meet.modelTitle":    {"Getting transcription ready", "Préparation de la transcription"},
	"meet.modelBody":     {"Sourdine downloads its speech model once. Afterwards, transcripts are written on your Mac, offline.", "Sourdine télécharge son modèle vocal une seule fois. Ensuite, les transcriptions sont écrites sur votre Mac, hors ligne."},
	"meet.modelFail":     {"The speech model could not be downloaded", "Le modèle vocal n’a pas pu être téléchargé"},
	"meet.modelFailBody": {"Check your internet connection, then retry the meeting.", "Vérifiez votre connexion internet, puis relancez la réunion."},

	// Meetings: transcript view.
	"meet.recBody":         {"The transcript appears here after the call.", "La transcription apparaîtra ici après l’appel."},
	"meet.transTitle":      {"Writing the transcript…", "Transcription en cours…"},
	"meet.transBody":       {"Sourdine works in the background. You can close this window.", "Sourdine travaille en arrière-plan. Vous pouvez fermer cette fenêtre."},
	"meet.waitBody":        {"Waiting for the previous meeting to finish.", "En attente de la fin de la réunion précédente."},
	"meet.cancel":          {"Cancel", "Annuler"},
	"meet.failTitle":       {"The transcript could not be written", "La transcription a échoué"},
	"meet.cancelled":       {"Transcription was cancelled.", "La transcription a été annulée."},
	"meet.noAudio":         {"Nothing was recorded.", "Rien n’a été enregistré."},
	"meet.noEngine":        {"Transcription is not available in this version of Sourdine.", "La transcription n’est pas disponible dans cette version de Sourdine."},
	"meet.audioGone":       {"The audio was deleted after %d days, so it cannot be transcribed again.", "L’audio a été supprimé après %d jours, la transcription ne peut pas être relancée."},
	"meet.emptyTranscript": {"No speech was found in this recording.", "Aucune parole n’a été trouvée dans cet enregistrement."},
	"meet.me":              {"Me", "Moi"},
	"meet.speaker":         {"Speaker %s", "Intervenant %s"},
	"meet.rename":          {"Rename %s", "Renommer %s"},
	"meet.ok":              {"OK", "OK"},
	"meet.copy":            {"Copy all", "Tout copier"},
	"meet.export":          {"Export Markdown", "Exporter .md"},
	"meet.delete":          {"Delete", "Supprimer"},
	"meet.deleteAsk":       {"Delete this meeting, its audio and its transcript?", "Supprimer cette réunion, son audio et sa transcription ?"},
	"meet.copied":          {"Copied to the clipboard.", "Copié dans le presse-papiers."},
	"meet.saved":           {"Saved to Downloads as %s.", "Enregistré dans Téléchargements sous %s."},
	"meet.saveFail":        {"Could not save the file: %s", "Impossible d’enregistrer le fichier : %s"},
	"meet.show":            {"Show in Finder", "Afficher dans le Finder"},
	"meet.defaultTitle":    {"Meeting %s", "Réunion du %s"},

	// Menu bar menu.
	"menu.recordCall": {"Record this call", "Enregistrer cet appel"},
	"menu.recordNow":  {"Record now", "Enregistrer maintenant"},
	"menu.stopRec":    {"Stop recording", "Arrêter l’enregistrement"},
	"menu.recording":  {"Recording this call", "Enregistrement de l’appel"},
	"menu.meetings":   {"Meetings…", "Réunions…"},
	"menu.ncOn":       {"Noise cancellation: On", "Réduction du bruit : activée"},
	"menu.ncOff":      {"Noise cancellation: Off", "Réduction du bruit : désactivée"},
	"menu.header":     {"Sourdine: %s", "Sourdine : %s"},
	"menu.mic":        {"Microphone", "Micro"},
	"menu.noMic":      {"No microphone found", "Aucun micro trouvé"},
	"menu.rescan":     {"Refresh devices", "Actualiser les appareils"},
	"menu.dock":       {"Dock at top", "Barre en haut de l’écran"},
	"menu.dictation":  {"Dictation: hold Right ⌥", "Dictée\u00a0: ⌥ droite maintenue"},
	"menu.open":       {"Open Sourdine…", "Ouvrir Sourdine…"},
	"menu.install":    {"Install the Sourdine microphone…", "Installer le micro Sourdine…"},
	"menu.update":     {"Update the Sourdine microphone…", "Mettre à jour le micro Sourdine…"},
	"menu.uninstall":  {"Uninstall the Sourdine microphone…", "Désinstaller le micro Sourdine…"},
	"menu.quit":       {"Quit Sourdine", "Quitter Sourdine"},
	"menu.errHint":    {"Error · open for details", "Erreur · ouvrir pour les détails"},
	"menu.setupHnt":   {"Setup · open for details", "À configurer · ouvrir pour les détails"},
}

// uiLang is "fr" or "en". Set once at start (main) or by tests.
var uiLang = detectLang()

// T returns the string for key in the UI language, formatted with args
// when given. A missing key panics in tests (strings_test.go) and shows
// the key itself in production.
func T(key string, args ...any) string {
	m, ok := messages[key]
	if !ok {
		return key
	}
	s := m.en
	if uiLang == "fr" {
		s = m.fr
	}
	if len(args) > 0 {
		return fmt.Sprintf(s, args...)
	}
	return s
}

// quote puts a device name in the language's quotes: "x" or « x ».
func quote(name string) string {
	if uiLang == "fr" {
		return "« " + name + " »"
	}
	return "\"" + name + "\""
}

// detectLang picks the UI language from SOURDINE_LANG, then the macOS
// preferred languages, then $LANG.
func detectLang() string {
	for _, l := range []string{os.Getenv("SOURDINE_LANG"), preferredLanguage(), os.Getenv("LANG")} {
		if l != "" {
			return langFor(l)
		}
	}
	return "en"
}

// langFor maps a locale identifier ("fr-FR", "fr_CA.UTF-8", "en-US") to
// a supported UI language.
func langFor(locale string) string {
	if strings.HasPrefix(strings.ToLower(locale), "fr") {
		return "fr"
	}
	return "en"
}
