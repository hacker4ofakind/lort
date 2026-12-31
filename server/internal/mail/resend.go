package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Resend's SMTP endpoint. Port 2465, not 465: DigitalOcean and Hetzner Cloud block 465 by default.
const (
	ResendHost = "smtp.resend.com"
	ResendPort = 2465
	resendUser = "resend"
)

// ErrBadKey is returned by CheckResendKey for a key Resend doesn't know.
var ErrBadKey = errBadKey

// Domain is a sending domain in the owner's Resend account.
type Domain struct {
	Name     string
	Verified bool
}

// resendAPI is replaced by tests.
var resendAPI = "https://api.resend.com"

// CheckResendKey asks Resend whether key works and which domains it can send from. A key that
// may only send emails is valid but can't list domains (sendOnly). ErrBadKey means Resend
// refused the key; any other error means it couldn't be asked.
func CheckResendKey(ctx context.Context, key string) (domains []Domain, sendOnly bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	after := ""
	for range 20 { // 2,000 domains is plenty
		q := url.Values{"limit": {"100"}}
		if after != "" {
			q.Set("after", after)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, resendAPI+"/domains?"+q.Encode(), nil)
		if err != nil {
			return nil, false, err
		}
		// A key with a line break or other junk in it can't be a header, or a key.
		if strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) || key == "" {
			return nil, false, ErrBadKey
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("User-Agent", "lort")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, false, err
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		_ = res.Body.Close()
		if err != nil {
			return nil, false, err
		}
		if res.StatusCode != http.StatusOK {
			var e struct{ Name, Message string }
			_ = json.Unmarshal(body, &e)
			refused := res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusForbidden
			switch {
			case res.StatusCode == http.StatusUnauthorized && e.Name == "restricted_api_key":
				return nil, true, nil
			case refused && strings.Contains(strings.ToLower(e.Message), "api key"):
				return nil, false, ErrBadKey
			}
			return nil, false, fmt.Errorf("Resend answered %d (%s)", res.StatusCode, e.Name)
		}
		var page struct {
			HasMore bool `json:"has_more"`
			Data    []struct{ ID, Name, Status string }
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, false, errors.New("Resend's answer made no sense")
		}
		for _, d := range page.Data {
			domains = append(domains, Domain{Name: strings.ToLower(d.Name), Verified: d.Status == "verified"})
		}
		if !page.HasMore || len(page.Data) == 0 {
			break
		}
		after = page.Data[len(page.Data)-1].ID
	}
	return domains, false, nil
}

// DefaultFrom is the sender to suggest: updates@ the verified Resend domain equal to the board's
// host or its closest parent, else updates@ the host.
func DefaultFrom(host string, domains []Domain) string {
	host = strings.ToLower(host)
	best := ""
	for _, d := range domains {
		if d.Verified && (d.Name == host || strings.HasSuffix(host, "."+d.Name)) && len(d.Name) > len(best) {
			best = d.Name
		}
	}
	if best == "" {
		best = host
	}
	return "updates@" + best
}

// DomainVerified reports whether address's domain is one of the verified ones. Resend verifies
// each subdomain on its own, so a parent isn't enough.
func DomainVerified(address string, domains []Domain) bool {
	for _, d := range domains {
		if d.Verified && d.Name == domainOf(address) {
			return true
		}
	}
	return false
}

func domainOf(address string) string {
	return strings.ToLower(address[strings.LastIndex(address, "@")+1:])
}
