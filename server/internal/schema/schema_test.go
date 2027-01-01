package schema_test

import (
	"testing"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/schema"
	"github.com/hacker4ofakind/lort/server/internal/testutil"
)

func TestEnsureIsIdempotent(t *testing.T) {
	app := testutil.NewApp(t)
	if err := schema.Ensure(app); err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	for _, name := range []string{"boards", "tags", "requests", "votes", "comments", "activity", "changelogs", "settings"} {
		if _, err := app.FindCollectionByNameOrId(name); err != nil {
			t.Errorf("missing collection %s", name)
		}
	}
	if n, _ := app.CountRecords("settings"); n != 1 {
		t.Errorf("settings records = %d, want 1", n)
	}
}

func TestSearchIndexFollowsRequests(t *testing.T) {
	app := testutil.NewApp(t)
	b := testutil.Board(t, app, "Features", true, false)
	u := testutil.User(t, app, "mara@example.com")
	r := testutil.Request(t, app, b, u, "Dark mode for the editor", "pending", 1)

	count := func(q string) int {
		var n int
		err := app.DB().NewQuery("SELECT count(*) FROM requests_fts WHERE requests_fts MATCH {:q}").
			Bind(dbx.Params{"q": q}).Row(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count("dark") != 1 {
		t.Fatal("new request not indexed")
	}
	r.Set("title", "Night theme for the editor")
	if err := app.Save(r); err != nil {
		t.Fatal(err)
	}
	if count("dark") != 0 || count("night") != 1 {
		t.Fatal("updated title not reindexed")
	}
	if err := app.Delete(r); err != nil {
		t.Fatal(err)
	}
	if count("night") != 0 {
		t.Fatal("deleted request still indexed")
	}
}

// The favicon links to the logo's 64x64 thumb, so boards created before it existed get it too.
func TestLogoHasAFaviconThumb(t *testing.T) {
	app := testutil.NewApp(t)
	c, err := app.FindCollectionByNameOrId("settings")
	if err != nil {
		t.Fatal(err)
	}
	c.Fields.GetByName("logo").(*core.FileField).Thumbs = nil
	if err := app.Save(c); err != nil {
		t.Fatal(err)
	}
	if err := schema.Ensure(app); err != nil {
		t.Fatal(err)
	}
	c, _ = app.FindCollectionByNameOrId("settings")
	if got := c.Fields.GetByName("logo").(*core.FileField).Thumbs; len(got) != 1 || got[0] != "64x64" {
		t.Errorf("logo thumbs = %v, want [64x64]", got)
	}
}

func TestBackfillStatusTime(t *testing.T) {
	app := testutil.NewApp(t)
	b := testutil.Board(t, app, "Features", true, false)
	u := testutil.User(t, app, "mara@example.com")
	withHistory := testutil.Request(t, app, b, u, "Has history", "planned", 0)
	noHistory := testutil.Request(t, app, b, u, "No history", "pending", 0)

	ac, _ := app.FindCollectionByNameOrId("activity")
	for _, kind := range []string{"created", "status_changed"} {
		a := core.NewRecord(ac)
		a.Set("request", withHistory.Id)
		a.Set("kind", kind)
		if err := app.Save(a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.DB().NewQuery("UPDATE requests SET statusChangedAt = ''").Execute(); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ { // the second run changes nothing
		if err := schema.Ensure(app); err != nil {
			t.Fatal(err)
		}
		got, _ := app.FindRecordById("requests", withHistory.Id)
		acts, _ := app.FindRecordsByFilter("activity", "request = {:r} && kind = 'status_changed'", "", 1, 0, dbx.Params{"r": withHistory.Id})
		if got.GetString("statusChangedAt") != acts[0].GetString("created") {
			t.Errorf("run %d: with history = %q, want %q", i, got.GetString("statusChangedAt"), acts[0].GetString("created"))
		}
		got, _ = app.FindRecordById("requests", noHistory.Id)
		if got.GetString("statusChangedAt") != got.GetString("created") {
			t.Errorf("run %d: without history = %q, want created %q", i, got.GetString("statusChangedAt"), got.GetString("created"))
		}
	}
}

func TestChangelogsAreSuperuserOnlyWithUniqueRealSlugs(t *testing.T) {
	app := testutil.NewApp(t)
	c, err := app.FindCollectionByNameOrId(schema.Changelogs)
	if err != nil {
		t.Fatal(err)
	}
	if c.ListRule != nil || c.ViewRule != nil || c.CreateRule != nil || c.UpdateRule != nil || c.DeleteRule != nil {
		t.Error("changelogs rules must all be nil")
	}
	insert := func(slug string) error {
		r := core.NewRecord(c)
		r.Set("state", "draft")
		r.Set("slug", slug)
		return app.SaveNoValidate(r)
	}
	// Untitled drafts share the empty slug; real ones are unique.
	for _, slug := range []string{"", "", "dark-mode"} {
		if err := insert(slug); err != nil {
			t.Fatalf("insert %q: %v", slug, err)
		}
	}
	if err := insert("dark-mode"); err == nil {
		t.Error("a duplicate slug was saved")
	}
}

// Boards from before notification emails have a visible notify field, which anyone could filter by.
func TestNotifyIsHiddenOnExistingBoards(t *testing.T) {
	app := testutil.NewApp(t)
	c, _ := app.FindCollectionByNameOrId("users")
	c.Fields.GetByName("notify").SetHidden(false)
	c.RemoveIndex("idx_users_unsubscribeToken")
	if err := app.Save(c); err != nil {
		t.Fatal(err)
	}
	if err := schema.Ensure(app); err != nil {
		t.Fatal(err)
	}
	c, _ = app.FindCollectionByNameOrId("users")
	if !c.Fields.GetByName("notify").GetHidden() || c.GetIndex("idx_users_unsubscribeToken") == "" {
		t.Error("an old board keeps its visible notify field, or has no token index")
	}
}
