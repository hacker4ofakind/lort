package setup

import (
	"errors"
	"strings"
	"testing"
)

const savedEnv = "LORT_URL=https://feedback.driftnote.app\nLORT_TLS=auto\nLORT_ENCRYPTION_KEY=abcdefghijklmnopqrstuvwxyz012345\nLORT_PB_ADMIN=1\n"

// rerun is a wizard run over an existing .env and board: only the address (kept) and email are asked.
func rerun(t *testing.T, env string, a ...string) *fixture {
	t.Helper()
	f := newFixture(t, answers(append([]string{""}, a...)...))
	f.setEnv(env)
	f.makeData()
	f.admin.state = AdminExists
	if err := f.run(); err != nil {
		t.Fatalf("%v\n%s", err, f.prompt.out.String())
	}
	for _, secret := range []string{"re_good", "re_send", "hunter2"} {
		if strings.Contains(f.prompt.out.String(), secret) {
			t.Errorf("%s was shown:\n%s", secret, f.prompt.out.String())
		}
	}
	return f
}

func (f *fixture) wantEmail(t *testing.T, lines string) {
	t.Helper()
	if got := f.env(); got != savedEnv+lines {
		t.Errorf(".env = %q\nwant %q\n%s", got, savedEnv+lines, f.prompt.out.String())
	}
}

func TestEmailIsOffByDefault(t *testing.T) {
	f := rerun(t, savedEnv, "")
	f.wantEmail(t, "")
	if out := f.prompt.out.String(); !strings.Contains(out, "Send emails? (confirming accounts, password resets, news about ideas)") || strings.Contains(out, "smtp") {
		t.Errorf("transcript:\n%s", out)
	}
}

func TestEmailWithResend(t *testing.T) {
	f := rerun(t, savedEnv, "y", "re_good", "", strings.Repeat("x", 301), "Driftnote, 1 Main Street, Vienna")
	f.wantEmail(t, "LORT_EMAIL_FROM=updates@driftnote.app\nLORT_RESEND_KEY=re_good\nLORT_POSTAL_ADDRESS=Driftnote, 1 Main Street, Vienna\n")
	out := f.prompt.out.String()
	for _, want := range []string{"https://resend.com", "Verified", "v=DMARC1; p=none", "Keep the postal address under 300 characters.", "change it in Settings → Email instead"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "smtp") {
		t.Error("the hidden smtp choice was mentioned before a key was refused")
	}
}

func TestEmailKeyIsAskedAgainWhenWrong(t *testing.T) {
	f := rerun(t, savedEnv, "y", "re_wrong", " re_send ", "nope", "hi@elsewhere.app", "")
	f.wantEmail(t, "LORT_EMAIL_FROM=hi@elsewhere.app\nLORT_RESEND_KEY=re_send\n")
	out := f.prompt.out.String()
	for _, want := range []string{"doesn't recognise that API key", "Type smtp", "Enter a sender address", "Only account emails go out until you add it"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestEmailUnverifiedDomainWarns(t *testing.T) {
	f := rerun(t, savedEnv, "y", "re_good", "a@pending.app", "n", "a@pending.app", "y", "")
	f.wantEmail(t, "LORT_EMAIL_FROM=a@pending.app\nLORT_RESEND_KEY=re_good\n")
	if !strings.Contains(f.prompt.out.String(), "pending.app isn't verified") {
		t.Error("no warning")
	}
}

func TestEmailWithoutANetwork(t *testing.T) {
	f := newFixture(t, answers("", "y", "re_any", "y", "", "", ""))
	f.setEnv(savedEnv)
	f.admin.state = AdminExists
	f.mail.err = errors.New("no such host")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.wantEmail(t, "LORT_EMAIL_FROM=updates@feedback.driftnote.app\nLORT_RESEND_KEY=re_any\n")
	if out := f.prompt.out.String(); !strings.Contains(out, "Continue anyway? You can finish this in Settings later.") || strings.Contains(out, "instead.") {
		t.Errorf("transcript:\n%s", out)
	}
}

func TestEmailWithSMTP(t *testing.T) {
	f := rerun(t, savedEnv, "y", "re_wrong", "smtp", "https://mail.example.com", "mail.example.com", "no", "", "me", "", "hunter2", "updates@example.com", "Driftnote, 1 Main Street, Vienna")
	f.wantEmail(t, "LORT_EMAIL_FROM=updates@example.com\nLORT_SMTP_HOST=mail.example.com\nLORT_SMTP_PORT=587\nLORT_SMTP_USERNAME=me\nLORT_SMTP_PASSWORD=hunter2\nLORT_POSTAL_ADDRESS=Driftnote, 1 Main Street, Vienna\n")

	f = rerun(t, savedEnv, "y", "smtp", "mail.example.com", "2525", "", "", "")
	f.wantEmail(t, "LORT_EMAIL_FROM=updates@feedback.driftnote.app\nLORT_SMTP_HOST=mail.example.com\nLORT_SMTP_PORT=2525\n")
}

func TestEmailOnARerun(t *testing.T) {
	const smtp = "LORT_EMAIL_FROM=old@example.com\nLORT_SMTP_HOST=mail.example.com\nLORT_SMTP_PORT=587\nLORT_POSTAL_ADDRESS=Old, 2 Side Street\n"
	f := rerun(t, savedEnv+smtp, "")
	f.wantEmail(t, smtp)
	if !strings.Contains(f.prompt.out.String(), "Keep sending emails from old@example.com?") {
		t.Errorf("transcript:\n%s", f.prompt.out.String())
	}
	rerun(t, savedEnv+smtp, "n", "").wantEmail(t, "")
	rerun(t, savedEnv+smtp, "n", "y", "re_good", "", "").wantEmail(t, "LORT_EMAIL_FROM=updates@driftnote.app\nLORT_RESEND_KEY=re_good\n")
}

func TestInputEndingInTheEmailStepChangesNothing(t *testing.T) {
	f := newFixture(t, answers("", "y", "re_good"))
	f.setEnv(savedEnv)
	if err := f.run(); !errors.Is(err, ErrInputEnded) {
		t.Fatalf("err = %v", err)
	}
	f.wantEmail(t, "")
}
