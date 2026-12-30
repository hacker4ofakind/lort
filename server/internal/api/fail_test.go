package api_test

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/router"

	"github.com/hacker4ofakind/lort/server/internal/api"
	"github.com/hacker4ofakind/lort/server/internal/refusal"
	"github.com/hacker4ofakind/lort/server/internal/testutil"
)

func apiError(t *testing.T, err error) *router.ApiError {
	t.Helper()
	var ae *router.ApiError
	if !errors.As(api.Fail(&core.RequestEvent{}, err), &ae) {
		t.Fatalf("fail(%v) did not return an ApiError", err)
	}
	return ae
}

// An error nobody wrote for a person (a database or disk failure) must never reach the browser.
func TestFailHidesUnexpectedErrors(t *testing.T) {
	for _, raw := range []error{
		errors.New("sql: database is locked"),
		fmt.Errorf("trending r1: %w", errors.New("UNIQUE constraint failed: requests.id")),
		errors.New("open /pb_data/data.db: permission denied"),
	} {
		ae := apiError(t, raw)
		if ae.Status != http.StatusInternalServerError {
			t.Errorf("%v: status = %d, want 500", raw, ae.Status)
		}
		if ae.Message != "Something went wrong while processing your request." {
			t.Errorf("%v: message = %q, want the generic one", raw, ae.Message)
		}
		// The cause stays on the error for PocketBase's request log.
		if !errors.Is(ae, raw) {
			t.Errorf("%v: the original error was dropped, so it can't be logged", raw)
		}
	}
}

func TestFailKeepsMessagesWrittenForPeople(t *testing.T) {
	ae := apiError(t, refusal.New("pick a board"))
	if ae.Status != http.StatusBadRequest || ae.Message != "Pick a board." {
		t.Errorf("got %d %q, want 400 \"Pick a board.\"", ae.Status, ae.Message)
	}
	// Still shown when a service wraps it with context.
	ae = apiError(t, fmt.Errorf("moving r1: %w", refusal.New("pick a board")))
	if ae.Status != http.StatusBadRequest || !strings.Contains(ae.Message, "pick a board") {
		t.Errorf("wrapped: got %d %q", ae.Status, ae.Message)
	}
}

func TestFailAnswersAMissingRecordWithA404(t *testing.T) {
	ae := apiError(t, fmt.Errorf("finding user: %w", sql.ErrNoRows))
	if ae.Status != http.StatusNotFound {
		t.Errorf("status = %d, want 404", ae.Status)
	}
	if strings.Contains(ae.Message, "sql") {
		t.Errorf("message %q leaks the query error", ae.Message)
	}
}

func TestBanErrorsOverHTTP(t *testing.T) {
	f := newFixture(t)
	auth := map[string]string{"Authorization": testutil.Token(t, f.su)}
	// A user that doesn't exist: not "sql: no rows in result set".
	f.run(t, tests.ApiScenario{Method: http.MethodPost, URL: "/api/lort/users/nobody/ban", Headers: auth,
		Body: strings.NewReader(`{"banned":true}`), ExpectedStatus: 404,
		NotExpectedContent: []string{"sql:", "no rows"}})
	// Banning an admin is a rule, and its sentence is shown (PocketBase capitalises it).
	admin := testutil.User(t, f.app, "admin@example.com")
	admin.Set("isAdmin", true)
	if err := f.app.Save(admin); err != nil {
		t.Fatal(err)
	}
	f.run(t, tests.ApiScenario{Method: http.MethodPost, URL: "/api/lort/users/" + admin.Id + "/ban", Headers: auth,
		Body: strings.NewReader(`{"banned":true}`), ExpectedStatus: 400,
		ExpectedContent: []string{"Admins can't be banned."}})
}

// Context a service adds around a refusal is for the log, not the person.
func TestFailSendsOnlyTheRefusalsWords(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("moving r1: %w", refusal.New("pick a board")),
		errors.Join(refusal.New("pick a board"), errors.New("open /pb_data/data.db: permission denied")),
	} {
		ae := apiError(t, err)
		if ae.Status != http.StatusBadRequest || ae.Message != "Pick a board." {
			t.Errorf("%v: got %d %q, want 400 \"Pick a board.\"", err, ae.Status, ae.Message)
		}
	}
}

// The handler's "@" check lets this through to PocketBase's email validator.
func TestInviteWithABadAddressIsAFieldErrorNotA500(t *testing.T) {
	f := newFixture(t)
	f.run(t, tests.ApiScenario{Method: http.MethodPost, URL: "/api/lort/team/invite",
		Headers: map[string]string{"Authorization": testutil.Token(t, f.su)},
		Body:    strings.NewReader(`{"email":"name@"}`), ExpectedStatus: 400,
		ExpectedContent: []string{`"email":{"code":"validation_is_email"`}})
}
