package mail

import (
	"bytes"
	"embed"
	"errors"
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

// The emails Lort sends in the owner's name: four about accounts, three that people can stop.
const (
	kindVerify = "mail.verify"
	kindReset  = "mail.reset"
	kindInvite = "mail.invite"
	kindTest   = "mail.test"

	kindShipped   = "mail.shipped"
	kindChangelog = "mail.changelog"
	kindReply     = "mail.reply"
)

// maxHTML is where a changelog email gets the excerpt instead of the post: Gmail cuts emails off
// at about 100 KB, and the unsubscribe links are at the end.
const maxHTML = 90 << 10

// brand is how the owner's app looks and where its board is.
type brand struct {
	AppName string
	Board   string // the board's address
	Logo    string // a PNG's address, or "" for the app name as text
	Color   string // #rrggbb
	Postal  string // the sender's name and postal address, in lines
}

// PostalLines is the postal address for the foot of a notification.
func (b brand) PostalLines() []string { return strings.Split(b.Postal, "\n") }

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

	// The rest is for notifications.
	Title    string   // the one request it is about, or the post's title
	Requests []link   // several, or the ones that shipped with the post
	Lines    []string // a reply's text
	Post     bool     // Title is a post's
	Cover    string
	Body     htmltemplate.HTML // the post, from postHTML
	BodyText string
	Reason   string // why they get it; empty for account emails, which have no unsubscribe links
	Stop     string
	StopAll  string
}

// link is a title someone wrote and the address it leads to.
type link struct{ Title, Link string }

// content is an email ready to be written. id and unsubscribe are set on notifications.
type content struct{ subject, text, html, id, unsubscribe string }

// compose fills in the words for one kind of email. The recipient's own name never appears in
// one, because anyone can sign up with someone else's address and any name.
func compose(kind string, b brand, m mailTo) (content, error) {
	b.AppName = oneLine(b.AppName)
	b.Board = strings.TrimRight(b.Board, "/")
	e := email{brand: b}
	if m.path != "" {
		e.Link = b.Board + m.path
	}
	for _, r := range m.requests {
		e.Requests = append(e.Requests, link{oneLine(r.title), b.Board + feedbackPath + "/" + r.id})
	}
	var unsubscribe string
	if k := m.stop; k != "" {
		e.Stop = b.Board + UnsubscribePath + unsubscribeQuery(m.token, k)
		e.StopAll = b.Board + UnsubscribePath + unsubscribeQuery(m.token, KindAll)
		unsubscribe = b.Board + unsubscribeAPIPath + unsubscribeQuery(m.token, k)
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
		e.Subject = fmt.Sprintf("%s invited you to the %s team", oneLine(m.inviter), b.BoardName())
		e.Intro = "You can triage requests, reply to people and publish the changelog. Pick a password to get into the dashboard. The link works for 7 days."
		e.Note = "The " + b.BoardName() + " runs on Lort."
		e.Button = "Join the team"
	case kindTest:
		e.Subject = "Email works on the " + b.BoardName()
		e.Intro = "This is the test email you asked for. Everything is set up."
	case kindShipped:
		if err := composeShipped(&e, m); err != nil {
			return content{}, err
		}
	case kindChangelog:
		if err := composeChangelog(&e, m); err != nil {
			return content{}, err
		}
	case kindReply:
		composeReply(&e, m)
	default:
		return content{}, fmt.Errorf("mail: no email called %q", kind)
	}
	e.ButtonColor, e.ButtonText = buttonColors(b.Color)

	html, text, err := render(e)
	if err == nil && len(html) > maxHTML && m.post != nil {
		e.Body, e.BodyText = "", ""
		e.Lines = []string{m.post.excerpt}
		html, text, err = render(e)
	}
	return content{subject: e.Subject, html: html, text: text, unsubscribe: unsubscribe}, err
}

func render(e email) (html, text string, err error) {
	var h, t bytes.Buffer
	if err := htmlTemplate.Execute(&h, e); err != nil {
		return "", "", err
	}
	if err := textTemplate.Execute(&t, e); err != nil {
		return "", "", err
	}
	return h.String(), t.String(), nil
}

const (
	feedbackPath  = "/feedback"
	changelogPath = "/changelog"
)

func composeShipped(e *email, m mailTo) error {
	e.Reason = "You got this because you suggested or voted for it."
	switch len(m.requests) {
	case 0:
		return errors.New("mail: a shipped email without a request")
	case 1:
		r := e.Requests[0]
		e.Requests = nil
		e.Subject = fmt.Sprintf("“%s” shipped · %s", r.Title, e.BoardName())
		e.Intro = "You voted for this, and now it's done:"
		if m.requests[0].own {
			e.Intro = "You suggested this, and now it's done:"
		}
		e.Title, e.Link, e.Button = r.Title, r.Link, "See it on the board"
	default:
		e.Subject = fmt.Sprintf("%d ideas you wanted shipped · %s", len(m.requests), e.BoardName())
		e.Intro = "You wanted these, and now they're done:"
		e.Link, e.Button = e.Board+feedbackPath, "Go to the board"
	}
	return nil
}

func composeChangelog(e *email, m mailTo) error {
	p := m.post
	if p == nil {
		return errors.New("mail: a changelog email without a post")
	}
	e.Reason = fmt.Sprintf("You got this because you have an account on the %s.", e.BoardName())
	e.Title, e.Post = oneLine(p.title), true
	e.Subject = fmt.Sprintf("%s · %s", e.Title, e.BoardName())
	switch len(m.requests) {
	case 0:
	case 1:
		e.Intro = "You wanted this, and it's in this update:"
	default:
		e.Intro = "You wanted these, and they're in this update:"
	}
	if p.cover != "" {
		e.Cover = e.Board + p.cover
	}
	body, err := postHTML(p.body, e.Board)
	if err != nil {
		return err
	}
	e.Body, e.BodyText = htmltemplate.HTML(body), postText(p.body, e.Board)
	e.Link, e.Button = e.Board+changelogPath+"/"+p.slug, "Read it on the board"
	return nil
}

func composeReply(e *email, m mailTo) {
	title := e.Requests[0]
	e.Requests = nil
	from, fromTeam := oneLine(m.reply.name), ""
	if from == "" {
		from = "The team"
	} else {
		fromTeam = " from the team"
	}
	e.Reason = "You got this because you suggested this or commented on it."
	e.Subject = fmt.Sprintf("%s replied to “%s” · %s", from, title.Title, e.BoardName())
	e.Intro = fmt.Sprintf("%s%s replied to “%s”:", from, fromTeam, title.Title)
	e.Lines = strings.Split(strings.ReplaceAll(strings.TrimSpace(m.reply.body), "\r\n", "\n"), "\n")
	e.Link, e.Button = title.Link, "See the reply"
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
