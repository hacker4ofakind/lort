package mail

import (
	"database/sql"
	"errors"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/changelog"
	"github.com/hacker4ofakind/lort/server/internal/jobs"
)

// Everything about a notification is checked again right before it is sent: days can pass in
// between. A check that fails ends the job without an email.
var (
	errOffNow     = jobs.Skip{Reason: "email is off"}
	errUnwanted   = jobs.Skip{Reason: "they no longer get this kind of email, or can't open the request"}
	errNothing    = jobs.Skip{Reason: "there is nothing left to tell them"}
	errPostGone   = jobs.Skip{Reason: "the post isn't published any more"}
	errSuperseded = jobs.Skip{Reason: "a newer publish or unpublish took over"}
	errReplyGone  = jobs.Skip{Reason: "the reply is gone"}
)

// lookUp finds a record, or nil when it is gone.
func lookUp(app core.App, collection, id string) (*core.Record, error) {
	r, err := app.FindRecordById(collection, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// stillIn ends the job when w's person has left the audience of k.
func (s *Service) stillIn(k Kind, w who) error {
	in, err := audience(s.app, k, w)
	if err == nil && len(in) == 0 {
		return errUnwanted
	}
	return err
}

// addressee starts the email for a notification's recipient.
func (s *Service) addressee(p payload, k Kind) (mailTo, error) {
	u, err := s.find("users", p.User)
	if err != nil {
		return mailTo{}, err
	}
	return mailTo{to: u.Email(), token: u.GetString("unsubscribeToken"), stop: k}, nil
}

// shippable are the requests of p that its person should still be told about by job.
func (s *Service) shippable(job string, p payload) ([]request, error) {
	ids, err := completedOnly(s.app, p.Requests)
	if err != nil {
		return nil, err
	}
	waiting, err := carried(s.app, job, aboutRequest)
	if err != nil {
		return nil, err
	}
	rs, err := audience(s.app, KindShipped, who{Requests: keep(ids, waiting), User: p.User})
	if err != nil {
		return nil, err
	}
	open := map[string]bool{}
	for _, r := range rs {
		open[r.Request] = true
	}
	var out []request
	for _, id := range keep(ids, open) {
		r, err := lookUp(s.app, "requests", id)
		if err != nil {
			return nil, err
		}
		if r != nil {
			out = append(out, request{id: id, title: r.GetString("title"), own: r.GetString("author") == p.User})
		}
	}
	return out, nil
}

func ids(rs []request) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.id
	}
	return out
}

func (s *Service) prepareShipped(j jobs.Job, p payload) (mailTo, error) {
	m, err := s.addressee(p, KindShipped)
	if err != nil {
		return m, err
	}
	if m.requests, err = s.shippable(j.ID, p); err != nil {
		return m, err
	}
	if len(m.requests) == 0 {
		return m, errNothing
	}
	m.sent = func() error {
		return s.app.RunInTransaction(func(tx core.App) error {
			return markRequestsSent(tx, j.ID, p.User, ids(m.requests), s.q.Now())
		})
	}
	return m, nil
}

func (s *Service) prepareChangelog(j jobs.Job, p payload) (mailTo, error) {
	m, err := s.addressee(p, KindChangelog)
	if err != nil {
		return m, err
	}
	r, err := lookUp(s.app, "changelogs", p.Post)
	if err != nil {
		return m, err
	}
	if r == nil || r.GetString("state") != changelog.Published {
		return m, errPostGone
	}
	if err := s.stillIn(KindChangelog, who{User: p.User}); errors.Is(err, errUnwanted) {
		// Changelog emails switched off since this was queued still leaves what shipped. The post
		// stays unsent.
		shipped, err := s.prepareShipped(j, p)
		if errors.Is(err, errNothing) {
			return shipped, errUnwanted
		}
		shipped.as = kindShipped
		return shipped, err
	} else if err != nil {
		return m, err
	}
	waiting, err := carried(s.app, j.ID, aboutPost)
	if err != nil {
		return m, err
	}
	if !waiting[r.Id] {
		return m, errNothing
	}
	p.Requests = keep(p.Requests, set(r.GetStringSlice("requests"))) // only these are in this update
	if m.requests, err = s.shippable(j.ID, p); err != nil {
		return m, err
	}
	m.post = &post{title: r.GetString("title"), slug: r.GetString("slug"), body: r.GetString("body"), excerpt: r.GetString("excerpt")}
	if cover := r.GetString("cover"); cover != "" {
		m.post.cover = postFiles + r.Id + "/" + cover + "?thumb=1600x0"
	}
	m.sent = func() error {
		now := s.q.Now()
		return s.app.RunInTransaction(func(tx core.App) error {
			if err := markSent(tx, j.ID, aboutPost, []string{r.Id}, now); err != nil {
				return err
			}
			if err := markRequestsSent(tx, j.ID, p.User, ids(m.requests), now); err != nil {
				return err
			}
			if p.RoundAt == "" {
				return nil
			}
			// Only the first accepted changelog email starts the round. A late send from an
			// older round can't move the date, nor can a shipped-only email.
			_, err := tx.NonconcurrentDB().Update("changelogs", dbx.Params{"lastEmailedAt": stamp(now)}, dbx.And(
				dbx.HashExp{"id": r.Id}, dbx.NewExp("lastEmailedAt < {:round}", dbx.Params{"round": p.RoundAt}))).Execute()
			return err
		})
	}
	return m, nil
}

func (s *Service) prepareReply(_ jobs.Job, p payload) (mailTo, error) {
	m, err := s.addressee(p, KindReplies)
	if err != nil {
		return m, err
	}
	c, err := lookUp(s.app, "comments", p.Comment)
	if err != nil {
		return m, err
	}
	if c == nil || c.GetBool("internal") {
		return m, errReplyGone
	}
	r, err := lookUp(s.app, "requests", c.GetString("request"))
	if err != nil {
		return m, err
	}
	if r == nil {
		return m, errReplyGone
	}
	if err := s.stillIn(KindReplies, who{Requests: []string{r.Id}, User: p.User}); err != nil {
		return m, err
	}
	m.requests = []request{{id: r.Id, title: r.GetString("title")}}
	m.reply = &reply{body: c.GetString("body")}
	if a, err := lookUp(s.app, "users", c.GetString("author")); err != nil {
		return m, err
	} else if a != nil {
		m.reply.name = a.GetString("name")
	}
	return m, nil
}
