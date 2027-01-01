package mail

import (
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// The notices table says who was told about which shipped request or changelog post. It is apart
// from the job queue, so the rules below don't depend on how long jobs are kept. Every read and
// write of it is in this file.
//
// A notice is written with the email's job and names it. It is on its way while that job is
// queued or running, sent once sentAt is set, and owed otherwise: a cancelled, skipped, expired
// or failed email leaves its notices owed without any clean-up.

const (
	aboutRequest = "request"
	aboutPost    = "post"
)

// roundGap is how long after an email the same news can be sent again.
const roundGap = 7 * 24 * time.Hour

const (
	onItsWay = `(n.sentAt = '' AND EXISTS (SELECT 1 FROM jobs j WHERE j.id = n.job AND j.state IN ('queued', 'running')))`
	owed     = `(n.sentAt = '' AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id = n.job AND j.state IN ('queued', 'running')))`
)

// notice is a person and what they were or are to be told about.
type notice struct {
	User    string `db:"user"`
	Subject string `db:"subject"`
}

func notices(app core.App, sql string, p dbx.Params) (map[notice]bool, error) {
	var rows []notice
	err := app.DB().NewQuery(sql).Bind(p).All(&rows)
	out := make(map[notice]bool, len(rows))
	for _, r := range rows {
		out[r] = true
	}
	return out, err
}

// toldRequests are the people who know that these requests shipped: an email is on its way, was
// sent after the request last changed its status (it is Completed, so since then), or was sent in
// the last 7 days.
func toldRequests(app core.App, ids []string, now time.Time) (map[notice]bool, error) {
	return notices(app, `SELECT n.[[user]], n.subject FROM notices n JOIN requests r ON r.id = n.subject
		WHERE n.kind = 'request' AND n.subject IN (SELECT value FROM json_each({:ids}))
		AND (`+onItsWay+` OR (n.sentAt != '' AND (n.sentAt >= r.statusChangedAt OR n.sentAt > {:since})))`,
		dbx.Params{"ids": idList(ids), "since": stamp(now.Add(-roundGap))})
}

// toldPost are the people who have the post, or will in a moment.
func toldPost(app core.App, post string, now time.Time) (map[notice]bool, error) {
	return notices(app, `SELECT n.[[user]], n.subject FROM notices n WHERE n.kind = 'post' AND n.subject = {:post}
		AND (`+onItsWay+` OR n.sentAt > {:since})`, dbx.Params{"post": post, "since": stamp(now.Add(-roundGap))})
}

// owedPost are the people whose email with the post never went out.
func owedPost(app core.App, post string) (map[notice]bool, error) {
	return notices(app, `SELECT n.[[user]], n.subject FROM notices n WHERE n.kind = 'post' AND n.subject = {:post} AND `+owed,
		dbx.Params{"post": post})
}

// note records, in the transaction that queued job, that it will tell user about these subjects.
func note(tx core.App, job, user, kind string, subjects []string, now time.Time) error {
	for _, id := range subjects {
		_, err := tx.NonconcurrentDB().NewQuery(`INSERT INTO notices (id, [[user]], kind, subject, job, sentAt, created, updated)
			VALUES ({:id}, {:user}, {:kind}, {:subject}, {:job}, '', {:now}, {:now})
			ON CONFLICT ([[user]], kind, subject) DO UPDATE SET job = excluded.job, sentAt = '', updated = excluded.updated`).
			Bind(dbx.Params{"id": core.GenerateDefaultRandomId(), "user": user, "kind": kind, "subject": id, "job": job, "now": stamp(now)}).Execute()
		if err != nil {
			return err
		}
	}
	return nil
}

// carried are the subjects job still has to tell its person about. One that another job took over,
// or that was already sent (this job ran before and crashed), isn't among them.
func carried(app core.App, job, kind string) (map[string]bool, error) {
	var ids []string
	err := app.DB().Select("subject").From("notices").Where(dbx.HashExp{"job": job, "kind": kind, "sentAt": ""}).Column(&ids)
	return set(ids), err
}

// markSent records that job's email, which named these subjects, was accepted.
func markSent(app core.App, job, kind string, subjects []string, now time.Time) error {
	if len(subjects) == 0 {
		return nil
	}
	_, err := app.NonconcurrentDB().NewQuery(`UPDATE notices SET sentAt = {:now}, updated = {:now}
		WHERE job = {:job} AND kind = {:kind} AND subject IN (SELECT value FROM json_each({:ids}))`).
		Bind(dbx.Params{"now": stamp(now), "job": job, "kind": kind, "ids": idList(subjects)}).Execute()
	return err
}

// markRequestsSent records acceptance even if a request was reopened during SMTP. Its old
// waiting notice may be gone or another job may now carry it; either way it has been delivered.
func markRequestsSent(tx core.App, job, user string, subjects []string, now time.Time) error {
	at := stamp(now)
	for _, subject := range subjects {
		_, err := tx.NonconcurrentDB().NewQuery(`INSERT INTO notices (id, [[user]], kind, subject, job, sentAt, created, updated)
			SELECT {:id}, {:user}, 'request', {:subject}, {:job}, {:now}, {:now}, {:now}
			WHERE EXISTS (SELECT 1 FROM users WHERE id = {:user})
				AND EXISTS (SELECT 1 FROM requests WHERE id = {:subject})
			ON CONFLICT ([[user]], kind, subject) DO UPDATE SET sentAt = MAX(notices.sentAt, excluded.sentAt), updated = excluded.updated`).
			Bind(dbx.Params{"id": core.GenerateDefaultRandomId(), "user": user, "subject": subject, "job": job, "now": at}).Execute()
		if err != nil {
			return err
		}
	}
	return nil
}

// dropWaiting takes a request off every email that hasn't gone out, once it isn't Completed any
// more: the next completion is news again. The emails keep whatever else they name.
func dropWaiting(tx core.App, requestID string) error {
	_, err := tx.NonconcurrentDB().NewQuery(`DELETE FROM notices WHERE kind = 'request' AND subject = {:id} AND sentAt = ''`).
		Bind(dbx.Params{"id": requestID}).Execute()
	return err
}

// dropUnsent forgets everything nobody has been told yet, for when email is turned off.
func dropUnsent(tx core.App) error {
	_, err := tx.NonconcurrentDB().NewQuery(`DELETE FROM notices WHERE sentAt = ''`).Execute()
	return err
}
