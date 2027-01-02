// Package mail sends Lort's emails in the owner's name: the settings (kept in PocketBase's own
// encrypted settings), the templates, the SMTP session and the queue's email jobs.
package mail

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/mail"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/config"
	"github.com/hacker4ofakind/lort/server/internal/jobs"
	"github.com/hacker4ofakind/lort/server/internal/refusal"
)

// Lane is the queue lane every email goes through.
const Lane = "email"

// lanes are all the lanes that turning email off or repairing it concerns.
var lanes = []string{Lane, LaneNotify}

// kindCheck marks a successful connection check in the queue's history. It isn't a mail.* kind,
// because no email was sent.
const kindCheck = "check"

const (
	providerResend = "resend"
	providerSMTP   = "smtp"
)

// Input is what the owner fills in to set up email. For Resend only From and Secret (the API
// key) matter. An empty Secret keeps the saved one while the server and username are the same.
type Input struct {
	Provider string `json:"provider"`
	From     string `json:"from"`
	Secret   string `json:"secret"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`

	PostalAddress string `json:"postalAddress"` // the sender's name and address, in lines
}

// Status is how email is set up and doing. It never holds the secret.
type Status struct {
	On             bool   `json:"on"`
	Provider       string `json:"provider"`
	From           string `json:"from"`
	SuggestedFrom  string `json:"suggestedFrom"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Username       string `json:"username"`
	HasSecret      bool   `json:"hasSecret"`
	Waiting        int    `json:"waiting"`
	Paused         string `json:"paused"` // "", "limit", "reserve" or "address"
	FailedLastHour int    `json:"failedLastHour"`
	Broken         bool   `json:"broken"` // an email failed for good and none has been sent since
	PostalAddress  string `json:"postalAddress"`

	Subscribers int        `json:"subscribers"` // who gets the changelog
	ResumesAt   *time.Time `json:"resumesAt"`   // with "reserve": when notifications go on
	Expired     int        `json:"expired"`     // notifications dropped in the last 7 days
}

// setup is a complete email configuration.
type setup struct {
	server
	on            bool
	from          string
	postalAddress string // only on the way to being saved; the settings record has it
}

// resend reports whether these are the Resend preset's details. "Other SMTP" may point at
// Resend's host with another port, and stays "Other SMTP".
func (s setup) resend() bool {
	return s.host == ResendHost && s.port == ResendPort && s.username == resendUser
}

// Service sends email. Make one per app, before the queue starts.
type Service struct {
	app     core.App
	q       *jobs.Queue
	baseURL string
	appName func() string
	host    string // the board's host name
	smtp    transport
	current atomic.Pointer[setup] // a copy of the saved settings, safe to read from the queue

	mu        sync.Mutex
	lastSend  time.Time
	lastTest  time.Time
	sent      int            // emails accepted so far
	limitedAt map[string]int // job id -> sent when it last hit the provider's limit
	rates     int            // "too many at once" replies in a row
}

// NewService returns the email service and registers its jobs on q.
func NewService(app core.App, q *jobs.Queue, baseURL string, appName func() string) *Service {
	host := "localhost"
	if u, err := url.Parse(baseURL); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	s := &Service{app: app, q: q, baseURL: strings.TrimRight(baseURL, "/"), appName: appName, host: host, limitedAt: map[string]int{},
		smtp: transport{dial: dialTCP, localName: greetingName(host), warn: log.Printf}}
	s.remember(app)
	app.OnSettingsReload().BindFunc(func(e *core.SettingsReloadEvent) error {
		err := e.Next() // PocketBase loads the new values inside Next
		s.remember(e.App)
		return err
	})
	app.OnRecordCreate("users").BindFunc(giveToken)
	app.OnRecordEnrich("users").BindFunc(showOwnSwitches)
	s.registerJobs()
	return s
}

// greetingName is host as EHLO wants it: an IP address goes in brackets.
func greetingName(host string) string {
	a, err := netip.ParseAddr(host)
	switch {
	case err != nil:
		return host
	case a.Is6():
		return "[IPv6:" + a.String() + "]"
	}
	return "[" + a.String() + "]"
}

func (s *Service) remember(app core.App) {
	c := app.Settings().SMTP
	s.current.Store(&setup{on: c.Enabled, from: app.Settings().Meta.SenderAddress,
		server: server{host: c.Host, port: c.Port, username: c.Username, password: c.Password}})
}

// On reports whether email is set up and switched on.
func (s *Service) On() bool { return s.current.Load().on }

// everSetUp reports whether the saved details are the owner's, not PocketBase's placeholders.
func (s *Service) everSetUp() bool {
	if s.On() {
		return true
	}
	r, err := settingsRecord(s.app)
	return err == nil && r.GetBool("emailConfigured") && s.current.Load().host != "smtp.example.com"
}

func settingsRecord(app core.App) (*core.Record, error) {
	return app.FindFirstRecordByFilter("settings", "")
}

// Status reports the saved settings and how sending is going.
func (s *Service) Status() (Status, error) {
	st := Status{On: s.On(), Provider: providerResend, SuggestedFrom: DefaultFrom(s.host, nil)}
	if s.everSetUp() {
		c := s.current.Load()
		if !c.resend() {
			st.Provider = providerSMTP
		}
		st.From, st.Host, st.Port, st.Username, st.HasSecret = c.from, c.host, c.port, c.username, c.password != ""
	}
	r, err := settingsRecord(s.app)
	if err != nil {
		return st, err
	}
	st.PostalAddress = r.GetString("postalAddress")
	if !st.On {
		return st, nil
	}
	lane := s.q.Lane(Lane)
	st.Waiting, st.FailedLastHour = lane.Waiting, lane.FailedLastHour
	switch {
	case lane.PauseReason == string(classLimit):
		st.Paused = lane.PauseReason
	case lane.HoldReason != "" && lane.Waiting > 0:
		st.Paused, st.ResumesAt = lane.HoldReason, &lane.HeldUntil
	}
	if st.Subscribers, err = s.Subscribers(s.app); err != nil {
		return st, err
	}
	if st.Expired, err = s.expired(); err != nil {
		return st, err
	}
	for _, lane := range lanes {
		broken, err := s.q.Broken(lane)
		if err != nil {
			return st, err
		}
		// A post that reaches nobody is as broken as an email that fails.
		st.Broken = st.Broken || broken
	}
	return st, nil
}

// expired counts the notifications of the last 7 days that waited too long to go out.
func (s *Service) expired() (int, error) {
	n, err := s.app.CountRecords("jobs", dbx.HashExp{"lane": Lane, "state": "failed", "lastError": jobs.Expired},
		dbx.In("kind", kindShipped, kindChangelog, kindReply), dbx.NewExp("updated > {:since}", dbx.Params{"since": stamp(s.q.Now().Add(-7 * 24 * time.Hour))}))
	return int(n), err
}

// cleanAddress returns address as a bare sender address, or errSender.
func cleanAddress(address string) (string, error) {
	a, err := mail.ParseAddress(strings.TrimSpace(address))
	if err != nil || a.Name != "" || strings.ContainsFunc(a.Address, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errSender
	}
	if d := domainOf(a.Address); d != "localhost" && (!strings.Contains(d, ".") || strings.HasSuffix(d, ".")) {
		return "", errSender
	}
	return a.Address, nil
}

// CleanSender checks a sender address the way saving does, for the setup wizard.
func CleanSender(address string) (string, error) { return cleanAddress(address) }

// maxPostalAddress is how many characters the settings record holds.
const maxPostalAddress = 300

// CleanPostalAddress tidies a postal address line by line. Empty is fine here: account emails go
// out without one.
func CleanPostalAddress(address string) (string, error) {
	var lines []string
	for l := range strings.Lines(strings.ReplaceAll(address, "\r", "\n")) {
		if l = oneLine(l); l != "" {
			lines = append(lines, l)
		}
	}
	out := strings.Join(lines, "\n")
	if utf8.RuneCountInString(out) > maxPostalAddress {
		return "", errLongAddress
	}
	return out, nil
}

// shape turns in into a setup, checking only what the values look like. saved supplies the
// secret in leaves empty; nil means there is none.
func shape(in Input, saved *setup) (setup, error) {
	from, err := cleanAddress(in.From)
	if err != nil {
		return setup{}, err
	}
	postal, err := CleanPostalAddress(in.PostalAddress)
	if err != nil {
		return setup{}, err
	}
	out := setup{on: true, from: from, postalAddress: postal}
	secret := in.Secret
	switch in.Provider {
	case providerResend:
		secret = strings.TrimSpace(secret)
		out.server = server{host: ResendHost, port: ResendPort, username: resendUser}
	case providerSMTP:
		out.server = server{host: strings.ToLower(strings.TrimSpace(in.Host)), port: in.Port, username: strings.TrimSpace(in.Username)}
		if out.host == "" || strings.ContainsAny(out.host, "/:@ \t\r\n") || in.Port < 1 || in.Port > 65535 {
			return setup{}, errNeedHost
		}
	default:
		return setup{}, errProvider
	}
	if secret == "" && saved != nil && saved.host == out.host && saved.port == out.port && saved.username == out.username {
		secret = saved.password
	}
	switch {
	case out.username == "":
		secret = "" // no sign-in
	case secret == "" && in.Provider == providerResend:
		return setup{}, errNeedKey
	case secret == "":
		return setup{}, errNeedPassword
	}
	out.password = secret
	return out, nil
}

// Save checks the details against the provider, saves them and turns email on. A refusal
// changes nothing.
func (s *Service) Save(ctx context.Context, in Input) (Status, error) {
	var saved *setup
	if s.everSetUp() {
		saved = s.current.Load()
	}
	next, err := shape(in, saved)
	if err != nil {
		return Status{}, err
	}
	if next.postalAddress == "" {
		return Status{}, errNeedAddress
	}
	if next.resend() {
		domains, sendOnly, err := CheckResendKey(ctx, next.password)
		switch {
		case errors.Is(err, ErrBadKey):
			return Status{}, err
		case err != nil:
			log.Printf("Couldn't check the Resend key: %v", err)
			return Status{}, errResendDown
		case !sendOnly && !DomainVerified(next.from, domains):
			return Status{}, refusal.Newf("%s isn't verified in Resend yet. Add its DNS records there, then try again.", domainOf(next.from))
		}
	}
	if err := s.smtp.check(ctx, next.server); err != nil {
		log.Printf("The mail server check failed: %v", err)
		return Status{}, explain(err, next.resend())
	}
	// Another server, port, username or key may be another account, with a limit of its own.
	changed := saved != nil && saved.server != next.server
	if err := s.store(next, func(tx core.App) error {
		if changed {
			if err := noteAccount(tx, stamp(s.q.Now())); err != nil {
				return err
			}
		}
		return forgetDayLimit(tx)
	}); err != nil {
		return Status{}, err
	}
	s.recovered(kindCheck)
	return s.Status()
}

// store saves the settings, marks email as configured and runs also, all in one transaction. It
// changes a copy: editing the live settings in place would leave a refused save switched on in
// memory.
func (s *Service) store(next setup, also func(tx core.App) error) error {
	c, err := s.app.Settings().Clone()
	if err != nil {
		return err
	}
	c.SMTP.Enabled, c.SMTP.Host, c.SMTP.Port = next.on, next.host, next.port
	c.SMTP.Username, c.SMTP.Password, c.SMTP.TLS = next.username, next.password, implicitTLS(next.port)
	c.Meta.SenderAddress = next.from
	return s.app.RunInTransaction(func(tx core.App) error {
		if err := tx.Save(c); err != nil {
			return err
		}
		r, err := settingsRecord(tx)
		if err != nil {
			return err
		}
		r.Set("emailConfigured", true)
		if next.postalAddress != "" {
			r.Set("postalAddress", next.postalAddress)
		}
		if err := tx.Save(r); err != nil {
			return err
		}
		if also != nil {
			return also(tx)
		}
		return nil
	})
}

// recovered tells the queue that sending works now: it clears the pause and the warnings, and
// runs waiting retries at once. how is what showed it: kindCheck or kindTest.
func (s *Service) recovered(how string) {
	s.forget()
	for lane, kind := range map[string]string{Lane: how, LaneNotify: kindCheck} {
		if err := s.q.Reset(lane, true); err != nil {
			log.Printf("Couldn't restart the waiting emails: %v", err)
		}
		if err := s.q.RecordDone(s.app, lane, kind); err != nil {
			log.Printf("Couldn't note that email works again: %v", err)
		}
	}
}

func (s *Service) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rates = 0
	clear(s.limitedAt)
}

// TurnOff stops all email and drops what is waiting. The details stay for next time.
func (s *Service) TurnOff() error {
	next := *s.current.Load()
	next.on = false
	err := s.store(next, func(tx core.App) error {
		for _, lane := range lanes {
			if _, err := s.q.CancelLane(tx, lane); err != nil {
				return err
			}
		}
		if err := forgetDayLimit(tx); err != nil {
			return err
		}
		// What was waiting is dropped for good, not sent when email comes back.
		if err := dropUnsent(tx); err != nil {
			return err
		}
		if _, err := tx.NonconcurrentDB().Update("changelogs", dbx.Params{"completedRequests": "[]"}, nil).Execute(); err != nil {
			return err
		}
		// Off before the commit: the settings reload after it, and a request in between would
		// otherwise queue an email that the cancel above has missed.
		s.current.Store(&next)
		return nil
	})
	if err != nil {
		s.remember(s.app) // nothing was saved
		return err
	}
	s.forget()
	return errors.Join(s.q.Reset(Lane, false), s.q.Reset(LaneNotify, false))
}

// SeedFromEnv turns email on from .env, unless it was already set up or turned off once. It only
// checks what the values look like and never touches the network: a reboot before DNS is up
// mustn't leave email off.
func (s *Service) SeedFromEnv(c config.Email) error {
	if !c.Set() {
		return nil
	}
	r, err := settingsRecord(s.app)
	if err != nil || r.GetBool("emailConfigured") {
		return err
	}
	in := Input{Provider: providerResend, From: c.From, Secret: c.ResendKey, PostalAddress: c.PostalAddress}
	if c.ResendKey == "" {
		in = Input{Provider: providerSMTP, From: c.From, Secret: c.SMTPPassword, Host: c.Host, Port: 587, Username: c.SMTPUsername,
			PostalAddress: c.PostalAddress}
		if c.Port != "" {
			if in.Port, err = strconv.Atoi(strings.TrimSpace(c.Port)); err != nil {
				return fmt.Errorf("%s isn't a number", config.SMTPPortEnv)
			}
		}
	}
	next, err := shape(in, nil)
	if err != nil {
		return err
	}
	return s.store(next, nil)
}
