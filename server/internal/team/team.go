// Package team manages admins: PocketBase superusers, each linked by email to a users profile.
package team

import (
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"

	"github.com/hacker4ofakind/lort/server/internal/refusal"
)

var (
	ErrRemoveSelf = errors.New("you can't remove yourself")
	ErrLastAdmin  = errors.New("a board needs at least one admin")
)

// InviteValidity is how long an invite link works.
const InviteValidity = 7 * 24 * time.Hour

// The pages an emailed or copied link opens; the token goes at the end.
const (
	InvitePath = "/dashboard/invite?token="
	ResetPath  = "/reset-password?token="
	VerifyPath = "/verify?token="
)

// NameFromEmail is the default display name: the part before the @.
func NameFromEmail(email string) string {
	name, _, _ := strings.Cut(email, "@")
	if len(name) > 60 {
		name = name[:60]
	}
	return name
}

// Profile returns the users record linked to superuser, creating or promoting it as needed.
func Profile(app core.App, superuser *core.Record) (*core.Record, error) {
	email := superuser.Email()
	p, err := app.FindAuthRecordByEmail("users", email)
	if err != nil {
		c, err := app.FindCollectionByNameOrId("users")
		if err != nil {
			return nil, err
		}
		p = core.NewRecord(c)
		p.SetEmail(email)
		p.SetRandomPassword()
		p.SetVerified(true)
		p.Set("name", NameFromEmail(email))
	}
	if p.IsNew() || !p.GetBool("isAdmin") {
		// Anyone can sign up with someone else's email, and confirming it only proves that
		// someone reads the inbox, not who chose the password. So an existing account loses its
		// password and sessions before it gains team rights; the admin reaches it through
		// /api/lort/team/me from now on. An account that is already the team's is left alone:
		// this runs on every team request.
		if !p.IsNew() {
			p.SetRandomPassword()
			p.RefreshTokenKey()
			p.SetVerified(true)
		}
		p.Set("isAdmin", true)
		if err := app.Save(p); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// HasAdmin reports whether a real superuser exists. PocketBase's installer account
// (__pbinstaller@example.com) doesn't count.
func HasAdmin(app core.App) (bool, error) {
	n, err := app.CountRecords(core.CollectionNameSuperusers, dbx.Not(dbx.HashExp{"email": core.DefaultInstallerEmail}))
	return n > 0, err
}

// SeedFirstAdmin creates the first superuser and profile from setup's answers, and removes
// PocketBase's installer account if an older boot left one. It does nothing once a real
// superuser exists.
func SeedFirstAdmin(app core.App, email, password string) error {
	if email == "" || password == "" {
		return nil
	}
	if has, err := HasAdmin(app); err != nil || has {
		return err
	}
	c, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		return err
	}
	return app.RunInTransaction(func(tx core.App) error {
		su := core.NewRecord(c)
		su.SetEmail(email)
		su.SetPassword(password)
		if err := tx.Save(su); err != nil {
			return err
		}
		if _, err := Profile(tx, su); err != nil {
			return err
		}
		if installer, err := tx.FindAuthRecordByEmail(core.CollectionNameSuperusers, core.DefaultInstallerEmail); err == nil {
			return tx.Delete(installer)
		}
		return nil
	})
}

// Member is one row of Settings → Team.
type Member struct {
	ID      string    `json:"id"`
	Email   string    `json:"email"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
}

// List returns every admin, oldest first.
func List(app core.App) ([]Member, error) {
	sus, err := app.FindRecordsByFilter(core.CollectionNameSuperusers, "", "created", 0, 0)
	if err != nil {
		return nil, err
	}
	out := make([]Member, 0, len(sus))
	for _, su := range sus {
		m := Member{ID: su.Id, Email: su.Email(), Created: su.GetDateTime("created").Time()}
		if p, err := app.FindAuthRecordByEmail("users", su.Email()); err == nil {
			m.Name = p.GetString("name")
		}
		out = append(out, m)
	}
	return out, nil
}

// Invite creates a superuser for email if there is none, with its board profile, and returns it.
func Invite(app core.App, email string) (*core.Record, error) {
	su, err := app.FindAuthRecordByEmail(core.CollectionNameSuperusers, email)
	if err != nil {
		c, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
		if err != nil {
			return nil, err
		}
		su = core.NewRecord(c)
		su.SetEmail(email)
		su.SetPassword(security.RandomString(32))
		if err := app.Save(su); err != nil {
			return nil, err
		}
	}
	if _, err := Profile(app, su); err != nil {
		return nil, err
	}
	return su, nil
}

// InviteLink returns a link that lets an invited admin set a password. It works for 7 days.
func InviteLink(baseURL string, su *core.Record) (string, error) {
	token, err := su.NewPasswordResetToken()
	if err != nil {
		return "", err
	}
	return strings.TrimRight(baseURL, "/") + InvitePath + token, nil
}

// Remove deletes an admin's superuser and demotes their profile.
func Remove(app core.App, actor *core.Record, id string) error {
	if actor.Id == id {
		return ErrRemoveSelf
	}
	return app.RunInTransaction(func(tx core.App) error {
		if n, err := tx.CountRecords(core.CollectionNameSuperusers); err != nil || n <= 1 {
			if err != nil {
				return err
			}
			return ErrLastAdmin
		}
		su, err := tx.FindRecordById(core.CollectionNameSuperusers, id)
		if err != nil {
			return err
		}
		if p, err := tx.FindAuthRecordByEmail("users", su.Email()); err == nil {
			p.Set("isAdmin", false)
			if err := tx.Save(p); err != nil {
				return err
			}
		}
		return tx.Delete(su)
	})
}

// ResetLink returns a password reset link for a board user (works without email).
func ResetLink(app core.App, baseURL, userID string) (string, error) {
	u, err := app.FindRecordById("users", userID)
	if err != nil {
		return "", err
	}
	token, err := u.NewPasswordResetToken()
	if err != nil {
		return "", err
	}
	return strings.TrimRight(baseURL, "/") + ResetPath + token, nil
}

// Summary is what the avatar popover shows about a user.
type Summary struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Email    string    `json:"email"`
	Joined   time.Time `json:"joined"`
	Requests int64     `json:"requests"`
	Votes    int64     `json:"votes"`
	Verified bool      `json:"verified"`
	Banned   bool      `json:"banned"`
	Team     bool      `json:"team"`
}

func UserSummary(app core.App, userID string) (Summary, error) {
	u, err := app.FindRecordById("users", userID)
	if err != nil {
		return Summary{}, err
	}
	reqs, _ := app.CountRecords("requests", dbx.HashExp{"author": u.Id})
	votes, _ := app.CountRecords("votes", dbx.HashExp{"user": u.Id})
	return Summary{
		ID: u.Id, Name: u.GetString("name"), Email: u.Email(), Joined: u.GetDateTime("created").Time(),
		Requests: reqs, Votes: votes, Verified: u.Verified(), Banned: u.GetBool("banned"), Team: u.GetBool("isAdmin"),
	}, nil
}

// SetBanned bans or unbans a board user. Admins can't be banned.
func SetBanned(app core.App, userID string, banned bool) error {
	u, err := app.FindRecordById("users", userID)
	if err != nil {
		return err
	}
	if u.GetBool("isAdmin") && banned {
		return refusal.New("admins can't be banned")
	}
	u.Set("banned", banned)
	return app.Save(u)
}

// ErrBadEmail is returned for an address that can't be an email.
var ErrBadEmail = refusal.New("enter an email address like name@example.com")

// UserByEmail returns the board user with this email, creating an unverified account with a
// random password when there is none. The team uses it to post a request for someone; that
// person can claim the account later through a password reset link.
func UserByEmail(app core.App, email string) (*core.Record, error) {
	addr, err := mail.ParseAddress(strings.TrimSpace(email))
	if err != nil || addr.Name != "" {
		return nil, ErrBadEmail
	}
	if u, err := app.FindAuthRecordByEmail("users", addr.Address); err == nil {
		return u, nil
	}
	c, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return nil, err
	}
	u := core.NewRecord(c)
	u.SetEmail(addr.Address)
	u.SetRandomPassword()
	u.Set("name", NameFromEmail(addr.Address))
	if err := app.Save(u); err != nil {
		return nil, err
	}
	return u, nil
}
