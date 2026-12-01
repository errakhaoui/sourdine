package main

// meetfmt.go: how meetings are worded in the UI (dates, durations,
// speaker names and colours, error messages), in English and French.

import (
	"fmt"
	"image/color"
	"regexp"
	"strings"
	"time"

	"sourdine/internal/app"
	"sourdine/internal/meeting"
)

var (
	monthsEN = [12]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
	monthsFR = [12]string{"janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."}
	daysEN   = [7]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	daysFR   = [7]string{"dim.", "lun.", "mar.", "mer.", "jeu.", "ven.", "sam."}
)

// dayMonth: "24 Nov" / "24 nov." (U+00A0 between day and month).
func dayMonth(t time.Time) string {
	m := monthsEN[t.Month()-1]
	if uiLang == "fr" {
		m = monthsFR[t.Month()-1]
	}
	return fmt.Sprintf("%d %s", t.Day(), m)
}

// fullDate: "Tue 24 Nov 2026, 15:30" / "mar. 24 nov. 2026, 15:30".
func fullDate(t time.Time) string {
	d := daysEN[t.Weekday()]
	if uiLang == "fr" {
		d = daysFR[t.Weekday()]
	}
	return fmt.Sprintf("%s %s %d, %s", d, dayMonth(t), t.Year(), t.Format("15:04"))
}

// defaultTitle is the title of a new meeting: "Meeting 24 Nov, 15:30".
func defaultTitle(t time.Time) string {
	return T("meet.defaultTitle", dayMonth(t)+", "+t.Format("15:04"))
}

// whenText is the date in the list: "Today, 15:30", "Yesterday, 09:10",
// "Tue 18 Nov, 15:30" (the year only when it is not this year).
func whenText(t, now time.Time) string {
	hm := t.Format("15:04")
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return T("meet.today", hm)
	}
	if yy, ym, yd := now.AddDate(0, 0, -1).Date(); y1 == yy && m1 == ym && d1 == yd {
		return T("meet.yesterday", hm)
	}
	d := daysEN[t.Weekday()]
	if uiLang == "fr" {
		d = daysFR[t.Weekday()]
	}
	s := d + " " + dayMonth(t)
	if y1 != y2 {
		s += fmt.Sprintf(" %d", y1)
	}
	return s + ", " + hm
}

// durationText: "< 1 min", "42 min", "1 h 05".
func durationText(d time.Duration) string {
	m := int(d / time.Minute)
	switch {
	case m < 1:
		return T("meet.lessMin")
	case m < 60:
		return T("meet.min", m)
	}
	return T("meet.hmin", m/60, m%60)
}

var defaultSpeakerRE = regexp.MustCompile(`^(Speaker|Intervenant) ([0-9]+)$`)

// speakerName is the name shown for speaker id: the user's name for it,
// else "Me"/"Moi" or "Speaker N"/"Intervenant N" in the UI language (the
// transcriber writes English defaults).
func speakerName(t *meeting.Transcript, id meeting.SpeakerID) string {
	name := ""
	isMe := id == meeting.Me
	if t != nil {
		for _, sp := range t.Speakers {
			if sp.ID == id {
				name, isMe = strings.TrimSpace(sp.Name), sp.IsMe || id == meeting.Me
				break
			}
		}
	}
	if isMe && (name == "" || name == "Me" || name == "Moi") {
		return T("meet.me")
	}
	if m := defaultSpeakerRE.FindStringSubmatch(name); m != nil {
		return T("meet.speaker", m[2])
	}
	if name == "" {
		return T("meet.speaker", strings.TrimPrefix(string(id), "s"))
	}
	return name
}

// speakerPalette: Me is brass (the accent), the others follow the brand
// status hues then three extra tints of the same lightness. All of them
// keep >= 4.5:1 on Raised (speaker_test).
var speakerPalette = []color.NRGBA{
	pal.Accent,                           // me
	pal.Success,                          // green
	{R: 0x7F, G: 0xAE, B: 0xF2, A: 0xFF}, // blue
	pal.Warning,                          // orange
	{R: 0xC2, G: 0x9F, B: 0xF2, A: 0xFF}, // lilac
	{R: 0x5F, G: 0xCC, B: 0xC8, A: 0xFF}, // teal
	{R: 0xF2, G: 0x9C, B: 0xC4, A: 0xFF}, // pink
}

// speakerColor: Me is brass; speaker N gets the Nth other colour.
func speakerColor(id meeting.SpeakerID) color.NRGBA {
	if id == meeting.Me {
		return speakerPalette[0]
	}
	n := 0
	fmt.Sscanf(strings.TrimPrefix(string(id), "s"), "%d", &n)
	if n < 1 {
		n = 1
	}
	return speakerPalette[1+(n-1)%(len(speakerPalette)-1)]
}

// failText words Meeting.Error for the failed state.
func failText(m meeting.Meeting) string {
	e := m.Error
	switch {
	case e == app.CancelledMsg:
		return T("meet.cancelled")
	case e == app.NoTranscriberMsg:
		return T("meet.noEngine")
	case strings.HasPrefix(e, app.NothingRecordedMsg):
		return T("meet.noAudio")
	case strings.HasPrefix(e, app.ModelsFailedPrefix):
		return T("meet.modelFail") + ". " + T("meet.modelFailBody")
	case e == "":
		return T("meet.failTitle") + "."
	}
	return errorDetail(e)
}

// exportName is the file name of a Markdown export: the title without
// characters Finder dislikes, plus ".md".
func exportName(m meeting.Meeting) string {
	name := strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '\n', '\r', '\t':
			return '-'
		}
		return r
	}, strings.TrimSpace(m.Title))
	name = strings.Trim(name, ". ")
	if name == "" {
		name = m.ID
	}
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}
	return name + ".md"
}
