package mail

import (
	"bytes"
	"embed"
	"fmt"
	htmltemplate "html/template"
	"math"
	"strconv"
	"strings"
	"text/template"
)

//go:embed templates
var files embed.FS

var (
	htmlTemplate = htmltemplate.Must(htmltemplate.ParseFS(files, "templates/email.html"))
	textTemplate = template.Must(template.ParseFS(files, "templates/email.txt"))
)

// The four emails Lort sends in the owner's name.
const (
	kindVerify = "mail.verify"
	kindReset  = "mail.reset"
	kindInvite = "mail.invite"
	kindTest   = "mail.test"
)

// brand is how the owner's app looks and where its board is.
type brand struct {
	AppName string
	Board   string // the board's address
	Logo    string // a PNG's address, or "" for the app name as text
	Color   string // #rrggbb
}

// BoardName is what every email calls its sender. The app's name alone reads as the app itself
// writing, when the account and the link are the feedback board's.
func (b brand) BoardName() string { return b.AppName + " feedback board" }

// email is what the templates render.
type email struct {
	brand
	Subject string
	Intro   string
	Note    string
	Button  string
	Link    string

	ButtonColor, ButtonText string
}

type content struct{ subject, text, html string }

// compose fills in the words for one kind of email. path is the page the button opens, with its
// token. inviter is only used by the invite: the person's own name never appears in an email,
// because anyone can sign up with someone else's address and any name.
func compose(kind string, b brand, path, inviter string) (content, error) {
	b.AppName = oneLine(b.AppName)
	b.Board = strings.TrimRight(b.Board, "/")
	e := email{brand: b}
	if path != "" {
		e.Link = b.Board + path
	}
	switch kind {
	case kindVerify:
		e.Subject = fmt.Sprintf("Confirm your email for the %s", b.BoardName())
		e.Intro = "Hi, tap the button to confirm this is your email. The link works for 24 hours."
		e.Note = fmt.Sprintf("Didn't sign up for the %s? Ignore this email and nothing happens.", b.BoardName())
		e.Button = "Confirm my email"
	case kindReset:
		e.Subject = fmt.Sprintf("Reset your %s password", b.BoardName())
		e.Intro = fmt.Sprintf("Someone asked to reset the password for your account on the %s. The link works for 30 minutes.", b.BoardName())
		e.Note = "Wasn't you? Ignore this email. Your password stays the same."
		e.Button = "Choose a new password"
	case kindInvite:
		e.Subject = fmt.Sprintf("%s invited you to the %s team", oneLine(inviter), b.BoardName())
		e.Intro = "You can triage requests, reply to people and publish the changelog. Pick a password to get into the dashboard. The link works for 7 days."
		e.Note = "The " + b.BoardName() + " runs on Lort."
		e.Button = "Join the team"
	case kindTest:
		e.Subject = "Email works on the " + b.BoardName()
		e.Intro = "This is the test email you asked for. Everything is set up."
	default:
		return content{}, fmt.Errorf("mail: no email called %q", kind)
	}
	e.ButtonColor, e.ButtonText = buttonColors(b.Color)

	var html, text bytes.Buffer
	if err := htmlTemplate.Execute(&html, e); err != nil {
		return content{}, err
	}
	if err := textTemplate.Execute(&text, e); err != nil {
		return content{}, err
	}
	return content{subject: e.Subject, html: html.String(), text: text.String()}, nil
}

const (
	defaultColor = "#cc3a6d"
	white        = "#ffffff"
	ink          = "#1e1a18"
)

// buttonColors returns the button's background and its text colour: white or ink, whichever
// contrasts more. If neither reaches 4.5:1 the background is darkened until white does.
func buttonColors(primary string) (background, text string) {
	c, ok := parseHex(primary)
	if !ok {
		primary = defaultColor
		c, _ = parseHex(primary)
	}
	w, _ := parseHex(white)
	k, _ := parseHex(ink)
	if contrast(c, k) >= 4.5 && contrast(c, k) > contrast(c, w) {
		return primary, ink
	}
	for contrast(c, w) < 4.5 {
		for i := range c {
			c[i] *= 0.98
		}
		// Measure the colour that will really be written, after rounding.
		c, _ = parseHex(hex(c))
	}
	return hex(c), white
}

type rgb [3]float64 // 0 to 255

func parseHex(s string) (rgb, bool) {
	if len(s) != 7 || s[0] != '#' {
		return rgb{}, false
	}
	n, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return rgb{}, false
	}
	return rgb{float64(n >> 16), float64(n >> 8 & 0xff), float64(n & 0xff)}, true
}

func hex(c rgb) string {
	return fmt.Sprintf("#%02x%02x%02x", int(c[0]), int(c[1]), int(c[2]))
}

func luminance(c rgb) float64 {
	ch := func(v float64) float64 {
		if v /= 255; v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c[0]) + 0.7152*ch(c[1]) + 0.0722*ch(c[2])
}

func contrast(a, b rgb) float64 {
	la, lb := luminance(a), luminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}
