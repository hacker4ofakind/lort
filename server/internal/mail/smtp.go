package mail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hacker4ofakind/lort/server/internal/refusal"
)

const (
	checkTimeout = 10 * time.Second
	sendTimeout  = 60 * time.Second
	quitTimeout  = 2 * time.Second
)

// server is a mail server and how to sign in to it.
type server struct {
	host               string
	port               int
	username, password string
}

// implicitTLS says whether the connection starts encrypted. Everywhere else it's STARTTLS.
func implicitTLS(port int) bool { return port == 465 || port == 2465 }

// step is the part of an SMTP session that failed.
type step string

const (
	stepDial     step = "connect"
	stepTLS      step = "encrypt"
	stepGreeting step = "greeting"
	stepAuth     step = "sign in"
	stepFrom     step = "sender"
	stepTo       step = "recipient"
	stepData     step = "message"
)

// sendError is a failed session: the step, and the server's reply when there was one (code 0
// means the connection itself failed or timed out).
type sendError struct {
	step step
	code int
	text string
	err  error
}

func (e *sendError) Error() string { return fmt.Sprintf("%s: %v", e.step, e.err) }
func (e *sendError) Unwrap() error { return e.err }

func failed(s step, err error) error {
	e := &sendError{step: s, err: err}
	var reply *textproto.Error
	if errors.As(err, &reply) {
		e.code, e.text = reply.Code, reply.Msg
	}
	return e
}

var (
	errNoTLS      = refusal.New("That mail server doesn't offer an encrypted connection, so Lort won't send through it.")
	errAuthMethod = refusal.New("That mail server needs a sign-in method Lort doesn't support.")
)

// transport opens SMTP sessions. Its fields exist for tests.
type transport struct {
	// dial connects and says which address answered.
	dial      func(ctx context.Context, addr string) (net.Conn, netip.Addr, error)
	roots     *x509.CertPool // nil means the system's
	localName string         // how Lort introduces itself; some servers refuse "localhost"
	warn      func(format string, a ...any)
}

func dialTCP(ctx context.Context, addr string) (net.Conn, netip.Addr, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, netip.Addr{}, err
	}
	ap, _ := netip.ParseAddrPort(conn.RemoteAddr().String())
	return conn, ap.Addr().Unmap(), nil
}

// session is a signed-in SMTP connection, ready to deliver.
type session struct {
	c    *smtp.Client
	conn net.Conn
	free func() bool
}

func (s *session) close() {
	s.free()
	_ = s.c.Close()
}

// quit says goodbye. Whatever it answers, the work is already done.
func (s *session) quit() {
	_ = s.conn.SetDeadline(time.Now().Add(quitTimeout))
	_ = s.c.Quit()
	s.close()
}

// open connects, encrypts and signs in, all within timeout. The deadline stays on the
// connection for whatever comes next.
func (t transport) open(ctx context.Context, srv server, timeout time.Duration) (*session, error) {
	deadline := time.Now().Add(timeout)
	dialCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	conn, remote, err := t.dial(dialCtx, net.JoinHostPort(srv.host, strconv.Itoa(srv.port)))
	if err != nil {
		return nil, failed(stepDial, err)
	}
	_ = conn.SetDeadline(deadline)
	raw := conn
	free := context.AfterFunc(ctx, func() { _ = raw.Close() })
	give := func(s step, err error) (*session, error) {
		free()
		_ = raw.Close()
		return nil, failed(s, err)
	}

	tlsConfig := &tls.Config{ServerName: srv.host, RootCAs: t.roots, MinVersion: tls.VersionTLS12}
	encrypted := false
	if implicitTLS(srv.port) {
		tc := tls.Client(conn, tlsConfig)
		if err := tc.HandshakeContext(dialCtx); err != nil {
			return give(stepTLS, err)
		}
		conn, encrypted = tc, true
	}
	c, err := smtp.NewClient(conn, srv.host)
	if err != nil {
		return give(stepGreeting, err)
	}
	if err := c.Hello(t.localName); err != nil {
		return give(stepGreeting, err)
	}
	if !encrypted {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsConfig); err != nil {
				return give(stepTLS, err)
			}
			encrypted = true
		}
	}
	if !encrypted {
		// Reset and invite links would cross the network readable by anyone on the way. That's
		// only acceptable on this machine or its private network, and a password only on this machine.
		private := remote.IsLoopback() || remote.IsPrivate() || srv.host == "host.docker.internal"
		if !private || (srv.username != "" && !remote.IsLoopback()) {
			return give(stepTLS, errNoTLS)
		}
		t.warn("The mail server at %s doesn't offer encryption. Lort only sends through it because it's on a private network.", srv.host)
	}
	if srv.username != "" {
		_, methods := c.Extension("AUTH")
		auth, err := signIn(srv, methods)
		if err != nil {
			return give(stepAuth, err)
		}
		if err := c.Auth(auth); err != nil {
			return give(stepAuth, err)
		}
	}
	return &session{c: c, conn: conn, free: free}, nil
}

// signIn picks the sign-in method. open has already made sure the connection may carry a password.
func signIn(srv server, methods string) (smtp.Auth, error) {
	offered := strings.Fields(strings.ToUpper(methods))
	switch {
	case slices.Contains(offered, "PLAIN"):
		return plainAuth{srv}, nil
	case slices.Contains(offered, "LOGIN"):
		return loginAuth{srv}, nil
	}
	return nil, errAuthMethod
}

type plainAuth struct{ server }

func (a plainAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00" + a.username + "\x00" + a.password), nil
}

func (plainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected question from the server")
	}
	return nil, nil
}

// loginAuth is AUTH LOGIN, which some servers (Outlook) need and net/smtp lacks: the server asks
// for the username, then the password.
type loginAuth struct{ server }

func (loginAuth) Start(*smtp.ServerInfo) (string, []byte, error) { return "LOGIN", nil, nil }

func (a loginAuth) Next(question []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	q := strings.ToLower(string(question))
	switch {
	case strings.Contains(q, "user"):
		return []byte(a.username), nil
	case strings.Contains(q, "pass"):
		return []byte(a.password), nil
	}
	return nil, errors.New("unexpected question from the server")
}

// check signs in and leaves.
func (t transport) check(ctx context.Context, srv server) error {
	s, err := t.open(ctx, srv, checkTimeout)
	if err != nil {
		return err
	}
	s.quit()
	return nil
}

// send delivers one message. Once the server has accepted it, nothing that follows is an error.
func (t transport) send(ctx context.Context, srv server, from, to string, msg []byte, timeout time.Duration) error {
	s, err := t.open(ctx, srv, timeout)
	if err != nil {
		return err
	}
	give := func(st step, err error) error {
		s.close()
		return failed(st, err)
	}
	if err := s.c.Mail(from); err != nil {
		return give(stepFrom, err)
	}
	if err := s.c.Rcpt(to); err != nil {
		return give(stepTo, err)
	}
	w, err := s.c.Data()
	if err != nil {
		return give(stepData, err)
	}
	if _, err := w.Write(msg); err != nil {
		return give(stepData, err)
	}
	if err := w.Close(); err != nil { // reads the server's answer to the message
		return give(stepData, err)
	}
	s.quit()
	return nil
}
