package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hacker4ofakind/lort/server/internal/testutil"
)

func (f *fixture) notify(t *testing.T) string {
	t.Helper()
	u, err := f.app.FindRecordById("users", f.mara.Id)
	if err != nil {
		t.Fatal(err)
	}
	return u.GetString("notify")
}

func TestUnsubscribeRoutes(t *testing.T) {
	f := newFixture(t)
	f.call(t, "GET", "/api/lort/health", "", "") // builds the mux
	token := f.mara.GetString("unsubscribeToken")
	path := "/api/lort/unsubscribe?token=" + token + "&kind=changelog"

	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	if rec.Code != 303 || rec.Header().Get("Location") != "/unsubscribe?kind=changelog&token="+token || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("GET = %d %v", rec.Code, rec.Header())
	}
	if got := f.notify(t); got != "null" && got != "" {
		t.Errorf("a GET set notify to %s", got)
	}

	// What a mail app sends (RFC 8058): a form, no cookies.
	post := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader("List-Unsubscribe=One-Click"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		f.mux.ServeHTTP(rec, req)
		return rec
	}
	if rec := post(path); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "{}" {
		t.Errorf("POST = %d %s", rec.Code, rec.Body)
	}
	if got := f.notify(t); got != `{"changelog":false}` {
		t.Errorf("notify = %s", got)
	}
	if rec := post("/api/lort/unsubscribe?token=" + token + "&kind=all"); rec.Code != 200 {
		t.Errorf("all = %d", rec.Code)
	}
	if got := f.notify(t); got != `{"changelog":false,"replies":false,"shipped":false}` {
		t.Errorf("notify = %s", got)
	}
	for path, want := range map[string]int{"?token=nope&kind=all": 404, "?kind=all": 404, "?token=" + token + "&kind=x": 400, "?token=" + token: 400} {
		if rec := post("/api/lort/unsubscribe" + path); rec.Code != want {
			t.Errorf("%s = %d, want %d", path, rec.Code, want)
		}
	}
}

func TestEmailSwitchesAreTheOwners(t *testing.T) {
	f := newFixture(t)
	users := "/api/collections/users/records"
	stranger := testutil.Token(t, testutil.User(t, f.app, "stranger@example.com"))
	own := testutil.Token(t, f.mara)
	patch := func(body string) (int, string) { return f.call(t, "PATCH", users+"/"+f.mara.Id, own, body) }

	if s, b := patch(`{"emails":{"changelog":false}}`); s != 200 || !strings.Contains(b, `"notify":{"changelog":false}`) || strings.Contains(b, "unsubscribeToken") {
		t.Errorf("own update = %d %s", s, b)
	}
	// Switched off elsewhere since the page loaded: only the kind sent changes.
	if s, b := f.call(t, "POST", "/api/lort/unsubscribe?token="+f.mara.GetString("unsubscribeToken")+"&kind=replies", "", ""); s != 200 {
		t.Fatal(s, b)
	}
	if s, _ := patch(`{"emails":{"changelog":true}}`); s != 200 || f.notify(t) != `{"changelog":true,"replies":false}` {
		t.Errorf("notify = %s", f.notify(t))
	}
	if s, b := patch(`{"name":"Mara"}`); s != 200 || f.notify(t) != `{"changelog":true,"replies":false}` {
		t.Errorf("saving the name: %d %s, notify = %s", s, b, f.notify(t))
	}
	for _, bad := range []string{`{"emails":{"changelog":"no"}}`, `{"emails":true}`, `{"emails":{"x":false}}`} {
		if s, _ := patch(bad); s != 400 {
			t.Errorf("%s = %d", bad, s)
		}
	}
	// Hidden fields sent directly are ignored.
	before := f.mara.GetString("unsubscribeToken")
	if s, _ := patch(`{"unsubscribeToken":"mine","notify":{"shipped":false}}`); s != 200 {
		t.Errorf("status %d", s)
	}
	u, _ := f.app.FindRecordById("users", f.mara.Id)
	if u.GetString("unsubscribeToken") != before || f.notify(t) != `{"changelog":true,"replies":false}` {
		t.Errorf("a person set %q, %s", u.GetString("unsubscribeToken"), f.notify(t))
	}

	for who, auth := range map[string]string{"nobody": "", "a stranger": stranger} {
		for _, url := range []string{users, users + "/" + f.mara.Id, "/api/collections/requests/records?expand=author"} {
			if s, b := f.call(t, "GET", url, auth, ""); s != 200 || strings.Contains(b, "notify") && strings.Contains(b, `"replies":false`) || strings.Contains(b, "unsubscribeToken") {
				t.Errorf("%s reads %s: %d %s", who, url, s, b)
			}
		}
		for _, url := range []string{users + "?filter=(notify.changelog=true)", users + "?sort=notify", users + "?filter=(unsubscribeToken!='')",
			"/api/collections/requests/records?filter=(author.notify.changelog=true)", "/api/collections/requests/records?sort=author.notify"} {
			if s, b := f.call(t, "GET", url, auth, ""); s != 400 {
				t.Errorf("%s queries %s: %d %s", who, url, s, b)
			}
		}
		if s, _ := f.call(t, "PATCH", users+"/"+f.mara.Id, auth, `{"emails":{"shipped":false}}`); s == 200 {
			t.Errorf("%s changed someone's switches", who)
		}
	}

	shows := func(what string, s int, b string) {
		t.Helper()
		if s != http.StatusOK || !strings.Contains(b, `"replies":false`) {
			t.Errorf("%s: %d %s", what, s, b)
		}
	}
	s, b := f.call(t, "POST", "/api/collections/users/auth-with-password", "", `{"identity":"mara@example.com","password":"correcthorse"}`)
	shows("sign-in", s, b)
	s, b = f.call(t, "POST", "/api/collections/users/auth-refresh", own, "")
	shows("refresh", s, b)
	s, b = f.call(t, "GET", users+"/"+f.mara.Id, own, "")
	shows("own record", s, b)
}

func TestTeamMeShowsTheSwitches(t *testing.T) {
	f := newFixture(t)
	s, b := f.call(t, "GET", "/api/lort/team/me", testutil.Token(t, f.su), "")
	if s != 200 || !strings.Contains(b, `"notify":`) || strings.Contains(b, "unsubscribeToken") {
		t.Errorf("team/me = %d %s", s, b)
	}
}
