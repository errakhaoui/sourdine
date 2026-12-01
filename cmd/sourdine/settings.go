package main

import (
	"fmt"
	"image/color"
	"log"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"sourdine/internal/app"
	"sourdine/internal/brand"
)

// controller is what the UI needs from *app.Controller (a fake in tests).
type controller interface {
	Status() app.Status
	SetNoiseCancellation(bool)
	SetInput(string)
	SetStrength(float32)
	SetDockAtTop(bool)
	SetDictation(bool)
	SetVocabLearn(bool)
	SetDictationStyle(bool)
	SetVoiceLevel(bool)
	ResetDenoiseGuard() // "Try again" after the guard bypassed the denoiser
	Refresh()
	// The Sourdine microphone: admin install / update / removal.
	InstallDriver()
	UninstallDriver()
	// Meetings tab (record, transcripts, playback).
	meetingCtrl
}

// Window geometry: a landscape window the user can resize between
// winMin and winMax (enforced natively, dock_darwin.m). The pages adapt:
// two columns on Noise and Dictation, list + detail on Meetings.
const (
	winDefaultW, winDefaultH = 880, 580
	winMinW, winMinH         = 720, 480
	winMaxW, winMaxH         = 1280, 860

	winPad = brand.Space6 // 24: left/right margin of the window
	colGap = brand.Space4 // 16: between columns
)

// micPrivacyURL opens System Settings › Privacy & Security › Microphone.
const micPrivacyURL = "x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone"

// accessibilityURL opens System Settings › Privacy & Security › Accessibility.
const accessibilityURL = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"

// alertKind is the optional card at the top of the Noise tab.
type alertKind int

const (
	alertNone   alertKind = iota
	alertDriver           // install the Sourdine microphone (and its busy states)
	alertDriverFailed
	alertUpdate
	alertNoMic
	alertHint // another setup hint, shown as is
	alertPermission
	alertGuard // the denoiser was erasing the voice and was bypassed
	alertError
)

// Tabs of the window.
const (
	tabNoise     = 0
	tabDictation = 1
	tabMeetings  = 2
)

// fluidPara is a paragraph whose wrap width follows the window: the
// column (or full page) width minus sub.
type fluidPara struct {
	p    *para
	full bool // page width instead of column width
	sub  float32
}

// dictEntry is one dictation of this session (Dictation tab).
type dictEntry struct {
	At   time.Time
	Text string
}

// settingsView is the content of the main window. update() copies a
// controller Status into the widgets; it must run on the Fyne goroutine.
type settingsView struct {
	ctrl    controller
	content fyne.CanvasObject

	// openURL opens System Settings links (nil in tests).
	openURL func(*url.URL) error
	// clamp resizes the window back within winMax (main sets it).
	clamp func(fyne.Size)

	width  float32 // current window width (0 = not laid out yet)
	fluids []fluidPara
	nFixed int // fluids made by the constructor (the rest are rebuilt)

	pill *pill

	// Noise tab: your microphone.
	nc       *toggleSwitch
	ncSub    *para
	strength *slider
	strVal   *canvas.Text
	mic      *dropdown
	micNote  *para             // Bluetooth mic: phone quality, suggest the Mac's mic
	micNoteW fyne.CanvasObject // micNote with its top gap (hidden together)
	meetHint *para
	ambient  *ambient // animated window background (halo), nil when SOURDINE_BG=plain
	dock     *toggleSwitch

	// Dictation tab. axTrusted reports the Accessibility permission and
	// grantAX asks for it (system prompt + System Settings); both are set
	// by main and replaced by fakes in tests. history lists this
	// session's dictations (nil: none).
	dict      *toggleSwitch
	axTrusted func() bool
	grantAX   func()
	axDot     *canvas.Circle
	axLine    *label
	axNeed    *para
	axBtn     *primaryButton
	axOK      fyne.CanvasObject // dot + "allowed"
	axAsk     fyne.CanvasObject // text + button
	dictOff   fyne.CanvasObject // "Dictation is off" line
	history   func() []dictEntry
	histBox   *fyne.Container
	histEmpty fyne.CanvasObject
	histKey   string

	// Dictation tab: "Mon vocabulaire" (vocab nil: not available).
	vocab       vocabSource
	learnTog    *toggleSwitch
	styleTog    *toggleSwitch
	voiceTog    *toggleSwitch
	vocabEntry  *editEntry
	chipsBox    *fyne.Container
	chipsFlow   *flowLayout
	vocabEmpty  fyne.CanvasObject
	vocabLegend fyne.CanvasObject
	vocabStats  *label
	statsBox    fyne.CanvasObject
	vocabKey    string
	vocabCard   fyne.CanvasObject
	dictPage    fyne.CanvasObject
	noisePage   fyne.CanvasObject
	noiseScroll fyne.CanvasObject
	dictScroll  fyne.CanvasObject

	alert        *fyne.Container
	alertDot     *canvas.Circle
	alertTitle   *canvas.Text
	alertBody    *para
	alertNote    *para // quiet extra line (password window closed...)
	alertButton  *primaryButton
	alertBtnRow  fyne.CanvasObject // padded button row
	alertBtnBox  *fyne.Container   // button, and an optional link at its right
	alertActions *fyne.Container
	alertLinks   fyne.CanvasObject // padded alertActions
	alertKind    alertKind
	alertKey     string // what the card shows now: rebuild only on change

	// updateLater hides the "update the Sourdine microphone" card until
	// the next launch.
	updateLater bool

	statusDot *canvas.Circle
	status    *label
	notice    *para

	howOpen bool
	howChev *canvas.Image
	howBody *para
	howBox  fyne.CanvasObject

	updating bool // true while update() sets widgets: ignore their callbacks

	tab  int
	tabs [3]*tabItem
	page *fyne.Container
	meet *meetingsView
}

// fpara makes a fluid paragraph (see fluidPara).
func (v *settingsView) fpara(text string, st textStyle, c color.Color, full bool, sub float32) *para {
	p := newPara(text, st, c, 200)
	v.fluids = append(v.fluids, fluidPara{p: p, full: full, sub: sub})
	if v.width > 0 {
		v.applyWidth(v.fluids[len(v.fluids)-1])
	}
	return p
}

// colInner is the text width inside a card of one column at window width w.
func colInner(w float32) float32 {
	return (w-2*winPad-colGap)/2 - 2*brand.Space4
}

// pageInner is the text width inside a full-width card at window width w.
func pageInner(w float32) float32 { return w - 2*winPad - 2*brand.Space4 }

func (v *settingsView) applyWidth(f fluidPara) {
	base := colInner(v.width)
	if f.full {
		base = pageInner(v.width)
	}
	if w := max(base-f.sub, 60); w != f.p.width {
		f.p.width = w
		f.p.Refresh()
	}
}

// setWidth re-wraps every fluid text for a window w points wide. It is
// called by the root layout before it lays the pages out.
func (v *settingsView) setWidth(w float32) {
	if w <= 0 || w == v.width {
		return
	}
	v.width = w
	for _, f := range v.fluids {
		v.applyWidth(f)
	}
	v.chipsFlow.width = colInner(w)
	v.meet.setWidth(w)
}

// rootLayout stacks the window content and tells the view its width first,
// so the texts wrap before the pages measure themselves.
type rootLayout struct{ v *settingsView }

func (l rootLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(winMinW, winMinH)
}

func (l rootLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	if c := l.v.clamp; c != nil && (size.Width > winMaxW || size.Height > winMaxH) {
		to := fyne.NewSize(min(size.Width, winMaxW), min(size.Height, winMaxH))
		go fyne.Do(func() { c(to) })
	}
	l.v.setWidth(size.Width)
	for _, o := range objs {
		o.Move(fyne.NewPos(0, 0))
		o.Resize(size)
	}
}

// halvesLayout puts two columns side by side, each half of the width
// (minus the gap), top-aligned with their own min height.
type halvesLayout struct{ gap float32 }

func (l halvesLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	a, b := objs[0].MinSize(), objs[1].MinSize()
	return fyne.NewSize(a.Width+l.gap+b.Width, max(a.Height, b.Height))
}

func (l halvesLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	w := (size.Width - l.gap) / 2
	for i, o := range objs {
		o.Move(fyne.NewPos(float32(i)*(w+l.gap), 0))
		o.Resize(fyne.NewSize(w, o.MinSize().Height))
	}
}

// toggleRow is a card row: title + fluid sub line on the left, a toggle
// on the right; the whole row toggles it.
func (v *settingsView) toggleRow(t *toggleSwitch, title string, titleStyle textStyle, sub *para) fyne.CanvasObject {
	return container.NewStack(
		newTapArea(func() { t.Toggle() }),
		container.NewBorder(nil, nil, nil, pad(0, 0, brand.Space4, 0, vcenter(t)),
			vstack(2, newText(title, titleStyle, pal.TextPrimary), sub)),
	)
}

// sectionHead is the caption above a column ("YOUR VOICE"), with an icon.
func sectionHead(icon, text string) fyne.CanvasObject {
	img := canvas.NewImageFromResource(iconRes(icon, pal.TextMuted))
	img.FillMode = canvas.ImageFillContain
	return pad(0, 0, 2, 0, hstack(6, vcenter(fixed(14, 14, img)), vcenter(caption(text))))
}

func newSettingsView(ctrl controller) *settingsView {
	v := &settingsView{ctrl: ctrl}
	toggleSub := brand.ToggleWidth + brand.Space4
	v.meet = newMeetingsView(ctrl)

	// Header (on Base): logo + wordmark on the left, status pill right.
	logo := canvas.NewImageFromResource(appIcon96)
	logo.FillMode = canvas.ImageFillContain
	word := newText(brand.Name, styleHeadline, pal.TextPrimary)
	v.pill = newPill()
	header := container.NewBorder(nil, nil,
		hstack(10, vcenter(fixed(28, 28, logo)), vcenter(word)),
		vcenter(v.pill))

	// Tab bar: real tabs on a hairline.
	v.tabs[tabNoise] = newTabItem(T("tab.noise"), func() { v.showTab(tabNoise) })
	v.tabs[tabDictation] = newTabItem(T("tab.dictation"), func() { v.showTab(tabDictation) })
	v.tabs[tabMeetings] = newTabItem(T("tab.meetings"), func() { v.showTab(tabMeetings) })
	v.tabs[tabNoise].active = true
	tabBar := hstack(brand.Space6, v.tabs[tabNoise], v.tabs[tabDictation], v.tabs[tabMeetings])

	// Alert card (setup, permission, error), hidden when all is well.
	v.alertDot = canvas.NewCircle(pal.Warning)
	v.alertTitle = newText("", styleTitle, pal.TextPrimary)
	v.alertBody = v.fpara("", styleFootnote, pal.TextSecondary, true, 0)
	v.alertNote = v.fpara("", styleFootnote, pal.TextMuted, true, 0)
	v.alertNote.Hide()
	v.alertActions = hstack(brand.Space4)
	v.alertButton = newPrimaryButton("", nil)
	v.alertBtnBox = container.NewStack(v.alertButton)
	v.alertBtnRow = pad(brand.Space2, 0, 0, 0, container.NewHBox(fixed(300, brand.ControlHeight, v.alertBtnBox)))
	v.alertLinks = pad(brand.Space1, 0, 0, 0, v.alertActions)
	v.alert = card(vstack(brand.Space2,
		hstack(brand.Space2, vcenter(fixed(8, 8, v.alertDot)), v.alertTitle),
		v.alertBody,
		v.alertNote,
		v.alertBtnRow,
		v.alertLinks,
	))
	v.alert.Hide()

	// ---- Noise tab, left column: your voice ----
	v.ncSub = v.fpara("", styleFootnote, pal.TextSecondary, false, toggleSub)
	v.nc = newToggleSwitch(func(on bool) {
		if !v.updating {
			v.ctrl.SetNoiseCancellation(on)
			v.update()
		}
	})
	v.strength = newSlider(0, 100, 1)
	v.strVal = newText("", styleFootnote, pal.TextSecondary)
	v.strVal.Alignment = fyne.TextAlignTrailing
	v.strength.OnChanged = func(f float64) {
		v.strVal.Text = T("nc.percent", f)
		v.strVal.Refresh()
		if !v.updating {
			v.ctrl.SetStrength(float32(f / 100))
		}
	}
	strengthRow := container.NewBorder(nil, nil,
		fixed(76, 24, vcenter(caption(T("nc.strength")))),
		pad(0, 0, brand.Space2, 0, fixed(40, 24, vcenter(v.strVal))),
		v.strength)
	v.voiceTog = newToggleSwitch(func(on bool) {
		if !v.updating {
			v.ctrl.SetVoiceLevel(on)
		}
	})
	v.mic = newDropdown(T("devices.noMic"), func(s string) {
		if !v.updating {
			v.ctrl.SetInput(s)
		}
	})
	rescan := newIconButton("refresh", func() { v.ctrl.Refresh() })
	v.micNote = v.fpara(T("devices.btNote"), styleFootnote, pal.TextSecondary, false, 0)
	v.micNoteW = pad(brand.Space2, 0, 0, 0, v.micNote)
	v.micNoteW.Hide()
	// No output to choose: audio always goes to the "Sourdine" microphone.
	v.meetHint = v.fpara(T("howto.body", quote(app.VirtualMicName)), styleFootnote, pal.TextSecondary, false, 0)
	micCard := card(vstack(0,
		v.toggleRow(v.nc, T("nc.title"), styleTitle, v.ncSub),
		gap(brand.Space3),
		strengthRow,
		gap(brand.Space3),
		v.toggleRow(v.voiceTog, T("voice.level"), styleBodyMed, v.fpara(T("voice.levelSub"), styleFootnote, pal.TextSecondary, false, toggleSub)),
		gap(brand.Space3),
		separator(),
		gap(brand.Space3),
		container.NewBorder(nil, nil, vcenter(caption(T("devices.mic"))), fixed(24, 16, rescan)),
		gap(brand.Space2),
		v.mic,
		v.micNoteW,
		gap(brand.Space3),
		caption(T("devices.meet")),
		gap(brand.Space1),
		v.meetHint,
	))

	left := vstack(brand.Space3, sectionHead("mic", T("sec.you")), micCard)

	// ---- Noise tab, right column: display ----
	v.dock = newToggleSwitch(func(on bool) {
		if !v.updating {
			v.ctrl.SetDockAtTop(on)
		}
	})
	dockCard := card(v.toggleRow(v.dock, T("dock.title"), styleBodyMed,
		v.fpara(T("dock.sub"), styleFootnote, pal.TextSecondary, false, toggleSub)))

	// Status line + notice.
	v.statusDot = canvas.NewCircle(pal.TextMuted)
	v.status = newLabel("", styleFootnote, pal.TextSecondary)
	v.notice = v.fpara("", styleFootnote, pal.TextMuted, false, 20-2*brand.Space4)
	statusLine := vstack(2,
		container.NewBorder(nil, nil, pad(0, 0, 2, brand.Space2, vcenter(fixed(6, 6, v.statusDot))), nil, v.status),
		pad(0, 0, 20, 0, v.notice),
	)

	// How to use: a disclosure row, collapsed by default.
	v.howChev = canvas.NewImageFromResource(iconRes("chevron-right", pal.TextSecondary))
	v.howChev.FillMode = canvas.ImageFillContain
	howHead := container.NewStack(
		newTapArea(func() { v.setHowOpen(!v.howOpen) }),
		hstack(brand.Space1, vcenter(fixed(14, 14, v.howChev)),
			newText(T("howto.title"), styleLink, pal.TextSecondary)),
	)
	v.howBody = v.fpara("", styleFootnote, pal.TextSecondary, false, 18-2*brand.Space4)
	v.howBox = pad(brand.Space1, 0, 18, 0, v.howBody)
	v.howBox.Hide()

	right := vstack(brand.Space3, sectionHead("display", T("sec.display")), dockCard,
		pad(brand.Space1, 0, brand.Space1, 0, statusLine),
		pad(0, 0, brand.Space1, 0, vstack(0, howHead, v.howBox)))

	v.noisePage = vstack(brand.Space4, v.alert, container.New(halvesLayout{gap: colGap}, left, right))
	v.noiseScroll = container.NewVScroll(pad(brand.Space5, brand.Space5, 0, 0, v.noisePage))

	// ---- Dictation tab ----
	v.dict = newToggleSwitch(func(on bool) {
		if !v.updating {
			v.ctrl.SetDictation(on)
			v.update()
		}
	})
	v.axTrusted = axTrusted
	v.grantAX = func() {
		axPrompt()
		if u, err := url.Parse(accessibilityURL); err == nil && v.openURL != nil {
			v.openURL(u)
		}
	}
	dictSub := v.fpara(T("dict.sub"), styleFootnote, pal.TextSecondary, false, toggleSub)
	v.axDot = canvas.NewCircle(pal.Success)
	v.axLine = newLabel(T("dict.axOK"), styleFootnote, pal.TextSecondary)
	v.axOK = hstack(brand.Space2, vcenter(fixed(6, 6, v.axDot)), v.axLine)
	v.axNeed = v.fpara(T("dict.axNeed"), styleFootnote, pal.TextSecondary, false, 0)
	v.axBtn = newPrimaryButton(T("dict.axButton"), func() { v.grantAX() })
	v.axAsk = vstack(brand.Space2, v.axNeed, container.NewHBox(fixed(measure(T("dict.axButton"), styleBodyMed).Width+2*brand.Space5, brand.ControlHeight, v.axBtn)))
	v.dictOff = v.fpara(T("dict.off"), styleFootnote, pal.TextMuted, false, 0)
	dictCard := card(vstack(0,
		v.toggleRow(v.dict, T("dict.title"), styleTitle, dictSub),
		gap(brand.Space3), separator(), gap(brand.Space3),
		caption(T("dict.shortcut")),
		gap(brand.Space2),
		container.NewHBox(keyCap(T("dict.key"))),
		gap(brand.Space2),
		newLabel(T("dict.esc"), styleFootnote, pal.TextMuted),
		gap(brand.Space3), separator(), gap(brand.Space3),
		caption(T("dict.access")),
		gap(brand.Space2),
		v.axOK, v.axAsk, v.dictOff,
	))

	step := func(n int, text string) fyne.CanvasObject {
		bg := canvas.NewCircle(pal.Overlay)
		bg.StrokeColor = pal.BorderStrong
		bg.StrokeWidth = brand.BorderWidth
		num := newText(fmt.Sprint(n), styleLink, pal.TextPrimary)
		num.Alignment = fyne.TextAlignCenter
		badge := fixed(22, 22, container.NewStack(bg, num))
		return container.NewBorder(nil, nil, pad(0, 0, 0, brand.Space3, container.NewVBox(badge)), nil,
			pad(3, 0, 0, 0, v.fpara(text, styleBody, pal.TextPrimary, false, 22+brand.Space3)))
	}
	howCard := card(vstack(brand.Space4,
		newText(T("dict.howTitle"), styleTitle, pal.TextPrimary),
		step(1, T("dict.step1")), step(2, T("dict.step2")), step(3, T("dict.step3")),
		separator(),
		v.fpara(T("dict.private"), styleFootnote, pal.TextSecondary, false, 0),
	))

	v.histBox = vstack(brand.Space3)
	v.histEmpty = v.fpara(T("dict.recentEmpty"), styleFootnote, pal.TextMuted, false, 0)
	histCard := card(vstack(brand.Space3,
		newText(T("dict.recent"), styleBodyMed, pal.TextPrimary),
		v.histEmpty, v.histBox))

	// Vocabulary and learning.
	v.chipsFlow = &flowLayout{gap: brand.Space2}
	v.chipsBox = container.New(v.chipsFlow)
	v.vocabEmpty = v.fpara(T("vocab.empty"), styleFootnote, pal.TextMuted, false, 0)
	v.vocabEntry = newEditEntry()
	v.vocabEntry.SetPlaceHolder(T("vocab.placeholder"))
	v.vocabEntry.OnSubmitted = func(string) { v.addVocab() }
	addBtn := newPrimaryButton(T("vocab.add"), v.addVocab)
	addRow := container.NewBorder(nil, nil, nil,
		pad(0, 0, brand.Space2, 0, fixed(measure(T("vocab.add"), styleBodyMed).Width+2*brand.Space5, brand.ControlHeight, addBtn)),
		v.vocabEntry)
	legendDot := canvas.NewCircle(pal.Accent)
	v.vocabLegend = hstack(brand.Space2, vcenter(fixed(6, 6, legendDot)),
		newLabel(T("vocab.learned"), styleFootnote, pal.TextMuted))
	v.vocabCard = card(vstack(brand.Space3,
		newText(T("vocab.title"), styleTitle, pal.TextPrimary),
		v.vocabEmpty, v.chipsBox, v.vocabLegend,
		addRow))
	v.learnTog = newToggleSwitch(func(on bool) {
		if !v.updating {
			v.ctrl.SetVocabLearn(on)
			v.update()
		}
	})
	v.styleTog = newToggleSwitch(func(on bool) {
		if !v.updating {
			v.ctrl.SetDictationStyle(on)
			v.update()
		}
	})
	v.vocabStats = newLabel("", styleFootnote, pal.TextSecondary)
	v.statsBox = vstack(0, gap(brand.Space3), separator(), gap(brand.Space3), v.vocabStats)
	learnCard := card(vstack(0,
		v.toggleRow(v.learnTog, T("vocab.learn"), styleBodyMed, v.fpara(T("vocab.learnSub"), styleFootnote, pal.TextSecondary, false, toggleSub)),
		gap(brand.Space3), separator(), gap(brand.Space3),
		v.toggleRow(v.styleTog, T("vocab.style"), styleBodyMed, v.fpara(T("vocab.styleSub"), styleFootnote, pal.TextSecondary, false, toggleSub)),
		v.statsBox,
	))

	v.dictPage = container.New(halvesLayout{gap: colGap},
		vstack(brand.Space3, dictCard, howCard),
		vstack(brand.Space3, v.vocabCard, learnCard, histCard))
	v.dictScroll = container.NewVScroll(pad(brand.Space5, brand.Space5, 0, 0, v.dictPage))

	// ---- Window ----
	v.page = container.NewStack(v.noiseScroll)
	// The active tab's underline sits on the hairline.
	tabRow := container.NewStack(
		container.NewBorder(nil, separator(), nil, nil),
		pad(0, 0, winPad, winPad, tabBar))
	top := vstack(0,
		pad(brand.Space1, 0, winPad, winPad, header),
		gap(brand.Space3),
		tabRow,
	)
	var bg fyne.CanvasObject = canvas.NewRectangle(pal.Base)
	if ambientOn() {
		v.ambient = newAmbient(false)
		bg = container.NewStack(bg, v.ambient)
	}
	body := container.NewBorder(top, nil, nil, nil, pad(0, 0, winPad, winPad, v.page))
	v.content = container.New(rootLayout{v}, bg, body)
	v.nFixed = len(v.fluids)
	v.setWidth(winDefaultW)
	v.update()
	return v
}

// showTab switches tabs (Noise, Dictation, Meetings).
func (v *settingsView) showTab(i int) {
	if i == v.tab {
		return
	}
	v.tab = i
	for j, t := range v.tabs {
		t.SetActive(j == i)
	}
	switch i {
	case tabMeetings:
		v.page.Objects = []fyne.CanvasObject{pad(brand.Space4, brand.Space4, 0, 0, v.meet.content)}
	case tabDictation:
		v.page.Objects = []fyne.CanvasObject{v.dictScroll}
	default:
		v.page.Objects = []fyne.CanvasObject{v.noiseScroll}
	}
	v.page.Refresh()
	v.update()
}

// separator is a 1 px BorderSubtle line.
func separator() fyne.CanvasObject {
	r := canvas.NewRectangle(pal.BorderSubtle)
	r.SetMinSize(fyne.NewSize(1, 1))
	return r
}

// windowSize is the default size of the main window.
func (v *settingsView) windowSize() fyne.Size {
	return fyne.NewSize(winDefaultW, winDefaultH)
}

func (v *settingsView) setHowOpen(open bool) {
	v.howOpen = open
	name := "chevron-right"
	if open {
		name = "chevron-down"
		v.howBox.Show()
	} else {
		v.howBox.Hide()
	}
	v.howChev.Resource = iconRes(name, pal.TextSecondary)
	v.howChev.Refresh()
	v.relayout()
}

// relayout re-measures the page after a height change inside it.
func (v *settingsView) relayout() {
	v.page.Refresh()
	v.content.Refresh()
}

// update copies the controller status into the widgets (Fyne goroutine).
func (v *settingsView) update() {
	s := v.ctrl.Status()
	if v.ambient != nil {
		v.ambient.SetLevel(ambientLevel(s))
	}
	v.updating = true
	defer func() { v.updating = false }()
	changed := false

	word, fg, tint, line := statusLook(s)
	v.pill.Set(word, fg, tint)
	dot := fg
	if s.Running && !s.NoiseCancellation && s.Error == "" {
		dot = pal.TextMuted
	}
	if v.statusDot.FillColor != dot {
		v.statusDot.FillColor = dot
		v.statusDot.Refresh()
	}
	v.status.SetText(line)

	// Meetings: a red dot on the tab while recording.
	if s.Meeting.Recording {
		v.tabs[tabMeetings].SetDot(pal.Danger)
	} else {
		v.tabs[tabMeetings].SetDot(nil)
	}

	switch v.tab {
	case tabMeetings:
		v.meet.update(s)
		return
	case tabDictation:
		v.updateDictation(s)
		return
	}

	v.nc.SetOn(s.NoiseCancellation)
	sub := T("nc.off")
	if s.NoiseCancellation {
		sub = T("nc.on")
	}
	changed = v.ncSub.SetText(sub) || changed

	setOptions(v.mic, s.Inputs, s.Input)
	if s.InputBluetooth != v.micNoteW.Visible() {
		setShown(v.micNoteW, s.InputBluetooth)
		changed = true
	}
	v.strength.SetValue(float64(s.Strength * 100))
	v.strVal.Text = T("nc.percent", v.strength.Value)
	if s.NoiseCancellation {
		v.strength.Enable()
		v.strVal.Color = pal.TextSecondary
	} else {
		v.strength.Disable()
		v.strVal.Color = pal.TextMuted
	}
	v.strVal.Refresh()

	v.dock.SetOn(s.DockAtTop)

	notice := ""
	if s.MissingInput != "" && s.Input != "" {
		notice = T("status.missing", quote(s.MissingInput), quote(s.Input))
	}
	if v.notice.SetText(notice) {
		changed = true
	}
	v.notice.Hidden = notice == ""

	changed = v.updateAlert(s) || changed

	how := T("howto.body", quote(app.VirtualMicName)) + "\n" + T("howto.tip")
	changed = v.howBody.SetText(how) || changed

	if changed {
		v.relayout()
	}
}

// updateDictation refreshes the Dictation tab.
func (v *settingsView) updateDictation(s app.Status) {
	changed := false
	v.dict.SetOn(s.DictationEnabled)
	trusted := v.axTrusted == nil || v.axTrusted()
	showOK, showAsk := s.DictationEnabled && trusted, s.DictationEnabled && !trusted
	if v.axOK.Visible() != showOK || v.axAsk.Visible() != showAsk || v.dictOff.Visible() != !s.DictationEnabled {
		setShown(v.axOK, showOK)
		setShown(v.axAsk, showAsk)
		setShown(v.dictOff, !s.DictationEnabled)
		changed = true
	}
	v.learnTog.SetOn(s.VocabLearn)
	v.styleTog.SetOn(s.DictationStyle)
	v.voiceTog.SetOn(s.VoiceLevel)
	if v.refreshVocabNow() {
		changed = true
	}
	var hist []dictEntry
	if v.history != nil {
		hist = v.history()
	}
	key := fmt.Sprint(len(hist))
	if n := len(hist); n > 0 {
		key += hist[n-1].Text + hist[n-1].At.String()
	}
	if key != v.histKey {
		v.histKey = key
		v.fluids = v.fluids[:v.nFixed]
		var objs []fyne.CanvasObject
		// Newest first, at most 5.
		for i := len(hist) - 1; i >= 0 && len(objs) < 5; i-- {
			h := hist[i]
			at := newText(h.At.Format("15:04"), styleFootnote, pal.TextMuted)
			objs = append(objs, container.NewBorder(nil, nil, pad(1, 0, 0, brand.Space3, fixed(36, styleFootnote.line, at)), nil,
				v.fpara(h.Text, styleBody, pal.TextPrimary, false, 36+brand.Space3)))
		}
		v.histBox.Objects = objs
		v.histBox.Refresh()
		setShown(v.histEmpty, len(objs) == 0)
		setShown(v.histBox, len(objs) > 0)
		changed = true
	}
	if changed {
		v.relayout()
	}
}

// statusLook gives the pill word, its colours and the status line.
func statusLook(s app.Status) (word string, fg, tint color.Color, line string) {
	switch {
	case s.Driver == app.DriverInstalling:
		return T("state.install"), pal.TextSecondary, pal.Track, T("status.install")
	case s.Driver == app.DriverStarting:
		return T("state.install"), pal.TextSecondary, pal.Track, T("drv.startTitle")
	case s.Driver == app.DriverUninstalling:
		return T("state.setup"), pal.Warning, pal.WarningSubtle, T("drv.removeTitle")
	case s.NeedsDriver():
		return T("state.setup"), pal.Warning, pal.WarningSubtle, T("status.setup")
	case s.Error != "":
		return T("state.error"), pal.Danger, pal.DangerSubtle, T("status.error")
	case s.SetupHint == app.NoMicHint:
		return T("state.setup"), pal.Warning, pal.WarningSubtle, T("status.noMic")
	case s.SetupHint != "":
		return T("state.setup"), pal.Warning, pal.WarningSubtle, T("status.setup")
	case s.Running && s.NoiseCancellation:
		line = T("status.active", s.LatencyMs)
		if s.Underruns > 0 {
			line += T("status.dropouts", s.Underruns)
		}
		if s.Driver == app.DriverOutdated {
			line += T("status.update")
		}
		return T("state.active"), pal.Success, pal.SuccessSubtle, line
	case s.Running:
		return T("state.bypass"), pal.TextSecondary, pal.Track, T("status.bypass")
	case s.Starting:
		return T("state.starting"), pal.TextSecondary, pal.Track, T("status.starting")
	}
	return T("state.off"), pal.TextSecondary, pal.Track, T("status.off")
}

// alertContent is what the alert card shows.
type alertContent struct {
	kind        alertKind
	title, body string
	note        string
	col         color.Color
	button      string // primary button label, "" = none
	buttonOn    bool
	onButton    func()
	links       []fyne.CanvasObject
	side        *linkText // link on the button's row ("Later")
	key         string
}

// driverAlert is the card for the Sourdine microphone, or ok=false.
func (v *settingsView) driverAlert(s app.Status) (a alertContent, ok bool) {
	install := func() { v.ctrl.InstallDriver(); v.update() }
	a.col = pal.Warning
	switch {
	case s.Driver == app.DriverInstalling: // busy: a quiet dot, like the pill
		a.title, a.body, a.button, a.col = T("drv.installTitle"), T("drv.installBody"), T("drv.installBusy"), pal.TextSecondary
	case s.Driver == app.DriverStarting:
		a.title, a.body, a.button, a.col = T("drv.startTitle"), T("drv.startBody"), T("drv.startBusy"), pal.TextSecondary
	case s.Driver == app.DriverUninstalling:
		a.title, a.body, a.button = T("drv.removeTitle"), T("drv.removeBody"), T("drv.removeBusy")
	case s.Driver == app.DriverFailed:
		a.kind, a.col = alertDriverFailed, pal.Danger
		a.title, a.body = T("drv.failTitle"), errorDetail(s.DriverError)
		if s.DriverError == app.DriverTimeoutMsg {
			a.body = T("drv.timeout")
		}
		if s.CanInstall {
			a.button, a.buttonOn, a.onButton = T("error.action"), true, install
		}
	case s.NeedsDriver():
		a.title, a.body = T("setup.title"), T("drv.body")
		if s.CanInstall {
			a.button, a.buttonOn, a.onButton = T("drv.install"), true, install
		} else {
			a.note = T("drv.noInstaller")
			a.links = []fyne.CanvasObject{newLinkText(T("setup.check"), func() { v.ctrl.Refresh() })}
		}
		if s.DriverCancelled {
			a.note = T("drv.cancelled")
		}
	case s.Driver == app.DriverOutdated && s.CanInstall && !v.updateLater:
		a.kind, a.col = alertUpdate, pal.Accent
		a.title = T("drv.updateTitle")
		a.body = T("drv.updateBody", s.DriverBundled, s.DriverVersion)
		a.button, a.buttonOn, a.onButton = T("drv.update"), true, install
		a.side = newLinkText(T("drv.later"), func() { v.updateLater = true; v.update() })
		if s.DriverCancelled {
			a.note = T("drv.cancelled")
		}
	default:
		return a, false
	}
	if a.kind == alertNone {
		a.kind = alertDriver
	}
	return a, true
}

// updateAlert shows the alert card for s; it reports a layout change.
func (v *settingsView) updateAlert(s app.Status) bool {
	var a alertContent
	if d, ok := v.driverAlert(s); ok && (s.NeedsDriver() || d.kind == alertDriverFailed) {
		a = d // no audio without the microphone: this comes first
	} else {
		a.col = pal.Warning
		check := newLinkText(T("setup.check"), func() { v.ctrl.Refresh() })
		switch {
		case s.Error != "":
			a.kind, a.title, a.body, a.col = alertError, T("error.title"), errorDetail(s.Error), pal.Danger
			a.links = []fyne.CanvasObject{newLinkText(T("error.action"), func() { v.ctrl.Refresh() })}
		case s.SetupHint == app.NoMicHint:
			a.kind, a.title, a.body = alertNoMic, T("nomic.title"), T("nomic.body")
			a.links = []fyne.CanvasObject{check}
		case s.SetupHint != "":
			a.kind, a.title, a.body = alertHint, T("setup.title"), s.SetupHint
			a.links = []fyne.CanvasObject{check}
		case s.MicSilent:
			a.kind, a.title, a.body, a.col = alertPermission, T("perm.title"), T("perm.body"), pal.Danger
			a.links = []fyne.CanvasObject{newLinkText(T("perm.action"), func() {
				if u, err := url.Parse(micPrivacyURL); err == nil && v.openURL != nil {
					_ = v.openURL(u)
				}
			})}
		case s.DenoiseGuardTripped:
			a.kind, a.body = alertGuard, T("guard.msg") // brand warning style (wrapping text, no title)
			a.links = []fyne.CanvasObject{newLinkText(T("guard.retry"), func() { v.ctrl.ResetDenoiseGuard(); v.update() })}
		case ok:
			a = d // update available: lowest priority
		}
	}
	a.key = fmt.Sprint(a.kind, a.title, a.body, a.note, a.button, a.buttonOn, len(a.links), a.side != nil)
	if a.key == v.alertKey {
		return false
	}
	v.alertKey = a.key
	v.alertKind = a.kind
	if a.kind == alertNone {
		v.alert.Hide()
		return true
	}
	v.alertDot.FillColor = a.col
	v.alertDot.Refresh()
	v.alertTitle.Text = a.title
	v.alertTitle.Refresh()
	v.alertBody.SetText(a.body)
	v.alertNote.SetText(a.note)
	v.alertNote.Hidden = a.note == ""
	v.alertButton.OnTap = a.onButton
	v.alertButton.Set(a.button, a.buttonOn)
	if a.side != nil {
		side := pad(0, 0, brand.Space5, brand.Space2, vcenter(a.side))
		v.alertBtnBox.Layout = layout.NewBorderLayout(nil, nil, nil, side)
		v.alertBtnBox.Objects = []fyne.CanvasObject{v.alertButton, side}
	} else {
		v.alertBtnBox.Layout = layout.NewStackLayout()
		v.alertBtnBox.Objects = []fyne.CanvasObject{v.alertButton}
	}
	v.alertBtnBox.Refresh()
	setShown(v.alertBtnRow, a.button != "")
	// Links sit under the button, or alone when there is no button.
	v.alertActions.Objects = a.links
	setShown(v.alertLinks, len(a.links) > 0)
	v.alertActions.Refresh()
	v.alert.Show()
	v.alert.Refresh()
	return true
}

func setShown(o fyne.CanvasObject, on bool) {
	if on {
		o.Show()
	} else {
		o.Hide()
	}
}

// errorDetail turns a controller error ("Audio stopped: device
// unplugged") into the body of the alert card: the part after the
// prefix the card title already says, capitalised.
func errorDetail(e string) string {
	for _, p := range []string{"Audio stopped: ", "Cannot start audio: ", "Cannot list audio devices: ",
		"Error while stopping audio: ", "Cannot save settings: "} {
		if rest, ok := strings.CutPrefix(e, p); ok {
			e = rest
			break
		}
	}
	r, n := utf8.DecodeRuneInString(e)
	if n == 0 {
		return e
	}
	e = string(unicode.ToUpper(r)) + e[n:]
	if !strings.HasSuffix(e, ".") && !strings.HasSuffix(e, "…") {
		e += "."
	}
	return e
}

// setOptions updates a dropdown without firing its callback needlessly.
func setOptions(sel *dropdown, options []string, selected string) {
	if !slices.Equal(sel.Options, options) {
		sel.SetOptions(slices.Clone(options))
	}
	if sel.Selected != selected {
		if selected == "" {
			sel.ClearSelected()
		} else {
			sel.SetSelected(selected)
		}
	}
	if len(options) == 0 {
		sel.Disable()
	} else {
		sel.Enable()
	}
}

// addVocab adds the word typed in the entry to the vocabulary.
func (v *settingsView) addVocab() {
	if v.vocab == nil {
		return
	}
	w := strings.TrimSpace(v.vocabEntry.Text)
	if w == "" {
		return
	}
	if err := v.vocab.Add(w); err != nil {
		log.Printf("vocabulary: add %q: %v", w, err)
		return
	}
	v.vocabEntry.SetText("")
	v.refreshVocab()
}

func (v *settingsView) removeVocab(w string) {
	if err := v.vocab.Remove(w); err != nil {
		log.Printf("vocabulary: remove %q: %v", w, err)
	}
	v.refreshVocab()
}

// refreshVocab redraws the vocabulary card after a change (Fyne goroutine).
func (v *settingsView) refreshVocab() {
	if v.refreshVocabNow() {
		v.relayout()
	}
}

// refreshVocabNow rebuilds the chips and the stats line when they
// changed; it reports whether the page height may have changed.
func (v *settingsView) refreshVocabNow() bool {
	if v.vocab == nil {
		setShown(v.vocabCard, false)
		return false
	}
	words, st := v.vocab.Words(), v.vocab.Stats()
	key := fmt.Sprint(words, st, uiLang)
	if key == v.vocabKey {
		return false
	}
	v.vocabKey = key
	learned := false
	objs := make([]fyne.CanvasObject, 0, len(words))
	for _, w := range words {
		learned = learned || w.Learned
		objs = append(objs, newWordChip(w.Word, w.Learned, func() { v.removeVocab(w.Word) }))
	}
	v.chipsBox.Objects = objs
	v.chipsBox.Refresh()
	setShown(v.chipsBox, len(words) > 0)
	setShown(v.vocabEmpty, len(words) == 0)
	setShown(v.vocabLegend, learned)
	v.vocabStats.SetText(statsLine(st))
	setShown(v.statsBox, st.Dictations > 0)
	return true
}

// statsLine is "N dictées · M mots · ~X min gagnées".
func statsLine(st vocabStats) string {
	one := func(n int, a, b string) string {
		if n == 1 {
			return a
		}
		return b
	}
	min := minutesSaved(st.Words)
	return one(st.Dictations, T("vocab.dict.1", st.Dictations), T("vocab.dict.n", st.Dictations)) + " · " +
		one(st.Words, T("vocab.word.1", st.Words), T("vocab.word.n", st.Words)) + " · " +
		one(min, T("vocab.min.1", min), T("vocab.min.n", min))
}
