package api

import (
	"net/http"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"

	"github.com/hacker4ofakind/lort/server/internal/mail"
)

// registerEmail adds Settings → Email. team is the superuser-only group.
func registerEmail(team *router.RouterGroup[*core.RequestEvent], d Deps) {
	team.GET("/email", d.emailStatus)
	team.PUT("/email", d.emailSave)
	team.POST("/email/test", d.emailTest)
	team.DELETE("/email", d.emailOff)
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
