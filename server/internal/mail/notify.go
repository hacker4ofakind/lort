package mail

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/changelog"
	"github.com/hacker4ofakind/lort/server/internal/jobs"
	"github.com/hacker4ofakind/lort/server/internal/requests"
	"github.com/hacker4ofakind/lort/server/internal/status"
)

// LaneNotify is the queue lane of the jobs that work out who gets an email. It is apart from the
// emails' own: there it would wait behind a provider's limit, and its success would count as a
// sent email.
const LaneNotify = "notify"

const (
	kindFanOut    = "notify.changelog" // a post went live
	kindCompleted = "notify.completed" // a post that completed requests is gone or still a draft
)

const (
	// shippedDelay is a little over the Undo window, for an Undo accepted in its last second.
	shippedDelay = requests.UndoWindow + 5*time.Second
	// fanOutDelay is over a minute because the editor's Unpublish waits 10 seconds in the browser.
	fanOutDelay = 75 * time.Second
	// draftDelay is how long an unpublished post has to come back before its requests are
	// announced without it.
	draftDelay = 24 * time.Hour
	// notificationLife is how long a notification may wait for the provider's limit.
	notificationLife = 14 * 24 * time.Hour
)

var (
	_ requests.Notifier  = (*Service)(nil)
	_ changelog.Notifier = (*Service)(nil)
)

func postKey(post string) string      { return "changelog:" + post }
func completedKey(post string) string { return "completed:" + post }

// news is who hears about which requests: user id -> request ids.
type news map[string][]string

// untold are the people who wanted these requests and haven't been told that they shipped,
// without by[request], who made it happen.
func (s *Service) untold(app core.App, ids []string, by map[string]string) (news, error) {
	rs, err := audience(app, KindShipped, who{Requests: ids})
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	told, err := toldRequests(app, ids, s.q.Now())
	if err != nil {
		return nil, err
	}
	in := map[string]map[string]bool{}
	for _, r := range rs {
		if told[notice{r.User, r.Request}] || by[r.Request] == r.User {
			continue
		}
		if in[r.User] == nil {
			in[r.User] = map[string]bool{}
		}
		in[r.User][r.Request] = true
	}
	out := news{}
	for user, requests := range in {
		out[user] = keep(ids, requests)
	}
	return out, nil
}

// tell queues one email together with its notices.
func (s *Service) tell(tx core.App, spec jobs.Spec, p payload) error {
	now := s.q.Now()
	spec.Payload, spec.ExpiresAt = p, now.Add(notificationLife)
	job, err := s.q.Enqueue(tx, spec)
	if err != nil {
		return err
	}
	if p.Post != "" {
		if err := note(tx, job, p.User, aboutPost, []string{p.Post}, now); err != nil {
			return err
		}
	}
	return note(tx, job, p.User, aboutRequest, p.Requests, now)
}

// Completed queues the "it shipped" emails for a request the team completed and returns how many.
// A post's completions are announced by the post's own emails. It runs in the transaction that
// changed the status.
func (s *Service) Completed(tx core.App, request, actor *core.Record, cause requests.Cause) (int, error) {
	if !s.On() || cause != requests.ByTeam {
		return 0, nil
	}
	by := map[string]string{}
	if actor != nil {
		by[request.Id] = actor.Id
	}
	people, err := s.untold(tx, []string{request.Id}, by)
	if err != nil {
		return 0, err
	}
	for user, ids := range people {
		err := s.tell(tx, jobs.Spec{Kind: kindShipped, Key: "shipped:" + request.Id + ":" + user, Priority: priorityShipped,
			RunAt: s.q.Now().Add(shippedDelay)}, payload{User: user, Requests: ids})
		if err != nil {
			return 0, err
		}
	}
	return len(people), nil
}

// Uncompleted cancels the emails that still wait when a request stops being Completed.
func (s *Service) Uncompleted(tx core.App, requestID string) error {
	if _, err := s.q.CancelPrefix(tx, "shipped:"+requestID+":"); err != nil {
		return err
	}
	return dropWaiting(tx, requestID)
}

// completedBy are the requests a post has completed so far.
func completedBy(post *core.Record) []string {
	var ids []string
	if err := json.Unmarshal([]byte(post.GetString("completedRequests")), &ids); err != nil {
		return nil
	}
	return ids
}

// setPost writes bookkeeping columns on a post. They aren't edits, so they skip the record's hooks:
// no new revision, no "updated", no check that the post isn't live.
func setPost(tx core.App, id string, cols dbx.Params) error {
	_, err := tx.NonconcurrentDB().Update("changelogs", cols, dbx.HashExp{"id": id}).Execute()
	return err
}

// Published queues the work of emailing a post that just went live and returns how many people
// will get an email. completed are the requests it completed this time.
func (s *Service) Published(tx core.App, post *core.Record, completed []string) (int, error) {
	if !s.On() {
		return 0, nil
	}
	all := completedBy(post)
	for _, id := range completed {
		if !slices.Contains(all, id) {
			all = append(all, id)
		}
	}
	if len(completed) > 0 {
		if err := setPost(tx, post.Id, dbx.Params{"completedRequests": idList(all)}); err != nil {
			return 0, err
		}
	}
	if _, err := s.q.CancelKey(tx, completedKey(post.Id)); err != nil {
		return 0, err
	}
	// Not EnqueueOnce: a run for an earlier publish may be finishing, and would take this with it.
	if _, err := s.q.Enqueue(tx, jobs.Spec{Kind: kindFanOut, Key: postKey(post.Id), Payload: payload{Post: post.Id},
		RunAt: s.q.Now().Add(fanOutDelay)}); err != nil {
		return 0, err
	}
	r, err := s.plan(tx, post, all)
	return r.people(), err
}

// Unpublished cancels the post's emails that haven't gone out and returns how many those were.
// What the post completed is announced a day later unless it is published again.
func (s *Service) Unpublished(tx core.App, post *core.Record) (int, error) {
	if _, err := s.q.CancelKey(tx, postKey(post.Id)); err != nil {
		return 0, err
	}
	stopped, err := s.q.CancelPrefix(tx, postKey(post.Id)+":")
	if err != nil {
		return 0, err
	}
	return stopped, s.announceCompleted(tx, post, draftDelay)
}

// Deleted announces at once what the post completed. It runs before the post goes.
func (s *Service) Deleted(tx core.App, post *core.Record) error {
	return s.announceCompleted(tx, post, 0)
}

func (s *Service) announceCompleted(tx core.App, post *core.Record, in time.Duration) error {
	ids := completedBy(post)
	if !s.On() || len(ids) == 0 {
		return nil
	}
	if _, err := s.q.CancelKey(tx, completedKey(post.Id)); err != nil {
		return err
	}
	// The ids travel in the job, because the post may be gone by then.
	_, err := s.q.Enqueue(tx, jobs.Spec{Kind: kindCompleted, Key: completedKey(post.Id), Payload: payload{Requests: ids}, RunAt: s.q.Now().Add(in)})
	return err
}

// round is who gets an email when a post goes out.
type round struct {
	due     bool // everyone who hasn't had the post lately, not just those left over
	post    news // the post, with the requests in it that they wanted
	shipped news // only what shipped
}

// people counts everyone once.
func (r round) people() int {
	n := len(r.post)
	for user := range r.shipped {
		if _, both := r.post[user]; !both {
			n++
		}
	}
	return n
}

// plan works out a post's round as of now. completed are the requests it has ever completed.
func (s *Service) plan(app core.App, post *core.Record, completed []string) (round, error) {
	ids, err := completedOnly(app, completed)
	if err != nil {
		return round{}, err
	}
	by, err := completers(app, ids)
	if err != nil {
		return round{}, err
	}
	return s.planWith(app, post, ids, by)
}

func (s *Service) planWith(app core.App, post *core.Record, completed []string, by map[string]string) (round, error) {
	now := s.q.Now()
	last := post.GetDateTime("lastEmailedAt")
	r := round{due: last.IsZero() || !last.Time().After(now.Add(-roundGap)), post: news{}, shipped: news{}}
	untold, err := s.untold(app, completed, by)
	if err != nil {
		return r, err
	}
	subscribers, err := audience(app, KindChangelog, who{})
	if err != nil {
		return r, err
	}
	told, err := toldPost(app, post.Id, now)
	if err != nil {
		return r, err
	}
	owing, err := owedPost(app, post.Id)
	if err != nil {
		return r, err
	}
	attached := set(post.GetStringSlice("requests"))
	for _, sub := range subscribers {
		n := notice{sub.User, post.Id}
		if (r.due && !told[n]) || (!r.due && owing[n]) {
			r.post[sub.User] = keep(untold[sub.User], attached)
		}
	}
	for user, ids := range untold {
		// A request taken off the post since isn't in this update, so it gets an email of its own.
		if _, gets := r.post[user]; gets {
			ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return attached[id] })
		}
		if len(ids) > 0 {
			r.shipped[user] = ids
		}
	}
	return r, nil
}

// inTransaction makes a handler of the notify lane: one transaction, and nothing when email is
// off. Delivery is at least once, so each leaves things so that running it again does nothing.
func (s *Service) inTransaction(run func(tx core.App, j jobs.Job, p payload) error) jobs.Handler {
	return jobs.Handler{Lane: LaneNotify, Backoff: backoff, Run: func(_ context.Context, j jobs.Job) error {
		var p payload
		if err := json.Unmarshal(j.Payload, &p); err != nil {
			return jobs.Limit{MaxAttempts: 1, Err: err}
		}
		return s.app.RunInTransaction(func(tx core.App) error {
			if !s.On() {
				return errOffNow
			}
			// Publishing and unpublishing cancel only jobs that still wait. This one may have been
			// claimed just before, and then the newer job does the work, at its own time.
			newer, err := s.q.HasNewer(tx, j.Key, j.ID)
			if err != nil {
				return err
			}
			if newer {
				return errSuperseded
			}
			return run(tx, j, p)
		})
	}}
}

// fanOut queues a published post's emails.
func (s *Service) fanOut(tx core.App, _ jobs.Job, p payload) error {
	post, err := lookUp(tx, "changelogs", p.Post)
	if err != nil {
		return err
	}
	if post == nil || post.GetString("state") != changelog.Published {
		return errPostGone
	}
	r, err := s.plan(tx, post, completedBy(post))
	if err != nil {
		return err
	}
	for _, user := range shuffled(r.post) {
		err := s.tell(tx, jobs.Spec{Kind: kindChangelog, Key: postKey(post.Id) + ":" + user, Priority: priorityChangelog},
			payload{User: user, Post: post.Id, Requests: r.post[user]})
		if err != nil {
			return err
		}
	}
	if err := s.tellShipped(tx, post.Id, r.shipped); err != nil {
		return err
	}
	// A round that reached nobody starts no 7 days: the first to be verified should still get it.
	if !r.due || len(r.post) == 0 {
		return nil
	}
	return setPost(tx, post.Id, dbx.Params{"lastEmailedAt": stamp(s.q.Now())})
}

// announce tells people about requests whose post never came back.
func (s *Service) announce(tx core.App, j jobs.Job, p payload) error {
	post := j.Key[len(completedKey("")):]
	// Published again since this job was claimed: the post's own emails cover its requests.
	if r, err := lookUp(tx, "changelogs", post); err != nil {
		return err
	} else if r != nil && r.GetString("state") == changelog.Published {
		return errSuperseded
	}
	ids, err := completedOnly(tx, p.Requests)
	if err != nil {
		return err
	}
	by, err := completers(tx, ids)
	if err != nil {
		return err
	}
	people, err := s.untold(tx, ids, by)
	if err != nil {
		return err
	}
	return s.tellShipped(tx, post, people)
}

func (s *Service) tellShipped(tx core.App, post string, people news) error {
	for _, user := range shuffled(people) {
		err := s.tell(tx, jobs.Spec{Kind: kindShipped, Key: "shipped:" + post + ":" + user, Priority: priorityShipped},
			payload{User: user, Requests: people[user]})
		if err != nil {
			return err
		}
	}
	return nil
}

// shuffled is the people in random order. In the database's order the same ones would always be
// last, and miss out when a limit holds things up.
func shuffled(n news) []string {
	users := make([]string, 0, len(n))
	for u := range n {
		users = append(users, u)
	}
	rand.Shuffle(len(users), func(i, j int) { users[i], users[j] = users[j], users[i] })
	return users
}

// Replied queues the emails about a team member's public comment: to whoever suggested the
// request and everyone who commented before, but not to the one who wrote it.
func (s *Service) Replied(tx core.App, comment, request, author *core.Record) error {
	if !s.On() || comment.GetBool("internal") || !author.GetBool("isAdmin") {
		return nil
	}
	people, err := audience(tx, KindReplies, who{Requests: []string{request.Id}})
	if err != nil {
		return err
	}
	for _, r := range people {
		if r.User == author.Id {
			continue
		}
		err := s.tell(tx, jobs.Spec{Kind: kindReply, Key: "reply:" + comment.Id + ":" + r.User, Priority: priorityReply},
			payload{User: r.User, Comment: comment.Id})
		if err != nil {
			return err
		}
	}
	return nil
}

// Audience is who would get an email if a post were published now.
type Audience struct {
	People             int        `json:"people"`    // get the post
	Rest               bool       `json:"rest"`      // only the ones left over from an earlier round are due
	EmailedAt          *time.Time `json:"emailedAt"` // the latest round
	Shipped            int        `json:"shipped"`   // more people who only hear what shipped
	ShippedIfCompleted int        `json:"shippedIfCompleted"`
}

// PostAudience answers for the publish menu. actor would be the one publishing.
func (s *Service) PostAudience(postID string, actor *core.Record) (Audience, error) {
	post, err := s.app.FindRecordById("changelogs", postID)
	if err != nil || !s.On() {
		return Audience{}, err
	}
	all := completedBy(post)
	now, err := s.plan(s.app, post, all)
	if err != nil {
		return Audience{}, err
	}
	a := Audience{People: len(now.post), Rest: !now.due, Shipped: now.people() - len(now.post)}
	if at := post.GetDateTime("lastEmailedAt"); !at.IsZero() {
		t := at.Time()
		a.EmailedAt = &t
	}

	// The same with the attached requests completed, by actor.
	done, err := completedOnly(s.app, all)
	if err != nil {
		return Audience{}, err
	}
	by, err := completers(s.app, done)
	if err != nil {
		return Audience{}, err
	}
	for _, id := range post.GetStringSlice("requests") {
		r, err := lookUp(s.app, "requests", id)
		if err != nil {
			return Audience{}, err
		}
		if r == nil || r.GetString("mergedInto") != "" || status.Ship(status.Status(r.GetString("status"))) != nil {
			continue
		}
		done = append(done, id)
		if actor != nil {
			by[id] = actor.Id
		}
	}
	then, err := s.planWith(s.app, post, done, by)
	a.ShippedIfCompleted = then.people() - len(then.post)
	return a, err
}
