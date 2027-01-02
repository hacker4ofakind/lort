package mail

import (
	"errors"
	"regexp"
	"strings"

	"github.com/hacker4ofakind/lort/server/internal/refusal"
)

// class says what a failed send means for the emails after it.
type class string

const (
	classRecipient  class = "recipient"  // this address only
	classLimit      class = "limit"      // the provider's daily or monthly limit
	classRate       class = "rate"       // too many at once
	classConnection class = "connection" // the server can't be reached or won't let Lort in
	classRefused    class = "refused"    // refused for good (5xx)
	classOther      class = "other"
)

// recipientCode is x.2.x (mailbox status) and x.3.4 (message too big for the system).
var recipientCode = regexp.MustCompile(`(?:^|\s)[245]\.(?:2\.\d{1,3}|3\.4)(?:\s|$)`)

// addressCode is an address that doesn't exist or can't get mail. Only an answer to the recipient
// means that: elsewhere some of these are about the sender.
var addressCode = regexp.MustCompile(`(?:^|\s)[245]\.1\.(?:1|2|3|6|10)(?:\s|$)`)

func hasAny(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// classify reads a failed send. Providers don't document their replies at the limit, so the
// wording decides and the code doesn't.
func classify(err error) class {
	var e *sendError
	if !errors.As(err, &e) {
		return classOther
	}
	if e.code == 0 {
		return classConnection // dial, TLS, a timeout or a dropped connection
	}
	text := strings.ToLower(e.text)
	if e.step != stepGreeting && e.step != stepAuth &&
		(recipientCode.MatchString(text) || (e.step == stepTo && addressCode.MatchString(text)) || hasAny(text, "mailbox", "quota for user", "message size")) {
		return classRecipient
	}
	quota := hasAny(text, "quota", "daily", "monthly", "sending limit")
	rate := hasAny(text, "requests per second", "too many requests", "rate limit")
	switch {
	case quota, !rate && strings.Contains(text, "limit exceeded"):
		return classLimit
	case rate: // also "rate limit exceeded"
		return classRate
	case e.step == stepAuth:
		return classConnection
	case e.code >= 500:
		return classRefused
	}
	return classOther
}

var (
	errBadKey       = refusal.New("Resend doesn't recognise that API key. Copy it again from Resend.")
	errSignIn       = refusal.New("The mail server didn't accept that username and password.")
	errUnreachable  = refusal.New("Couldn't reach the mail server. Check the host and port.")
	errResendDown   = refusal.New("Couldn't reach Resend. Your server's host may be blocking outgoing email.")
	errLimitReached = refusal.New("Your email provider's sending limit is reached. Try again later.")
	errSender       = refusal.New("Enter a sender address like updates@yoursite.com.")
	errRefusedMail  = refusal.New("The mail server refused the email. Its reply is in Lort's log.")
	errOff          = refusal.New("Email is off. Set it up first.")
	errTestTooSoon  = refusal.New("You just sent a test email. Try again in a few seconds.")
	errNeedKey      = refusal.New("Enter your Resend API key.")
	errNeedPassword = refusal.New("Enter the password for this mail server.")
	errNeedHost     = refusal.New("Enter your mail server's address and port.")
	errNeedAddress  = refusal.New("Enter your name or business name and your postal address.")
	errLongAddress  = refusal.New("Keep the postal address under 300 characters.")
	errProvider     = refusal.New("Pick Resend or another mail server.")
)

// explain turns a failed session into the sentence the owner sees. The server's own words only
// go to the log.
func explain(err error, resend bool) error {
	var ready *refusal.Error
	if errors.As(err, &ready) {
		return ready
	}
	var e *sendError
	if !errors.As(err, &e) {
		return errRefusedMail
	}
	switch classify(err) {
	case classLimit, classRate:
		return errLimitReached
	case classConnection:
		switch {
		case e.step == stepAuth && e.code >= 500 && resend:
			return errBadKey
		case e.step == stepAuth && e.code >= 500:
			return errSignIn
		case e.code != 0: // sign-in is temporarily unavailable
			return errRefusedMail
		case resend:
			return errResendDown
		}
		return errUnreachable
	}
	return errRefusedMail
}
