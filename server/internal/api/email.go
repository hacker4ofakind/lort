package api

import (
	"net/http"
	"net/url"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"

	"github.com/hacker4ofakind/lort/server/internal/mail"
)

// registerEmail adds Settings → Email to team, the superuser-only group, and the unsubscribe
// links to g.
func registerEmail(g, team *router.RouterGroup[*core.RequestEvent], d Deps) {
	g.GET("/unsubscribe", d.unsubscribePage)
	g.POST("/unsubscribe", d.unsubscribe)
	team.GET("/email", d.emailStatus)
	team.PUT("/email", d.emailSave)
	team.POST("/email/test", d.emailTest)
	team.DELETE("/email", d.emailOff)
}

// unsubscribePage sends a browser that opened the mail app's address to the page that asks. It
// changes nothing: mail scanners open every link.
func (d Deps) unsubscribePage(e *core.RequestEvent) error {
	q := e.Request.URL.Query()
	e.Response.Header().Set("Referrer-Policy", "no-referrer")
	return e.Redirect(http.StatusSeeOther, mail.UnsubscribePath+"?"+url.Values{"token": {q.Get("token")}, "kind": {q.Get("kind")}}.Encode())
}

// unsubscribe is the one-click unsubscribe of RFC 8058 and the page's buttons. Mail apps post a
// form without cookies, so everything it needs is in the address, and it never redirects.
func (d Deps) unsubscribe(e *core.RequestEvent) error {
	q := e.Request.URL.Query()
	if err := d.Mail.Unsubscribe(q.Get("token"), mail.Kind(q.Get("kind"))); err != nil {
		return fail(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{})
}

func (d Deps) emailStatus(e *core.RequestEvent) error {
	st, err := d.Mail.Status()
	if err != nil {
		return fail(e, err)
	}
	return e.JSON(http.StatusOK, st)
}

func (d Deps) emailSave(e *core.RequestEvent) error {
	var in mail.Input
	if err := e.BindBody(&in); err != nil {
		return e.BadRequestError("Check the email details and try again.", nil)
	}
	st, err := d.Mail.Save(e.Request.Context(), in)
	if err != nil {
		return fail(e, err)
	}
	return e.JSON(http.StatusOK, st)
}

func (d Deps) emailTest(e *core.RequestEvent) error {
	to := e.Auth.Email()
	if err := d.Mail.SendTest(e.Request.Context(), to); err != nil {
		return fail(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"to": to})
}

func (d Deps) emailOff(e *core.RequestEvent) error {
	if err := d.Mail.TurnOff(); err != nil {
		return fail(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}
