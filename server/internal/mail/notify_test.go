package mail

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/jobs"
	"github.com/hacker4ofakind/lort/server/internal/testutil"
)

func create(t *testing.T, app core.App, collection string, data map[string]any) *core.Record {
	t.Helper()
	c, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		t.Fatal(err)
	}
	r := core.NewRecord(c)
	for k, v := range data {
		r.Set(k, v)
	}
	if err := app.Save(r); err != nil {
		t.Fatal(err)
	}
	return r
}

// world is a board with a request Ana suggested and Ben voted for, a published post that lists it
// and a reply by Luk from the team.
type world struct {
	*fixture
	board, ana, ben, luk, req, post, comment *core.Record
}

func newWorld(t *testing.T) *world {
	f := newFixture(t).turnOn(t)
	f.set(t, "appName", "Driftnote")
	w := &world{fixture: f, board: testutil.Board(t, f.app, "Features", true, false),
		ana: testutil.User(t, f.app, "ana@example.com"), ben: testutil.User(t, f.app, "ben@example.com"), luk: testutil.User(t, f.app, "luk@example.com")}
	f.update(t, w.luk, dbx.Params{"isAdmin": true, "name": "Luk"})
	w.req = w.request(t, "Dark mode")
	w.post = create(t, f.app, "changelogs", map[string]any{"title": "Faster everything", "slug": "faster", "body": "Hello **there**", "excerpt": "Hello there",
		"state": "published", "requests": []string{w.req.Id}})
	w.comment = create(t, f.app, "comments", map[string]any{"request": w.req.Id, "author": w.luk.Id, "body": "On it.\nNext week."})
	return w
}

func (w *world) request(t *testing.T, title string) *core.Record {
	t.Helper()
	r := testutil.Request(t, w.app, w.board, w.ana, title, "completed", 0)
	w.vote(t, r, w.ben)
	return r
}

// queue queues one notification with its notices, the way the notifiers do.
func (w *world) queue(t *testing.T, kind string, p payload) string {
	t.Helper()
	id, err := w.q.Enqueue(w.app, jobs.Spec{Kind: kind, Payload: p, Priority: priorityShipped})
	if err != nil {
		t.Fatal(err)
	}
	if err := note(w.app, id, p.User, aboutRequest, p.Requests, w.now); err != nil {
		t.Fatal(err)
	}
	if p.Post != "" {
		if err := note(w.app, id, p.User, aboutPost, []string{p.Post}, w.now); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func (w *world) send(t *testing.T, kind string, p payload) testutil.Mail {
	t.Helper()
	before := len(w.sink.Mails())
	id := w.queue(t, kind, p)
	w.q.RunDue()
	m := w.sink.Mails()
	if len(m) != before+1 {
		r, _ := w.app.FindRecordById("jobs", id)
		t.Fatalf("%s sent %d emails: %s", kind, len(m)-before, r.GetString("lastError"))
	}
	if got := m[before].Header.Get("Message-Id"); got != "<"+id+"@driftnote.app>" {
		t.Errorf("Message-ID = %s", got)
	}
	return m[before]
}

func TestTheNotifications(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	second := w.request(t, "Offline mode")
	w.update(t, w.post, dbx.Params{"requests": `["` + w.req.Id + `","` + second.Id + `"]`})
	both := []string{w.req.Id, second.Id}
	for _, c := range []struct {
		name, kind, subject string
		p                   payload
		stop                Kind
		has                 []string
		button, link        string
	}{
		{"own", kindShipped, "“Dark mode” shipped · Driftnote feedback board", payload{User: w.ana.Id, Requests: both[:1]}, KindShipped,
			[]string{"You suggested this, and now it's done:", "Dark mode", "You got this because you suggested or voted for it."}, "See it on the board", "/feedback/" + w.req.Id},
		{"voted", kindShipped, "“Dark mode” shipped · Driftnote feedback board", payload{User: w.ben.Id, Requests: both[:1]}, KindShipped,
			[]string{"You voted for this, and now it's done:"}, "See it on the board", "/feedback/" + w.req.Id},
		{"several", kindShipped, "2 ideas you wanted shipped · Driftnote feedback board", payload{User: w.ben.Id, Requests: both}, KindShipped,
			[]string{"You wanted these, and now they're done:", "Dark mode", "Offline mode", "/feedback/" + second.Id}, "Go to the board", "/feedback"},
		{"post", kindChangelog, "Faster everything · Driftnote feedback board", payload{User: w.luk.Id, Post: w.post.Id}, KindChangelog,
			[]string{"Faster everything", "Hello", "You got this because you have an account on the Driftnote feedback board."}, "Read it on the board", "/changelog/faster"},
		{"post with one", kindChangelog, "Faster everything · Driftnote feedback board", payload{User: w.ben.Id, Post: w.post.Id, Requests: both[:1]}, KindChangelog,
			[]string{"You wanted this, and it's in this update:", "/feedback/" + w.req.Id, "Hello"}, "Read it on the board", "/changelog/faster"},
		{"post with two", kindChangelog, "Faster everything · Driftnote feedback board", payload{User: w.ana.Id, Post: w.post.Id, Requests: both}, KindChangelog,
			[]string{"You wanted these, and they're in this update:", "Offline mode"}, "Read it on the board", "/changelog/faster"},
		{"reply", kindReply, "Luk replied to “Dark mode” · Driftnote feedback board", payload{User: w.ana.Id, Comment: w.comment.Id}, KindReplies,
			[]string{"Luk from the team replied to “Dark mode”:", "On it.", "Next week.", "You got this because you suggested this or commented on it."}, "See the reply", "/feedback/" + w.req.Id},
	} {
		m := w.send(t, c.kind, c.p)
		if m.Subject != c.subject || !slices.Equal(m.Parts, []string{"text/plain", "text/html"}) {
			t.Errorf("%s: subject %q, parts %v", c.name, m.Subject, m.Parts)
		}
		u, _ := w.app.FindRecordById("users", c.p.User)
		token := u.GetString("unsubscribeToken")
		stop, all := board+"/unsubscribe?token="+token+"&kind="+string(c.stop), board+"/unsubscribe?token="+token+"&kind=all"
		for _, s := range append(c.has, c.button+": "+board+c.link, "Unsubscribe from these emails: "+stop, "Unsubscribe from all emails: "+all, postal) {
			if !strings.Contains(strings.ReplaceAll(m.Text, "\r\n", "\n"), s) {
				t.Errorf("%s: no %q in the text:\n%s", c.name, s, m.Text)
			}
		}
		html := strings.NewReplacer("&#39;", "'", "&amp;", "&").Replace(m.HTML)
		for _, s := range append(c.has, `href="`+board+c.link+`"`, `href="`+stop+`"`, `href="`+all+`"`, ">"+c.button+"<", strings.ReplaceAll(postal, "\n", "<br>")) {
			if !strings.Contains(html, s) {
				t.Errorf("%s: no %q in the HTML:\n%s", c.name, s, m.HTML)
			}
		}
		if got := m.Header.Get("List-Unsubscribe"); got != "<"+board+"/api/lort/unsubscribe?token="+token+"&kind="+string(c.stop)+">" {
			t.Errorf("%s: List-Unsubscribe = %s", c.name, got)
		}
		if got := m.Header.Get("List-Unsubscribe-Post"); got != "List-Unsubscribe=One-Click" {
			t.Errorf("%s: List-Unsubscribe-Post = %s", c.name, got)
		}
		if all := m.Text + m.HTML + m.Subject; strings.Contains(all, "Lort") || strings.Contains(all, "{{") || strings.Contains(all, "ZgotmplZ") || strings.Contains(all, "button doesn't work") {
			t.Errorf("%s: unwanted text:\n%s", c.name, m.Text)
		}
	}
	if !strings.Contains(w.send(t, kindReply, payload{User: w.ana.Id, Comment: w.comment.Id}).HTML, "On it.<br>Next week.") {
		t.Error("the reply lost its line break")
	}
	w.update(t, w.luk, dbx.Params{"name": ""})
	if m := w.send(t, kindReply, payload{User: w.ana.Id, Comment: w.comment.Id}); !strings.HasPrefix(m.Subject, "The team replied to “Dark mode”") || !strings.Contains(m.Text, "The team replied to “Dark mode”:") {
		t.Errorf("nameless reply: %q\n%s", m.Subject, m.Text)
	}

	w.verify(t, w.person(t, "new@example.com"))
	w.q.RunDue()
	mails := w.sink.Mails()
	if m := mails[len(mails)-1]; m.Header.Get("List-Unsubscribe") != "" || strings.Contains(strings.ToLower(m.Text+m.HTML), "unsubscribe") || strings.Contains(m.Text+m.HTML, "1 Main Street") {
		t.Errorf("an account email can be unsubscribed from:\n%s", m.Text)
	}
}

func TestPostMarkdown(t *testing.T) {
	t.Parallel()
	md := strings.Join([]string{
		"## Big", "### Small", "A **bold** *soft* ~~gone~~ `code` [board](/feedback/x) [docs](https://docs.example) https://auto.example", "- one\n- two", "1. first",
		"- [x] done\n- [ ] not", "> quoted", "---", "| a | b |\n|---|---|\n| 1 | 2 |",
		"```html\n<img src=x onerror=y>\n</code></pre>\n```", "    <b>indented</b> </code>",
		"![shot](/api/files/changelogs/p1/a.png)", "![anim](/api/files/changelogs/p1/b.gif)", "![tracker](https://evil.example/p.png)",
		"[bad](javascript:alert(1))", "<script>alert(1)</script>", "inline <b onclick=x>html</b>",
	}, "\n\n")
	h, err := postHTML(md, board)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<h2 `, `<h3 `, `href="` + board + `/feedback/x"`, `href="https://docs.example"`, `href="https://auto.example"`, "☑ done", "☐ not",
		"&lt;img src=x onerror=y&gt;\n&lt;/code&gt;&lt;/pre&gt;", "&lt;b&gt;indented&lt;/b&gt; &lt;/code&gt;",
		`src="` + board + `/api/files/changelogs/p1/a.png?thumb=1600x0" alt="shot"`, `src="` + board + `/api/files/changelogs/p1/b.gif"`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("no %q in:\n%s", want, h)
		}
	}
	for _, bad := range []string{"evil.example", "javascript:", "<script", "onclick", "<b>", "raw HTML omitted", "<input", "<p ></p>"} {
		if strings.Contains(h, bad) {
			t.Errorf("%q in:\n%s", bad, h)
		}
	}
	for _, tag := range []string{"h2", "h3", "p", "ul", "ol", "li", "blockquote", "hr", "code", "pre", "table", "td", "th", "a", "img", "del"} {
		if strings.Contains(h, "<"+tag+">") || !strings.Contains(h, "<"+tag+" ") {
			t.Errorf("<%s> isn't there or has no style:\n%s", tag, h)
		}
	}
	txt := postText(md, board)
	if strings.Contains(txt, "![") || !strings.Contains(txt, "[board]("+board+"/feedback/x)") || !strings.Contains(txt, "## Big") {
		t.Errorf("text:\n%s", txt)
	}
}

func TestALongPostSendsItsExcerpt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.update(t, w.post, dbx.Params{"body": strings.Repeat("word ", 20000), "excerpt": "The short of it"})
	m := w.send(t, kindChangelog, payload{User: w.ben.Id, Post: w.post.Id})
	if len(m.HTML) > maxHTML || !strings.Contains(m.HTML, "The short of it") || !strings.Contains(m.HTML, "Unsubscribe from these emails") || !strings.Contains(m.HTML, "1 Main Street") || strings.Contains(m.HTML, "word word") || strings.Contains(m.Text, "word word") {
		t.Errorf("%d bytes of HTML:\n%.2000s", len(m.HTML), m.HTML)
	}
}

func TestTitlesAreHarmless(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.update(t, w.req, dbx.Params{"title": "<b>x</b>\r\nBcc: spam@example.com"})
	w.update(t, w.comment, dbx.Params{"body": "<i>hi</i>\n**not bold**"})
	for _, m := range []testutil.Mail{
		w.send(t, kindShipped, payload{User: w.ana.Id, Requests: []string{w.req.Id}}),
		w.send(t, kindChangelog, payload{User: w.ana.Id, Post: w.post.Id, Requests: []string{w.req.Id}}),
		w.send(t, kindReply, payload{User: w.ana.Id, Comment: w.comment.Id}),
	} {
		if m.Header.Get("Bcc") != "" || strings.Contains(m.HTML, "<b>") || strings.Contains(m.HTML, "<i>") || !strings.Contains(m.Text, "<b>x</b> Bcc: spam@example.com") {
			t.Errorf("%s:\n%s", m.Subject, m.Text)
		}
	}
}

// Anything can happen between queueing and sending.
func TestNotificationsCheckAgain(t *testing.T) {
	t.Parallel()
	shipped := func(w *world) (string, payload) {
		return kindShipped, payload{User: w.ben.Id, Requests: []string{w.req.Id}}
	}
	changelog := func(w *world) (string, payload) { return kindChangelog, payload{User: w.ben.Id, Post: w.post.Id} }
	reply := func(w *world) (string, payload) { return kindReply, payload{User: w.ana.Id, Comment: w.comment.Id} }
	for _, c := range []struct {
		name   string
		job    func(*world) (string, payload)
		change func(*testing.T, *world)
	}{
		{"opted out of shipped", shipped, func(t *testing.T, w *world) { w.update(t, w.ben, dbx.Params{"notify": `{"shipped":false}`}) }},
		{"opted out of changelog", changelog, func(t *testing.T, w *world) { w.update(t, w.ben, dbx.Params{"notify": `{"changelog":false}`}) }},
		{"opted out of replies", reply, func(t *testing.T, w *world) { w.update(t, w.ana, dbx.Params{"notify": `{"replies":false}`}) }},
		{"banned", shipped, func(t *testing.T, w *world) { w.update(t, w.ben, dbx.Params{"banned": true}) }},
		{"unverified", changelog, func(t *testing.T, w *world) { w.update(t, w.ben, dbx.Params{"verified": false}) }},
		{"account deleted", shipped, func(t *testing.T, w *world) {
			if err := w.app.Delete(w.ben); err != nil {
				t.Fatal(err)
			}
		}},
		{"reopened", shipped, func(t *testing.T, w *world) { w.update(t, w.req, dbx.Params{"status": "progress"}) }},
		{"hidden", shipped, func(t *testing.T, w *world) { w.update(t, w.req, dbx.Params{"visible": false}) }},
		{"unpublished", changelog, func(t *testing.T, w *world) { w.update(t, w.post, dbx.Params{"state": "draft"}) }},
		{"reply deleted", reply, func(t *testing.T, w *world) {
			if err := w.app.Delete(w.comment); err != nil {
				t.Fatal(err)
			}
		}},
		{"reply made internal", reply, func(t *testing.T, w *world) { w.update(t, w.comment, dbx.Params{"internal": true}) }},
		{"already told", shipped, func(t *testing.T, w *world) {
			if _, err := w.app.DB().Update("notices", dbx.Params{"sentAt": stamp(w.now)}, nil).Execute(); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			kind, p := c.job(w)
			id := w.queue(t, kind, p)
			c.change(t, w)
			w.q.RunDue()
			r, err := w.app.FindRecordById("jobs", id)
			if err != nil {
				t.Fatal(err)
			}
			if len(w.sink.Mails()) != 0 || r.GetString("state") != "done" || r.GetString("lastError") == "" {
				t.Errorf("sent %d, %s: %q", len(w.sink.Mails()), r.GetString("state"), r.GetString("lastError"))
			}
			if st, err := w.s.Status(); err != nil || st.Broken {
				t.Errorf("status = %+v, %v", st, err)
			}
		})
	}
}

func TestTheAuthorStillHearsAboutAHiddenRequest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.update(t, w.req, dbx.Params{"visible": false})
	w.send(t, kindShipped, payload{User: w.ana.Id, Requests: []string{w.req.Id}})
}

func TestReopenedRequestsLeaveTheList(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	b, c := w.request(t, "Offline mode"), w.request(t, "Sync")
	id := w.queue(t, kindShipped, payload{User: w.ben.Id, Requests: []string{w.req.Id, b.Id, c.Id}})
	w.update(t, w.req, dbx.Params{"status": "planned"})
	w.update(t, b, dbx.Params{"status": "planned"})
	w.q.RunDue()
	m := w.sink.Mails()
	if len(m) != 1 || !strings.HasPrefix(m[0].Subject, "“Sync” shipped") || strings.Contains(m[0].Text, "Offline") {
		t.Fatalf("mails = %+v", m)
	}
	// Only what the email named counts as told.
	var sent []string
	if err := w.app.DB().Select("subject").From("notices").Where(dbx.NewExp("sentAt != ''")).AndWhere(dbx.HashExp{"job": id}).Column(&sent); err != nil || !slices.Equal(sent, []string{c.Id}) {
		t.Errorf("marked %v, %v", sent, err)
	}
}

// A changelog email still goes out as the plain post when none of its requests hold up.
func TestAChangelogEmailLosesItsRequests(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.queue(t, kindChangelog, payload{User: w.ben.Id, Post: w.post.Id, Requests: []string{w.req.Id}})
	w.update(t, w.post, dbx.Params{"requests": "[]"}) // detached
	w.q.RunDue()
	if m := w.sink.Mails(); len(m) != 1 || strings.Contains(m[0].Text, "Dark mode") || !strings.Contains(m[0].Text, "Hello") {
		t.Fatalf("mails = %+v", m)
	}
}

func TestDeadAddressesDontRaiseTheAlarm(t *testing.T) {
	t.Parallel()
	for reply, tries := range map[string]int{"550 5.1.1 No such user": refusedTries, "450 4.2.2 Mailbox full": len(backoff) + 1} {
		w := newWorld(t)
		w.sink.SetReply(func(step, _ string) string {
			if step == "RCPT" {
				return reply
			}
			return ""
		})
		id := w.queue(t, kindShipped, payload{User: w.ben.Id, Requests: []string{w.req.Id}})
		for range tries {
			w.q.RunDue()
			w.now = w.now.Add(24 * time.Hour)
		}
		r, _ := w.app.FindRecordById("jobs", id)
		if r.GetString("state") != "failed" || r.GetInt("attempts") != tries {
			t.Errorf("%s: %s after %d tries", reply, r.GetString("state"), r.GetInt("attempts"))
		}
		if st, err := w.s.Status(); err != nil || st.Broken || st.FailedLastHour != 0 {
			t.Errorf("%s: %+v, %v", reply, st, err)
		}
	}
}

// A board set up before the address was asked for keeps its notifications until there is one.
func TestNotificationsWaitForAPostalAddress(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.set(t, "postalAddress", "")
	w.queue(t, kindShipped, payload{User: w.ana.Id, Requests: []string{w.req.Id}})
	w.verify(t, w.person(t, "new@example.com"))
	w.q.RunDue()
	w.q.RunDue()
	if m := w.sink.Mails(); len(m) != 1 || m[0].To != "new@example.com" {
		t.Fatalf("sent %v, want only the account email", w.to(m))
	}
	if st, err := w.s.Status(); err != nil || st.Paused != holdForAddress || st.Waiting != 1 || st.PostalAddress != "" || st.Broken {
		t.Errorf("status = %+v, %v", st, err)
	}

	in := w.input()
	in.PostalAddress = " \r\n "
	if _, err := w.s.Save(t.Context(), in); !errors.Is(err, errNeedAddress) {
		t.Errorf("no address: %v", err)
	}
	in.PostalAddress = strings.Repeat("ü", maxPostalAddress+1)
	if _, err := w.s.Save(t.Context(), in); !errors.Is(err, errLongAddress) {
		t.Errorf("a long address: %v", err)
	}
	in.PostalAddress = "  Drift <b>&</b> Note \r\n\r\n1  Main\tStreet\n"
	st, err := w.s.Save(t.Context(), in)
	if err != nil || st.PostalAddress != "Drift <b>&</b> Note\n1 Main Street" {
		t.Fatalf("saved %q, %v", st.PostalAddress, err)
	}
	w.q.RunDue()
	m := w.sink.Mails()
	if len(m) != 2 || !strings.Contains(m[1].HTML, "Drift &lt;b&gt;&amp;&lt;/b&gt; Note<br>1 Main Street") {
		t.Fatalf("the waiting email: %v", w.to(m))
	}
	if err := w.s.TurnOff(); err != nil {
		t.Fatal(err)
	}
	if st, err := w.s.Status(); err != nil || st.On || st.PostalAddress == "" {
		t.Errorf("turning email off lost the address: %+v, %v", st, err)
	}
}
