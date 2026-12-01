package main

// playback_view.go: the player bar of the Meetings tab and the turns of
// the transcript. The player (app.Player, internal/playback) is opened on
// the first Play or click on a turn, and closed when another meeting is
// selected. The bar is refreshed with the rest of the tab (~15 Hz while
// the window is visible): position, scrubber, the turn being played.

import (
	"errors"
	"image/color"
	"log"
	"strconv"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"

	"sourdine/internal/app"
	"sourdine/internal/brand"
	"sourdine/internal/meeting"
)

// setWidth adapts the transcript card to a window w points wide.
func (v *meetingsView) setWidth(w float32) {
	dw := detailWidth(w)
	if dw == v.detailW {
		return
	}
	v.detailW = dw
	if v.loaded {
		v.refreshDetail()
		v.updateLive()
	}
}

// turnInset is the padding inside a turn row (around its highlight).
// The transcript scroll bleeds by turnBleed into the card padding so
// the text stays aligned with the header.
const (
	turnInset = 10
	turnBleed = 12
)

// turnRow is one speaker turn of the transcript: click to play from there.
type turnRow struct {
	start, end time.Duration
	bg         *canvas.Rectangle
	obj        fyne.CanvasObject
}

func (v *meetingsView) newTurnRow(tu meeting.Turn) *turnRow {
	r := &turnRow{start: tu.Start, end: tu.End}
	name := newText(speakerName(v.tr, tu.Speaker), styleLink, speakerColor(tu.Speaker))
	at := newText(meeting.Clock(tu.Start), styleFootnote, pal.TextMuted)
	r.bg = canvas.NewRectangle(color.Transparent)
	r.bg.CornerRadius = brand.RadiusSmall
	start := tu.Start
	r.obj = container.NewStack(r.bg, newTapArea(func() { v.seekTo(start) }),
		pad(6, 6, turnInset, turnInset, vstack(2,
			hstack(brand.Space2, name, at),
			newPara(tu.Text, styleBody, pal.TextPrimary, v.detailW-2*brand.Space1),
		)))
	return r
}

// playerBar: [▶] 0:42 ━━━●──── 12:34 [1×], or why it cannot play.
func (v *meetingsView) playerBar() fyne.CanvasObject {
	m := v.cur
	var why string
	switch {
	case !v.ctrl.CanPlay():
		why = T("play.unavail")
	case !m.AudioKept:
		why = T("play.gone", app.DefaultKeepAudioDays)
	case v.playErr != "":
		why = v.playErr
	}
	v.playBtn = newPlayButton(v.togglePlay)
	if why != "" {
		v.playBtn.disabled = true
		col := pal.TextMuted
		if v.playErr != "" {
			col = pal.Danger
		}
		note := newPara(why, styleFootnote, col, v.detailW-32-brand.Space3)
		return vstack(0, separator(), gap(brand.Space3),
			container.NewBorder(nil, nil, pad(0, 0, 0, brand.Space3, vcenter(fixed(32, 32, v.playBtn))), nil, vcenter(note)))
	}
	v.scrub = newSlider(0, max(m.Duration.Seconds(), 1), 0)
	v.scrub.OnChanged = func(f float64) {
		if !v.updating {
			v.seek(time.Duration(f * float64(time.Second)))
		}
	}
	v.posText = newText(meeting.Clock(0), styleFootnote, pal.TextSecondary)
	v.durText = newText(meeting.Clock(m.Duration), styleFootnote, pal.TextMuted)
	v.durText.Alignment = fyne.TextAlignTrailing
	v.speedBtn = newButton(speedLabel(playSpeeds[v.speed]), v.cycleSpeed)
	clockW := measure("00:00:00", styleFootnote).Width
	if m.Duration < time.Hour {
		clockW = measure("00:00", styleFootnote).Width + 2
	}
	bar := container.NewBorder(nil, nil,
		hstack(brand.Space3, vcenter(fixed(32, 32, v.playBtn)), vcenter(fixed(clockW, 16, v.posText))),
		hstack(brand.Space3, vcenter(fixed(clockW, 16, v.durText)), vcenter(fixed(56, 28, v.speedBtn))),
		pad(0, 0, brand.Space2, brand.Space2, vcenter(v.scrub)))
	v.updatePlayer()
	return vstack(0, separator(), gap(brand.Space3), bar)
}

func speedLabel(s float64) string {
	return T("play.speed", strconv.FormatFloat(s, 'f', -1, 64))
}

// ensurePlayer opens the player of the selected meeting if needed.
func (v *meetingsView) ensurePlayer() bool {
	if v.player != nil && v.playerID == v.cur.ID {
		return true
	}
	v.closePlayer()
	p, err := v.ctrl.OpenPlayer(v.cur.ID)
	if err != nil {
		log.Printf("meetings: playback %s: %v", v.cur.ID, err)
		if errors.Is(err, app.ErrNoPlayback) {
			v.playErr = T("play.unavail")
		} else {
			v.playErr = T("play.fail", errorDetail(err.Error()))
		}
		v.refreshDetail()
		return false
	}
	v.player, v.playerID, v.playErr = p, v.cur.ID, ""
	p.SetSpeed(playSpeeds[v.speed])
	return true
}

// closePlayer stops and releases the player (another meeting, deletion).
func (v *meetingsView) closePlayer() {
	if v.player != nil {
		if err := v.player.Close(); err != nil {
			log.Printf("meetings: playback close: %v", err)
		}
	}
	v.player, v.playerID = nil, ""
}

// pausePlayback pauses (window hidden).
func (v *meetingsView) pausePlayback() {
	if v.player != nil && v.player.Playing() {
		v.player.Pause()
	}
}

func (v *meetingsView) togglePlay() {
	if !v.ensurePlayer() {
		return
	}
	p := v.player
	if p.Playing() {
		p.Pause()
	} else {
		if d := p.Duration(); d > 0 && p.Position() >= d-100*time.Millisecond {
			p.Seek(0)
		}
		if err := p.Play(); err != nil {
			v.playErr = T("play.fail", errorDetail(err.Error()))
			v.refreshDetail()
			return
		}
	}
	v.updatePlayer()
}

// seek moves the playhead (scrubber).
func (v *meetingsView) seek(d time.Duration) {
	if !v.ensurePlayer() {
		return
	}
	v.player.Seek(d)
	v.updatePlayer()
}

// seekTo plays from d (click on a turn).
func (v *meetingsView) seekTo(d time.Duration) {
	if v.playBtn == nil || v.playBtn.disabled || !v.ensurePlayer() {
		return
	}
	v.player.Seek(d)
	if !v.player.Playing() {
		if err := v.player.Play(); err != nil {
			v.playErr = T("play.fail", errorDetail(err.Error()))
			v.refreshDetail()
			return
		}
	}
	v.updatePlayer()
}

func (v *meetingsView) cycleSpeed() {
	v.speed = (v.speed + 1) % len(playSpeeds)
	if v.player != nil {
		v.player.SetSpeed(playSpeeds[v.speed])
	}
	if v.speedBtn != nil {
		v.speedBtn.SetText(speedLabel(playSpeeds[v.speed]))
	}
}

// turnAt is the index of the turn playing at pos (-1: none). Between two
// turns, the previous one stays current.
func turnAt(turns []*turnRow, pos time.Duration) int {
	cur := -1
	for i, t := range turns {
		if t.start <= pos {
			cur = i
		} else {
			break
		}
	}
	return cur
}

// updatePlayer refreshes the bar and the highlighted turn.
func (v *meetingsView) updatePlayer() {
	if v.playBtn == nil {
		return
	}
	playing := v.player != nil && v.player.Playing()
	v.playBtn.SetPlaying(playing)
	if v.scrub == nil {
		return
	}
	pos, dur := time.Duration(0), v.cur.Duration
	if v.player != nil {
		pos = v.player.Position()
		if d := v.player.Duration(); d > 0 {
			dur = d
		}
	}
	upd := v.updating
	v.updating = true
	if hi := max(dur.Seconds(), 1); hi != v.scrub.Max {
		v.scrub.Max = hi
		v.scrub.Refresh()
	}
	if !v.scrub.dragging {
		v.scrub.SetValue(pos.Seconds())
	}
	v.updating = upd
	if t := meeting.Clock(pos); v.posText.Text != t {
		v.posText.Text = t
		v.posText.Refresh()
	}
	if t := meeting.Clock(dur); v.durText.Text != t {
		v.durText.Text = t
		v.durText.Refresh()
	}
	cur := -1
	if v.player != nil && (playing || pos > 0) {
		cur = turnAt(v.turns, pos)
	}
	if cur != v.curTurn {
		if v.curTurn >= 0 && v.curTurn < len(v.turns) {
			v.turns[v.curTurn].bg.FillColor = color.Transparent
			v.turns[v.curTurn].bg.Refresh()
		}
		if cur >= 0 {
			v.turns[cur].bg.FillColor = pal.AccentSubtle
			v.turns[cur].bg.Refresh()
			if playing {
				v.scrollToTurn(cur)
			}
		}
		v.curTurn = cur
	}
}

// scrollToTurn keeps the turn being played in view.
func (v *meetingsView) scrollToTurn(i int) {
	sc := v.trScroll
	if sc == nil {
		return
	}
	o := v.turns[i].obj
	y, h := o.Position().Y, o.Size().Height
	top, view := sc.Offset.Y, sc.Size().Height
	if y < top || y+h > top+view {
		sc.Offset.Y = max(0, min(y-brand.Space4, sc.Content.MinSize().Height-view))
		sc.Refresh()
	}
}

// ---- play button ----------------------------------------------------------------

// playButton is the round 32 pt play/pause button: Accent fill and an
// OnAccent glyph; disabled: Track fill and a muted glyph.
type playButton struct {
	widget.BaseWidget
	playing, disabled, hovered bool
	OnTap                      func()
}

func newPlayButton(tap func()) *playButton {
	b := &playButton{OnTap: tap}
	b.ExtendBaseWidget(b)
	return b
}

func (b *playButton) SetPlaying(on bool) {
	if b.playing != on {
		b.playing = on
		b.Refresh()
	}
}

func (b *playButton) Tapped(*fyne.PointEvent) {
	if !b.disabled && b.OnTap != nil {
		b.OnTap()
	}
}
func (b *playButton) Cursor() desktop.Cursor {
	if b.disabled {
		return desktop.DefaultCursor
	}
	return desktop.PointerCursor
}
func (b *playButton) MouseIn(*desktop.MouseEvent)    { b.hovered = true; b.Refresh() }
func (b *playButton) MouseMoved(*desktop.MouseEvent) {}
func (b *playButton) MouseOut()                      { b.hovered = false; b.Refresh() }

func (b *playButton) CreateRenderer() fyne.WidgetRenderer {
	r := &playRenderer{b: b, bg: canvas.NewCircle(pal.Accent), img: canvas.NewImageFromResource(nil)}
	r.img.FillMode = canvas.ImageFillContain
	r.Refresh()
	return r
}

type playRenderer struct {
	b   *playButton
	bg  *canvas.Circle
	img *canvas.Image
}

func (r *playRenderer) MinSize() fyne.Size { return fyne.NewSize(32, 32) }
func (r *playRenderer) Layout(size fyne.Size) {
	r.bg.Resize(size)
	const icon = 16
	x := (size.Width - icon) / 2
	if !r.b.playing {
		x += 1 // optical centre of the triangle
	}
	r.img.Move(fyne.NewPos(x, (size.Height-icon)/2))
	r.img.Resize(fyne.NewSize(icon, icon))
}
func (r *playRenderer) Refresh() {
	b := r.b
	name := "play"
	if b.playing {
		name = "pause"
	}
	fill, fg := pal.Accent, pal.OnAccent
	switch {
	case b.disabled:
		fill, fg = pal.Track, pal.TextMuted
	case b.hovered:
		fill = pal.AccentHover
	}
	r.bg.FillColor = fill
	r.img.Resource = iconRes(name, fg)
	r.Layout(b.Size())
	r.bg.Refresh()
	r.img.Refresh()
}
func (r *playRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.bg, r.img} }
func (r *playRenderer) Destroy()                     {}
