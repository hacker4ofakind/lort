package mail

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/jobs"
	"github.com/hacker4ofakind/lort/server/internal/testutil"
)

const dailyReply = "450 You have exceeded your daily email sending quota."

// onResend makes the fixture's mail server look like Resend's.
func (w *world) onResend() {
	c := *w.s.current.Load()
	c.host = ResendHost
	w.s.current.Store(&c)
	w.s.smtp.dial = func(ctx context.Context, _ string) (net.Conn, netip.Addr, error) {
		return dialTCP(ctx, fmt.Sprintf("127.0.0.1:%d", w.sink.Port))
	}
}

// sentBefore adds n emails that went out at a time.
func (w *world) sentBefore(t *testing.T, n int, at time.Time) {
	t.Helper()
	err := w.app.RunInTransaction(func(tx core.App) error {
		for range n {
			if _, err := tx.DB().Insert("jobs", dbx.Params{"id": core.GenerateDefaultRandomId(), "kind": kindShipped, "lane": Lane,
				"state": "done", "scope": w.s.current.Load().account, "created": stamp(at), "updated": stamp(at)}).Execute(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// hit runs one verification into a provider that answers reply.
func (w *world) hit(t *testing.T, reply string) {
	t.Helper()
	w.sink.SetReply(func(step, _ string) string {
		if step == "DATA" {
			return reply
		}
		return ""
	})
	w.verify(t, w.person(t, core.GenerateDefaultRandomId()+"@example.com"))
	w.q.RunDue()
	w.sink.SetReply(nil)
}

func (w *world) limit(t *testing.T) int {
	t.Helper()
	n, err := w.s.dayLimit(w.s.current.Load())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (w *world) status(t *testing.T) Status {
	t.Helper()
	st, err := w.s.Status()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func (w *world) notify(t *testing.T) string {
	return w.queue(t, kindReply, payload{User: w.ana.Id, Comment: w.comment.Id})
}

func at(hour int) time.Time { return time.Date(2027, 3, 1, hour, 0, 0, 0, time.UTC) }

func TestTheReserveOnResend(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.onResend()
	w.now = at(20)
	w.sentBefore(t, 100, at(9))
	w.hit(t, dailyReply)
	if n := w.limit(t); n != 100 {
		t.Fatalf("learned %d", n)
	}
	w.notify(t)
	if st := w.status(t); st.Paused != "limit" || st.ResumesAt != nil {
		t.Errorf("paused = %+v", st)
	}

	// The next UTC day: 89 have gone out, so one more notification fits.
	w.now = at(24 + 9)
	w.q.RunDue() // the verification and the first notification
	sent := len(w.sink.Mails())
	if sent != 2 {
		t.Fatalf("sent %d", sent)
	}
	w.sentBefore(t, 87, at(24+1))
	w.notify(t)
	w.q.RunDue()
	held := w.notify(t)
	w.q.RunDue()
	if got := len(w.sink.Mails()) - sent; got != 1 {
		t.Errorf("%d notifications went out, want 1", got)
	}
	midnight := at(48)
	if st := w.status(t); st.Paused != "reserve" || st.ResumesAt == nil || !st.ResumesAt.Equal(midnight) || st.Waiting != 1 {
		t.Errorf("held = %+v", st)
	}

	// Account emails go on, also after a restart, which forgets the hold but not the number.
	w.q = jobs.New(w.app)
	w.q.Now = func() time.Time { return w.now }
	w.s.q = w.q
	w.s.registerJobs()
	w.verify(t, w.person(t, "new@example.com"))
	if err := w.s.QueueReset(w.app, w.ben); err != nil {
		t.Fatal(err)
	}
	w.q.RunDue()
	if got := len(w.sink.Mails()) - sent; got != 3 {
		t.Errorf("sent %d after the restart, want the two account emails as well", got-1)
	}
	if r, _ := w.app.FindRecordById("jobs", held); r.GetString("state") != "queued" || r.GetInt("attempts") != 0 {
		t.Errorf("the held job is %s with %d attempts", r.GetString("state"), r.GetInt("attempts"))
	}
	w.now = midnight
	w.q.RunDue()
	if r, _ := w.app.FindRecordById("jobs", held); r.GetString("state") != "done" {
		t.Errorf("after midnight it is %s", r.GetString("state"))
	}
	if st := w.status(t); st.Paused != "" || st.ResumesAt != nil {
		t.Errorf("after midnight: %+v", st)
	}
}

func TestTheReserveElsewhereIsTheLast24Hours(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.now = at(14)
	w.sentBefore(t, 300, at(14))
	w.now = at(15)
	w.hit(t, "550 5.4.5 Daily user sending limit exceeded")
	if n := w.limit(t); n != 300 {
		t.Fatalf("learned %d", n)
	}
	w.now = at(24 + 1) // past midnight, past the pause
	w.q.RunDue()       // the verification that hit the limit
	id := w.notify(t)
	w.q.RunDue()
	st := w.status(t)
	if st.Paused != "reserve" || st.ResumesAt == nil || st.ResumesAt.Truncate(time.Second) != at(24+14) {
		t.Fatalf("status = %+v, resumes at %v", st, st.ResumesAt)
	}
	w.now = *st.ResumesAt
	w.q.RunDue()
	if r, _ := w.app.FindRecordById("jobs", id); r.GetString("state") != "done" {
		t.Errorf("a day later it is %s: %s", r.GetString("state"), r.GetString("lastError"))
	}
}

func TestWhatTeachesNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, reply string
		sent        int
		resend      bool
	}{
		{"monthly", "450 You have exceeded your monthly sending quota", 50, true},
		{"one mailbox", "452 4.2.2 Mailbox daily quota exceeded", 50, true},
		{"after 12", dailyReply, 12, true},
		{"vague, elsewhere", "450 Sending limit reached", 50, false},
	} {
		w := newWorld(t)
		if c.resend {
			w.onResend()
		}
		w.now = at(12)
		w.sentBefore(t, c.sent, at(9))
		w.hit(t, c.reply)
		if n := w.limit(t); n != 0 {
			t.Errorf("%s taught %d", c.name, n)
		}
	}

	w := newWorld(t)
	w.onResend()
	w.now = at(12)
	w.sentBefore(t, 50, at(9))
	for range 3 {
		w.hit(t, "450 Too many requests")
		w.now = w.now.Add(time.Minute)
	}
	if got := w.q.Lane(Lane).PauseReason; got != "limit" || w.limit(t) != 0 {
		t.Errorf("a burst: paused for %q, taught %d", got, w.limit(t))
	}
	// Resend doesn't say how it words it, so there anything but "month" counts.
	w.now = w.now.Add(time.Hour)
	w.hit(t, "450 Sending limit reached")
	if n := w.limit(t); n != 50 {
		t.Errorf("Resend's vague reply taught %d", n)
	}
	// A lower number doesn't replace a valid one. A higher one does.
	w.now = at(24 + 12)
	w.sentBefore(t, 30, at(24+9))
	w.hit(t, dailyReply)
	if n := w.limit(t); n != 50 {
		t.Errorf("a lower number made it %d", n)
	}
	w.now = at(48 + 12)
	w.sentBefore(t, 70, at(48+9))
	w.hit(t, dailyReply)
	if n := w.limit(t); n != 70 {
		t.Errorf("a higher number made it %d", n)
	}
}

func TestTheDayLimitExpires(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.onResend()
	w.now = at(12)
	w.sentBefore(t, 100, at(9))
	w.hit(t, dailyReply)
	w.now = w.now.Add(dayLimitLife - time.Minute)
	if n := w.limit(t); n != 100 {
		t.Errorf("just before: %d", n)
	}
	w.now = w.now.Add(time.Minute)
	if n := w.limit(t); n != 0 {
		t.Errorf("after 7 days: %d", n)
	}
	// The same number again counts from now.
	w.sentBefore(t, 100, w.now.Add(-time.Hour))
	w.hit(t, dailyReply)
	w.now = w.now.Add(6 * day)
	if n := w.limit(t); n != 100 {
		t.Errorf("learned again, 6 days on: %d", n)
	}
}

func TestWhatClearsTheDayLimit(t *testing.T) {
	t.Parallel()
	learned := func(t *testing.T, sentToday int) *world {
		w := newWorld(t)
		w.now = at(12)
		if err := setDayLimit(w.app, 100, stamp(w.now), nil); err != nil {
			t.Fatal(err)
		}
		w.sentBefore(t, sentToday, at(9))
		return w
	}
	test := func(w *world) {
		t.Helper()
		if err := w.s.SendTest(t.Context(), "me@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	w := learned(t, 91)
	w.notify(t)
	test(w)
	if n := w.limit(t); n != 100 {
		t.Errorf("a test at 91 left %d", n)
	}
	w.q.RunDue()
	if st := w.status(t); st.Paused != "reserve" {
		t.Errorf("a test at 91 let notifications out: %+v", st)
	}

	w = learned(t, 100)
	w.notify(t)
	w.q.RunDue()
	test(w)
	if n := w.limit(t); n != 0 {
		t.Errorf("a test at 100 left %d", n)
	}
	w.q.RunDue()
	if got := len(w.sink.Mails()); got != 2 {
		t.Errorf("%d emails after the test, want it and the one that waited", got)
	}

	w = learned(t, 50)
	w.turnOn(t)
	if n := w.limit(t); n != 0 {
		t.Errorf("a save left %d", n)
	}
	w = learned(t, 50)
	if err := w.s.TurnOff(); err != nil {
		t.Fatal(err)
	}
	if n := w.limit(t); n != 0 {
		t.Errorf("turning off left %d", n)
	}
}

func TestStatusCountsTheExpiredAndTheSubscribers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.now = at(12)
	w.q.Reset(Lane, false)
	for _, d := range []time.Duration{time.Hour, 2 * time.Hour} {
		if _, err := w.q.Enqueue(w.app, jobs.Spec{Kind: kindChangelog, Payload: payload{User: w.ben.Id, Post: w.post.Id}, RunAt: w.now.Add(d), ExpiresAt: w.now.Add(d)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.q.Enqueue(w.app, jobs.Spec{Kind: kindVerify, RunAt: w.now.Add(time.Hour), ExpiresAt: w.now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	w.now = w.now.Add(3 * time.Hour)
	w.q.RunDue()
	if st := w.status(t); st.Expired != 2 || st.Subscribers != 3 || st.Broken {
		t.Errorf("status = %+v", st)
	}
	w.now = w.now.Add(8 * day)
	if st := w.status(t); st.Expired != 0 {
		t.Errorf("a week later: %+v", st)
	}
}

// Emails that went out through another provider say nothing about this one's limit.
func TestTheDayLimitCountsOnlyTheCurrentAccount(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.now = at(12)
	w.sentBefore(t, 100, at(9))
	in := w.input()
	in.Host = "localhost"
	if _, err := w.s.Save(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	w.now = at(13)
	w.sentBefore(t, 30, at(13))
	w.hit(t, "550 5.4.5 Daily user sending limit exceeded")
	if n := w.limit(t); n != 30 {
		t.Errorf("learned %d", n)
	}
	// Saving the same account again keeps the count.
	if _, err := w.s.Save(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	w.hit(t, "550 5.4.5 Daily user sending limit exceeded")
	if n := w.limit(t); n != 30 {
		t.Errorf("after saving again, learned %d", n)
	}
}

func TestInFlightSMTPUsesItsOriginalAccount(t *testing.T) {
	for _, reply := range []string{"", dailyReply} {
		t.Run(fmt.Sprintf("quota=%t", reply != ""), func(t *testing.T) {
			w := newWorld(t)
			w.now = at(12)
			w.sentBefore(t, 40, at(9))
			old := w.s.current.Load()
			in := w.input()
			next := testutil.NewSMTP(t)
			in.Port = next.Port
			switched := make(chan error, 1)
			w.sink.SetReply(func(step, _ string) string {
				if step != "DATA" {
					return ""
				}
				_, err := w.s.Save(t.Context(), in)
				switched <- err
				return reply
			})
			w.verify(t, w.person(t, "switch@example.com"))
			w.q.RunDue()
			select {
			case err := <-switched:
				if err != nil {
					t.Fatal(err)
				}
			default:
				t.Fatal("did not reach SMTP DATA")
			}
			current := w.s.current.Load()
			if current.account == old.account {
				t.Fatal("changing only the SMTP port kept the original account")
			}
			// A refused email can retry through the new account; only that delivery counts there.
			if sent, _, err := w.s.inDay(current, 0); err != nil || sent != len(next.Mails()) {
				t.Errorf("new account counted %d sends, want %d: %v", sent, len(next.Mails()), err)
			}
			if n := w.limit(t); n != 0 {
				t.Errorf("new account learned %d", n)
			}
			want := 40
			if reply == "" {
				want++
			}
			if sent, _, err := w.s.inDay(old, 0); err != nil || sent != want {
				t.Errorf("old account counted %d sends, want %d: %v", sent, want, err)
			}
		})
	}
}
