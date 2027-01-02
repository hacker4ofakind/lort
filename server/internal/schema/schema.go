// Package schema creates and updates Lort's PocketBase collections.
//
// Ensure is idempotent: it is registered as a migration for real installs and called
// directly by tests, so the schema lives in exactly one place.
package schema

import (
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

const (
	Users      = "users"
	Boards     = "boards"
	Tags       = "tags"
	Requests   = "requests"
	Votes      = "votes"
	Comments   = "comments"
	Activity   = "activity"
	Changelogs = "changelogs"
	Settings   = "settings"
	Jobs       = "jobs"
	Notices    = "notices"
)

const imageMax = 5 << 20

var imageTypes = []string{"image/png", "image/jpeg", "image/webp", "image/gif"}

// Ensure creates or updates every Lort collection, the FTS index and the rate limits.
func Ensure(app core.App) error {
	return app.RunInTransaction(func(tx core.App) error {
		steps := []func(core.App) error{
			ensureUsers, ensureSuperusers, ensureBoards, ensureTags, ensureRequests, ensureVotes,
			ensureComments, ensureActivity, ensureChangelogs, backfillStatusTime, ensureSettings, ensureJobs, ensureNotices, ensureSearch, ensureRateLimits,
		}
		for _, step := range steps {
			if err := step(tx); err != nil {
				return err
			}
		}
		return nil
	})
}

// collection returns the existing collection or a new base collection with created/updated fields.
func collection(app core.App, name string) *core.Collection {
	c, err := app.FindCollectionByNameOrId(name)
	if err == nil {
		return c
	}
	c = core.NewBaseCollection(name)
	c.Fields.Add(
		&core.AutodateField{Name: "created", OnCreate: true},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	)
	return c
}

// add adds f unless a field with the same name already exists.
func add(c *core.Collection, fields ...core.Field) {
	for _, f := range fields {
		if c.Fields.GetByName(f.GetName()) == nil {
			c.Fields.Add(f)
		}
	}
}

func id(app core.App, name string) string {
	c, err := app.FindCollectionByNameOrId(name)
	if err != nil {
		panic("schema: " + name + " must be created first")
	}
	return c.Id
}

func ensureUsers(app core.App) error {
	c, err := app.FindCollectionByNameOrId(Users)
	if err != nil {
		return err
	}
	add(c,
		&core.BoolField{Name: "isAdmin"},
		&core.BoolField{Name: "banned"},
		&core.JSONField{Name: "notify", MaxSize: 2000, Hidden: true},
		&core.TextField{Name: "unsubscribeToken", Hidden: true},
	)
	// Profiles are public, so hiding it from the output alone would leave it open to filters. Set on
	// existing boards too: add() skips fields that exist.
	c.Fields.GetByName("notify").SetHidden(true)
	c.AddIndex("idx_users_unsubscribeToken", true, "unsubscribeToken", "unsubscribeToken != ''")
	// People may edit their own name and avatar, never their admin or ban flags.
	c.UpdateRule = types.Pointer("id = @request.auth.id && @request.body.isAdmin:isset = false && @request.body.banned:isset = false")
	// Public profiles: anyone may read name and avatar; the email stays hidden by PocketBase.
	c.ListRule = types.Pointer("")
	c.ViewRule = types.Pointer("")
	// The verification and reset emails say how long their links work.
	c.VerificationToken.Duration = 24 * 60 * 60
	c.PasswordResetToken.Duration = 30 * 60
	noSignInAlerts(c)
	if err := app.Save(c); err != nil {
		return err
	}
	// People from before unsubscribe links existed get a token too. New ones get theirs from a hook.
	_, err = app.DB().NewQuery("UPDATE users SET unsubscribeToken = lower(hex(randomblob(16))) WHERE unsubscribeToken = ''").Execute()
	return err
}

// noSignInAlerts turns off PocketBase's own "new device" email. It is on by default and would
// start going out, unbranded, the day SMTP is set up.
func noSignInAlerts(c *core.Collection) { c.AuthAlert.Enabled = false }

// ensureSuperusers makes admin invite links (password reset tokens) last 7 days.
func ensureSuperusers(app core.App) error {
	c, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		return err
	}
	c.PasswordResetToken.Duration = 7 * 24 * 60 * 60
	noSignInAlerts(c)
	return app.Save(c)
}

func ensureBoards(app core.App) error {
	c := collection(app, Boards)
	add(c,
		&core.TextField{Name: "name", Required: true, Max: 60},
		&core.NumberField{Name: "order", OnlyInt: true},
		&core.BoolField{Name: "isPublic"},
		&core.BoolField{Name: "requireApproval"},
	)
	c.ListRule = types.Pointer("isPublic = true")
	c.ViewRule = types.Pointer("isPublic = true")
	return app.Save(c)
}

func ensureTags(app core.App) error {
	c := collection(app, Tags)
	add(c,
		&core.TextField{Name: "name", Required: true, Max: 40},
		&core.NumberField{Name: "order", OnlyInt: true},
	)
	c.ListRule = types.Pointer("")
	c.ViewRule = types.Pointer("")
	c.AddIndex("idx_tags_name", true, "name", "")
	return app.Save(c)
}

// publicRequest is the filter for requests anyone may see: visible, on a public board, not merged.
const publicRequest = "visible = true && board.isPublic = true && mergedInto = ''"

// mine matches the signed-in user's own records. The auth check matters: deleting an account
// empties its author fields, and an empty author would otherwise match an anonymous visitor.
const mine = "(@request.auth.id != '' && author = @request.auth.id)"

func ensureRequests(app core.App) error {
	c := collection(app, Requests)
	add(c,
		&core.RelationField{Name: "board", CollectionId: id(app, Boards), MaxSelect: 1, Required: true},
		&core.RelationField{Name: "author", CollectionId: id(app, Users), MaxSelect: 1},
		&core.TextField{Name: "title", Required: true, Min: 3, Max: 140},
		&core.TextField{Name: "body", Max: 10000},
		&core.FileField{Name: "images", MaxSelect: 3, MaxSize: imageMax, MimeTypes: imageTypes},
		&core.RelationField{Name: "tags", CollectionId: id(app, Tags), MaxSelect: 20},
		&core.SelectField{Name: "status", MaxSelect: 1, Required: true,
			Values: []string{"pending", "reviewing", "planned", "progress", "completed", "closed"}},
		&core.BoolField{Name: "visible"},
		&core.BoolField{Name: "awaitingApproval"},
		&core.NumberField{Name: "upvoteCount", OnlyInt: true},
		&core.NumberField{Name: "trendScore"},
		&core.TextField{Name: "mergedInto", Max: 15},
		&core.DateField{Name: "teamSeenAt"},
		// When the request entered its current status. Hooks keep it; clients can't write it.
		&core.DateField{Name: "statusChangedAt"},
	)
	protectImages(c)
	c.ListRule = types.Pointer(publicRequest + " || " + mine)
	// Merged requests leave the list but keep their page (it shows "Merged into …"), as long
	// as they were public; a hidden or private one stays hidden after a merge.
	c.ViewRule = types.Pointer("(visible = true && board.isPublic = true) || " + mine)
	// Creation goes through the record API so files work; the hooks package fills in
	// author, status, visibility and counts and rejects banned users.
	c.CreateRule = types.Pointer("@request.auth.id != '' && @request.auth.collectionName = 'users'")
	// Authors may edit their own request while it is still pending; triage happens in /api/lort.
	// Moving it to another board is the team's call (boards decide visibility and approval).
	c.UpdateRule = types.Pointer(mine + " && status = 'pending' && @request.body.board:isset = false && @request.body.status:isset = false && @request.body.visible:isset = false && @request.body.awaitingApproval:isset = false && @request.body.upvoteCount:isset = false && @request.body.trendScore:isset = false && @request.body.mergedInto:isset = false && @request.body.teamSeenAt:isset = false && @request.body.statusChangedAt:isset = false && @request.body.author:isset = false")
	c.DeleteRule = nil
	c.AddIndex("idx_requests_board_status", false, "board, status", "")
	c.AddIndex("idx_requests_trend", false, "trendScore", "")
	c.AddIndex("idx_requests_status_time", false, "status, statusChangedAt", "")
	return app.Save(c)
}

// protectImages makes downloads of a collection's images follow its ViewRule. Requests without
// a file token are checked as anonymous, so public images keep working without one.
func protectImages(c *core.Collection) {
	if f, ok := c.Fields.GetByName("images").(*core.FileField); ok {
		f.Protected = true
	}
}

func ensureVotes(app core.App) error {
	c := collection(app, Votes)
	add(c,
		&core.RelationField{Name: "user", CollectionId: id(app, Users), MaxSelect: 1, Required: true, CascadeDelete: true},
		&core.RelationField{Name: "request", CollectionId: id(app, Requests), MaxSelect: 1, Required: true, CascadeDelete: true},
	)
	// Votes are only written by /api/lort/requests/{id}/vote and merges.
	c.ListRule = types.Pointer("user = @request.auth.id")
	c.ViewRule = types.Pointer("user = @request.auth.id")
	c.AddIndex("idx_votes_user_request", true, "user, request", "")
	return app.Save(c)
}

func ensureComments(app core.App) error {
	c := collection(app, Comments)
	add(c,
		&core.RelationField{Name: "request", CollectionId: id(app, Requests), MaxSelect: 1, Required: true, CascadeDelete: true},
		&core.RelationField{Name: "author", CollectionId: id(app, Users), MaxSelect: 1},
		&core.TextField{Name: "parent", Max: 15},
		&core.TextField{Name: "body", Required: true, Max: 5000},
		&core.FileField{Name: "images", MaxSelect: 3, MaxSize: imageMax, MimeTypes: imageTypes},
		&core.BoolField{Name: "internal"},
	)
	protectImages(c)
	c.ListRule = types.Pointer("internal = false && request.visible = true && request.board.isPublic = true")
	c.ViewRule = c.ListRule
	c.CreateRule = types.Pointer("@request.auth.id != '' && @request.auth.collectionName = 'users'")
	c.DeleteRule = types.Pointer(mine)
	return app.Save(c)
}

func ensureActivity(app core.App) error {
	c := collection(app, Activity)
	add(c,
		&core.RelationField{Name: "request", CollectionId: id(app, Requests), MaxSelect: 1, Required: true, CascadeDelete: true},
		&core.RelationField{Name: "actor", CollectionId: id(app, Users), MaxSelect: 1},
		&core.TextField{Name: "actorName", Max: 120},
		&core.SelectField{Name: "kind", MaxSelect: 1, Required: true,
			Values: []string{"created", "status_changed", "merged_in", "merged_from", "board_changed"}},
		&core.TextField{Name: "from", Max: 40},
		&core.TextField{Name: "to", Max: 40},
		// On a status change: when the request entered `from`, so Undo can put that time back.
		&core.DateField{Name: "statusSince"},
	)
	c.ListRule = types.Pointer("request.visible = true && request.board.isPublic = true")
	c.ViewRule = c.ListRule
	c.AddIndex("idx_activity_request_created", false, "request, created", "")
	return app.Save(c)
}

// ensureChangelogs is the changelog. Every rule is nil (superusers only): the public reads go
// through /api/lort, and the dashboard edits drafts through the record API as a superuser,
// guarded by the changelog package's hooks. Files are not protected, so covers load for link
// crawlers; their URLs carry the record id and a random suffix, so a draft's can't be guessed.
func ensureChangelogs(app core.App) error {
	c := collection(app, Changelogs)
	add(c,
		&core.TextField{Name: "title", Max: 160},
		&core.TextField{Name: "slug", Max: 80},
		&core.BoolField{Name: "slugCustom"},
		&core.TextField{Name: "body", Max: 100000},
		&core.TextField{Name: "excerpt", Max: 240},
		&core.FileField{Name: "cover", MaxSelect: 1, MaxSize: imageMax, MimeTypes: imageTypes},
		&core.FileField{Name: "images", MaxSelect: 30, MaxSize: imageMax, MimeTypes: imageTypes},
		&core.SelectField{Name: "labels", MaxSelect: 3, Values: []string{"new", "improved", "fixed"}},
		&core.RelationField{Name: "requests", CollectionId: id(app, Requests), MaxSelect: 50},
		&core.SelectField{Name: "state", MaxSelect: 1, Required: true, Values: []string{"draft", "scheduled", "published"}},
		&core.DateField{Name: "publishAt"},
		&core.DateField{Name: "publishedAt"},
		&core.DateField{Name: "lastEmailedAt"},
		&core.BoolField{Name: "completeAttached"},
		&core.RelationField{Name: "author", CollectionId: id(app, Users), MaxSelect: 1},
		&core.RelationField{Name: "scheduledBy", CollectionId: id(app, Users), MaxSelect: 1},
		&core.TextField{Name: "publishError", Max: 300},
		// Rises by one on every content save, so an edit made from a stale copy is refused.
		&core.NumberField{Name: "revision", OnlyInt: true},
		// The requests this post marked as completed, whoever has been told so far.
		&core.JSONField{Name: "completedRequests", MaxSize: 20000},
	)
	// Display thumbs: the cover's share size, and a width-capped size for body images.
	c.Fields.GetByName("cover").(*core.FileField).Thumbs = []string{"1200x630", "1600x0"}
	c.Fields.GetByName("images").(*core.FileField).Thumbs = []string{"1600x0"}
	c.ListRule, c.ViewRule, c.CreateRule, c.UpdateRule, c.DeleteRule = nil, nil, nil, nil, nil
	// An untitled draft has no slug yet, so only real slugs must be unique.
	c.AddIndex("idx_changelogs_slug", true, "slug", "slug != ''")
	c.AddIndex("idx_changelogs_state_published", false, "state, publishedAt", "")
	c.AddIndex("idx_changelogs_state_publishAt", false, "state, publishAt", "")
	return app.Save(c)
}

// backfillStatusTime fills statusChangedAt on requests that predate the field: the time of the
// latest status change or merge, else the time the request was created. It runs after
// ensureActivity (a fresh install has no activity table while requests are made) and does
// nothing once every row has a value. Both columns use PocketBase's stored text format, so
// MAX and comparisons order correctly.
func backfillStatusTime(app core.App) error {
	_, err := app.DB().NewQuery(`
		UPDATE requests SET statusChangedAt = COALESCE(
			(SELECT MAX(created) FROM activity WHERE request = requests.id AND kind IN ('status_changed', 'merged_in')),
			created)
		WHERE statusChangedAt = '' OR statusChangedAt IS NULL`).Execute()
	return err
}

func ensureSettings(app core.App) error {
	c := collection(app, Settings)
	add(c,
		&core.TextField{Name: "appName", Max: 60},
		&core.FileField{Name: "logo", MaxSelect: 1, MaxSize: 2 << 20, MimeTypes: []string{"image/png", "image/svg+xml", "image/webp"}},
		&core.TextField{Name: "primaryColor", Pattern: `^#[0-9a-fA-F]{6}$`},
		&core.BoolField{Name: "showLandingCard"},
		&core.BoolField{Name: "roadmapPublic"},
		// Email was set up or turned off once, so .env no longer seeds it.
		&core.BoolField{Name: "emailConfigured"},
		// Who sends the notifications and where they are, for the foot of each one.
		&core.TextField{Name: "postalAddress", Max: 300},
		// The provider's daily limit as Lort met it, and when (mail/reserve.go). 0 means not known.
		&core.NumberField{Name: "emailDayLimit", OnlyInt: true},
		&core.DateField{Name: "emailDayLimitAt"},
		// Since when emails go through the account that is set up now: older ones don't count
		// toward its daily limit.
		&core.DateField{Name: "emailAccountAt"},
	)
	// The favicon is the logo's 64x64 thumb. Set on existing boards too: add() skips fields that exist.
	c.Fields.GetByName("logo").(*core.FileField).Thumbs = []string{"64x64"}
	// Superusers only. Public values are served by GET /api/lort/config.
	c.ListRule, c.ViewRule, c.CreateRule, c.UpdateRule, c.DeleteRule = nil, nil, nil, nil, nil
	if err := app.Save(c); err != nil {
		return err
	}
	if n, _ := app.CountRecords(c); n > 0 {
		return nil
	}
	r := core.NewRecord(c)
	r.Set("appName", "My app")
	r.Set("primaryColor", "#cc3a6d")
	r.Set("showLandingCard", true)
	r.Set("roadmapPublic", true)
	return app.Save(r)
}

// ensureJobs is the durable job queue. Only the jobs package touches it, mostly in raw SQL.
func ensureJobs(app core.App) error {
	c := collection(app, Jobs)
	add(c,
		&core.TextField{Name: "kind", Required: true, Max: 60},
		&core.TextField{Name: "lane", Required: true, Max: 40},
		&core.TextField{Name: "key", Max: 120},
		&core.JSONField{Name: "payload", MaxSize: 20000},
		&core.NumberField{Name: "priority", OnlyInt: true}, // lower first
		&core.DateField{Name: "runAt"},
		&core.DateField{Name: "expiresAt"}, // empty means never
		&core.NumberField{Name: "attempts", OnlyInt: true},
		&core.SelectField{Name: "state", MaxSelect: 1, Required: true,
			Values: []string{"queued", "running", "done", "failed", "cancelled"}},
		&core.TextField{Name: "lastError", Max: 500},
		&core.BoolField{Name: "ownFault"}, // it failed through its own fault, not the lane's
	)
	c.ListRule, c.ViewRule, c.CreateRule, c.UpdateRule, c.DeleteRule = nil, nil, nil, nil, nil
	c.AddIndex("idx_jobs_state_lane_runAt", false, "state, lane, runAt", "")
	c.AddIndex("idx_jobs_key", false, "`key`", "")
	return app.Save(c)
}

// ensureNotices is who was told about which shipped request or changelog post. Only the mail
// package touches it (notices.go), in raw SQL. Nothing prunes it.
func ensureNotices(app core.App) error {
	c := collection(app, Notices)
	add(c,
		&core.RelationField{Name: "user", CollectionId: id(app, Users), MaxSelect: 1, Required: true, CascadeDelete: true},
		&core.SelectField{Name: "kind", MaxSelect: 1, Required: true, Values: []string{"request", "post"}},
		&core.TextField{Name: "subject", Required: true, Max: 15}, // the request's or post's id
		&core.TextField{Name: "job", Max: 15},                     // the job that carries the email
		&core.DateField{Name: "sentAt"},                           // empty until the email was accepted
	)
	c.ListRule, c.ViewRule, c.CreateRule, c.UpdateRule, c.DeleteRule = nil, nil, nil, nil, nil
	c.AddIndex("idx_notices_user_subject", true, "user, kind, subject", "")
	c.AddIndex("idx_notices_subject", false, "kind, subject", "")
	c.AddIndex("idx_notices_job", false, "job", "")
	return app.Save(c)
}

// ensureSearch keeps an FTS5 index of request titles and bodies in sync with triggers, plus
// its vocabulary (every distinct indexed word), which search uses to forgive typos.
func ensureSearch(app core.App) error {
	_, err := app.DB().NewQuery(`
		CREATE VIRTUAL TABLE IF NOT EXISTS requests_fts USING fts5(
			title, body, content='requests', content_rowid='rowid', tokenize='porter unicode61'
		);
		CREATE VIRTUAL TABLE IF NOT EXISTS requests_fts_vocab USING fts5vocab(requests_fts, 'row');
		CREATE TRIGGER IF NOT EXISTS requests_fts_ai AFTER INSERT ON requests BEGIN
			INSERT INTO requests_fts(rowid, title, body) VALUES (new.rowid, new.title, new.body);
		END;
		CREATE TRIGGER IF NOT EXISTS requests_fts_ad AFTER DELETE ON requests BEGIN
			INSERT INTO requests_fts(requests_fts, rowid, title, body) VALUES ('delete', old.rowid, old.title, old.body);
		END;
		CREATE TRIGGER IF NOT EXISTS requests_fts_au AFTER UPDATE OF title, body ON requests BEGIN
			INSERT INTO requests_fts(requests_fts, rowid, title, body) VALUES ('delete', old.rowid, old.title, old.body);
			INSERT INTO requests_fts(rowid, title, body) VALUES (new.rowid, new.title, new.body);
		END;
	`).Execute()
	return err
}

func ensureRateLimits(app core.App) error {
	s := app.Settings()
	s.RateLimits.Enabled = true
	s.RateLimits.Rules = []core.RateLimitRule{
		{Label: "*:auth", MaxRequests: 5, Duration: 10},
		{Label: "users:create", MaxRequests: 3, Duration: 60},
		{Label: "users:requestVerification", MaxRequests: 5, Duration: 60},
		{Label: "users:requestPasswordReset", MaxRequests: 5, Duration: 60},
		{Label: "requests:create", MaxRequests: 5, Duration: 60},
		{Label: "comments:create", MaxRequests: 10, Duration: 60},
		{Label: "/api/lort/requests/", Audience: "@auth", MaxRequests: 60, Duration: 60},
		{Label: "/api/", MaxRequests: 300, Duration: 10},
	}
	return app.Save(s)
}
