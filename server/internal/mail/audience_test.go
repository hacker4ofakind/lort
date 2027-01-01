package mail

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/schema"
	"github.com/hacker4ofakind/lort/server/internal/testutil"
)

// update writes columns past every hook and validation.
func (f *fixture) update(t *testing.T, r *core.Record, cols dbx.Params) {
	t.Helper()
	if _, err := f.app.DB().Update(r.Collection().Name, cols, dbx.HashExp{"id": r.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) reload(t *testing.T, r *core.Record) *core.Record {
	t.Helper()
	r, err := f.app.FindRecordById(r.Collection(), r.Id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (f *fixture) vote(t *testing.T, r *core.Record, users ...*core.Record) {
	t.Helper()
	c, _ := f.app.FindCollectionByNameOrId("votes")
	for _, u := range users {
		v := core.NewRecord(c)
		v.Set("user", u.Id)
		v.Set("request", r.Id)
		if err := f.app.Save(v); err != nil {
			t.Fatal(err)
		}
	}
}

func users(t *testing.T, app core.App, k Kind, w who) []string {
	t.Helper()
	rs, err := audience(app, k, w)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rs {
		out = append(out, r.User)
	}
	slices.Sort(out)
	return out
}

func sorted(rs ...*core.Record) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Id)
	}
	slices.Sort(out)
	return out
}

func TestAnythingButFalseCountsAsOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	u := testutil.User(t, f.app, "a@example.com")
	for _, c := range []struct {
		notify string
		on     []Kind
	}{
		{"null", kinds}, {`""`, kinds}, {"", kinds}, {`"x"`, kinds}, {"[]", kinds}, {"{}", kinds}, {"{broken", kinds},
		{`{"changelog":true}`, kinds}, {`{"changelog":null}`, kinds},
		{`{"changelog":false}`, []Kind{KindShipped, KindReplies}},
	} {
		f.update(t, u, dbx.Params{"notify": c.notify})
		for _, k := range kinds {
			w := who{}
			if k != KindChangelog {
				w.Requests = []string{"r"}
			}
			var n int
			if err := f.app.DB().NewQuery("SELECT COUNT(*) FROM users u WHERE " + wants(k)).Row(&n); err != nil {
				t.Fatalf("%s: %v", c.notify, err)
			}
			if (n == 1) != slices.Contains(c.on, k) {
				t.Errorf("%s: %s = %d", c.notify, k, n)
			}
		}
	}
}

func TestAudiences(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	public, private := testutil.Board(t, f.app, "Features", true, false), testutil.Board(t, f.app, "Inside", false, false)
	ana, ben := testutil.User(t, f.app, "ana@example.com"), testutil.User(t, f.app, "ben@example.com")
	admin := testutil.User(t, f.app, "admin@example.com")
	f.update(t, admin, dbx.Params{"isAdmin": true})
	unconfirmed, banned := f.person(t, "cleo@example.com"), testutil.User(t, f.app, "bad@example.com")
	f.update(t, banned, dbx.Params{"banned": true})
	r := testutil.Request(t, f.app, public, ana, "Dark mode", "completed", 0)
	f.vote(t, r, ana, ben, admin, unconfirmed, banned)

	w := who{Requests: []string{r.Id}}
	if got, want := users(t, f.app, KindShipped, w), sorted(ana, ben, admin); !slices.Equal(got, want) {
		t.Errorf("public request = %v, want %v", got, want)
	}
	f.update(t, r, dbx.Params{"visible": false})
	if got, want := users(t, f.app, KindShipped, w), sorted(ana, admin); !slices.Equal(got, want) {
		t.Errorf("hidden request = %v, want %v", got, want)
	}
	f.update(t, r, dbx.Params{"visible": true, "board": private.Id})
	if got, want := users(t, f.app, KindShipped, w), sorted(ana, admin); !slices.Equal(got, want) {
		t.Errorf("private board = %v, want %v", got, want)
	}
	if got, want := users(t, f.app, KindChangelog, who{}), sorted(ana, ben, admin); !slices.Equal(got, want) {
		t.Errorf("changelog = %v, want %v", got, want)
	}
	if got := users(t, f.app, KindChangelog, who{User: banned.Id}); got != nil {
		t.Errorf("one banned person = %v", got)
	}
	if n, err := f.s.Subscribers(f.app); n != 3 || err != nil {
		t.Errorf("subscribers = %d, %v", n, err)
	}
	if got := users(t, f.app, KindShipped, who{}); got != nil {
		t.Errorf("no requests = %v", got)
	}
}

func TestEveryoneHasTheirOwnToken(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := testutil.User(t, f.app, "a@example.com"), testutil.User(t, f.app, "b@example.com")
	old, old2 := testutil.User(t, f.app, "old@example.com"), testutil.User(t, f.app, "old2@example.com")
	for _, u := range []*core.Record{old, old2} { // from before the upgrade
		f.update(t, u, dbx.Params{"unsubscribeToken": ""})
	}
	if err := schema.Ensure(f.app); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, u := range []*core.Record{a, b, old, old2} {
		token := f.reload(t, u).GetString("unsubscribeToken")
		if len(token) != 32 || seen[token] {
			t.Errorf("%s has token %q", u.Email(), token)
		}
		seen[token] = true
	}
	before := f.reload(t, a).GetString("unsubscribeToken")
	if err := schema.Ensure(f.app); err != nil {
		t.Fatal(err)
	}
	if got := f.reload(t, a).GetString("unsubscribeToken"); got != before {
		t.Error("a restart changed a token, which breaks the links in old emails")
	}
}

func TestUnsubscribe(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	u := testutil.User(t, f.app, "a@example.com")
	f.update(t, u, dbx.Params{"notify": `{"shipped":true,"other":"kept"}`})
	token := u.GetString("unsubscribeToken")
	notify := func() string { return f.reload(t, u).GetString("notify") }
	if err := f.s.Unsubscribe(token, KindChangelog); err != nil {
		t.Fatal(err)
	}
	if got := notify(); got != `{"changelog":false,"other":"kept","shipped":true}` {
		t.Errorf("notify = %s", got)
	}
	if err := f.s.Unsubscribe(token, KindAll); err != nil {
		t.Fatal(err)
	}
	if got := notify(); got != `{"changelog":false,"other":"kept","replies":false,"shipped":false}` {
		t.Errorf("notify = %s", got)
	}
	f.update(t, u, dbx.Params{"notify": "null"})
	for _, c := range []struct {
		token string
		kind  Kind
		want  error
	}{{"nope", KindAll, ErrBadLink}, {"", KindAll, ErrBadLink}, {token, "news", ErrBadKind}, {token, "", ErrBadKind}} {
		if err := f.s.Unsubscribe(c.token, c.kind); err != c.want {
			t.Errorf("Unsubscribe(%q, %q) = %v, want %v", c.token, c.kind, err, c.want)
		}
	}
	if got := notify(); got != "null" {
		t.Errorf("a bad link changed notify to %s", got)
	}
}

func TestNoticeStates(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	u := testutil.User(t, f.app, "a@example.com")
	const post, job = "post00000000001", "job000000000001"
	setJob := func(state string) {
		t.Helper()
		if _, err := f.app.DB().Delete("jobs", dbx.HashExp{"id": job}).Execute(); err != nil {
			t.Fatal(err)
		}
		if state == "" {
			return
		}
		if _, err := f.app.DB().Insert("jobs", dbx.Params{"id": job, "kind": "x", "lane": "x", "state": state, "updated": stamp(f.now)}).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	state := func() string {
		t.Helper()
		told, err := toldPost(f.app, post, f.now)
		if err != nil {
			t.Fatal(err)
		}
		owing, err := owedPost(f.app, post)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case told[notice{u.Id, post}] && owing[notice{u.Id, post}]:
			return "both"
		case told[notice{u.Id, post}]:
			return "told"
		case owing[notice{u.Id, post}]:
			return "owed"
		}
		return "neither"
	}
	if err := note(f.app, job, u.Id, aboutPost, []string{post}, f.now); err != nil {
		t.Fatal(err)
	}
	for job, want := range map[string]string{"queued": "told", "running": "told", "done": "owed", "failed": "owed", "cancelled": "owed", "": "owed"} {
		setJob(job)
		if got := state(); got != want {
			t.Errorf("job %q: %s, want %s", job, got, want)
		}
	}
	setJob("")
	if err := markSent(f.app, "anotherjob", aboutPost, []string{post}, f.now); err != nil || state() != "owed" {
		t.Errorf("another job marked it: %s, %v", state(), err)
	}
	if err := markSent(f.app, job, aboutPost, []string{post}, f.now); err != nil {
		t.Fatal(err)
	}
	for _, job := range []string{"done", ""} {
		setJob(job)
		if got := state(); got != "told" {
			t.Errorf("sent, job %q: %s", job, got)
		}
	}
	f.now = f.now.Add(8 * 24 * time.Hour)
	if got := state(); got != "neither" {
		t.Errorf("sent 8 days ago: %s", got)
	}
	// Queued again: the same row, unsent.
	if err := note(f.app, "job2", u.Id, aboutPost, []string{post}, f.now); err != nil || state() != "owed" {
		t.Errorf("queued again: %s, %v", state(), err)
	}
	if n, _ := f.app.CountRecords("notices"); n != 1 {
		t.Errorf("%d notices", n)
	}
	if err := f.app.Delete(u); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.app.CountRecords("notices"); n != 0 {
		t.Errorf("%d notices outlived their person", n)
	}
}

func TestToldAboutARequest(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	u := testutil.User(t, f.app, "a@example.com")
	r := testutil.Request(t, f.app, testutil.Board(t, f.app, "Features", true, false), u, "Dark mode", "completed", 0)
	day := 24 * time.Hour
	for _, c := range []struct {
		name            string
		sent, completed time.Duration // ago
		told            bool
	}{
		{"sent yesterday, completed again today", day, 0, true},
		{"sent 8 days ago, completed again today", 8 * day, 0, false},
		{"sent 30 days ago, never reopened", 30 * day, 30*day + time.Minute, true},
	} {
		f.update(t, r, dbx.Params{"statusChangedAt": stamp(f.now.Add(-c.completed))})
		if err := note(f.app, "job", u.Id, aboutRequest, []string{r.Id}, f.now); err != nil {
			t.Fatal(err)
		}
		if err := markSent(f.app, "job", aboutRequest, []string{r.Id}, f.now.Add(-c.sent)); err != nil {
			t.Fatal(err)
		}
		told, err := toldRequests(f.app, []string{r.Id}, f.now)
		if err != nil || told[notice{u.Id, r.Id}] != c.told {
			t.Errorf("%s: told = %v, %v", c.name, told, err)
		}
	}
}

func TestSwitchesRefuseAnythingButBooleans(t *testing.T) {
	t.Parallel()
	for _, bad := range []any{nil, "x", true, map[string]any{"changelog": "false"}, map[string]any{"changelog": nil}, map[string]any{"all": false}, map[string]any{"x": true}} {
		if got, err := Switches(bad); err == nil {
			t.Errorf("%v = %v", bad, got)
		}
	}
	if got, err := Switches(map[string]any{"changelog": false, "replies": true}); err != nil || len(got) != 2 || got[KindChangelog] || !got[KindReplies] {
		t.Errorf("good switches = %v, %v", got, err)
	}
	if !strings.Contains(unsubscribeQuery("a b", KindAll), "token=a+b&kind=all") {
		t.Error("the token isn't escaped")
	}
}
