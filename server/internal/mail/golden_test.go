package mail

import (
	"os"
	"strings"
	"testing"
)

// The account emails must stay exactly as Phase 3A shipped them, now that they share their
// template with the notifications.
func TestAccountEmailsAreUnchanged(t *testing.T) {
	var out string
	for _, k := range []string{kindVerify, kindReset, kindInvite, kindTest} {
		m := mailTo{path: "/x?token=abc", inviter: "Luk"}
		if k == kindTest {
			m.path = ""
		}
		c, err := compose(k, brand{AppName: "Drift & Note", Board: board, Logo: board + "/logo.png", Color: "#cc3a6d"}, m)
		if err != nil {
			t.Fatal(err)
		}
		out += "== " + c.subject + "\n" + c.text + "\n--html--\n" + c.html + "\n"
	}
	golden, err := os.ReadFile("testdata/account-emails.golden")
	if err != nil {
		t.Fatal(err)
	}
	unix := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	if unix(out) != unix(string(golden)) {
		t.Errorf("the account emails changed:\n%s", out)
	}
}
