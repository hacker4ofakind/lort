package mail

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/jobs"
	"github.com/hacker4ofakind/lort/server/internal/team"
)

// Priorities: junk sign-ups can't hold up a reset, which expires after an hour.
const (
	priorityUrgent = 0 // reset and invite
	priorityVerify = 1

	// Notifications. A reply can't wait for days behind a changelog.
	priorityReply     = 10
	priorityShipped   = 11
	priorityChangelog = 12
)

const (
	resendCooldown = time.Minute
	testCooldown   = 10 * time.Second
	sendGap        = 150 * time.Millisecond

	// Caps, so made-up sign-ups can't spend the provider's quota.
	perPersonADay   = 5
	boardAnHour     = 30 // verifications, and resets for unconfirmed accounts
	limitPause      = 30 * time.Minute
	ratePause       = 10 * time.Second
	connectionPause = time.Minute
	refusedTries    = 4 // the first and 3 retries
)

var backoff = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 12 * time.Hour, 24 * time.Hour}

// payload holds record ids and revisions only. The handler loads the records and makes the token
// when it sends, so a delayed email has a working link and the table holds nothing worth stealing.
type payload struct {
	User      string `json:"user,omitempty"`
	Superuser string `json:"superuser,omitempty"`
	Inviter   string `json:"inviter,omitempty"`
	Revision  string `json:"revision,omitempty"` // of the password a reset or invite would replace

	Requests []string `json:"requests,omitempty"`
	Post     string   `json:"post,omitempty"`
	Comment  string   `json:"comment,omitempty"`
	RoundAt  string   `json:"roundAt,omitempty"` // fan-out time, only for a new changelog round
}

// revision changes whenever r's password does. It is a hash, so it can't sign anything.
func revision(r *core.Record) string {
	sum := sha256.Sum256([]byte(r.TokenKey()))
	return fmt.Sprintf("%x", sum[:8])
}

// outdated reports whether r's password changed since the caller loaded it. Such a request must
// not overwrite what a newer one queued.
func outdated(tx core.App, r *core.Record) (bool, error) {
	current, err := tx.FindRecordById(r.Collection(), r.Id)
	if err != nil {
		return false, err
	}
	return revision(current) != revision(r), nil
}

var errPasswordChanged = jobs.Skip{Reason: "the password has changed since it was asked for"}

func (s *Service) registerJobs() {
	for kind, prepare := range map[string]func(jobs.Job, payload) (mailTo, error){
		kindVerify: s.prepareVerify, kindReset: s.prepareReset, kindInvite: s.prepareInvite,
		kindShipped: s.prepareShipped, kindChangelog: s.prepareChangelog, kindReply: s.prepareReply,
	} {
		s.q.Handle(kind, jobs.Handler{Lane: Lane, Backoff: backoff, Run: func(ctx context.Context, j jobs.Job) error {
			return s.run(ctx, j, prepare)
		}})
	}
	s.q.Handle(kindFanOut, s.inTransaction(s.fanOut))
	s.q.Handle(kindCompleted, s.inTransaction(s.announce))
}

// QueueVerify queues the "confirm your email" email. It does nothing when email is off, the
// address is confirmed, one was asked for in the last minute or a cap is reached.
func (s *Service) QueueVerify(app core.App, user *core.Record) error {
	if user.Verified() {
		return nil
	}
	return s.queueForUser(app, kindVerify, "verify:"+user.Id, user, priorityVerify, 24*time.Hour)
}

// QueueReset queues a password reset email, under the same conditions.
func (s *Service) QueueReset(app core.App, user *core.Record) error {
	return s.queueForUser(app, kindReset, "reset:"+user.Id, user, priorityUrgent, time.Hour)
}

func (s *Service) queueForUser(app core.App, kind, key string, user *core.Record, priority int, expires time.Duration) error {
	return app.RunInTransaction(func(tx core.App) error {
		// Inside the transaction, so it can't slip in behind TurnOff's.
		if !s.On() {
			return nil
		}
		if kind == kindReset {
			if stale, err := outdated(tx, user); stale || err != nil {
				return err
			}
		}
		// A waiting email is only moved up, so the caps don't apply to it.
		waiting, err := s.q.HasWaiting(tx, key)
		if err != nil {
			return err
		}
		if !waiting {
			n, err := s.q.CountSince(tx, dbx.HashExp{"key": key}, 24*time.Hour)
			if err != nil {
				return err
			}
			if n >= perPersonADay {
				log.Printf("Not sending another %s email to user %s: they've had %d in a day.", kind, user.Id, n)
				return nil
			}
			// Anyone can make unconfirmed accounts, so what they can send is capped for the whole
			// board. A confirmed account's reset is never stopped by it.
			if kind == kindVerify || !user.Verified() {
				if n, err = s.q.CountSince(tx, dbx.HashExp{"kind": kind}, time.Hour); err != nil {
					return err
				}
				if n >= boardAnHour {
					log.Printf("Not sending a %s email to user %s: the board has sent %d in an hour.", kind, user.Id, n)
					return nil
				}
			}
		}
		_, err = s.q.EnqueueOnce(tx, jobs.Spec{Kind: kind, Key: key, Priority: priority,
			Payload: payload{User: user.Id, Revision: revision(user)}, ExpiresAt: s.q.Now().Add(expires)}, resendCooldown)
		return err
	})
}

// QueueInvite queues the email that invites superuser to the team. inviter may be nil. Invites
// have no cooldown and no cap.
func (s *Service) QueueInvite(app core.App, superuser, inviter *core.Record) error {
	p := payload{Superuser: superuser.Id, Revision: revision(superuser)}
	if inviter != nil {
		p.Inviter = inviter.Id
	}
	return app.RunInTransaction(func(tx core.App) error {
		if !s.On() {
			return nil
		}
		if stale, err := outdated(tx, superuser); stale || err != nil {
			return err
		}
		_, err := s.q.EnqueueOnce(tx, jobs.Spec{Kind: kindInvite, Key: "invite:" + superuser.Id, Priority: priorityUrgent,
			Payload: p, ExpiresAt: s.q.Now().Add(team.InviteValidity)}, 0)
		return err
	})
}

// mailTo is an email ready to be written: who gets it and what it is about.
type mailTo struct {
	to      string
	as      string // the kind of email to write, when it isn't the job's
	path    string // the page the button opens, with its token (account emails)
	inviter string // who sent the invite

	stop     Kind   // what the unsubscribe link stops; empty for account emails
	token    string // of the unsubscribe links
	requests []request
	post     *post
	reply    *reply
	sent     func() error // runs once the email was accepted
}

type (
	request struct {
		id, title string
		own       bool // the recipient suggested it
	}
	post  struct{ title, slug, body, excerpt, cover string } // cover is a path on the board
	reply struct{ name, body string }
)

// find loads a record an email is about. A deleted one means there's nothing left to send.
func (s *Service) find(collection, id string) (*core.Record, error) {
	r, err := s.app.FindRecordById(collection, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, jobs.Skip{Reason: "the account is gone"}
	}
	return r, err
}

func (s *Service) prepareVerify(_ jobs.Job, p payload) (mailTo, error) {
	u, err := s.find("users", p.User)
	if err != nil {
		return mailTo{}, err
	}
	if u.Verified() || u.GetBool("banned") {
		return mailTo{}, jobs.Skip{Reason: "already verified, or banned"}
	}
	token, err := u.NewVerificationToken()
	return mailTo{to: u.Email(), path: team.VerifyPath + token}, err
}

func (s *Service) prepareReset(_ jobs.Job, p payload) (mailTo, error) {
	u, err := s.find("users", p.User)
	if err != nil {
		return mailTo{}, err
	}
	if u.GetBool("banned") {
		return mailTo{}, jobs.Skip{Reason: "banned"}
	}
	if revision(u) != p.Revision {
		return mailTo{}, errPasswordChanged
	}
	token, err := u.NewPasswordResetToken()
	return mailTo{to: u.Email(), path: team.ResetPath + token}, err
}

func (s *Service) prepareInvite(_ jobs.Job, p payload) (mailTo, error) {
	su, err := s.find(core.CollectionNameSuperusers, p.Superuser)
	if err != nil {
		return mailTo{}, err
	}
	if revision(su) != p.Revision {
		return mailTo{}, errPasswordChanged
	}
	m := mailTo{to: su.Email(), inviter: "An admin"}
	if p.Inviter != "" {
		if u, err := s.app.FindRecordById("users", p.Inviter); err == nil && u.GetString("name") != "" {
			m.inviter = u.GetString("name")
		}
	}
	link, err := team.InviteLink("", su)
	m.path = link
	return m, err
}

// run is every email job: check that the email is still wanted, write it, send it, and tell the
// queue what a failure means for the rest of the lane.
func (s *Service) run(ctx context.Context, j jobs.Job, prepare func(jobs.Job, payload) (mailTo, error)) error {
	cfg := s.current.Load()
	if !cfg.on {
		return errOffNow
	}
	var p payload
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return jobs.Limit{MaxAttempts: 1, Err: err}
	}
	if notification(j.Kind) {
		if err := s.hold(cfg); err != nil {
			return err
		}
	}
	m, err := prepare(j, p)
	if err != nil {
		return err
	}
	if err := s.deliver(ctx, cfg, j.Kind, j.ID, m); err != nil {
		log.Printf("Couldn't send %s job %s: %v", j.Kind, j.ID, err)
		if s.current.Load().account != cfg.account {
			return err
		}
		return s.steer(j, err)
	}
	if m.sent != nil {
		if err := m.sent(); err != nil { // it did go out, so it mustn't go out again
			log.Printf("Couldn't note that %s job %s was sent: %v", j.Kind, j.ID, err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent++
	s.rates = 0
	delete(s.limitedAt, j.ID)
	return nil
}

// steer turns a failed send into what the queue should do next.
func (s *Service) steer(j jobs.Job, err error) error {
	c := classify(err)
	s.mu.Lock()
	defer s.mu.Unlock()
	if c == classRate {
		if s.rates++; s.rates >= 3 {
			c = classLimit
		}
	} else {
		s.rates = 0
	}
	var e *sendError
	permanent := errors.As(err, &e) && e.code >= 500
	switch c {
	case classRate:
		return jobs.Pause{For: ratePause, Reason: string(c), Err: err}
	case classLimit:
		// If another email got through since this one last hit the limit, the limit isn't the
		// provider's but this email's, so it uses up its attempts.
		before, again := s.limitedAt[j.ID]
		s.limitedAt[j.ID] = s.sent
		return jobs.Pause{For: limitPause, Reason: string(c), CountAttempt: again && s.sent > before, Err: err}
	case classConnection:
		return jobs.Pause{For: connectionPause, Reason: string(c), CountAttempt: true, Err: err}
	case classRefused:
		return jobs.Limit{MaxAttempts: refusedTries, Err: err}
	case classRecipient:
		tries := len(backoff) + 1 // the full backoff
		if permanent {
			tries = refusedTries
		}
		return jobs.Limit{MaxAttempts: tries, OwnFault: true, Err: err}
	}
	return err
}

// deliver writes one email and hands it to the mail server. job is the id of its job, "" for none.
func (s *Service) deliver(ctx context.Context, cfg *setup, kind, job string, m mailTo) error {
	b, err := s.brand()
	if err != nil {
		return err
	}
	if m.as != "" {
		kind = m.as
	}
	c, err := compose(kind, b, m)
	if err != nil {
		return err
	}
	if m.stop != "" {
		c.id = job // so a duplicate after a crash is recognisable as the same message
	}
	msg, err := buildMessage(b.BoardName(), cfg.from, m.to, c, time.Now())
	if err != nil {
		return err
	}
	if err := s.waitTurn(ctx); err != nil {
		return err
	}
	if job != "" {
		if err := s.q.SetScope(job, cfg.account); err != nil {
			return err
		}
	}
	err = s.smtp.send(ctx, cfg.server, cfg.from, m.to, msg, sendTimeout)
	if err != nil && classify(err) == classLimit {
		if err := s.learnDayLimit(cfg, err); err != nil {
			log.Printf("Couldn't note the provider's daily limit: %v", err)
		}
	}
	return err
}

// waitTurn leaves a gap between emails: providers cap how many they take per second.
func (s *Service) waitTurn(ctx context.Context) error {
	s.mu.Lock()
	at := s.lastSend.Add(sendGap)
	if now := time.Now(); at.Before(now) {
		at = now
	}
	s.lastSend = at
	s.mu.Unlock()
	select {
	case <-time.After(time.Until(at)):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) brand() (brand, error) {
	r, err := settingsRecord(s.app)
	if err != nil {
		return brand{}, err
	}
	b := brand{AppName: s.appName(), Board: s.baseURL, Color: r.GetString("primaryColor")}
	// Mail apps don't show SVG, and Outlook doesn't show WebP.
	if f := r.GetString("logo"); strings.HasSuffix(strings.ToLower(f), ".png") {
		b.Logo = s.baseURL + "/api/files/settings/" + r.Id + "/" + f
	}
	return b, nil
}

// SendTest sends the test email right away, outside the queue.
func (s *Service) SendTest(ctx context.Context, to string) error {
	cfg := s.current.Load()
	if !cfg.on {
		return errOff
	}
	s.mu.Lock()
	soon := time.Since(s.lastTest) < testCooldown
	if !soon {
		s.lastTest = time.Now()
	}
	s.mu.Unlock()
	if soon {
		return errTestTooSoon
	}
	if err := s.deliver(ctx, cfg, kindTest, "", mailTo{to: to}); err != nil {
		log.Printf("The test email failed: %v", err)
		return explain(err, cfg.resend())
	}
	// Only a test past the known limit shows that the limit went up. One below it proves nothing,
	// and forgetting then would spend what is kept for password resets.
	if beyond, err := s.beyondDayLimit(cfg); err != nil {
		log.Printf("Couldn't check the provider's daily limit: %v", err)
	} else if beyond {
		if err := setDayLimit(s.app, 0, "", dbx.HashExp{"emailAccount": cfg.account}); err != nil {
			log.Printf("Couldn't clear the provider's daily limit: %v", err)
		}
	}
	if s.current.Load().account == cfg.account {
		s.recovered(kindTest, cfg.account)
	} else if err := s.q.RecordDone(s.app, Lane, jobs.Spec{Kind: kindTest, Scope: cfg.account}); err != nil {
		log.Printf("Couldn't note that the test email went out: %v", err)
	}
	return nil
}
