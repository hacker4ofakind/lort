package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/config"
	"github.com/hacker4ofakind/lort/server/internal/jobs"
	"github.com/hacker4ofakind/lort/server/internal/team"
	"github.com/hacker4ofakind/lort/server/internal/testutil"
)

const (
	board  = "https://feedback.driftnote.app"
	postal = "Driftnote GmbH\n1 Main Street\n1010 Vienna, Austria"
)

type fixture struct {
	app  core.App
	q    *jobs.Queue
	s    *Service
	sink *testutil.SMTP
	now  time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{app: testutil.NewApp(t), sink: testutil.NewSMTP(t), now: time.Now()}
	f.q = jobs.New(f.app)
	f.q.Now = func() time.Time { return f.now }
	f.s = NewService(f.app, f.q, board, func() string { return f.setting(t).GetString("appName") })
	return f
}

func (f *fixture) setting(t *testing.T) *core.Record {
	t.Helper()
	r, err := settingsRecord(f.app)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (f *fixture) set(t *testing.T, key string, v any) {
	t.Helper()
	r := f.setting(t)
	r.Set(key, v)
	if err := f.app.Save(r); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) input() Input {
	return Input{Provider: "smtp", From: "updates@driftnote.app", Host: "127.0.0.1", Port: f.sink.Port, PostalAddress: postal}
}

func (f *fixture) turnOn(t *testing.T) *fixture {
	t.Helper()
	if _, err := f.s.Save(t.Context(), f.input()); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) person(t *testing.T, email string) *core.Record {
	t.Helper()
	u := testutil.User(t, f.app, email)
	u.SetVerified(false)
	if err := f.app.Save(u); err != nil {
		t.Fatal(err)
	}
	return u
}

func (f *fixture) verify(t *testing.T, u *core.Record) {
	t.Helper()
	if err := f.s.QueueVerify(f.app, u); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) to(mails []testutil.Mail) []string {
	var out []string
	for _, m := range mails {
		out = append(out, m.To)
	}
	return out
}

func (f *fixture) queued(t *testing.T) int64 {
	t.Helper()
	n, err := f.app.CountRecords("jobs", dbx.HashExp{"state": "queued"})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *fixture) job(t *testing.T, key string) *core.Record {
	t.Helper()
	r, err := f.app.FindFirstRecordByData("jobs", "key", key)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// asPublic makes every connection land on the fake server while looking like a public host.
func (f *fixture) asPublic() {
	f.s.smtp.dial = func(ctx context.Context, _ string) (net.Conn, netip.Addr, error) {
		c, _, err := dialTCP(ctx, fmt.Sprintf("127.0.0.1:%d", f.sink.Port))
		return c, netip.MustParseAddr("203.0.113.9"), err
	}
}

func TestTheThreeEmails(t *testing.T) {
	f := newFixture(t).turnOn(t)
	f.set(t, "appName", "Drift & Note")
	u := f.person(t, "new@example.com")
	f.verify(t, u)
	if err := f.s.QueueReset(f.app, u); err != nil {
		t.Fatal(err)
	}
	luk := testutil.User(t, f.app, "luk@driftnote.app")
	luk.Set("name", "<b>Luk</b>")
	if err := f.app.Save(luk); err != nil {
		t.Fatal(err)
	}
	sofia := testutil.Superuser(t, f.app, "sofia@driftnote.app")
	if err := f.s.QueueInvite(f.app, sofia, luk); err != nil {
		t.Fatal(err)
	}
	f.q.RunDue()
	mails := f.sink.Mails()
	if len(mails) != 3 {
		t.Fatalf("sent %d emails", len(mails))
	}
	bySubject := map[string]testutil.Mail{}
	for _, m := range mails {
		bySubject[m.Subject] = m
		if !slices.Equal(m.Parts, []string{"text/plain", "text/html"}) {
			t.Errorf("%s: parts = %v", m.Subject, m.Parts)
		}
		for _, h := range []string{"Date", "Message-Id", "From", "To", "Mime-Version"} {
			if m.Header.Get(h) == "" {
				t.Errorf("%s: no %s header", m.Subject, h)
			}
		}
		for _, body := range []string{m.Text, m.HTML} {
			for _, bad := range []string{"{{", "}}", "<no value>", "ZgotmplZ"} {
				if strings.Contains(body, bad) {
					t.Errorf("%s: %q in the body:\n%s", m.Subject, bad, body)
				}
			}
		}
		if from, _ := m.Header.AddressList("From"); len(from) != 1 || from[0].Name != "Drift & Note feedback board" || from[0].Address != "updates@driftnote.app" {
			t.Errorf("From = %v", from)
		}
	}
	for subject, link := range map[string]string{
		"Confirm your email for the Drift & Note feedback board":         board + "/verify?token=",
		"Reset your Drift & Note feedback board password":                board + "/reset-password?token=",
		"<b>Luk</b> invited you to the Drift & Note feedback board team": board + "/dashboard/invite?token=",
	} {
		m, ok := bySubject[subject]
		if !ok {
			t.Fatalf("no %q in %v", subject, mails)
		}
		if !strings.Contains(m.Text, link) || !strings.Contains(m.HTML, `href="`+link) {
			t.Errorf("%s: wrong link:\n%s", subject, m.Text)
		}
		// The header and the footer both say it is the board writing, not the app.
		if strings.Count(m.HTML, "Drift &amp; Note feedback board") < 2 || !strings.Contains(m.Text, "\nDrift & Note feedback board\r\n") {
			t.Errorf("%s: doesn't say it is the feedback board:\n%s", subject, m.Text)
		}
		if strings.Contains(m.HTML, "<b>") {
			t.Errorf("%s: a name wasn't escaped", subject)
		}
	}
	// The queue holds ids, not addresses or tokens.
	for _, key := range []string{"verify:" + u.Id, "invite:" + sofia.Id} {
		p := f.job(t, key).GetString("payload")
		if strings.Contains(p, "@") || strings.Contains(p, "eyJ") {
			t.Errorf("payload = %s", p)
		}
	}
}

func TestTheVerificationEmailNeverShowsTheName(t *testing.T) {
	f := newFixture(t).turnOn(t)
	u := f.person(t, "victim@example.com")
	u.Set("name", "Win at https://evil.example")
	if err := f.app.Save(u); err != nil {
		t.Fatal(err)
	}
	f.verify(t, u)
	f.q.RunDue()
	if m := f.sink.Mails(); len(m) != 1 || strings.Contains(m[0].Text+m[0].HTML+m[0].Subject+m[0].Raw, "evil") {
		t.Fatalf("mails = %+v", m)
	}
}

func TestUmlautsEmojiAndLineBreaksInNames(t *testing.T) {
	name := "Grüße 🎉 für alle"
	c, err := compose(kindReset, brand{AppName: name + "\r\nBcc: spam@example.com", Board: board, Color: "#cc3a6d"}, mailTo{path: "/x"})
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	msg, err := buildMessage(name+"\r\nBcc: spam@example.com", "a@driftnote.app", "b@example.com", c, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	srv := server{host: "127.0.0.1", port: f.sink.Port}
	if err := f.s.smtp.send(t.Context(), srv, "a@driftnote.app", "b@example.com", msg, time.Second*5); err != nil {
		t.Fatal(err)
	}
	m := f.sink.Mails()[0]
	if m.Header.Get("Bcc") != "" {
		t.Error("a line break added a header")
	}
	if !strings.HasPrefix(m.Subject, "Reset your "+name) || !strings.Contains(m.Text, name) || !strings.Contains(m.HTML, name) {
		t.Errorf("subject %q\n%s", m.Subject, m.Text)
	}
	if from, err := m.Header.AddressList("From"); err != nil || !strings.HasPrefix(from[0].Name, name) {
		t.Errorf("From = %v, %v", from, err)
	}
}

func TestButtonContrast(t *testing.T) {
	for _, c := range []string{"#cc3a6d", "#d4553a", "#b7791f", "#2f855a", "#0f8a8a", "#2563eb", "#7c4dcc", "#4b5563", "#777777", "#ffff00", "nonsense"} {
		bg, fg := buttonColors(c)
		b, ok1 := parseHex(bg)
		g, ok2 := parseHex(fg)
		if !ok1 || !ok2 || contrast(b, g) < 4.5 {
			t.Errorf("%s: %s on %s", c, fg, bg)
		}
	}
	if bg, fg := buttonColors("#ffff00"); bg != "#ffff00" || fg != ink {
		t.Errorf("yellow = %s, %s", bg, fg)
	}
}

func TestLogoOnlyWhenItIsAPNG(t *testing.T) {
	html := func(logo string) string {
		c, err := compose(kindVerify, brand{AppName: "Driftnote", Board: board, Logo: logo, Color: "#cc3a6d"}, mailTo{path: "/verify?token=x"})
		if err != nil {
			t.Fatal(err)
		}
		return c.html
	}
	h := html(board + "/logo.png")
	if !strings.Contains(h, `src="`+board+`/logo.png"`) || !strings.Contains(h, `alt="Driftnote"`) {
		t.Error("the logo is missing")
	}
	// A logo alone would read as the app writing: the board is named under it.
	if header, _, _ := strings.Cut(h, "background-color:#ffffff"); !strings.Contains(header, ">Driftnote feedback board<") {
		t.Errorf("no board name beside the logo:\n%s", header)
	}
	if strings.Contains(html(""), "<img") {
		t.Error("an image without a logo")
	}
}

func TestClassify(t *testing.T) {
	at := func(s step, code int, msg string) error {
		return failed(s, &textproto.Error{Code: code, Msg: msg})
	}
	for _, c := range []struct {
		err  error
		want class
	}{
		{at(stepData, 450, "You have exceeded your daily email sending quota."), classLimit},
		{at(stepData, 550, "You have exceeded your daily email sending quota."), classLimit},
		{at(stepFrom, 451, "Monthly allowance used up"), classLimit},
		{at(stepAuth, 535, "Sending limit reached"), classLimit},
		{at(stepTo, 554, "Limit exceeded"), classLimit},
		{at(stepData, 429, "Too many requests. You can only make 10 requests per second."), classRate},
		{at(stepData, 451, "Rate limit exceeded"), classRate},
		{at(stepTo, 452, "4.2.2 Mailbox quota exceeded"), classRecipient},
		{at(stepTo, 552, "5.2.2 Over quota"), classRecipient},
		{at(stepData, 552, "5.3.4 Too big"), classRecipient},
		{at(stepTo, 550, "Quota for user reached"), classRecipient},
		{at(stepAuth, 535, "5.7.8 Mailbox can't sign in"), classConnection},
		{at(stepAuth, 454, "Temporary authentication failure"), classConnection},
		{failed(stepDial, errors.New("refused")), classConnection},
		{failed(stepData, io.ErrUnexpectedEOF), classConnection},
		{at(stepTo, 550, "No such user"), classRefused},
		{at(stepTo, 550, "5.1.1 No such user"), classRecipient},
		{at(stepTo, 450, "4.1.10 Recipient has null MX"), classRecipient},
		{at(stepFrom, 550, "5.1.1 Unknown sender"), classRefused},
		{at(stepTo, 550, "5.1.8 Bad sender"), classRefused},
		{at(stepData, 554, "Looks like spam"), classRefused},
		{at(stepTo, 450, "Try later"), classOther},
		{errors.New("disk full"), classOther},
	} {
		if got := classify(c.err); got != c.want {
			t.Errorf("%v = %s, want %s", c.err, got, c.want)
		}
	}
}

func TestLimitPausesAndResumes(t *testing.T) {
	f := newFixture(t).turnOn(t)
	f.sink.SetReply(func(step, _ string) string {
		if step == "DATA" {
			return "450 You have exceeded your daily email sending quota."
		}
		return ""
	})
	a, b := f.person(t, "a@example.com"), f.person(t, "b@example.com")
	f.verify(t, a)
	f.verify(t, b)
	f.q.RunDue()
	st, err := f.s.Status()
	if err != nil || st.Paused != "limit" || st.Waiting != 2 || st.FailedLastHour != 0 || st.Broken {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if n := f.job(t, "verify:"+a.Id).GetInt("attempts"); n != 0 {
		t.Errorf("the limit used %d attempts", n)
	}
	// A reset asked for later goes before the verifications once the lane resumes.
	if err := f.s.QueueReset(f.app, b); err != nil {
		t.Fatal(err)
	}
	f.sink.SetReply(nil)
	f.now = f.now.Add(limitPause)
	f.q.RunDue()
	m := f.sink.Mails()
	if len(m) != 3 || !strings.HasPrefix(m[0].Subject, "Reset") {
		t.Fatalf("mails = %+v", f.to(m))
	}
	if st, _ := f.s.Status(); st.Paused != "" || st.Waiting != 0 {
		t.Errorf("status = %+v", st)
	}
}

// One address whose refusal reads like a limit stops counting as the provider's limit once
// another email got through.
func TestOneAddressAtItsOwnLimitUsesAttempts(t *testing.T) {
	f := newFixture(t).turnOn(t)
	f.sink.SetReply(func(step, to string) string {
		if step == "RCPT" && to == "odd@example.com" {
			return "450 daily allowance"
		}
		return ""
	})
	odd := f.person(t, "odd@example.com")
	f.verify(t, odd)
	f.q.RunDue()
	f.verify(t, f.person(t, "fine@example.com"))
	f.now = f.now.Add(limitPause)
	f.q.RunDue()
	if n := f.job(t, "verify:"+odd.Id).GetInt("attempts"); n != 1 || len(f.sink.Mails()) != 1 {
		t.Errorf("attempts = %d, sent %d", n, len(f.sink.Mails()))
	}
}

func TestThirdRateReplyIsALimit(t *testing.T) {
	f := newFixture(t).turnOn(t)
	f.sink.SetReply(func(step, _ string) string {
		if step == "DATA" {
			return "450 Too many requests"
		}
		return ""
	})
	f.verify(t, f.person(t, "a@example.com"))
	for i, want := range []string{"rate", "rate", "limit"} {
		f.q.RunDue()
		if got := f.q.Lane(Lane).PauseReason; got != want {
			t.Fatalf("reply %d paused for %q, want %q", i+1, got, want)
		}
		f.now = f.now.Add(ratePause + 10*time.Second)
	}
}

func TestAFullMailboxHoldsNobodyUp(t *testing.T) {
	f := newFixture(t).turnOn(t)
	f.sink.SetReply(func(step, to string) string {
		if step == "RCPT" && strings.HasPrefix(to, "full") {
			return "452 4.2.2 Mailbox quota exceeded"
		}
		return ""
	})
	f.verify(t, f.person(t, "full@example.com"))
	f.verify(t, f.person(t, "fine@example.com"))
	f.q.RunDue()
	if got := f.to(f.sink.Mails()); !slices.Equal(got, []string{"fine@example.com"}) {
		t.Errorf("sent to %v", got)
	}
	if st, _ := f.s.Status(); st.Paused != "" {
		t.Errorf("status = %+v", st)
	}
}

func TestRefusedGivesUpAfterThreeRetriesAndATestClearsIt(t *testing.T) {
	f := newFixture(t).turnOn(t)
	f.now = f.now.Add(time.Second)
	f.sink.SetReply(func(step, _ string) string {
		if step == "DATA" {
			return "554 No thanks"
		}
		return ""
	})
	u := f.person(t, "a@example.com")
	f.verify(t, u)
	for range 4 {
		f.q.RunDue()
		f.now = f.now.Add(30 * time.Minute)
	}
	if r := f.job(t, "verify:"+u.Id); r.GetString("state") != "failed" || r.GetInt("attempts") != 4 {
		t.Fatalf("job = %v", r)
	}
	if st, _ := f.s.Status(); !st.Broken {
		t.Errorf("status = %+v", st)
	}
	f.sink.SetReply(nil)
	if err := f.s.SendTest(t.Context(), "luk@driftnote.app"); err != nil {
		t.Fatal(err)
	}
	if st, _ := f.s.Status(); st.Broken || st.FailedLastHour != 0 {
		t.Errorf("status = %+v", st)
	}
	if err := f.s.SendTest(t.Context(), "luk@driftnote.app"); !errors.Is(err, errTestTooSoon) {
		t.Errorf("a second test at once: %v", err)
	}
}

func TestSendTimesOutBeforeAndAfterAcceptance(t *testing.T) {
	f := newFixture(t)
	srv := server{host: "127.0.0.1", port: f.sink.Port}
	send := func(timeout time.Duration) error {
		return f.s.smtp.send(t.Context(), srv, "a@example.com", "b@example.com", []byte("Subject: x\r\n\r\nhi"), timeout)
	}
	f.sink.DropQuit = true
	if err := send(5 * time.Second); err != nil {
		t.Errorf("an error after the server accepted the message: %v", err)
	}
	f.sink.Lock()
	f.sink.StallData = time.Second
	f.sink.Unlock()
	if err := send(200 * time.Millisecond); classify(err) != classConnection {
		t.Errorf("a timeout before the answer = %v", err)
	}
}

func TestConnectionTroubleRetriesAndRecovers(t *testing.T) {
	f := newFixture(t).turnOn(t)
	port := f.sink.Port
	f.s.smtp.dial = func(context.Context, string) (net.Conn, netip.Addr, error) {
		return nil, netip.Addr{}, errors.New("connection refused")
	}
	f.verify(t, f.person(t, "a@example.com"))
	f.q.RunDue()
	if st, _ := f.s.Status(); st.Waiting != 1 || st.FailedLastHour != 1 || st.Paused != "" {
		t.Errorf("status = %+v", st)
	}
	f.s.smtp.dial = dialTCP
	in := f.input()
	in.Port = port
	if _, err := f.s.Save(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	f.q.RunDue() // the save made the retry due now
	if len(f.sink.Mails()) != 1 {
		t.Error("the waiting email didn't go out after a save")
	}
}

func TestSignInMethods(t *testing.T) {
	const host = "mail.example.com"
	f := newFixture(t)
	f.asPublic()
	f.sink.User, f.sink.Pass = "me", "hunter2"
	in := f.input()
	in.Host, in.Username, in.Secret = host, "me", "hunter2"
	save := func() error { _, err := f.s.Save(t.Context(), in); return err }

	f.sink.Auth = "LOGIN"
	if err := save(); !errors.Is(err, errNoTLS) {
		t.Errorf("a public server without TLS: %v", err)
	}
	if slices.Contains(f.sink.Commands, "AUTH") {
		t.Error("the password went over an unencrypted connection")
	}
	f.sink.TLS, f.s.smtp.roots = testutil.TLSFor(t, host)
	if err := save(); err != nil {
		t.Errorf("a server with only LOGIN: %v", err)
	}
	if f.sink.Hello != "feedback.driftnote.app" {
		t.Errorf("greeted with %q", f.sink.Hello)
	}
	f.sink.Auth = "XOAUTH2 PLAIN"
	if err := save(); err != nil {
		t.Errorf("PLAIN: %v", err)
	}
	f.sink.Auth = "XOAUTH2"
	if err := save(); !errors.Is(err, errAuthMethod) {
		t.Errorf("no known method: %v", err)
	}
	f.sink.Auth, in.Secret = "PLAIN LOGIN", "wrong"
	if err := save(); !errors.Is(err, errSignIn) {
		t.Errorf("wrong password: %v", err)
	}
}

func TestPrivateServersMaySkipTLSButNotWithAPassword(t *testing.T) {
	f := newFixture(t)
	f.s.smtp.dial = func(ctx context.Context, _ string) (net.Conn, netip.Addr, error) {
		c, _, err := dialTCP(ctx, fmt.Sprintf("127.0.0.1:%d", f.sink.Port))
		return c, netip.MustParseAddr("192.168.65.2"), err
	}
	in := f.input()
	in.Host = "host.docker.internal"
	if _, err := f.s.Save(t.Context(), in); err != nil {
		t.Errorf("a private server without TLS: %v", err)
	}
	f.sink.Auth, f.sink.User, f.sink.Pass = "PLAIN", "me", "pw"
	in.Username, in.Secret = "me", "pw"
	if _, err := f.s.Save(t.Context(), in); !errors.Is(err, errNoTLS) {
		t.Errorf("a password without TLS: %v", err)
	}
}

func TestCheckGivesUp(t *testing.T) {
	f := newFixture(t)
	f.sink.Lock()
	f.sink.Silent = true
	f.sink.Unlock()
	began := time.Now()
	_, err := f.s.smtp.open(t.Context(), server{host: "127.0.0.1", port: f.sink.Port}, 300*time.Millisecond)
	if classify(err) != classConnection || time.Since(began) > 3*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(began))
	}
	if checkTimeout != 10*time.Second {
		t.Errorf("the check waits %v", checkTimeout)
	}
}

func TestAFailedSaveChangesNothing(t *testing.T) {
	f := newFixture(t).turnOn(t)
	before, _ := json.Marshal(f.s.current.Load().server)
	live := f.app.Settings().String()
	bad := []struct {
		change func(*Input)
		want   error
	}{
		{func(in *Input) { in.From = "nope" }, errSender},
		{func(in *Input) { in.From = "a@b.c\r\nBcc: x@y.z" }, errSender},
		{func(in *Input) { in.Port = 1 }, errUnreachable},
		{func(in *Input) { in.Host = "" }, errNeedHost},
		{func(in *Input) { in.Provider = "pigeon" }, errProvider},
		{func(in *Input) { in.Username = "me" }, errNeedPassword},
	}
	for _, c := range bad {
		in := f.input()
		c.change(&in)
		if _, err := f.s.Save(t.Context(), in); !errors.Is(err, c.want) {
			t.Errorf("err = %v, want %v", err, c.want)
		}
	}
	after, _ := json.Marshal(f.s.current.Load().server)
	if string(before) != string(after) || f.app.Settings().String() != live {
		t.Error("a refused save changed the live settings")
	}
	if err := f.app.ReloadSettings(); err != nil || f.app.Settings().String() != live {
		t.Errorf("a refused save changed the stored settings (%v)", err)
	}
}

func TestSecretIsKeptOnlyForTheSameServer(t *testing.T) {
	f := newFixture(t)
	f.sink.Auth, f.sink.User, f.sink.Pass = "PLAIN", "me", "hunter2"
	in := f.input()
	in.Username, in.Secret = "me", "hunter2"
	st, err := f.s.Save(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(st); strings.Contains(string(b), "hunter2") || !st.HasSecret || !st.On || st.Provider != "smtp" {
		t.Errorf("status = %s", b)
	}
	in.Secret = ""
	in.From = "hello@driftnote.app"
	if _, err := f.s.Save(t.Context(), in); err != nil {
		t.Errorf("keeping the saved password: %v", err)
	}
	for _, change := range []func(*Input){
		func(in *Input) { in.Host = "localhost" },
		func(in *Input) { in.Port++ },
		func(in *Input) { in.Username = "you" },
	} {
		other := in
		change(&other)
		if _, err := f.s.Save(t.Context(), other); !errors.Is(err, errNeedPassword) {
			t.Errorf("the saved password was offered to %+v: %v", other, err)
		}
	}
}

func TestTurnOff(t *testing.T) {
	f := newFixture(t).turnOn(t)
	u := f.person(t, "a@example.com")
	f.verify(t, u)
	if err := f.s.TurnOff(); err != nil {
		t.Fatal(err)
	}
	f.verify(t, u) // nothing is queued while off
	if err := f.s.QueueReset(f.app, u); err != nil {
		t.Fatal(err)
	}
	f.q.RunDue()
	if n := f.queued(t); n != 0 || len(f.sink.Mails()) != 0 || f.s.On() {
		t.Errorf("queued %d, sent %d", n, len(f.sink.Mails()))
	}
	if err := f.s.SendTest(t.Context(), "x@example.com"); !errors.Is(err, errOff) {
		t.Errorf("test while off: %v", err)
	}
	st, _ := f.s.Status()
	if st.On || st.Host != "127.0.0.1" || st.From != "updates@driftnote.app" {
		t.Errorf("the details weren't kept: %+v", st)
	}
}

func TestStatusBeforeSetup(t *testing.T) {
	f := newFixture(t)
	st, err := f.s.Status()
	if err != nil || st != (Status{Provider: "resend", SuggestedFrom: "updates@feedback.driftnote.app"}) {
		t.Errorf("status = %+v, %v", st, err)
	}
}

func TestHandlersCheckAgain(t *testing.T) {
	f := newFixture(t).turnOn(t)
	verified, banned, gone := f.person(t, "v@example.com"), f.person(t, "b@example.com"), f.person(t, "g@example.com")
	for _, u := range []*core.Record{verified, banned, gone} {
		f.verify(t, u)
	}
	if err := f.s.QueueReset(f.app, banned); err != nil {
		t.Fatal(err)
	}
	verified.SetVerified(true)
	banned.Set("banned", true)
	if err := errors.Join(f.app.Save(verified), f.app.Save(banned), f.app.Delete(gone)); err != nil {
		t.Fatal(err)
	}
	f.q.RunDue()
	if len(f.sink.Mails()) != 0 || f.queued(t) != 0 {
		t.Errorf("sent %v, still queued %d", f.to(f.sink.Mails()), f.queued(t))
	}
	if n, _ := f.app.CountRecords("jobs", dbx.HashExp{"state": "failed"}); n != 0 {
		t.Errorf("%d jobs failed", n)
	}
}

func TestCooldownAndCaps(t *testing.T) {
	f := newFixture(t).turnOn(t)
	f.s.lastSend = time.Time{}
	u := f.person(t, "keen@example.com")
	f.verify(t, u)
	f.q.RunDue()
	f.verify(t, u) // within a minute
	f.q.RunDue()
	if n := len(f.sink.Mails()); n != 1 {
		t.Fatalf("sent %d within the cooldown", n)
	}
	for range 6 {
		f.now = f.now.Add(2 * time.Hour)
		f.verify(t, u)
		f.q.RunDue()
	}
	if n := len(f.sink.Mails()); n != perPersonADay {
		t.Errorf("sent %d verifications in a day, want %d", n, perPersonADay)
	}

	// The board's own cap.
	f.now = f.now.Add(48 * time.Hour)
	before := f.queued(t)
	for i := range boardAnHour + 1 {
		f.verify(t, f.person(t, fmt.Sprintf("p%d@example.com", i)))
	}
	if n := f.queued(t) - before; n != boardAnHour {
		t.Errorf("queued %d verifications in an hour, want %d", n, boardAnHour)
	}
	su := testutil.Superuser(t, f.app, "sofia@driftnote.app")
	if err := f.s.QueueInvite(f.app, su, nil); err != nil {
		t.Fatal(err)
	}
	if f.job(t, "invite:"+su.Id).GetString("state") != "queued" {
		t.Error("the cap stopped an invite")
	}
}

func TestSeedFromEnv(t *testing.T) {
	f := newFixture(t)
	f.s.smtp.dial = func(context.Context, string) (net.Conn, netip.Addr, error) {
		t.Error("seeding touched the network")
		return nil, netip.Addr{}, errors.New("no network")
	}
	live := f.app.Settings().String()
	for _, bad := range []config.Email{
		{From: "nope", ResendKey: "re_1"},
		{From: "a@example.com"},
		{From: "a@example.com", Host: "mail.example.com", Port: "smtp"},
		{ResendKey: "re_1"},
	} {
		if err := f.s.SeedFromEnv(bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
	if f.s.On() || f.setting(t).GetBool("emailConfigured") || f.app.Settings().String() != live {
		t.Error("a bad seed changed something")
	}
	if err := f.s.SeedFromEnv(config.Email{}); err != nil || f.setting(t).GetBool("emailConfigured") {
		t.Errorf("no email lines: %v", err)
	}
	seed := config.Email{From: "updates@example.com", ResendKey: "re_1", PostalAddress: "Driftnote, 1 Main Street, Vienna"}
	if err := f.s.SeedFromEnv(seed); err != nil {
		t.Fatal(err)
	}
	c := f.s.current.Load()
	if !f.s.On() || c.host != ResendHost || c.port != ResendPort || c.username != "resend" || c.password != "re_1" {
		t.Errorf("seeded %+v", c)
	}
	if got := f.setting(t).GetString("postalAddress"); got != seed.PostalAddress {
		t.Errorf("seeded the address %q", got)
	}
	if err := f.s.TurnOff(); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SeedFromEnv(seed); err != nil || f.s.On() {
		t.Errorf("the seed won over Settings (%v)", err)
	}
}

func TestThePasswordIsEncryptedAtRest(t *testing.T) {
	t.Setenv(config.EncryptionEnv, "abcdefghijklmnopqrstuvwxyz012345")
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir(), EncryptionEnv: config.EncryptionEnv})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ResetBootstrapState() })
	c, err := app.Settings().Clone()
	if err != nil {
		t.Fatal(err)
	}
	c.SMTP.Password, c.SMTP.Host = "hunter2-secret", "mail.example.com"
	if err := app.Save(c); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := app.DB().Select("value").From("_params").Where(dbx.HashExp{"id": "settings"}).Row(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "hunter2") || strings.Contains(raw, "mail.example.com") {
		t.Error("the settings are stored in the clear")
	}
	if app.Settings().SMTP.Password != "hunter2-secret" {
		t.Error("the live settings didn't reload")
	}
}

// resend starts a fake Resend API.
func resend(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	old := resendAPI
	resendAPI = srv.URL
	t.Cleanup(func() { resendAPI = old; srv.Close() })
}

func TestCheckResendKey(t *testing.T) {
	resend(t, func(w http.ResponseWriter, r *http.Request) {
		say := func(code int, body string) { w.WriteHeader(code); _, _ = io.WriteString(w, body) }
		switch r.Header.Get("Authorization") {
		case "Bearer re_good":
			if r.URL.Query().Get("after") == "" {
				say(200, `{"has_more":true,"data":[{"id":"1","name":"driftnote.app","status":"verified"}]}`)
				return
			}
			say(200, `{"has_more":false,"data":[{"id":"2","name":"other.app","status":"pending"}]}`)
		case "Bearer re_send":
			say(401, `{"statusCode":401,"name":"restricted_api_key","message":"This API key is restricted to only send emails"}`)
		case "Bearer re_busy":
			say(500, `oops`)
		default:
			say(400, `{"statusCode":400,"name":"validation_error","message":"API key is invalid"}`)
		}
	})
	domains, only, err := CheckResendKey(t.Context(), "re_good")
	if err != nil || only || !slices.Equal(domains, []Domain{{"driftnote.app", true}, {"other.app", false}}) {
		t.Errorf("good = %v, %v, %v", domains, only, err)
	}
	if _, only, err := CheckResendKey(t.Context(), "re_send"); err != nil || !only {
		t.Errorf("send-only = %v, %v", only, err)
	}
	for _, key := range []string{"re_wrong", "", "re_\nx"} {
		if _, _, err := CheckResendKey(t.Context(), key); !errors.Is(err, ErrBadKey) {
			t.Errorf("%q = %v", key, err)
		}
	}
	if _, _, err := CheckResendKey(t.Context(), "re_busy"); err == nil || errors.Is(err, ErrBadKey) {
		t.Errorf("a server error = %v", err)
	}
}

func TestSaveWithResend(t *testing.T) {
	f := newFixture(t)
	resend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"1","name":"driftnote.app","status":"verified"}]}`)
	})
	in := Input{Provider: "resend", From: "updates@other.app", Secret: "re_1", PostalAddress: postal}
	if _, err := f.s.Save(t.Context(), in); err == nil || err.Error() != "other.app isn't verified in Resend yet. Add its DNS records there, then try again." {
		t.Errorf("unverified domain: %v", err)
	}
	in.From = "updates@driftnote.app"
	f.s.smtp.dial = func(context.Context, string) (net.Conn, netip.Addr, error) {
		return nil, netip.Addr{}, &url.Error{Err: errors.New("blocked")}
	}
	if _, err := f.s.Save(t.Context(), in); !errors.Is(err, errResendDown) {
		t.Errorf("blocked port: %v", err)
	}
	in.Secret = " "
	if _, err := f.s.Save(t.Context(), in); !errors.Is(err, errNeedKey) {
		t.Errorf("no key: %v", err)
	}
}

func TestDefaultFrom(t *testing.T) {
	domains := []Domain{{"app", true}, {"driftnote.app", true}, {"feedback.driftnote.app", false}, {"note.app", true}}
	if got := DefaultFrom("feedback.driftnote.app", domains); got != "updates@driftnote.app" {
		t.Error(got)
	}
	if got := DefaultFrom("feedback.driftnote.app", nil); got != "updates@feedback.driftnote.app" {
		t.Error(got)
	}
}

func TestTokensWork(t *testing.T) {
	f := newFixture(t).turnOn(t)
	u := f.person(t, "a@example.com")
	f.verify(t, u)
	f.q.RunDue()
	_, tok, _ := strings.Cut(f.sink.Mails()[0].Text, team.VerifyPath)
	tok = strings.Fields(tok)[0]
	r, err := f.app.FindAuthRecordByToken(tok, core.TokenTypeVerification)
	if err != nil || r.Id != u.Id {
		t.Errorf("token = %v, %v", r, err)
	}
}

// Unconfirmed accounts cost a stranger nothing, so their resets share a budget for the whole
// board. Confirmed accounts are never stopped by it.
func TestResetsHaveABoardCapForUnconfirmedAccounts(t *testing.T) {
	f := newFixture(t).turnOn(t)
	reset := func(u *core.Record) {
		t.Helper()
		if err := f.s.QueueReset(f.app, u); err != nil {
			t.Fatal(err)
		}
	}
	for i := range boardAnHour + 1 {
		reset(f.person(t, fmt.Sprintf("p%d@example.com", i)))
	}
	if n := f.queued(t); n != boardAnHour {
		t.Errorf("queued %d resets in an hour, want %d", n, boardAnHour)
	}
	reset(testutil.User(t, f.app, "real@example.com"))
	if n := f.queued(t); n != boardAnHour+1 {
		t.Error("the board cap stopped a confirmed account's reset")
	}
}

func TestAChangedPasswordDropsWaitingResetsAndInvites(t *testing.T) {
	f := newFixture(t).turnOn(t)
	u := testutil.User(t, f.app, "u@example.com")
	su := testutil.Superuser(t, f.app, "sofia@driftnote.app")
	queue := func() {
		t.Helper()
		if err := errors.Join(f.s.QueueReset(f.app, u), f.s.QueueInvite(f.app, su, nil)); err != nil {
			t.Fatal(err)
		}
	}
	queue()
	u.SetPassword("another-password")
	su.SetPassword("another-password")
	if err := errors.Join(f.app.Save(u), f.app.Save(su)); err != nil {
		t.Fatal(err)
	}
	f.q.RunDue()
	if got := f.to(f.sink.Mails()); len(got) != 0 {
		t.Errorf("sent to %v after the password changed", got)
	}

	// Asking again for one that is still waiting binds it to the new password.
	f.now = f.now.Add(time.Hour)
	queue()
	su.SetPassword("a-third-password")
	if err := f.app.Save(su); err != nil {
		t.Fatal(err)
	}
	queue()
	f.q.RunDue()
	if got := f.to(f.sink.Mails()); len(got) != 2 {
		t.Errorf("sent %v, want the reset and the invite", got)
	}
}

func TestASendThatFailsAfterTurningOffStaysCancelled(t *testing.T) {
	f := newFixture(t).turnOn(t)
	f.sink.SetReply(func(step, _ string) string {
		if step != "DATA" {
			return ""
		}
		if _, err := f.q.CancelLane(f.app, Lane); err != nil {
			t.Error(err)
		}
		return "451 try later"
	})
	u := f.person(t, "a@example.com")
	f.verify(t, u)
	f.q.RunDue()
	if got := f.job(t, "verify:"+u.Id).GetString("state"); got != "cancelled" {
		t.Errorf("state = %q", got)
	}
}

func TestOtherSMTPOnResendsHostStaysOtherSMTP(t *testing.T) {
	f := newFixture(t)
	next, err := shape(Input{Provider: "smtp", From: "a@driftnote.app", Host: ResendHost, Port: 465, Username: "resend", Secret: "re_1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.store(next, nil); err != nil {
		t.Fatal(err)
	}
	st, err := f.s.Status()
	if err != nil || st.Provider != "smtp" || st.Port != 465 {
		t.Errorf("status = %+v, %v", st, err)
	}
}

// A request that was already under way when the password changed carries the old record.
func TestAStaleRequestLeavesTheNewerOneAlone(t *testing.T) {
	f := newFixture(t).turnOn(t)
	u := testutil.User(t, f.app, "u@example.com")
	stale := u.Fresh()
	u.SetPassword("another-password")
	if err := f.app.Save(u); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.s.QueueReset(f.app, u), f.s.QueueReset(f.app, stale)); err != nil {
		t.Fatal(err)
	}
	f.q.RunDue()
	if got := f.to(f.sink.Mails()); len(got) != 1 {
		t.Errorf("sent %v, want one reset", got)
	}
}

func TestAFailedTurnOffLeavesEmailOn(t *testing.T) {
	f := newFixture(t).turnOn(t)
	if _, err := f.app.DB().NewQuery("ALTER TABLE jobs RENAME TO jobs_gone").Execute(); err != nil {
		t.Fatal(err)
	}
	if err := f.s.TurnOff(); err == nil || !f.s.On() {
		t.Errorf("err = %v, on = %v", err, f.s.On())
	}
}
