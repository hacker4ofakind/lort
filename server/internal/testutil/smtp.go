package testutil

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"
)

// Mail is one email the fake server accepted.
type Mail struct {
	From, To   string // the envelope
	Header     mail.Header
	Subject    string // decoded
	Text, HTML string // decoded
	Parts      []string
	Raw        string
}

// SMTP is a fake mail server on a loopback port. Set the fields before connecting to it, or
// under Lock.
type SMTP struct {
	sync.Mutex
	Port      int
	Auth      string                        // the AUTH list it offers, like "PLAIN LOGIN"
	User      string                        // with Pass, the only sign-in it accepts
	Pass      string                        //
	TLS       *tls.Config                   // offers STARTTLS when set
	Reply     func(step, arg string) string // "" means accept; step is MAIL, RCPT or DATA
	Silent    bool                          // accepts connections and never speaks
	StallData time.Duration                 // waits this long before answering a message
	DropQuit  bool                          // hangs up instead of answering QUIT
	Hello     string                        // how the last client introduced itself
	Commands  []string                      // every command, without secrets
	accepted  []Mail
	ln        net.Listener
}

// NewSMTP starts a fake mail server that accepts everything.
func NewSMTP(t testing.TB) *SMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &SMTP{ln: ln, Port: ln.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

// Mails returns the emails accepted so far.
func (s *SMTP) Mails() []Mail {
	s.Lock()
	defer s.Unlock()
	return append([]Mail(nil), s.accepted...)
}

// SetReply changes how the server answers; see Reply.
func (s *SMTP) SetReply(f func(step, arg string) string) {
	s.Lock()
	defer s.Unlock()
	s.Reply = f
}

func (s *SMTP) answer(step, arg string) string {
	s.Lock()
	defer s.Unlock()
	if s.Reply != nil {
		return s.Reply(step, arg)
	}
	return ""
}

func (s *SMTP) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	s.Lock()
	silent := s.Silent
	s.Unlock()
	if silent {
		_, _ = io.Copy(io.Discard, c)
		return
	}
	r := bufio.NewReader(c)
	say := func(line string) { _, _ = io.WriteString(c, line+"\r\n") }
	read := func() (string, bool) {
		l, err := r.ReadString('\n')
		return strings.TrimRight(l, "\r\n"), err == nil
	}
	b64 := func(v string) string { b, _ := base64.StdEncoding.DecodeString(v); return string(b) }
	var from, to string
	encrypted := false
	say("220 fake ESMTP")
	for {
		line, ok := read()
		if !ok {
			return
		}
		verb, arg, _ := strings.Cut(line, " ")
		verb = strings.ToUpper(verb)
		s.Lock()
		s.Commands = append(s.Commands, verb)
		s.Unlock()
		switch verb {
		case "EHLO", "HELO":
			s.Lock()
			s.Hello = arg
			lines := []string{"fake"}
			if s.TLS != nil && !encrypted {
				lines = append(lines, "STARTTLS")
			}
			if s.Auth != "" {
				lines = append(lines, "AUTH "+s.Auth)
			}
			s.Unlock()
			for i, l := range lines {
				sep := "-"
				if i == len(lines)-1 {
					sep = " "
				}
				say("250" + sep + l)
			}
		case "STARTTLS":
			say("220 go ahead")
			tc := tls.Server(c, s.TLS)
			if tc.Handshake() != nil {
				return
			}
			c, r, encrypted = tc, bufio.NewReader(tc), true
		case "AUTH":
			method, first, _ := strings.Cut(arg, " ")
			var user, pass string
			switch strings.ToUpper(method) {
			case "PLAIN":
				if parts := strings.Split(b64(first), "\x00"); len(parts) == 3 {
					user, pass = parts[1], parts[2]
				}
			case "LOGIN":
				say("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
				l, _ := read()
				user = b64(l)
				say("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
				l, _ = read()
				pass = b64(l)
			}
			if user == s.User && pass == s.Pass {
				say("235 welcome")
			} else {
				say("535 5.7.8 Authentication credentials invalid SECRET-PROVIDER-TEXT")
			}
		case "MAIL":
			from = addressIn(arg)
			say(or(s.answer("MAIL", from), "250 ok"))
		case "RCPT":
			to = addressIn(arg)
			say(or(s.answer("RCPT", to), "250 ok"))
		case "DATA":
			say("354 go on")
			var b strings.Builder
			for {
				l, ok := read()
				if !ok {
					return
				}
				if l == "." {
					break
				}
				b.WriteString(strings.TrimPrefix(l, ".") + "\r\n")
			}
			s.Lock()
			stall := s.StallData
			s.Unlock()
			time.Sleep(stall)
			reply := s.answer("DATA", to)
			if reply == "" {
				m := parseMail(b.String())
				m.From, m.To = from, to
				s.Lock()
				s.accepted = append(s.accepted, m)
				s.Unlock()
			}
			say(or(reply, "250 accepted"))
		case "QUIT":
			if s.DropQuit {
				return
			}
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func addressIn(arg string) string {
	_, a, _ := strings.Cut(arg, "<")
	a, _, _ = strings.Cut(a, ">")
	return a
}

func parseMail(raw string) Mail {
	m := Mail{Raw: raw}
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		return m
	}
	m.Header = msg.Header
	m.Subject, _ = new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		return m
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := mr.NextRawPart()
		if err != nil {
			return m
		}
		body, _ := io.ReadAll(quotedprintable.NewReader(p))
		kind, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		m.Parts = append(m.Parts, kind)
		if kind == "text/html" {
			m.HTML = string(body)
		} else {
			m.Text = string(body)
		}
	}
}

// TLSFor makes a self-signed certificate for host: the server's config and the pool that trusts it.
func TLSFor(t testing.TB, host string) (*tls.Config, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{host}, IsCA: true, BasicConstraintsValid: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(fmt.Errorf("certificate: %w", err))
	}
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}, pool
}
