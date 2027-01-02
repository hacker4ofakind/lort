package api_test

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	"github.com/hacker4ofakind/lort/server/internal/mail"
	"github.com/hacker4ofakind/lort/server/internal/testutil"
)

func (f *fixture) emailOn(t *testing.T) *testutil.SMTP {
	t.Helper()
	sink := testutil.NewSMTP(t)
	if _, err := f.mail.Save(t.Context(), mail.Input{Provider: "smtp", From: "updates@f.example", Host: "127.0.0.1", Port: sink.Port,
		PostalAddress: "F Ltd, 1 Main Street"}); err != nil {
		t.Fatal(err)
	}
	return sink
}

// call sends one request and returns the status and body. Rate limits would get in the way.
func (f *fixture) call(t *testing.T, method, url, auth, body string) (int, string) {
	t.Helper()
	f.app.Settings().RateLimits.Enabled = false
	if f.mux == nil {
		r, err := apis.NewRouter(f.app)
		if err != nil {
			t.Fatal(err)
		}
		se := &core.ServeEvent{Router: r, Server: &http.Server{}}
		se.App = f.app
		if err := f.app.OnServe().Trigger(se, func(*core.ServeEvent) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if f.mux, err = r.BuildMux(); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func (f *fixture) jobCount(t *testing.T, kind string) int64 {
	t.Helper()
	n, err := f.app.CountRecords("jobs", dbx.HashExp{"kind": kind, "state": "queued"})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func signUp(email string) string {
	return fmt.Sprintf(`{"email":%q,"password":"correcthorse","passwordConfirm":"correcthorse"}`, email)
}

func TestSignUpQueuesOneVerification(t *testing.T) {
	f := newFixture(t)
	if s, b := f.call(t, "POST", "/api/collections/users/records", "", signUp("off@example.com")); s != 200 {
		t.Fatal(s, b)
	}
	if n := f.jobCount(t, "mail.verify"); n != 0 {
		t.Errorf("queued %d with email off", n)
	}
	sink := f.emailOn(t)
	if s, b := f.call(t, "POST", "/api/collections/users/records", "", signUp("new@example.com")); s != 200 {
		t.Fatal(s, b)
	}
	if n := f.jobCount(t, "mail.verify"); n != 1 {
		t.Errorf("queued %d", n)
	}

	// The link in the email confirms the account through PocketBase's own endpoint.
	f.queue.RunDue()
	token := tokenIn(t, sink.Mails()[0].Text, "/verify?token=")
	if s, b := f.call(t, "POST", "/api/collections/users/confirm-verification", "", `{"token":"`+token+`"}`); s != 204 {
		t.Fatal(s, b)
	}
	if u, _ := f.app.FindAuthRecordByEmail("users", "new@example.com"); !u.Verified() {
		t.Error("the account isn't verified")
	}
}

func TestSignUpSurvivesTheCap(t *testing.T) {
	f := newFixture(t)
	f.emailOn(t)
	for i := range 31 {
		if s, b := f.call(t, "POST", "/api/collections/users/records", "", signUp(fmt.Sprintf("p%d@example.com", i))); s != 200 {
			t.Fatalf("sign-up %d: %d %s", i, s, b)
		}
	}
	if n := f.jobCount(t, "mail.verify"); n != 30 {
		t.Errorf("queued %d", n)
	}
}

func tokenIn(t *testing.T, text, path string) string {
	t.Helper()
	_, tok, ok := strings.Cut(text, path)
	if !ok {
		t.Fatalf("no %s in:\n%s", path, text)
	}
	return strings.Fields(tok)[0]
}

func TestAskingForEmailsNeverSaysWhoHasAnAccount(t *testing.T) {
	f := newFixture(t)
	u := testutil.User(t, f.app, "unverified@example.com")
	u.SetVerified(false)
	if err := f.app.Save(u); err != nil {
		t.Fatal(err)
	}
	ask := func(what string) {
		t.Helper()
		for _, address := range []string{"unverified@example.com", "unverified@example.com", "mara@example.com", "nobody@example.com"} {
			for _, route := range []string{"request-verification", "request-password-reset"} {
				if s, b := f.call(t, "POST", "/api/collections/users/"+route, "", `{"email":"`+address+`"}`); s != 204 || b != "" {
					t.Errorf("%s: %s for %s = %d %q", what, route, address, s, b)
				}
			}
		}
	}
	ask("off")
	if n, _ := f.app.CountRecords("jobs"); n != 0 {
		t.Errorf("queued %d with email off", n)
	}
	f.emailOn(t)
	ask("on")
	if v, r := f.jobCount(t, "mail.verify"), f.jobCount(t, "mail.reset"); v != 1 || r != 2 {
		t.Errorf("queued %d verifications and %d resets", v, r)
	}
	f.queue.RunDue()
	ask("cooling down")
	if n, _ := f.app.CountRecords("jobs", dbx.HashExp{"state": "queued"}); n != 0 {
		t.Errorf("queued %d during the cooldown", n)
	}
}

func TestResetTokenSetsANewPassword(t *testing.T) {
	f := newFixture(t)
	sink := f.emailOn(t)
	f.call(t, "POST", "/api/collections/users/request-password-reset", "", `{"email":"mara@example.com"}`)
	f.queue.RunDue()
	token := tokenIn(t, sink.Mails()[0].Text, "/reset-password?token=")
	if s, b := f.call(t, "POST", "/api/collections/users/confirm-password-reset", "",
		`{"token":"`+token+`","password":"newpassword1","passwordConfirm":"newpassword1"}`); s != 204 {
		t.Fatal(s, b)
	}
	if u, _ := f.app.FindAuthRecordByEmail("users", "mara@example.com"); !u.ValidatePassword("newpassword1") {
		t.Error("the password didn't change")
	}
}

func TestPocketBaseSendsNothingItself(t *testing.T) {
	f := newFixture(t)
	sink := f.emailOn(t)
	f.app.TestMailer.Reset()
	if s, b := f.call(t, "POST", "/api/collections/_superusers/request-password-reset", "", `{"email":"luk@driftnote.app"}`); s != 204 || b != "" {
		t.Errorf("superuser reset = %d %q", s, b)
	}
	if s, _ := f.call(t, "POST", "/api/collections/users/request-email-change", testutil.Token(t, f.mara), `{"newEmail":"new@example.com"}`); s != 400 {
		t.Errorf("email change = %d", s)
	}
	for i, agent := range []string{"one", "two"} {
		(&tests.ApiScenario{Method: http.MethodPost, URL: "/api/collections/users/auth-with-password", Headers: map[string]string{"User-Agent": agent},
			Body: strings.NewReader(`{"identity":"mara@example.com","password":"correcthorse"}`), ExpectedStatus: 200, ExpectedContent: []string{`"token"`},
			TestAppFactory: func(testing.TB) *tests.TestApp { return f.app }, DisableTestAppCleanup: true}).Test(t)
		if n := f.app.TestMailer.TotalSend(); n != 0 {
			t.Errorf("sign-in %d sent %d alerts", i+1, n)
		}
	}
	time.Sleep(50 * time.Millisecond)
	f.queue.RunDue()
	if n := f.app.TestMailer.TotalSend() + len(sink.Mails()); n != 0 {
		t.Errorf("%d emails went out", n)
	}
}

func TestInviteEmail(t *testing.T) {
	f := newFixture(t)
	auth := testutil.Token(t, f.su)
	invite := func(body, want string) {
		t.Helper()
		if s, b := f.call(t, "POST", "/api/lort/team/invite", auth, body); s != 200 || !strings.Contains(b, want) || !strings.Contains(b, `"link":"https://f.example/dashboard/invite?token=`) {
			t.Errorf("%s = %d %s", body, s, b)
		}
	}
	invite(`{"email":"sofia@driftnote.app","send":true}`, `"emailed":false`) // email is off
	sink := f.emailOn(t)
	invite(`{"email":"sofia@driftnote.app"}`, `"emailed":false`) // Copy invite link
	if n := f.jobCount(t, "mail.invite"); n != 0 {
		t.Errorf("copying a link queued %d emails", n)
	}
	invite(`{"email":"sofia@driftnote.app","send":true}`, `"emailed":true`)
	f.queue.RunDue()
	if m := sink.Mails(); len(m) != 1 || m[0].Subject != "luk invited you to the Driftnote feedback board team" {
		t.Errorf("mails = %+v", m)
	}
}

func TestInvitingYourselfIsRefused(t *testing.T) {
	f := newFixture(t)
	f.emailOn(t)
	auth := testutil.Token(t, f.su)
	for _, email := range []string{"luk@driftnote.app", " Luk@Driftnote.app "} {
		s, b := f.call(t, "POST", "/api/lort/team/invite", auth, `{"email":"`+email+`","send":true}`)
		if s != 400 || !strings.Contains(b, "You're already on the team.") || strings.Contains(b, "token=") {
			t.Errorf("%q = %d %s", email, s, b)
		}
	}
	if n := f.jobCount(t, "mail.invite"); n != 0 {
		t.Errorf("queued %d emails", n)
	}
	// Anyone else can be invited again, for a fresh link.
	for range 2 {
		if s, b := f.call(t, "POST", "/api/lort/team/invite", auth, `{"email":"sofia@driftnote.app","send":true}`); s != 200 || !strings.Contains(b, `"emailed":true`) {
			t.Errorf("sofia = %d %s", s, b)
		}
	}
}

func TestInvitingABoardUserSignsThemOut(t *testing.T) {
	f := newFixture(t)
	old := testutil.Token(t, f.mara)
	admin, _ := f.call(t, "GET", "/api/lort/team/me", testutil.Token(t, f.su), "")
	lukBefore, _ := f.app.FindAuthRecordByEmail("users", "luk@driftnote.app")
	if admin != 200 {
		t.Fatal(admin)
	}
	f.call(t, "POST", "/api/lort/team/invite", testutil.Token(t, f.su), `{"email":"mara@example.com"}`)
	if s, _ := f.call(t, "POST", "/api/lort/requests/"+f.req.Id+"/vote", old, ""); s != 401 {
		t.Errorf("the old session still votes: %d", s)
	}
	if s, _ := f.call(t, "POST", "/api/collections/users/auth-with-password", "", `{"identity":"mara@example.com","password":"correcthorse"}`); s != 400 {
		t.Errorf("the old password still signs in: %d", s)
	}
	f.call(t, "GET", "/api/lort/team/me", testutil.Token(t, f.su), "")
	if luk, _ := f.app.FindAuthRecordByEmail("users", "luk@driftnote.app"); luk.TokenKey() != lukBefore.TokenKey() {
		t.Error("the existing admin was signed out")
	}
}

func TestEmailSettingsAreTeamOnly(t *testing.T) {
	f := newFixture(t)
	for _, r := range [][2]string{{"GET", "/api/lort/email"}, {"PUT", "/api/lort/email"}, {"POST", "/api/lort/email/test"}, {"DELETE", "/api/lort/email"}} {
		if s, _ := f.call(t, r[0], r[1], "", "{}"); s != 401 {
			t.Errorf("%v anonymous = %d", r, s)
		}
		if s, _ := f.call(t, r[0], r[1], testutil.Token(t, f.mara), "{}"); s != 403 {
			t.Errorf("%v board user = %d", r, s)
		}
	}
}

func TestEmailSettingsLifecycle(t *testing.T) {
	f := newFixture(t)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	auth := testutil.Token(t, f.su)
	sink := testutil.NewSMTP(t)
	sink.Auth, sink.User, sink.Pass = "PLAIN", "me", "hunter2"
	put := func(password string) (int, string) {
		return f.call(t, "PUT", "/api/lort/email", auth, fmt.Sprintf(
			`{"provider":"smtp","from":"updates@f.example","host":"127.0.0.1","port":%d,"username":"me","secret":%q,"postalAddress":"F Ltd\n1 Main Street"}`, sink.Port, password))
	}
	s, b := put("wrong")
	if s != 400 || !strings.Contains(b, "The mail server didn't accept that username and password.") || strings.Contains(b, "SECRET-PROVIDER-TEXT") {
		t.Errorf("wrong password = %d %s", s, b)
	}
	if !strings.Contains(logged.String(), "SECRET-PROVIDER-TEXT") {
		t.Error("the provider's reply isn't in the log")
	}
	if s, b = put("hunter2"); s != 200 || !strings.Contains(b, `"on":true`) || !strings.Contains(b, `"postalAddress":"F Ltd\n1 Main Street"`) || strings.Contains(b, "hunter2") {
		t.Fatalf("save = %d %s", s, b)
	}
	if _, b = f.call(t, "GET", "/api/lort/config", "", ""); !strings.Contains(b, `"email":true`) {
		t.Errorf("config = %s", b)
	}
	sink.SetReply(func(step, _ string) string {
		if step == "DATA" {
			return "554 PROVIDER-SAYS-NO"
		}
		return ""
	})
	if s, b = f.call(t, "POST", "/api/lort/email/test", auth, ""); s != 400 || !strings.Contains(b, "The mail server refused the email. Its reply is in Lort's log.") {
		t.Errorf("refused test = %d %s", s, b)
	}
	if !strings.Contains(logged.String(), "PROVIDER-SAYS-NO") || strings.Contains(logged.String(), "hunter2") {
		t.Errorf("log:\n%s", logged.String())
	}
	if _, b = f.call(t, "GET", "/api/settings", auth, ""); strings.Contains(b, "hunter2") {
		t.Error("PocketBase's settings show the password")
	}
	if s, _ = f.call(t, "DELETE", "/api/lort/email", auth, ""); s != 204 {
		t.Errorf("turn off = %d", s)
	}
	if _, b = f.call(t, "GET", "/api/lort/config", "", ""); !strings.Contains(b, `"email":false`) {
		t.Errorf("config = %s", b)
	}
}
