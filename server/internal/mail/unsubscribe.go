package mail

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"

	"github.com/hacker4ofakind/lort/server/internal/refusal"
)

// Where the links in the emails lead: the page that asks, and the address mail apps post to.
const (
	UnsubscribePath    = "/unsubscribe"
	unsubscribeAPIPath = "/api/lort/unsubscribe"
)

var (
	ErrBadLink = errors.New("That unsubscribe link doesn't work.")
	ErrBadKind = refusal.New("That unsubscribe link doesn't work.")

	errBadSwitch = refusal.New("Turn each kind of email on or off.")
)

// unsubscribeQuery is the part of an unsubscribe address after the path.
func unsubscribeQuery(token string, k Kind) string {
	return "?token=" + url.QueryEscape(token) + "&kind=" + url.QueryEscape(string(k))
}

// giveToken gives every new account its unsubscribe token, whichever way it is made.
func giveToken(e *core.RecordEvent) error {
	if e.Record.GetString("unsubscribeToken") == "" {
		e.Record.Set("unsubscribeToken", security.RandomString(32))
	}
	return e.Next()
}

// Unsubscribe switches emails of kind k off for the person token belongs to. The token does
// nothing else and never expires: people unsubscribe from old emails.
func (s *Service) Unsubscribe(token string, k Kind) error {
	off := map[Kind]bool{k: false}
	if k == KindAll {
		off = map[Kind]bool{KindShipped: false, KindChangelog: false, KindReplies: false}
	} else if !k.valid() {
		return ErrBadKind
	}
	if token == "" {
		return ErrBadLink
	}
	return s.app.RunInTransaction(func(tx core.App) error {
		u, err := tx.FindFirstRecordByFilter("users", "unsubscribeToken = {:token}", dbx.Params{"token": token})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrBadLink
		}
		if err != nil {
			return err
		}
		// Only this column: a profile that no longer passes validation must still be able to leave.
		_, err = tx.NonconcurrentDB().Update("users", dbx.Params{"notify": withSwitches(u, off)}, dbx.HashExp{"id": u.Id}).Execute()
		return err
	})
}

// withSwitches is u's notify value with changes applied. Everything else in it stays.
func withSwitches(u *core.Record, changes map[Kind]bool) string {
	all := map[string]any{}
	if err := json.Unmarshal([]byte(u.GetString("notify")), &all); err != nil || all == nil {
		all = map[string]any{} // null, or not an object: everything is on
	}
	for k, on := range changes {
		all[string(k)] = on
	}
	b, _ := json.Marshal(all) // it came from JSON
	return string(b)
}

// Switches reads the profile's email switches from a request body: {shipped?, changelog?,
// replies?}, each true or false.
func Switches(body any) (map[Kind]bool, error) {
	in, ok := body.(map[string]any)
	if !ok {
		return nil, errBadSwitch
	}
	out := map[Kind]bool{}
	for name, v := range in {
		on, isBool := v.(bool)
		if k := Kind(name); !isBool || !k.valid() {
			return nil, errBadSwitch
		}
		out[Kind(name)] = on
	}
	return out, nil
}

// ApplySwitches sets changes on u as it is stored now, so a page that was open for a while can't
// undo an unsubscribe made elsewhere. The caller saves u, in the same transaction.
func ApplySwitches(tx core.App, u *core.Record, changes map[Kind]bool) error {
	fresh, err := tx.FindRecordById("users", u.Id)
	if err != nil {
		return err
	}
	u.Set("notify", withSwitches(fresh, changes))
	return nil
}

// showOwnSwitches lets people see their own email switches, which are hidden from everyone else.
func showOwnSwitches(e *core.RecordEnrichEvent) error {
	if a := e.RequestInfo.Auth; a != nil && a.Id == e.Record.Id && a.Collection().Name == "users" {
		e.Record.Unhide("notify")
	}
	return e.Next()
}
