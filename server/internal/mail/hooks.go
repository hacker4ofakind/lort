package mail

import (
	"log"
	"net/http"

	"github.com/pocketbase/pocketbase/core"
)

// Bind makes PocketBase's own account endpoints queue Lort's emails and never send PocketBase's.
func Bind(app core.App, s *Service) {
	// The verification email goes out after a sign-up. Accounts the team makes with "On behalf
	// of" don't come through this route, so they get none. A failure never fails the sign-up.
	app.OnRecordCreateRequest("users").BindFunc(func(e *core.RecordRequestEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		logQueueing(kindVerify, s.QueueVerify(s.app, e.Record))
		return nil
	})

	// These two only fire for addresses that have an account, so they always answer 204, whatever
	// happened. Anything else would tell strangers who has one.
	app.OnRecordRequestVerificationRequest("users").BindFunc(func(e *core.RecordRequestVerificationRequestEvent) error {
		logQueueing(kindVerify, s.QueueVerify(s.app, e.Record))
		return e.NoContent(http.StatusNoContent)
	})
	app.OnRecordRequestPasswordResetRequest("users").BindFunc(func(e *core.RecordRequestPasswordResetRequestEvent) error {
		logQueueing(kindReset, s.QueueReset(s.app, e.Record))
		return e.NoContent(http.StatusNoContent)
	})
	// Admins recover with `--reset-admin` on the server.
	app.OnRecordRequestPasswordResetRequest(core.CollectionNameSuperusers).BindFunc(func(e *core.RecordRequestPasswordResetRequestEvent) error {
		return e.NoContent(http.StatusNoContent)
	})
	app.OnRecordRequestEmailChangeRequest("users", core.CollectionNameSuperusers).BindFunc(func(e *core.RecordRequestEmailChangeRequestEvent) error {
		return e.BadRequestError("Email addresses can't be changed.", nil)
	})

	// A safety net: nothing above should let PocketBase write an email, and if something does,
	// it must not go out unbranded (or through sendmail when email is off).
	for name, h := range map[string]interface {
		BindFunc(func(*core.MailerRecordEvent) error) string
	}{
		"sign-in alert":    app.OnMailerRecordAuthAlertSend(),
		"password reset":   app.OnMailerRecordPasswordResetSend(),
		"verification":     app.OnMailerRecordVerificationSend(),
		"email change":     app.OnMailerRecordEmailChangeSend(),
		"one-time sign-in": app.OnMailerRecordOTPSend(),
	} {
		h.BindFunc(func(*core.MailerRecordEvent) error {
			log.Printf("Dropped PocketBase's own %s email.", name)
			return nil
		})
	}
}

func logQueueing(kind string, err error) {
	if err != nil {
		log.Printf("Couldn't queue a %s email: %v", kind, err)
	}
}
