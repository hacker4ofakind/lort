package setup

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/hacker4ofakind/lort/server/internal/config"
	"github.com/hacker4ofakind/lort/server/internal/envfile"
	"github.com/hacker4ofakind/lort/server/internal/mail"
)

// MailCheck asks Resend about an API key. ErrBadKey (from mail) means the key is wrong; any
// other error means Resend couldn't be asked.
type MailCheck interface {
	CheckKey(ctx context.Context, key string) (domains []mail.Domain, sendOnly bool, err error)
}

type resendCheck struct{}

func (resendCheck) CheckKey(ctx context.Context, key string) ([]mail.Domain, bool, error) {
	return mail.CheckResendKey(ctx, key)
}

// emailLines are every .env line the email step owns, in the order it writes them.
var emailLines = []string{config.EmailFromEnv, config.ResendKeyEnv, config.SMTPHostEnv, config.SMTPPortEnv, config.SMTPUsernameEnv, config.SMTPPasswordEnv, config.PostalAddressEnv}

// emailAnswer is what to do with .env's email lines: keep them as they are, or replace all of
// them with these (none turns email off).
type emailAnswer struct {
	keep  bool
	lines map[string]string
}

func (a emailAnswer) apply(f *envfile.File) {
	if a.keep {
		return
	}
	for _, k := range emailLines {
		if v := a.lines[k]; v != "" {
			f.Set(k, v)
		} else {
			f.Unset(k)
		}
	}
}

const continueAnyway = "Continue anyway? You can finish this in Settings later."

// askEmailSetup is the wizard's email step. It writes nothing itself.
func askEmailSetup(ctx context.Context, h Host, saved envfile.File, host string, hasData bool) (emailAnswer, error) {
	p := h.Prompt
	note := func() {
		if hasData {
			p.Say("If this board already has email set up, change it in Settings → Email instead.")
		}
	}
	question := "Send emails? (confirming accounts, password resets, news about ideas)"
	if from, _ := saved.Get(config.EmailFromEnv); from != "" {
		note()
		keep, err := p.Confirm("Keep sending emails from "+from+"?", true)
		if err != nil {
			return emailAnswer{}, ended(err)
		}
		if keep {
			p.Say("")
			return emailAnswer{keep: true}, nil
		}
		question = "Set up a different email sender instead?"
	}
	yes, err := p.Confirm(question, false)
	if err != nil {
		return emailAnswer{}, ended(err)
	}
	if !yes {
		p.Say("No emails, then. You can turn them on later in Settings.")
		p.Say("")
		return emailAnswer{}, nil
	}
	if from, _ := saved.Get(config.EmailFromEnv); from == "" {
		note()
	}
	lines, err := askResend(ctx, h, host)
	if err != nil {
		return emailAnswer{}, ended(err)
	}
	if lines[config.PostalAddressEnv], err = askPostalAddress(p); err != nil {
		return emailAnswer{}, ended(err)
	}
	p.Say("")
	return emailAnswer{lines: lines}, nil
}

func askResend(ctx context.Context, h Host, host string) (map[string]string, error) {
	p := h.Prompt
	p.Say("Lort sends emails through Resend, which is free for small boards:")
	p.Say("  1. Create a free account at https://resend.com.")
	p.Say("  2. Add your domain under Domains.")
	p.Say("  3. Add the DNS records it shows and wait until it says Verified.")
	p.Say("  4. If your domain has no DMARC record yet, add one: a TXT record named _dmarc with the value v=DMARC1; p=none")
	p.Say("  5. Create an API key and paste it here.")
	for {
		key, err := p.AskSecret("Resend API key")
		if err != nil {
			return nil, err
		}
		key = strings.TrimSpace(key)
		if strings.EqualFold(key, "smtp") {
			return askSMTP(p, host)
		}
		domains, sendOnly, err := h.Mail.CheckKey(ctx, key)
		switch {
		case errors.Is(err, mail.ErrBadKey):
			p.Say("%v", err)
			p.Say("(Using another mail server? Type smtp instead of a key.)")
			continue
		case err != nil:
			p.Say("Couldn't reach Resend to check that key.")
			on, err := p.Confirm(continueAnyway, false)
			if err != nil {
				return nil, err
			}
			if !on {
				continue
			}
			sendOnly = true // there's nothing to compare the sender's domain with
		}
		from, err := askResendSender(p, mail.DefaultFrom(host, domains), domains, sendOnly)
		if err != nil {
			return nil, err
		}
		return map[string]string{config.EmailFromEnv: from, config.ResendKeyEnv: key}, nil
	}
}

func askResendSender(p Prompter, def string, domains []mail.Domain, unknown bool) (string, error) {
	for {
		from, err := askSender(p, def)
		if err != nil || unknown || mail.DomainVerified(from, domains) {
			return from, err
		}
		p.Say("%s isn't verified in Resend yet, so emails won't go out until it is.", from[strings.LastIndex(from, "@")+1:])
		on, err := p.Confirm(continueAnyway, false)
		if err != nil || on {
			return from, err
		}
	}
}

func askSender(p Prompter, def string) (string, error) {
	for {
		in, err := p.Ask("Send emails from", def)
		if err != nil {
			return "", err
		}
		from, err := mail.CleanSender(in)
		if err == nil {
			return from, nil
		}
		p.Say("%v", err)
	}
}

// askPostalAddress may be left empty: .env only starts email off, and Settings asks again.
func askPostalAddress(p Prompter) (string, error) {
	p.Say("News about ideas and changelog emails need your name or business name and a postal address at the end. Anti-spam laws such as CAN-SPAM require it. In the US, a registered PO box counts.")
	for {
		in, err := p.Ask("Name and postal address, on one line (leave empty to add it in Settings later)", "")
		if err != nil {
			return "", err
		}
		address, err := mail.CleanPostalAddress(in)
		if err != nil {
			p.Say("%v", err)
			continue
		}
		if address == "" {
			p.Say("Only account emails go out until you add it in Settings → Email.")
		}
		return address, nil
	}
}

func askSMTP(p Prompter, host string) (map[string]string, error) {
	p.Say("Your domain needs the SPF and DKIM records your mail provider gives you, and a DMARC record: a TXT record named _dmarc with the value v=DMARC1; p=none")
	lines := map[string]string{}
	for lines[config.SMTPHostEnv] == "" {
		in, err := p.Ask("Mail server", "")
		if err != nil {
			return nil, err
		}
		if in = strings.TrimSpace(in); in == "" || strings.ContainsAny(in, "/:@ \t") {
			p.Say("Type just its address, like smtp.yoursite.com.")
			continue
		}
		lines[config.SMTPHostEnv] = in
	}
	for lines[config.SMTPPortEnv] == "" {
		in, err := p.Ask("Port", "587")
		if err != nil {
			return nil, err
		}
		if n, err := strconv.Atoi(strings.TrimSpace(in)); err == nil && n > 0 && n < 65536 {
			lines[config.SMTPPortEnv] = strconv.Itoa(n)
			continue
		}
		p.Say("Type a port number, like 587 or 465.")
	}
	user, err := p.Ask("Username (leave empty if it needs none)", "")
	if err != nil {
		return nil, err
	}
	if user = strings.TrimSpace(user); user != "" {
		lines[config.SMTPUsernameEnv] = user
		for lines[config.SMTPPasswordEnv] == "" {
			if lines[config.SMTPPasswordEnv], err = p.AskSecret("Password"); err != nil {
				return nil, err
			}
		}
	}
	if lines[config.EmailFromEnv], err = askSender(p, mail.DefaultFrom(host, nil)); err != nil {
		return nil, err
	}
	return lines, nil
}
