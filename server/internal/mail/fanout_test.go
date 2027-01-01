package mail

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/changelog"
	"github.com/hacker4ofakind/lort/server/internal/jobs"
	"github.com/hacker4ofakind/lort/server/internal/requests"
	"github.com/hacker4ofakind/lort/server/internal/status"
	"github.com/hacker4ofakind/lort/server/internal/testutil"
)

const day = 24 * time.Hour

// stage is a board with the real services around the emails, all on one clock. Ana suggests, Ben
// votes, Luk is the team.
type stage struct {
	*fixture
	t             *testing.T
	board         *core.Record
	ana, ben, luk *core.Record
	requests      *requests.Service
	posts         *changelog.Service
	seen          int // emails already looked at
}

func newStage(t *testing.T) *stage {
	f := newFixture(t).turnOn(t)
	f.set(t, "appName", "Driftnote")
	s := &stage{fixture: f, t: t, board: testutil.Board(t, f.app, "Features", true, false),
		ana: testutil.User(t, f.app, "ana@example.com"), ben: testutil.User(t, f.app, "ben@example.com"), luk: testutil.User(t, f.app, "luk@example.com")}
	f.update(t, s.luk, dbx.Params{"isAdmin": true, "name": "Luk"})
	f.app.OnRecordUpdate("requests").BindFunc(func(e *core.RecordEvent) error { // BindStatusTime on this clock
		if e.Record.GetString("status") != e.Record.Original().GetString("status") {
			e.Record.Set("statusChangedAt", f.now)
		}
		return e.Next()
	})
	s.requests = requests.New(f.app)
	s.posts = changelog.New(f.app)
	s.posts.Requests, s.posts.Now = s.requests, func() time.Time { return f.now }
	s.requests.Notifier, s.posts.Notifier = f.s, f.s
	changelog.Bind(f.app, s.posts)
	return s
}

func (s *stage) must(err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
}

// request is one Ana suggested and the others voted for, in progress.
func (s *stage) request(title string, voters ...*core.Record) *core.Record {
	s.t.Helper()
	r := testutil.Request(s.t, s.app, s.board, s.ana, title, "progress", 0)
	s.vote(s.t, r, voters...)
	return r
}

func (s *stage) complete(r *core.Record) int {
	s.t.Helper()
	ch, err := s.requests.SetStatus(r.Id, status.Complete, s.luk)
	s.must(err)
	return ch.People
}

// reopen takes a completed request back to In progress, by the roadmap.
func (s *stage) reopen(r *core.Record) {
	s.t.Helper()
	_, err := s.requests.MoveOnRoadmap(r.Id, status.Completed, status.Progress, s.luk)
	s.must(err)
}

func (s *stage) draft(title string, rs ...*core.Record) *core.Record {
	s.t.Helper()
	return create(s.t, s.app, "changelogs", map[string]any{"title": title, "body": "What's new.", "state": "draft", "completeAttached": true, "requests": sortedIDs(rs)})
}

func sortedIDs(rs []*core.Record) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, r.Id)
	}
	return out
}

func (s *stage) attach(p *core.Record, rs ...*core.Record) {
	s.t.Helper()
	p = s.reload(s.t, p)
	p.Set("requests", sortedIDs(rs))
	s.must(s.app.Save(p))
}

func (s *stage) publish(p *core.Record) int {
	s.t.Helper()
	res, err := s.posts.Publish(p.Id, s.luk)
	s.must(err)
	return res.People
}

func (s *stage) unpublish(p *core.Record) int {
	s.t.Helper()
	res, err := s.posts.Unpublish(p.Id)
	s.must(err)
	return res.Stopped
}

// after moves the clock and runs what is due, the fan-outs' emails included.
func (s *stage) after(d time.Duration) {
	s.now = s.now.Add(d)
	s.q.RunDue() // lanes run in alphabetical order: email, then notify
	s.q.RunDue()
}

// expect checks the emails since the last look, as "who: subject" without the board's name.
func (s *stage) expect(what string, want ...string) {
	s.t.Helper()
	var got []string
	mails := s.sink.Mails()
	for _, m := range mails[s.seen:] {
		who, _, _ := strings.Cut(m.To, "@")
		got = append(got, who+": "+strings.TrimSuffix(m.Subject, " · Driftnote feedback board"))
	}
	s.seen = len(mails)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		s.t.Errorf("%s: sent\n  %s\nwant\n  %s", what, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func (s *stage) lastTo(who string) string {
	mails := s.sink.Mails()
	for _, m := range slices.Backward(mails) {
		if strings.HasPrefix(m.To, who) {
			return m.Text
		}
	}
	return ""
}

func (s *stage) count(table string) int64 {
	s.t.Helper()
	n, err := s.app.CountRecords(table)
	s.must(err)
	return n
}

func TestCompletingTellsAuthorAndVoters(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	r := s.request("Dark mode", s.ana, s.ben, s.luk, s.person(t, "cleo@example.com"))
	if n := s.complete(r); n != 2 {
		t.Errorf("people = %d", n)
	}
	if n := s.queued(t); n != 2 {
		t.Errorf("queued %d", n)
	}
	s.after(60 * time.Second)
	s.expect("within the minute")
	s.after(5 * time.Second)
	s.expect("after it", "ana: “Dark mode” shipped", "ben: “Dark mode” shipped")

	r = s.request("Offline mode", s.ben)
	ch, err := s.requests.MoveOnRoadmap(r.Id, status.Progress, status.Completed, s.luk)
	if err != nil || ch.People != 2 {
		t.Errorf("from the roadmap: %+v, %v", ch, err)
	}
	s.after(shippedDelay)
	s.expect("from the roadmap", "ana: “Offline mode” shipped", "ben: “Offline mode” shipped")
}

func TestLeavingCompletedStopsTheEmails(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	undone, reopened, merged, again := s.request("Undone", s.ben), s.request("Reopened", s.ben), s.request("Merged", s.ben), s.request("Again", s.ben)
	for _, r := range []*core.Record{undone, reopened, merged, again} {
		s.complete(r)
	}
	undo := func(r *core.Record) {
		t.Helper()
		_, err := s.requests.UndoComplete(r.Id)
		s.must(err)
	}
	undo(undone)
	s.reopen(reopened)
	s.must(s.requests.Merge(merged.Id, undone.Id, s.luk))
	undo(again)
	if n := s.complete(again); n != 2 {
		t.Errorf("completing again tells %d", n)
	}
	s.after(shippedDelay)
	s.expect("only the one completed again", "ana: “Again” shipped", "ben: “Again” shipped")
}

func TestReopeningSoonTellsNobodyTwice(t *testing.T) {
	t.Parallel()
	const mail1, mail2 = "ana: “Dark mode” shipped", "ben: “Dark mode” shipped"
	for _, c := range []struct {
		name  string
		first func(s *stage, r *core.Record) // tells everyone
		again func(s *stage, r *core.Record)
		later []string // what a repeat 8 days on sends
	}{
		{"triage twice", func(s *stage, r *core.Record) { s.complete(r) }, func(s *stage, r *core.Record) { s.complete(r) }, []string{mail1, mail2}},
		{"triage, then a post", func(s *stage, r *core.Record) { s.complete(r) }, func(s *stage, r *core.Record) { s.publish(s.draft("News", r)) },
			[]string{"ana: News", "ben: News", "luk: News"}},
		{"a post, then triage", func(s *stage, r *core.Record) { s.publish(s.draft("News", r)) }, func(s *stage, r *core.Record) { s.complete(r) }, []string{mail1, mail2}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			for _, wait := range []time.Duration{day, 8 * day} {
				s := newStage(t)
				r := s.request("Dark mode", s.ben)
				c.first(s, r)
				s.after(2 * time.Minute)
				s.seen = len(s.sink.Mails())
				s.after(wait)
				s.reopen(r)
				c.again(s, r)
				s.after(2 * time.Minute)
				if wait > roundGap {
					s.expect("8 days later", c.later...)
					if strings.HasPrefix(c.later[0], "ana: News") && !strings.Contains(s.lastTo("ben"), "You wanted this") {
						t.Errorf("the post doesn't name the request:\n%s", s.lastTo("ben"))
					}
				} else if c.name == "triage, then a post" {
					s.expect("the next day", "ana: News", "ben: News", "luk: News") // the post is new, the request isn't
					if strings.Contains(s.lastTo("ben"), "You wanted this") {
						t.Errorf("told twice about the request:\n%s", s.lastTo("ben"))
					}
				} else {
					s.expect("the next day")
				}
			}
		})
	}
}

func TestPublishReopenCompletePublish(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	r := s.request("Dark mode", s.ben)
	p := s.draft("News", r)
	s.publish(p)
	s.after(2 * time.Minute)
	s.expect("first", "ana: News", "ben: News", "luk: News")
	s.after(day)
	s.unpublish(p)
	s.reopen(r)
	if n := s.complete(r); n != 0 {
		t.Errorf("completing by hand tells %d", n)
	}
	if n := s.publish(p); n != 0 {
		t.Errorf("publishing tells %d", n)
	}
	s.after(2 * day)
	s.expect("all of it again")
}

func TestAPostCombinesItsRequests(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	noPost, noShipped := testutil.User(t, s.app, "nopost@example.com"), testutil.User(t, s.app, "noshipped@example.com")
	s.update(t, noPost, dbx.Params{"notify": `{"changelog":false}`})
	s.update(t, noShipped, dbx.Params{"notify": `{"shipped":false}`})
	a, b := s.request("Dark mode", s.ben, noPost, noShipped), s.request("Offline mode", s.ben)
	p := s.draft("News", a, b)
	audience, err := s.s.PostAudience(p.Id, s.luk)
	if err != nil || audience.People != 4 || audience.Rest || audience.EmailedAt != nil || audience.Shipped != 0 || audience.ShippedIfCompleted != 1 {
		t.Errorf("audience = %+v, %v", audience, err)
	}
	if n := s.publish(p); n != 5 {
		t.Errorf("people = %d", n)
	}
	s.after(fanOutDelay - time.Second)
	s.expect("too early")
	s.after(time.Second)
	s.expect("once each", "ana: News", "ben: News", "luk: News", "noshipped: News", "nopost: “Dark mode” shipped")
	if txt := s.lastTo("ben"); !strings.Contains(txt, "You wanted these") || !strings.Contains(txt, "Dark mode") || !strings.Contains(txt, "Offline mode") {
		t.Errorf("Ben's email:\n%s", txt)
	}
	for _, who := range []string{"luk", "noshipped"} {
		if txt := s.lastTo(who); strings.Contains(txt, "wanted") {
			t.Errorf("%s gets more than the post:\n%s", who, txt)
		}
	}
	// Delivery is at least once.
	before := s.count("jobs")
	s.must(s.app.RunInTransaction(func(tx core.App) error { return s.s.fanOut(tx, jobs.Job{}, payload{Post: p.Id}) }))
	if n := s.count("jobs"); n != before {
		t.Errorf("a second run queued %d", n-before)
	}
}

func TestTheOneWhoDidItIsNotTold(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	byHand, byPost := s.request("By hand", s.luk), s.request("By post", s.luk)
	s.complete(byHand)
	s.after(shippedDelay)
	s.expect("by hand", "ana: “By hand” shipped")
	s.publish(s.draft("News", byPost))
	s.after(fanOutDelay)
	s.expect("by a post", "ana: News", "ben: News", "luk: News")
	if strings.Contains(s.lastTo("luk"), "wanted") || !strings.Contains(s.lastTo("ana"), "You wanted this") {
		t.Errorf("Luk:\n%s\nAna:\n%s", s.lastTo("luk"), s.lastTo("ana"))
	}
}

func TestUnpublishingInTimeThenAddingARequest(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	a, b, c := s.request("One", s.ben), s.request("Two", s.ben), s.request("Three", s.ben)
	p := s.draft("News", a, b)
	s.publish(p)
	s.after(65 * time.Second)
	s.unpublish(p)
	s.after(5 * time.Minute)
	s.expect("unpublished in time")
	s.attach(p, a, b, c)
	s.publish(p)
	s.after(2 * time.Minute)
	s.expect("one email", "ana: News", "ben: News", "luk: News")
	for _, title := range []string{"One", "Two", "Three"} {
		if !strings.Contains(s.lastTo("ben"), title) {
			t.Errorf("no %s in:\n%s", title, s.lastTo("ben"))
		}
	}
	s.after(3 * day)
	s.expect("nothing more")
}

func TestAPostThatNeverComesBack(t *testing.T) {
	t.Parallel()
	shipped := []string{"ana: “Dark mode” shipped", "ben: “Dark mode” shipped"}
	start := func(t *testing.T) (*stage, *core.Record) {
		s := newStage(t)
		p := s.draft("News", s.request("Dark mode", s.ben))
		s.publish(p)
		s.after(20 * time.Second)
		s.unpublish(p)
		s.after(2 * time.Minute)
		s.expect("unpublished")
		return s, p
	}
	t.Run("left", func(t *testing.T) {
		s, _ := start(t)
		s.after(day)
		s.expect("a day later", shipped...)
	})
	t.Run("published again", func(t *testing.T) {
		s, p := start(t)
		s.publish(p)
		s.after(2 * day)
		s.expect("only the combined email", "ana: News", "ben: News", "luk: News")
	})
	t.Run("deleted", func(t *testing.T) {
		s, p := start(t)
		s.must(s.app.Delete(s.reload(t, p)))
		s.after(time.Second)
		s.expect("at once", shipped...)
		s.after(2 * day)
		s.expect("and only once")
	})
	t.Run("everyone knows", func(t *testing.T) {
		s := newStage(t)
		p := s.draft("News", s.request("Dark mode", s.ben))
		s.publish(p)
		s.after(2 * time.Minute)
		s.unpublish(p)
		s.seen = len(s.sink.Mails())
		s.after(2 * day)
		s.expect("nothing")
	})
}

func TestADetachedRequestIsAnnouncedOnItsOwn(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	gone, stays := s.request("Gone", s.ben), s.request("Stays", s.ben)
	p := s.draft("News", gone, stays)
	s.publish(p)
	s.unpublish(p)
	s.attach(p, stays)
	s.publish(p)
	s.after(2 * time.Minute)
	s.expect("apart", "ana: News", "ben: News", "luk: News", "ana: “Gone” shipped", "ben: “Gone” shipped")
	for _, m := range s.sink.Mails() {
		if strings.HasPrefix(m.Subject, "News") && strings.Contains(m.Text, "Gone") {
			t.Errorf("the update claims a request that isn't in it:\n%s", m.Text)
		}
	}
}

// A provider with a small limit: most people are still waiting when the post is fixed.
func TestTheRestGetItAfterARepublish(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	for i := range 7 {
		testutil.User(t, s.app, fmt.Sprintf("p%d@example.com", i))
	}
	p := s.draft("News")
	if n := s.publish(p); n != 10 {
		t.Fatalf("people = %d", n)
	}
	got := 0
	s.sink.SetReply(func(step, _ string) string {
		if step == "DATA" {
			if got++; got > 3 {
				return "450 You have exceeded your daily email sending quota."
			}
		}
		return ""
	})
	s.after(fanOutDelay)
	first := s.to(s.sink.Mails())
	if len(first) != 3 {
		t.Fatalf("sent %d", len(first))
	}
	if n := s.unpublish(p); n != 7 {
		t.Errorf("stopped %d", n)
	}
	s.sink.SetReply(nil)
	s.after(day)
	testutil.User(t, s.app, "newcomer@example.com")
	a, err := s.s.PostAudience(p.Id, s.luk)
	if err != nil || a.People != 7 || !a.Rest || a.EmailedAt == nil {
		t.Errorf("audience = %+v, %v", a, err)
	}
	if n := s.publish(p); n != 7 {
		t.Errorf("the rest = %d", n)
	}
	s.after(2 * time.Minute)
	all := s.to(s.sink.Mails())
	slices.Sort(all)
	if len(all) != 10 || len(slices.Compact(slices.Clone(all))) != 10 || slices.Contains(all, "newcomer@example.com") {
		t.Errorf("sent to %v", all)
	}

	// Day 8 of the first round: everyone but the seven who had it less than 7 days ago.
	s.after(7*day - time.Hour)
	s.unpublish(p)
	s.seen = len(s.sink.Mails())
	if n := s.publish(p); n != 4 {
		t.Errorf("day 8 = %d", n)
	}
	s.after(2 * time.Minute)
	if again := s.to(s.sink.Mails()[s.seen:]); len(again) != 4 || !slices.Contains(again, "newcomer@example.com") {
		t.Errorf("day 8 went to %v", again)
	}
}

func TestRepublishingWithANewRequest(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	dora := testutil.User(t, s.app, "dora@example.com")
	p := s.draft("News")
	s.publish(p)
	s.sink.SetReply(func(step, to string) string { // Dora's never gets through
		if step == "RCPT" && to == "dora@example.com" {
			return "450 Try later"
		}
		return ""
	})
	s.after(fanOutDelay)
	s.expect("first round", "ana: News", "ben: News", "luk: News")
	s.unpublish(p)
	s.sink.SetReply(nil)
	s.after(2 * day)
	s.attach(p, s.request("Dark mode", s.ben, dora))
	if n := s.publish(p); n != 3 {
		t.Errorf("people = %d", n)
	}
	s.after(2 * time.Minute)
	s.expect("only its voters", "ana: “Dark mode” shipped", "ben: “Dark mode” shipped", "dora: News")
	if !strings.Contains(s.lastTo("dora"), "You wanted this") {
		t.Errorf("Dora's email isn't combined:\n%s", s.lastTo("dora"))
	}
}

func TestAScheduledPostSendsToo(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	p := s.draft("News", s.request("Dark mode", s.ben))
	_, err := s.posts.Schedule(p.Id, s.now.Add(time.Hour), s.luk)
	s.must(err)
	s.now = s.now.Add(time.Hour)
	s.must(s.posts.PublishDue())
	s.after(fanOutDelay)
	s.expect("scheduled", "ana: News", "ben: News", "luk: News")
	if !strings.Contains(s.lastTo("ben"), "You wanted this") {
		t.Errorf("not combined:\n%s", s.lastTo("ben"))
	}
}

// The board shows no thread under an internal note, so there is nothing to link to.
func TestAReplyUnderAnInternalNoteIsNotEmailed(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	r := s.request("Dark mode")
	note := create(t, s.app, "comments", map[string]any{"request": r.Id, "author": s.luk.Id, "body": "Hm", "internal": true})
	c := create(t, s.app, "comments", map[string]any{"request": r.Id, "author": s.luk.Id, "body": "Hi", "parent": note.Id})
	s.must(s.s.Replied(s.app, c, r, s.reload(t, s.luk)))
	s.after(time.Second)
	s.expect("nothing")
}

func TestReplies(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	r := s.request("Dark mode")
	comment := func(on, by *core.Record, internal bool) {
		t.Helper()
		c := create(t, s.app, "comments", map[string]any{"request": on.Id, "author": by.Id, "body": "Hi", "internal": internal})
		s.must(s.s.Replied(s.app, c, on, s.reload(t, by)))
		s.after(time.Second)
	}
	comment(r, s.ben, false)
	comment(r, s.ben, false)
	comment(r, s.luk, true)
	s.expect("a user's comments and an internal note")
	comment(r, s.luk, false)
	s.expect("a reply", "ana: Luk replied to “Dark mode”", "ben: Luk replied to “Dark mode”")
	mod := testutil.User(t, s.app, "mod@example.com")
	s.update(t, mod, dbx.Params{"isAdmin": true})
	s.update(t, r, dbx.Params{"visible": false})
	comment(r, mod, false)
	s.expect("a hidden request", "ana: mod replied to “Dark mode”", "luk: mod replied to “Dark mode”")
}

func TestEmailOffQueuesNothingAndForgets(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	r, other := s.request("Dark mode", s.ben), s.request("Offline mode", s.ben)
	p := s.draft("News", r)
	s.publish(p)
	s.complete(other)
	s.must(s.s.TurnOff())
	s.after(time.Hour)
	s.expect("turned off in time")
	if n := s.queued(t); n != 0 || s.count("notices") != 0 || completedBy(s.reload(t, p)) != nil && len(completedBy(s.reload(t, p))) != 0 {
		t.Errorf("queued %d, notices %d, completed %v", n, s.count("notices"), completedBy(s.reload(t, p)))
	}
	before := s.count("jobs")
	third := s.request("Third", s.ben)
	p2 := s.draft("More", third)
	if n := s.publish(p2) + s.complete(s.request("Fourth", s.ben)); n != 0 {
		t.Errorf("people with email off = %d", n)
	}
	c := create(t, s.app, "comments", map[string]any{"request": r.Id, "author": s.luk.Id, "body": "Hi"})
	s.must(s.s.Replied(s.app, c, r, s.reload(t, s.luk)))
	s.unpublish(p2)
	if s.count("jobs") != before || s.count("notices") != 0 || len(completedBy(s.reload(t, p2))) != 0 {
		t.Error("something was queued with email off")
	}
	if a, err := s.s.PostAudience(p2.Id, s.luk); err != nil || a != (Audience{}) {
		t.Errorf("audience = %+v, %v", a, err)
	}
	// Turned on again: the post goes to everyone, and the old requests stay unannounced.
	s.turnOn(t)
	s.publish(p2)
	s.after(2 * day)
	s.expect("later", "ana: More", "ben: More", "luk: More")
	if strings.Contains(s.lastTo("ben"), "wanted") {
		t.Errorf("an old request was announced:\n%s", s.lastTo("ben"))
	}
}

func TestAFanOutThatKeepsFailingShowsAsBroken(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	s.publish(s.draft("News"))
	if _, err := s.app.DB().NewQuery("ALTER TABLE notices RENAME TO away").Execute(); err != nil {
		t.Fatal(err)
	}
	s.after(fanOutDelay)
	if st, err := s.s.Status(); err != nil || st.Broken {
		t.Errorf("broken after one failure: %+v, %v", st, err)
	}
	for range backoff {
		s.after(day)
	}
	if st, err := s.s.Status(); err != nil || !st.Broken {
		t.Errorf("status = %+v, %v", st, err)
	}
	if _, err := s.app.DB().NewQuery("ALTER TABLE away RENAME TO notices").Execute(); err != nil {
		t.Fatal(err)
	}
	s.turnOn(t) // saving works, so the warning goes
	if st, err := s.s.Status(); err != nil || st.Broken {
		t.Errorf("status after saving = %+v, %v", st, err)
	}
}

func TestARolledBackActionLeavesNothing(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	r := s.request("Dark mode", s.ben)
	before := s.count("jobs")
	err := s.app.RunInTransaction(func(tx core.App) error {
		if _, err := s.requests.With(tx).SetStatus(r.Id, status.Complete, s.luk); err != nil {
			t.Fatal(err)
		}
		return errors.New("changed my mind")
	})
	if err == nil || s.count("jobs") != before || s.count("notices") != 0 {
		t.Errorf("%v: %d jobs, %d notices", err, s.count("jobs")-before, s.count("notices"))
	}
}

type recorder struct{ causes []requests.Cause }

func (r *recorder) Completed(_ core.App, _, _ *core.Record, c requests.Cause) (int, error) {
	r.causes = append(r.causes, c)
	return 0, nil
}
func (*recorder) Uncompleted(core.App, string) error { return nil }

func TestPostsSayTheyDidIt(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	rec := &recorder{}
	s.requests.Notifier = rec
	s.publish(s.draft("News", s.request("Dark mode")))
	s.complete(s.request("Offline mode"))
	if !slices.Equal(rec.causes, []requests.Cause{requests.ByPost, requests.ByTeam}) {
		t.Errorf("causes = %v", rec.causes)
	}
}

// A post's emails still waiting must not swallow a later completion of a request they name.
func TestLeavingCompletedTakesTheRequestOffWaitingEmails(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	r := s.request("Dark mode", s.ben)
	s.publish(s.draft("News", r))
	s.now = s.now.Add(fanOutDelay)
	s.q.RunDue() // the fan-out; its emails wait for the next run
	s.reopen(r)
	if n := s.complete(r); n != 2 {
		t.Errorf("completing again tells %d", n)
	}
	_, err := s.requests.UndoComplete(r.Id)
	s.must(err)
	s.after(2 * time.Minute)
	s.expect("undone", "ana: News", "ben: News", "luk: News")
	if strings.Contains(s.lastTo("ben"), "Dark mode") {
		t.Errorf("the post still names it:\n%s", s.lastTo("ben"))
	}
}

func TestAPostThatReachesNobodyStaysDue(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	for _, u := range []*core.Record{s.ana, s.ben, s.luk} {
		s.update(t, u, dbx.Params{"verified": false})
	}
	p := s.draft("News")
	s.publish(p)
	s.after(fanOutDelay)
	s.unpublish(p)
	s.update(t, s.ben, dbx.Params{"verified": true})
	s.publish(p)
	s.after(2 * time.Minute)
	s.expect("the first to be verified", "ben: News")
}

// A job claimed just before a newer publish or unpublish must leave the work to the newer one.
func TestAClaimedFanOutThatWasSupersededDoesNothing(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	r := s.request("Dark mode", s.ben)
	p := s.draft("News", r)
	queued := func(key string) jobs.Job {
		t.Helper()
		j, err := s.app.FindFirstRecordByFilter("jobs", "key = {:key} && state = 'queued'", dbx.Params{"key": key})
		s.must(err)
		return jobs.Job{ID: j.Id, Key: key, Payload: []byte(j.GetString("payload"))}
	}
	run := func(what string, run func(core.App, jobs.Job, payload) error, j jobs.Job) {
		t.Helper()
		before := s.count("jobs")
		err := s.s.inTransaction(run).Run(t.Context(), j)
		var skip jobs.Skip
		if !errors.As(err, &skip) || s.count("jobs") != before {
			t.Errorf("%s: %v, %d new jobs", what, err, s.count("jobs")-before)
		}
	}
	s.publish(p)
	fanOut := queued(postKey(p.Id))
	s.unpublish(p)
	fallback := queued(completedKey(p.Id))
	s.publish(p)
	run("the fan-out of an earlier publish", s.s.fanOut, fanOut)
	run("the fallback after a republish", s.s.announce, fallback)
	s.unpublish(p)
	run("the fallback of an earlier unpublish", s.s.announce, fallback)
}

// A retry of an older job mustn't take over from the one that replaced it.
func TestAReplacementRunsThoughTheOlderJobWaitsForARetry(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	r := s.request("Dark mode", s.ben)
	p := s.draft("News", r)
	s.publish(p)
	s.unpublish(p)
	older, err := s.app.FindFirstRecordByFilter("jobs", "key = {:key} && state = 'queued'", dbx.Params{"key": completedKey(p.Id)})
	s.must(err)
	s.update(t, older, dbx.Params{"state": "running"})
	s.must(s.app.Delete(s.reload(t, p)))
	s.update(t, older, dbx.Params{"state": "queued", "runAt": stamp(s.now.Add(12 * time.Hour))})
	s.after(0)
	s.after(shippedDelay)
	s.expect("at once", "ana: “Dark mode” shipped", "ben: “Dark mode” shipped")
}

// The email naming a request may be on the wire while the team reopens and completes it again.
func TestReopeningWhileTheEmailGoesOutTellsNobodyTwice(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	r := s.request("Dark mode", s.ben)
	s.complete(r)
	s.now = s.now.Add(shippedDelay)
	reopened := false
	s.sink.SetReply(func(step, _ string) string {
		if step == "DATA" && !reopened {
			reopened = true
			s.reopen(r)
		}
		return ""
	})
	s.q.RunDue()
	s.sink.SetReply(nil)
	first := s.sink.Mails()[0].To
	// Only the other one, whose email was still waiting.
	if n := s.complete(r); n != 1 {
		t.Errorf("completing again tells %d, one email went to %s", n, first)
	}
	s.after(shippedDelay)
	if got := s.to(s.sink.Mails()); len(got) != 2 || got[0] == got[1] {
		t.Errorf("sent to %v", got)
	}
}

func TestTurningTheChangelogOffLeavesTheShippedEmail(t *testing.T) {
	t.Parallel()
	s := newStage(t)
	r := s.request("Dark mode", s.ben)
	p := s.draft("News", r)
	s.publish(p)
	s.now = s.now.Add(fanOutDelay)
	s.q.RunDue() // the fan-out; its emails wait for the next run
	s.update(t, s.ben, dbx.Params{"notify": `{"changelog":false}`})
	s.after(0)
	s.expect("what shipped, without the post", "ana: News", "luk: News", "ben: “Dark mode” shipped")
	owing, err := owedPost(s.app, p.Id)
	s.must(err)
	if !owing[notice{s.ben.Id, p.Id}] {
		t.Error("the post counts as sent")
	}
}
