package mail

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// Kind is a kind of notification people can switch off. The names are also the keys of
// users.notify, of the profile's switches and of the unsubscribe links.
type Kind string

const (
	KindShipped   Kind = "shipped"
	KindChangelog Kind = "changelog"
	KindReplies   Kind = "replies"
	KindAll       Kind = "all" // for unsubscribing only
)

// kinds are the ones with a switch of their own.
var kinds = []Kind{KindShipped, KindChangelog, KindReplies}

func (k Kind) valid() bool {
	return k == KindShipped || k == KindChangelog || k == KindReplies
}

// wants is the SQL condition for user u getting emails of kind k: confirmed, not banned and not
// switched off. Anything in notify but an explicit false means on, a broken value included.
func wants(k Kind) string {
	return `u.verified = TRUE AND u.banned = FALSE
		AND COALESCE(CASE WHEN json_valid(u.notify) THEN json_type(u.notify, '$.` + string(k) + `') END, '') != 'false'`
}

// canOpen is the SQL condition for user u being able to open request r, whose board is b. It
// matches canSee in the requests package.
const canOpen = `((r.visible = TRUE AND b.isPublic = TRUE) OR r.author = u.id OR u.isAdmin = TRUE)`

// involved are the people a request matters to, per kind, as rows of (person, request).
var involved = map[Kind]string{
	KindShipped: `SELECT author AS person, id AS request FROM requests WHERE id IN (SELECT value FROM json_each({:requests}))
		UNION SELECT [[user]], request FROM votes WHERE request IN (SELECT value FROM json_each({:requests}))`,
	KindReplies: `SELECT author AS person, id AS request FROM requests WHERE id IN (SELECT value FROM json_each({:requests}))
		UNION SELECT author, request FROM comments WHERE internal = FALSE AND request IN (SELECT value FROM json_each({:requests}))`,
}

// who narrows an audience down. Requests is required for shipped and replies emails and means
// nothing for the changelog. User is one person, for the check before sending.
type who struct {
	Requests []string
	User     string
}

// recipient is someone who gets an email: about Request, when the kind is about one.
type recipient struct {
	User    string `db:"user"`
	Request string `db:"request"`
}

// audience is the one answer to who gets an email of kind k. The counts in the dashboard, the
// queueing and the check before sending all ask it, so they can't disagree.
func audience(app core.App, k Kind, w who) ([]recipient, error) {
	p := dbx.Params{}
	sql := `SELECT u.id AS [[user]], '' AS request FROM users u WHERE ` + wants(k)
	if people, ok := involved[k]; ok {
		if len(w.Requests) == 0 {
			return nil, nil
		}
		p["requests"] = idList(w.Requests)
		sql = `SELECT u.id AS [[user]], r.id AS request FROM (` + people + `) i
			JOIN users u ON u.id = i.person JOIN requests r ON r.id = i.request JOIN boards b ON b.id = r.board
			WHERE ` + wants(k) + ` AND ` + canOpen
	}
	if w.User != "" {
		sql += ` AND u.id = {:user}`
		p["user"] = w.User
	}
	var out []recipient
	err := app.DB().NewQuery(sql).Bind(p).All(&out)
	return out, err
}

// Subscribers is how many people get the changelog by email.
func (s *Service) Subscribers(app core.App) (int, error) {
	var n int
	err := app.DB().NewQuery(`SELECT COUNT(*) FROM users u WHERE ` + wants(KindChangelog)).Row(&n)
	return n, err
}

// completedOnly keeps the ids of requests that are Completed now, in their order.
func completedOnly(app core.App, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var found []string
	err := app.DB().NewQuery(`SELECT id FROM requests WHERE status = 'completed' AND mergedInto = ''
		AND id IN (SELECT value FROM json_each({:ids}))`).Bind(dbx.Params{"ids": idList(ids)}).Column(&found)
	return keep(ids, set(found)), err
}

// completers says who made each request Completed last: they get no email about it.
func completers(app core.App, ids []string) (map[string]string, error) {
	var rows []struct {
		Request string `db:"request"`
		Actor   string `db:"actor"`
	}
	// SQLite takes actor from the row with the latest time; rowid settles a shared millisecond.
	err := app.DB().NewQuery(`SELECT request, actor FROM activity a WHERE kind = 'status_changed' AND [[to]] = 'completed'
		AND request IN (SELECT value FROM json_each({:ids})) AND rowid = (
			SELECT l.rowid FROM activity l WHERE l.request = a.request AND l.kind = 'status_changed' ORDER BY l.created DESC, l.rowid DESC LIMIT 1)`).
		Bind(dbx.Params{"ids": idList(ids)}).All(&rows)
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.Request] = r.Actor
	}
	return out, err
}

// idList is ids as a JSON array, for json_each: one parameter, however many there are.
func idList(ids []string) string {
	if len(ids) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(ids) // strings always marshal
	return string(b)
}

func set(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// keep returns the ids that are in the set, in order and once each.
func keep(ids []string, in map[string]bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, id := range ids {
		if id = strings.TrimSpace(id); in[id] && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// stamp is t as PocketBase stores dates: text that sorts by time.
func stamp(t time.Time) string {
	d, _ := types.ParseDateTime(t.UTC())
	return d.String()
}
