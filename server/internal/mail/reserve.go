package mail

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/jobs"
)

// The reserve keeps the last emails of a provider's daily limit for account emails. Providers
// don't say what the limit is, so it is learned: how many emails had gone out when a reply said
// the day's limit was reached. From then on notifications stop a little short of it.
const (
	reserved       = 10                 // kept for account emails
	minDayLimit    = 20                 // fewer emails than this in a day teach nothing
	dayLimitLife   = 7 * 24 * time.Hour // then it is learned again, or a bigger plan would go unnoticed
	holdForReserve = "reserve"
	holdForAddress = "address"
)

func notification(kind string) bool {
	return kind == kindShipped || kind == kindChangelog || kind == kindReply
}

// dayLimit is the limit as learned, or 0 when none is known or it is too old.
func (s *Service) dayLimit() (int, error) {
	r, err := settingsRecord(s.app)
	if err != nil {
		return 0, err
	}
	if at := r.GetDateTime("emailDayLimitAt").Time(); !at.Add(dayLimitLife).After(s.q.Now()) {
		return 0, nil
	}
	return r.GetInt("emailDayLimit"), nil
}

// setDayLimit writes only its own columns: saving the whole record could undo a branding edit made
// at the same moment.
func setDayLimit(app core.App, n int, at string) error {
	_, err := app.NonconcurrentDB().Update("settings", dbx.Params{"emailDayLimit": n, "emailDayLimitAt": at}, nil).Execute()
	return err
}

func forgetDayLimit(app core.App) error { return setDayLimit(app, 0, "") }

// noteAccount records that emails go through another account from now on.
func noteAccount(app core.App, at string) error {
	_, err := app.NonconcurrentDB().Update("settings", dbx.Params{"emailAccountAt": at}, nil).Execute()
	return err
}

// onResend reports whether emails go through Resend, whichever way it was set up.
func (s *Service) onResend() bool { return s.current.Load().host == ResendHost }

// inDay counts the emails that went out in the provider's day and says when there will be fewer
// than line. Resend's day is the UTC calendar day; for everyone else (Google Workspace, Amazon
// SES) it is the last 24 hours. Emails sent before the account changed don't count.
func (s *Service) inDay(line int) (sent int, below time.Time, err error) {
	now := s.q.Now().UTC()
	start := now.Add(-24 * time.Hour)
	if s.onResend() {
		start = now.Truncate(24 * time.Hour)
	}
	ends := start.Add(24 * time.Hour) // of Resend's day
	r, err := settingsRecord(s.app)
	if err != nil {
		return 0, time.Time{}, err
	}
	if since := r.GetDateTime("emailAccountAt").Time(); since.After(start) {
		start = since
	}
	// The jobs table remembers through a restart. Successes that sent nothing have a lastError.
	query := func(cols string) *dbx.SelectQuery {
		return s.app.DB().Select(cols).From("jobs").Where(dbx.HashExp{"state": "done", "lane": Lane, "lastError": ""}).
			AndWhere(dbx.NewExp("kind LIKE 'mail.%' AND updated >= {:start}", dbx.Params{"start": stamp(start)}))
	}
	if err := query("COUNT(*)").Row(&sent); err != nil {
		return 0, time.Time{}, err
	}
	if s.onResend() || sent < line || line < 1 {
		return sent, ends, nil
	}
	// Once the line-th newest email is a day old, fewer than line are left.
	var at string
	err = query("updated").OrderBy("updated DESC").Offset(int64(line - 1)).Limit(1).Row(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return sent, now, nil
	}
	if err != nil {
		return 0, time.Time{}, err
	}
	t, err := time.Parse("2006-01-02 15:04:05.000Z", at)
	return sent, t.Add(24*time.Hour + time.Millisecond), err
}

// hold keeps notifications waiting while there is no postal address to put in them, which the law
// asks of bulk email (CAN-SPAM, CASL), or while only the reserve is left. Saving the settings ends
// either at once.
func (s *Service) hold() error {
	r, err := settingsRecord(s.app)
	if err != nil {
		return err
	}
	if r.GetString("postalAddress") == "" {
		return jobs.Hold{Until: s.q.Now().Add(time.Hour), From: priorityReply, Reason: holdForAddress}
	}
	limit, err := s.dayLimit()
	if err != nil || limit == 0 {
		return err
	}
	line := limit - reserved
	sent, until, err := s.inDay(line)
	if err != nil || sent < line {
		return err
	}
	return jobs.Hold{Until: until, From: priorityReply, Reason: holdForReserve}
}

// learnDayLimit remembers how many emails went out before the provider said the day's limit was
// reached. A monthly limit, one person's quota or a burst says nothing about the day.
func (s *Service) learnDayLimit(reply error) error {
	var e *sendError
	if !errors.As(reply, &e) {
		return nil
	}
	text := strings.ToLower(e.text)
	daily := hasAny(text, "daily", "per day", "24 hour", "24-hour") || (s.onResend() && !strings.Contains(text, "month"))
	if !daily {
		return nil
	}
	sent, _, err := s.inDay(0)
	if err != nil || sent < minDayLimit {
		return err
	}
	// While a number is valid, a lower one doesn't replace it: the owner's app may share the
	// account and have used up most of one day.
	if known, err := s.dayLimit(); err != nil || sent <= known {
		return err
	}
	return setDayLimit(s.app, sent, stamp(s.q.Now()))
}

// beyondDayLimit reports whether the known limit's worth of emails had already gone out.
func (s *Service) beyondDayLimit() (bool, error) {
	limit, err := s.dayLimit()
	if err != nil || limit == 0 {
		return false, err
	}
	sent, _, err := s.inDay(0)
	return sent >= limit, err
}
