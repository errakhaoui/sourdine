package main

// meetings_view.go: the Meetings tab. Master-detail that follows the
// window width (the list keeps 272 pt, the transcript takes the rest):
// on the left the recording card (Record now / REC 12:34 + Stop, the
// "Transcribe calls automatically" switch), the model download card and
// the list of meetings; on the right the selected meeting: title (click
// to edit), date, speakers (click to rename), Copy all / Export Markdown
// / Delete, then the transcript grouped by speaker turns. While a
// meeting is recorded, transcribed or has failed, the right side shows
// that state instead. A player bar under the transcript plays the
// recording (internal/playback); clicking a turn seeks to it, and the
// turn being played is highlighted.

import (
	"fmt"
	"image/color"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"

	"sourdine/internal/app"
	"sourdine/internal/brand"
	"sourdine/internal/meeting"
)

// meetingCtrl is what the Meetings tab needs from the controller.
type meetingCtrl interface {
	RecordNow()
	StopRecording()
	SetAutoTranscribe(bool)
	Meetings() ([]meeting.Meeting, error)
	Meeting(id string) (meeting.Meeting, *meeting.Transcript, error)
	RetryMeeting(id string) error
	CancelTranscription(id string)
	DeleteMeeting(id string) error
	SetMeetingTitle(id, title string) error
	RenameSpeaker(id string, sid meeting.SpeakerID, name string) error
	MeetingMarkdown(id string, name func(meeting.Speaker) string) (string, error)
	// Playback of the recorded audio.
	CanPlay() bool
	OpenPlayer(id string) (app.Player, error)
}

// Geometry of the Meetings tab. The list column has a fixed width; the
// detail card takes the rest of the window (detailWidth).
const (
	meetLeftW = 272                           // list column
	leftInner = meetLeftW - 2*brand.Space4    // 240: text width in left cards
	rowInner  = meetLeftW - 12 - brand.Space3 // list row text width
	recRed    = "dot"
)

// detailWidth is the text width inside the transcript card for a window
// w points wide.
func detailWidth(w float32) float32 {
	return w - 2*winPad - meetLeftW - colGap - 2*brand.Space5
}

// playSpeeds are the speeds the speed button cycles through.
var playSpeeds = []float64{1, 1.25, 1.5, 2}

type meetingsView struct {
	ctrl    controller
	content fyne.CanvasObject

	// Injected (main sets the real ones; tests use fakes).
	now       func() time.Time
	openURL   func(*url.URL) error
	copyText  func(string)
	exportDir func() string

	// Left column.
	recIdle     fyne.CanvasObject
	recLive     fyne.CanvasObject
	recordBtn   *button
	recErr      *para
	recClock    *canvas.Text
	auto        *toggleSwitch
	modelCard   fyne.CanvasObject
	modelTitle  *canvas.Text
	modelBody   *para
	modelBar    *progressBar
	modelPct    *canvas.Text
	listCaption fyne.CanvasObject
	list        *fyne.Container
	rows        map[string]*meetRow

	// Right column.
	detail  *fyne.Container
	detailW float32 // text width in the transcript card

	// Playback (player is opened on the first Play).
	player   app.Player
	playerID string
	playErr  string
	speed    int // index in playSpeeds
	playBtn  *playButton
	scrub    *slider
	posText  *canvas.Text
	durText  *canvas.Text
	speedBtn *button
	turns    []*turnRow
	curTurn  int
	trScroll *container.Scroll

	// State.
	meetings []meeting.Meeting
	version  uint64
	loaded   bool
	selected string
	cur      meeting.Meeting
	tr       *meeting.Transcript
	st       app.Status
	detailK  string

	renaming     meeting.SpeakerID // speaker being renamed ("" = none)
	editingTitle bool
	confirmDel   bool
	note         string // feedback after Copy / Export
	noteFile     string // exported file (Show in Finder)
	noteUntil    time.Time

	// Live parts of the detail view (updated every tick).
	liveClock *canvas.Text
	liveBar   *progressBar
	livePct   *canvas.Text
	liveTitle *canvas.Text
	liveBody  *para

	updating bool
}

func newMeetingsView(ctrl controller) *meetingsView {
	v := &meetingsView{
		ctrl: ctrl, now: time.Now, rows: map[string]*meetRow{}, curTurn: -1,
		detailW:  detailWidth(winDefaultW),
		copyText: func(string) {},
		exportDir: func() string {
			home, _ := os.UserHomeDir()
			return filepath.Join(home, "Downloads")
		},
	}

	// Recording card, idle: Record now + the automatic switch.
	v.recordBtn = newButton(T("meet.recordNow"), func() { v.ctrl.RecordNow() })
	v.recordBtn.mark = recRed
	v.recErr = newPara("", styleFootnote, pal.Danger, leftInner)
	v.recErr.Hide()
	v.auto = newToggleSwitch(func(on bool) {
		if !v.updating {
			v.ctrl.SetAutoTranscribe(on)
		}
	})
	autoText := vstack(2,
		newPara(T("meet.auto"), styleBodyMed, pal.TextPrimary, leftInner-brand.ToggleWidth-brand.Space3),
		newPara(T("meet.autoSub"), styleFootnote, pal.TextSecondary, leftInner-brand.ToggleWidth-brand.Space3))
	autoRow := container.NewStack(
		newTapArea(func() { v.auto.Toggle() }),
		container.NewBorder(nil, nil, nil, pad(0, 0, brand.Space3, 0, container.NewVBox(v.auto)), autoText),
	)
	v.recIdle = card(vstack(brand.Space3, v.recordBtn, v.recErr, separator(), autoRow))

	// Recording card, live: ● REC 12:34 [Stop], then the consent line.
	dot := canvas.NewCircle(pal.Danger)
	v.recClock = newText("", styleTitle, pal.Danger)
	stop := newButton(T("meet.stop"), func() { v.ctrl.StopRecording() })
	stop.mark = "square"
	v.recLive = dangerCard(vstack(brand.Space2,
		container.NewBorder(nil, nil,
			hstack(brand.Space2, vcenter(fixed(10, 10, dot)), vcenter(v.recClock)),
			fixed(96, brand.ControlHeight, stop)),
		newPara(T("meet.consent"), styleFootnote, pal.TextSecondary, leftInner),
	))
	v.recLive.Hide()

	// Model download card.
	v.modelTitle = newText(T("meet.modelTitle"), styleBodyMed, pal.TextPrimary)
	v.modelPct = newText("", styleFootnote, pal.TextSecondary)
	v.modelBar = newProgressBar()
	v.modelBody = newPara(T("meet.modelBody"), styleFootnote, pal.TextSecondary, leftInner)
	v.modelCard = card(vstack(brand.Space2,
		container.NewBorder(nil, nil, nil, v.modelPct, v.modelTitle),
		v.modelBar,
		v.modelBody))
	v.modelCard.Hide()

	v.listCaption = pad(brand.Space1, 0, brand.Space3, 0, caption(T("meet.list")))
	v.list = vstack(2)
	listScroll := container.NewVScroll(v.list)

	left := container.NewBorder(
		vstack(brand.Space3, v.recIdle, v.recLive, v.modelCard, v.listCaption), nil, nil, nil,
		pad(brand.Space1, 0, 0, 0, listScroll))

	v.detail = container.NewStack()
	right := container.NewStack(cardBG(), v.detail)

	v.content = container.New(&columnsLayout{left: meetLeftW, gap: colGap}, left, right)
	return v
}

// dangerCard is a card with a red border (recording).
func dangerCard(content fyne.CanvasObject) *fyne.Container {
	c := card(content)
	bg := c.Objects[0].(*canvas.Rectangle)
	bg.StrokeColor = pal.Danger
	return c
}

// cardBG is the Raised rounded background of the transcript card.
func cardBG() fyne.CanvasObject {
	bg := canvas.NewRectangle(pal.Raised)
	bg.CornerRadius = brand.RadiusMedium
	bg.StrokeColor = pal.BorderSubtle
	bg.StrokeWidth = brand.BorderWidth
	return bg
}

// columnsLayout puts objs[0] in a fixed-width left column and objs[1] in
// the rest, both full height.
type columnsLayout struct{ left, gap float32 }

func (l *columnsLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	a, b := objs[0].MinSize(), objs[1].MinSize()
	return fyne.NewSize(l.left+l.gap+b.Width, max(a.Height, b.Height))
}
func (l *columnsLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	objs[0].Move(fyne.NewPos(0, 0))
	objs[0].Resize(fyne.NewSize(l.left, size.Height))
	objs[1].Move(fyne.NewPos(l.left+l.gap, 0))
	objs[1].Resize(fyne.NewSize(size.Width-l.left-l.gap, size.Height))
}

// ---- update ------------------------------------------------------------------

// update refreshes the tab from a controller status (Fyne goroutine).
func (v *meetingsView) update(s app.Status) {
	v.updating = true
	defer func() { v.updating = false }()
	v.st = s
	ms := s.Meeting
	vis0 := v.visKey()
	if !v.loaded || ms.Version != v.version {
		v.version = ms.Version
		v.reload()
	}

	// Recording card.
	if ms.Recording {
		v.recIdle.Hide()
		v.recLive.Show()
		v.recClock.Text = T("meet.rec", meeting.Clock(v.now().Sub(ms.RecordingSince)))
		v.recClock.Refresh()
	} else {
		v.recLive.Hide()
		v.recIdle.Show()
		label := T("meet.recordNow")
		if ms.InCall {
			label = T("meet.recordCall")
		}
		v.recordBtn.SetText(label)
		v.auto.SetOn(s.AutoTranscribe)
		errText := ""
		if ms.Error != "" {
			errText = T("meet.recFail") + ". " + errorDetail(ms.Error)
		}
		v.recErr.SetText(errText)
		setShown(v.recErr, errText != "")
	}

	// Model card: while downloading, or after a failed download.
	switch ms.Models {
	case app.ModelsDownloading:
		v.modelTitle.Text, v.modelTitle.Color = T("meet.modelTitle"), pal.TextPrimary
		v.modelBody.SetText(T("meet.modelBody"))
		v.modelBar.SetValue(ms.ModelProgress)
		v.modelPct.Text = T("nc.percent", ms.ModelProgress*100)
		v.modelBar.Show()
		v.modelCard.Show()
	case app.ModelsFailed:
		v.modelTitle.Text, v.modelTitle.Color = T("meet.modelFail"), pal.Danger
		v.modelBody.SetText(T("meet.modelFailBody"))
		v.modelPct.Text = ""
		v.modelBar.Hide()
		v.modelCard.Show()
	default:
		v.modelCard.Hide()
	}
	v.modelTitle.Refresh()
	v.modelPct.Refresh()

	for _, r := range v.rows {
		r.apply(v, ms)
	}
	v.refreshDetail()
	v.updateLive()
	// A card shown or hidden: lay the column out again (Show alone does
	// not, and a never-laid-out card would keep a zero size).
	if v.visKey() != vis0 {
		v.content.Refresh()
	}
}

// visKey says which optional parts of the left column are shown.
func (v *meetingsView) visKey() string {
	return fmt.Sprint(v.recIdle.Visible(), v.recLive.Visible(), v.modelCard.Visible(), v.modelBar.Visible(),
		v.recErr.Visible(), v.listCaption.Visible(), v.recErr.text, v.modelBody.text)
}

// reload re-reads the list and the selected meeting from disk.
func (v *meetingsView) reload() {
	v.loaded = true
	ms, err := v.ctrl.Meetings()
	if err != nil {
		log.Printf("meetings: %v", err)
	}
	v.meetings = ms
	if v.selected != "" && v.find(v.selected) < 0 {
		v.selected = ""
	}
	if v.player != nil && v.playerID != v.selected {
		v.closePlayer()
	}
	if v.selected == "" && len(ms) > 0 {
		v.selected = ms[0].ID
	}
	v.loadSelected()
	v.buildList()
}

func (v *meetingsView) find(id string) int {
	for i, m := range v.meetings {
		if m.ID == id {
			return i
		}
	}
	return -1
}

func (v *meetingsView) loadSelected() {
	v.cur, v.tr = meeting.Meeting{}, nil
	if v.selected == "" {
		return
	}
	m, t, err := v.ctrl.Meeting(v.selected)
	if err != nil {
		log.Printf("meetings: %s: %v", v.selected, err)
		if i := v.find(v.selected); i >= 0 {
			m = v.meetings[i]
		}
	}
	v.cur, v.tr = m, t
}

func (v *meetingsView) selectMeeting(id string) {
	if id == v.selected {
		return
	}
	v.selected = id
	v.closePlayer()
	v.playErr = ""
	v.renaming, v.editingTitle, v.confirmDel, v.note = "", false, false, ""
	v.loadSelected()
	for rid, r := range v.rows {
		r.bg.SetSelected(rid == id)
	}
	v.refreshDetail()
	v.updateLive()
}

// ---- list ------------------------------------------------------------------

type meetRow struct {
	id    string
	m     meeting.Meeting
	bg    *rowBG
	title *label
	when  *label
	chip  *pill
	retry *linkText
	obj   fyne.CanvasObject
}

func (v *meetingsView) buildList() {
	v.rows = map[string]*meetRow{}
	objs := make([]fyne.CanvasObject, 0, len(v.meetings))
	for _, m := range v.meetings {
		r := &meetRow{id: m.ID, m: m}
		id := m.ID
		r.bg = newRowBG(func() { v.selectMeeting(id) })
		r.bg.selected = id == v.selected
		r.title = newLabel(m.Title, styleBodyMed, pal.TextPrimary)
		r.when = newLabel("", styleFootnote, pal.TextSecondary)
		r.chip = newPill()
		r.retry = newLinkText(T("meet.retry"), func() {
			if err := v.ctrl.RetryMeeting(id); err != nil {
				log.Printf("meetings: retry %s: %v", id, err)
			}
			v.reload()
		})
		r.obj = container.NewStack(r.bg, pad(10, 10, 12, brand.Space3, vstack(4,
			container.NewBorder(nil, nil, nil, pad(0, 0, brand.Space2, 0, r.chip), r.title),
			container.NewBorder(nil, nil, nil, pad(0, 0, brand.Space2, 0, r.retry), r.when),
		)))
		r.apply(v, v.st.Meeting)
		v.rows[id] = r
		objs = append(objs, r.obj)
	}
	v.list.Objects = objs
	v.list.Refresh()
	setShown(v.listCaption, len(objs) > 0)
}

func (r *meetRow) apply(v *meetingsView, ms app.MeetingStatus) {
	m := r.m
	when := whenText(m.StartedAt, v.now())
	showRetry := false
	switch {
	case ms.Recording && ms.RecordingID == m.ID:
		r.chip.Set(T("chip.rec"), pal.Danger, pal.DangerSubtle)
		when += " · " + meeting.Clock(v.now().Sub(ms.RecordingSince))
	case ms.Transcribing == m.ID:
		if ms.Models == app.ModelsDownloading {
			r.chip.Set(T("chip.waiting"), pal.Accent, pal.AccentSubtle) // the model card shows the download
		} else {
			r.chip.Set(T("nc.percent", ms.Progress*100), pal.Accent, pal.AccentSubtle)
		}
		when += " · " + durationText(m.Duration)
	case m.State == meeting.Recording || m.State == meeting.Transcribing:
		r.chip.Set(T("chip.waiting"), pal.TextSecondary, pal.Track)
		when += " · " + durationText(m.Duration)
	case m.State == meeting.Failed:
		r.chip.Set(T("chip.failed"), pal.Danger, pal.DangerSubtle)
		when += " · " + durationText(m.Duration)
		showRetry = m.AudioKept
	default:
		r.chip.Set(T("chip.done"), pal.TextSecondary, pal.Track)
		when += " · " + durationText(m.Duration)
	}
	r.when.SetText(when)
	setShown(r.retry, showRetry)
}

// ---- detail ------------------------------------------------------------------

// detailKey says what the right side shows; it is rebuilt when it changes.
func (v *meetingsView) detailKey() string {
	ms := v.st.Meeting
	m := v.cur
	mode := v.detailMode()
	segs := 0
	if v.tr != nil {
		segs = len(v.tr.Segments)
	}
	return fmt.Sprint(len(v.meetings), v.selected, m.Title, m.State, m.Error, m.AudioKept, mode,
		ms.Models == app.ModelsDownloading, v.renaming, v.editingTitle, v.confirmDel, v.note, segs, v.version,
		v.detailW, v.playErr)
}

type detailMode int

const (
	modeEmpty   detailMode = iota // no meetings at all
	modeNone                      // nothing selected
	modeRec                       // being recorded
	modeWorking                   // being transcribed
	modeWaiting                   // in the queue
	modeFailed
	modeDone
)

func (v *meetingsView) detailMode() detailMode {
	ms := v.st.Meeting
	switch {
	case len(v.meetings) == 0:
		return modeEmpty
	case v.selected == "":
		return modeNone
	case ms.Recording && ms.RecordingID == v.selected:
		return modeRec
	case ms.Transcribing == v.selected:
		return modeWorking
	case v.cur.State == meeting.Recording || v.cur.State == meeting.Transcribing:
		return modeWaiting
	case v.cur.State == meeting.Failed:
		return modeFailed
	}
	return modeDone
}

func (v *meetingsView) refreshDetail() {
	if v.note != "" && !v.noteUntil.IsZero() && v.now().After(v.noteUntil) {
		v.note, v.noteFile = "", ""
	}
	k := v.detailKey()
	if k == v.detailK {
		return
	}
	v.detailK = k
	v.liveClock, v.liveBar, v.livePct, v.liveTitle, v.liveBody = nil, nil, nil, nil, nil
	v.playBtn, v.scrub, v.posText, v.durText, v.speedBtn, v.turns, v.trScroll = nil, nil, nil, nil, nil, nil, nil
	v.curTurn = -1
	var body fyne.CanvasObject
	switch v.detailMode() {
	case modeEmpty:
		body = v.emptyState()
	case modeNone:
		body = centered(newPara(T("meet.select"), styleFootnote, pal.TextSecondary, v.detailW))
	case modeDone:
		body = v.transcriptView()
	default:
		body = container.NewBorder(v.detailHeader(false), nil, nil, nil, v.stateView())
	}
	v.detail.Objects = []fyne.CanvasObject{pad(brand.Space5, brand.Space4, brand.Space5, brand.Space5, body)}
	v.detail.Refresh()
}

// updateLive refreshes the clocks and progress bars of the detail view.
func (v *meetingsView) updateLive() {
	ms := v.st.Meeting
	if v.liveClock != nil {
		v.liveClock.Text = T("meet.rec", meeting.Clock(v.now().Sub(ms.RecordingSince)))
		v.liveClock.Refresh()
	}
	if v.liveBar != nil {
		p := ms.Progress
		if ms.Models == app.ModelsDownloading {
			p = ms.ModelProgress
		}
		v.liveBar.SetValue(p)
		v.livePct.Text = T("nc.percent", p*100)
		v.livePct.Refresh()
	}
	v.updatePlayer()
}

func centered(o fyne.CanvasObject) fyne.CanvasObject {
	return container.NewCenter(o)
}

// emptyState: no meeting recorded yet.
func (v *meetingsView) emptyState() fyne.CanvasObject {
	logo := canvas.NewImageFromResource(appIcon96)
	logo.FillMode = canvas.ImageFillContain
	title := newText(T("meet.emptyTitle"), styleTitle, pal.TextPrimary)
	title.Alignment = fyne.TextAlignCenter
	const w = 320
	body := newCenteredPara(T("meet.emptyBody"), styleFootnote, pal.TextSecondary, w)
	items := []fyne.CanvasObject{
		container.NewCenter(fixed(56, 56, logo)),
		gap(brand.Space2),
		fixed(w, styleTitle.line, title),
		body,
	}
	if !v.st.AutoTranscribe {
		items = append(items, gap(brand.Space2),
			newCenteredPara(T("meet.emptyOff"), styleFootnote, pal.TextMuted, w))
	}
	if v.st.Meeting.Models == app.ModelsMissing {
		items = append(items, gap(brand.Space2),
			newCenteredPara(T("meet.modelBody"), styleFootnote, pal.TextMuted, w))
	}
	return container.NewCenter(vstack(brand.Space2, items...))
}

// newCenteredPara is a para whose lines are centred.
func newCenteredPara(text string, st textStyle, c color.Color, width float32) *para {
	p := newPara(text, st, c, width)
	p.align = fyne.TextAlignCenter
	return p
}

// detailHeader: title (editable), date line, and (done) speakers + actions.
func (v *meetingsView) detailHeader(done bool) fyne.CanvasObject {
	m := v.cur
	var titleRow fyne.CanvasObject
	if v.editingTitle {
		e := newEditEntry()
		e.SetText(m.Title)
		save := func() {
			if err := v.ctrl.SetMeetingTitle(m.ID, e.Text); err != nil {
				log.Printf("meetings: title: %v", err)
			}
			v.editingTitle = false
			v.reload()
			v.refreshDetail()
		}
		cancel := func() { v.editingTitle = false; v.refreshDetail() }
		e.OnSubmitted = func(string) { save() }
		e.OnCancel = cancel
		titleRow = container.NewBorder(nil, nil, nil,
			hstack(brand.Space1, pad(0, 0, brand.Space2, 0, vcenter(newIconButton("check", save))), vcenter(newIconButton("close", cancel))),
			e)
		v.focusLater(e)
	} else {
		title := newLabel(m.Title, styleHeadline, pal.TextPrimary)
		startEdit := func() { v.editingTitle, v.renaming, v.confirmDel = true, "", false; v.refreshDetail() }
		edit := newIconButton("pencil", startEdit)
		titleRow = container.NewBorder(nil, nil, nil, pad(0, 0, brand.Space2, 0, vcenter(edit)),
			container.NewStack(newTapArea(startEdit), title))
	}
	meta := fullDate(m.StartedAt)
	if m.Duration > 0 {
		meta += " · " + durationText(m.Duration)
	}
	if m.App != "" {
		meta += " · " + m.App
	}
	var metaRow fyne.CanvasObject = newLabel(meta, styleFootnote, pal.TextSecondary)
	if !done && !v.confirmDel {
		// Only Delete applies: it sits at the end of the date line.
		metaRow = container.NewBorder(nil, nil, nil, pad(0, 0, 0, -brand.Space2, v.deleteButton()), vcenter(metaRow))
	}
	items := []fyne.CanvasObject{titleRow, metaRow}
	if done {
		if chips := v.speakerChips(); chips != nil {
			items = append(items, gap(brand.Space1), chips)
		}
		if v.renaming != "" {
			items = append(items, v.renameRow())
		}
	}
	if done || v.confirmDel {
		items = append(items, gap(brand.Space1), v.toolbar(done))
	}
	if v.note != "" {
		items = append(items, v.noteRow())
	}
	return vstack(brand.Space1, items...)
}

func (v *meetingsView) speakerChips() fyne.CanvasObject {
	if v.tr == nil || len(v.tr.Speakers) == 0 {
		return nil
	}
	var objs []fyne.CanvasObject
	for _, sp := range v.tr.Speakers {
		id := sp.ID
		c := newChip(speakerName(v.tr, id), speakerColor(id), func() {
			if v.renaming == id {
				v.renaming = ""
			} else {
				v.renaming, v.editingTitle, v.confirmDel = id, false, false
			}
			v.refreshDetail()
		})
		c.selected = v.renaming == id
		objs = append(objs, c)
	}
	return container.New(&flowLayout{gap: brand.Space2, width: v.detailW}, objs...)
}

func (v *meetingsView) renameRow() fyne.CanvasObject {
	id := v.renaming
	m := v.cur
	e := newEditEntry()
	e.SetText(speakerName(v.tr, id))
	save := func() {
		if err := v.ctrl.RenameSpeaker(m.ID, id, e.Text); err != nil {
			log.Printf("meetings: rename: %v", err)
		}
		v.renaming = ""
		v.loadSelected()
		v.refreshDetail()
	}
	cancel := func() { v.renaming = ""; v.refreshDetail() }
	e.OnSubmitted = func(string) { save() }
	e.OnCancel = cancel
	ok := newButton(T("meet.ok"), save)
	v.focusLater(e)
	return pad(brand.Space2, 0, 0, 0, vstack(brand.Space2,
		caption(T("meet.rename", speakerName(v.tr, id))),
		container.NewBorder(nil, nil, nil,
			hstack(brand.Space2, pad(0, 0, brand.Space2, 0, fixed(64, brand.ControlHeight, ok)), vcenter(newIconButton("close", cancel))),
			e)))
}

// toolbar: Copy all · Export Markdown … Delete (with an inline confirm).
func (v *meetingsView) toolbar(done bool) fyne.CanvasObject {
	if v.confirmDel {
		id := v.cur.ID
		del := newButton(T("meet.delete"), func() {
			if err := v.ctrl.DeleteMeeting(id); err != nil {
				log.Printf("meetings: delete %s: %v", id, err)
			}
			v.confirmDel = false
			v.selected = ""
			v.reload()
			v.refreshDetail()
		})
		del.danger = true
		cancel := newGhostButton("close", T("meet.cancel"), pal.TextSecondary, func() { v.confirmDel = false; v.refreshDetail() })
		return dangerBox(vstack(brand.Space2,
			newPara(T("meet.deleteAsk"), styleFootnote, pal.TextPrimary, v.detailW-2*brand.Space3),
			hstack(brand.Space2, fixed(measure(T("meet.delete"), styleBodyMed).Width+2*brand.Space4, brand.ControlHeight, del), vcenter(cancel)),
		))
	}
	del := v.deleteButton()
	var left fyne.CanvasObject = layout.NewSpacer()
	if done {
		left = hstack(brand.Space1,
			newGhostButton("copy", T("meet.copy"), pal.TextSecondary, v.copyAll),
			newGhostButton("download", T("meet.export"), pal.TextSecondary, v.export))
	}
	return pad(0, 0, -brand.Space2, -brand.Space2, container.NewBorder(nil, nil, left, del))
}

func (v *meetingsView) deleteButton() fyne.CanvasObject {
	return newGhostButton("trash", T("meet.delete"), pal.TextSecondary, func() {
		v.confirmDel, v.renaming, v.editingTitle = true, "", false
		v.refreshDetail()
	})
}

// dangerBox: DangerSubtle panel, radius 6 (delete confirmation).
func dangerBox(o fyne.CanvasObject) fyne.CanvasObject {
	bg := canvas.NewRectangle(pal.DangerSubtle)
	bg.CornerRadius = brand.RadiusSmall
	return container.NewStack(bg, pad(brand.Space3, brand.Space3, brand.Space3, brand.Space3, o))
}

func (v *meetingsView) noteRow() fyne.CanvasObject {
	icon := canvas.NewImageFromResource(iconRes("check", pal.Success))
	icon.FillMode = canvas.ImageFillContain
	objs := []fyne.CanvasObject{vcenter(fixed(14, 14, icon)), newText(v.note, styleFootnote, pal.TextSecondary)}
	if v.noteFile != "" {
		file := v.noteFile
		objs = append(objs, newLinkText(T("meet.show"), func() {
			if v.openURL != nil {
				v.openURL(&url.URL{Scheme: "file", Path: filepath.Dir(file)})
			}
		}))
	}
	return hstack(brand.Space2, objs...)
}

// stateView: recording, transcribing, waiting or failed.
func (v *meetingsView) stateView() fyne.CanvasObject {
	ms := v.st.Meeting
	m := v.cur
	const w = 320
	var items []fyne.CanvasObject
	switch v.detailMode() {
	case modeRec:
		dot := canvas.NewCircle(pal.Danger)
		v.liveClock = newText("", styleHeadline, pal.Danger)
		stop := newButton(T("meet.stop"), func() { v.ctrl.StopRecording() })
		stop.mark = "square"
		items = []fyne.CanvasObject{
			container.NewCenter(hstack(brand.Space2, vcenter(fixed(12, 12, dot)), v.liveClock)),
			newCenteredPara(T("meet.recBody"), styleFootnote, pal.TextSecondary, w),
			newCenteredPara(T("meet.consent"), styleFootnote, pal.TextMuted, w),
			gap(brand.Space2),
			container.NewCenter(fixed(120, brand.ControlHeight, stop)),
		}
	case modeWorking:
		title, body := T("meet.transTitle"), T("meet.transBody")
		if ms.Models == app.ModelsDownloading {
			title, body = T("meet.modelTitle"), T("meet.modelBody")
		}
		v.liveBar = newProgressBar()
		v.livePct = newText("", styleFootnote, pal.TextSecondary)
		v.livePct.Alignment = fyne.TextAlignLeading
		id := m.ID
		t := newText(title, styleTitle, pal.TextPrimary)
		t.Alignment = fyne.TextAlignCenter
		items = []fyne.CanvasObject{
			fixed(w, styleTitle.line, t),
			gap(brand.Space1),
			fixed(w, 16, container.NewBorder(nil, nil, nil, pad(0, 0, brand.Space3, 0, fixed(36, 16, v.livePct)), v.liveBar)),
			gap(brand.Space1),
			newCenteredPara(body, styleFootnote, pal.TextSecondary, w),
			container.NewCenter(newLinkText(T("meet.cancel"), func() { v.ctrl.CancelTranscription(id) })),
		}
	case modeWaiting:
		id := m.ID
		t := newText(T("chip.waiting"), styleTitle, pal.TextPrimary)
		t.Alignment = fyne.TextAlignCenter
		items = []fyne.CanvasObject{
			fixed(w, styleTitle.line, t),
			newCenteredPara(T("meet.waitBody"), styleFootnote, pal.TextSecondary, w),
			container.NewCenter(newLinkText(T("meet.cancel"), func() { v.ctrl.CancelTranscription(id) })),
		}
	case modeFailed:
		id := m.ID
		t := newText(T("meet.failTitle"), styleTitle, pal.TextPrimary)
		t.Alignment = fyne.TextAlignCenter
		dot := canvas.NewCircle(pal.Danger)
		items = []fyne.CanvasObject{
			container.NewCenter(hstack(brand.Space2, vcenter(fixed(8, 8, dot)), t)),
			newCenteredPara(failText(m), styleFootnote, pal.TextSecondary, w),
			gap(brand.Space2),
		}
		if m.AudioKept {
			retry := newPrimaryButton(T("meet.retry"), func() {
				if err := v.ctrl.RetryMeeting(id); err != nil {
					log.Printf("meetings: retry %s: %v", id, err)
				}
				v.reload()
				v.refreshDetail()
			})
			items = append(items, container.NewCenter(fixed(140, brand.ControlHeight, retry)))
		} else {
			items = append(items, newCenteredPara(T("meet.audioGone", app.DefaultKeepAudioDays), styleFootnote, pal.TextMuted, w))
		}
	}
	return container.NewCenter(vstack(brand.Space2, items...))
}

// transcriptView: header, scrollable turns, player bar.
func (v *meetingsView) transcriptView() fyne.CanvasObject {
	header := vstack(0, v.detailHeader(true), gap(brand.Space3), separator())
	var turns []fyne.CanvasObject
	if v.tr != nil {
		for _, tu := range meeting.Turns(v.tr.Segments) {
			r := v.newTurnRow(tu)
			v.turns = append(v.turns, r)
			turns = append(turns, r.obj)
		}
	}
	var body fyne.CanvasObject
	if len(turns) == 0 {
		body = centered(newPara(T("meet.emptyTranscript"), styleFootnote, pal.TextSecondary, v.detailW))
	} else {
		// Rows carry inner padding for their highlight: the scroll bleeds
		// into the card padding so the text lines up with the header.
		side := float32(turnBleed - turnInset)
		v.trScroll = container.NewVScroll(pad(brand.Space3, brand.Space3, side, side+brand.Space1, vstack(brand.Space1, turns...)))
		body = pad(0, 0, -turnBleed, -turnBleed, v.trScroll)
	}
	return container.NewBorder(header, v.playerBar(), nil, nil, body)
}

// ---- actions -------------------------------------------------------------------

// speakerLabel gives export names in the UI language.
func (v *meetingsView) speakerLabel(sp meeting.Speaker) string { return speakerName(v.tr, sp.ID) }

func (v *meetingsView) markdown() (string, error) {
	return v.ctrl.MeetingMarkdown(v.cur.ID, v.speakerLabel)
}

func (v *meetingsView) copyAll() {
	md, err := v.markdown()
	if err != nil {
		log.Printf("meetings: copy: %v", err)
		return
	}
	v.copyText(md)
	v.flash(T("meet.copied"), "")
}

func (v *meetingsView) export() {
	md, err := v.markdown()
	if err != nil {
		v.flash(T("meet.saveFail", err.Error()), "")
		return
	}
	dir := v.exportDir()
	name := exportName(v.cur)
	path := filepath.Join(dir, name)
	for n := 2; ; n++ { // never overwrite an earlier export
		if _, err := os.Stat(path); err != nil {
			break
		}
		path = filepath.Join(dir, fmt.Sprintf("%s %d.md", name[:len(name)-3], n))
	}
	if err := meeting.WriteFileAtomic(path, []byte(md)); err != nil {
		v.flash(T("meet.saveFail", err.Error()), "")
		return
	}
	v.flash(T("meet.saved", filepath.Base(path)), path)
}

func (v *meetingsView) flash(msg, file string) {
	v.note, v.noteFile = msg, file
	v.noteUntil = v.now().Add(6 * time.Second)
	v.refreshDetail()
}

// focusLater gives e the keyboard focus once it is on a canvas.
func (v *meetingsView) focusLater(e *editEntry) {
	time.AfterFunc(60*time.Millisecond, func() {
		fyne.Do(func() {
			if a := fyne.CurrentApp(); a != nil {
				if cv := a.Driver().CanvasForObject(e); cv != nil {
					cv.Focus(e)
				}
			}
		})
	})
}

// ---- flow layout -------------------------------------------------------------

// flowLayout lines objects up left to right and wraps to a new row when
// the width is used up (speaker chips).
type flowLayout struct{ gap, width float32 }

func (l *flowLayout) rows(objs []fyne.CanvasObject, width float32) (h float32) {
	x, rowH := float32(0), float32(0)
	for _, o := range objs {
		s := o.MinSize()
		if x > 0 && x+s.Width > width {
			h += rowH + l.gap
			x, rowH = 0, 0
		}
		x += s.Width + l.gap
		rowH = max(rowH, s.Height)
	}
	return h + rowH
}

func (l *flowLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(0, l.rows(objs, l.width))
}

func (l *flowLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	x, y, rowH := float32(0), float32(0), float32(0)
	for _, o := range objs {
		s := o.MinSize()
		if x > 0 && x+s.Width > size.Width {
			y += rowH + l.gap
			x, rowH = 0, 0
		}
		o.Move(fyne.NewPos(x, y))
		o.Resize(s)
		x += s.Width + l.gap
		rowH = max(rowH, s.Height)
	}
}
