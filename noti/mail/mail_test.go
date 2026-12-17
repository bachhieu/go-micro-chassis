package mail

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"html/template"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http/httptest"
	netmail "net/mail"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/noti"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

// smtpServer is an SMTP server on the loopback interface. It records what it
// gets, and answers a command with replies[command] when it is set.
type smtpServer struct {
	ln       net.Listener
	tls      *tls.Config
	implicit bool
	replies  map[string]string

	mu       sync.Mutex
	commands []string // guarded by mu
	data     string   // guarded by mu
}

// newServer starts a server and returns it with the config and the roots of a
// client for it.
func newServer(t *testing.T, mode string, replies map[string]string) (*smtpServer, *Client) {
	t.Helper()
	certs := httptest.NewUnstartedServer(nil)
	certs.StartTLS()
	certs.Close()
	roots := x509.NewCertPool()
	roots.AddCert(certs.Certificate())

	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &smtpServer{
		ln: ln, implicit: mode == TLSImplicit, replies: replies,
		tls: &tls.Config{Certificates: certs.TLS.Certificates, MinVersion: tls.VersionTLS12},
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { s.serve(conn) })
		}
	})
	t.Cleanup(func() { _ = ln.Close(); wg.Wait() })

	cfg := DefaultClientConfig()
	cfg.Host, cfg.Port = "127.0.0.1", ln.Addr().(*net.TCPAddr).Port
	cfg.TLS, cfg.Timeout = mode, 5*time.Second
	cfg.Username, cfg.Password, cfg.From = "user", "s3cret", "Orders <no-reply@example.com>"
	c, err := New("test", cfg)
	if err != nil {
		t.Fatal(err)
	}
	c.roots = roots
	return s, c
}

func (s *smtpServer) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	if s.implicit {
		conn = tls.Server(conn, s.tls)
	}
	r := bufio.NewReader(conn)
	reply := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
	reply("220 test")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		s.mu.Lock()
		s.commands = append(s.commands, line)
		s.mu.Unlock()
		verb, _, _ := strings.Cut(line, " ")
		answer, set := s.replies[verb]
		switch {
		case answer == "hang":
			_, _ = r.ReadString('\n') // until the client closes the connection
			return
		case set:
			reply(answer)
		case verb == "EHLO" && s.tls != nil:
			reply("250-test\r\n250-STARTTLS\r\n250 AUTH PLAIN")
		case verb == "STARTTLS":
			reply("220 go")
			conn = tls.Server(conn, s.tls)
			r = bufio.NewReader(conn)
		case verb == "AUTH":
			reply("235 ok")
		case verb == "DATA":
			reply("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(strings.TrimPrefix(l, "."))
			}
			s.mu.Lock()
			s.data = b.String()
			s.mu.Unlock()
			if answer, ok := s.replies["."]; ok {
				reply(answer)
			} else {
				reply("250 queued")
			}
		case verb == "QUIT":
			reply("221 bye")
			return
		default:
			reply("250 ok")
		}
	}
}

func (s *smtpServer) received() (commands []string, data string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.commands), s.data
}

func TestSendDeliversToEveryRecipient(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{TLSImplicit, TLSStartTLS, TLSNone} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			s, c := newServer(t, mode, nil)
			err := c.Send(t.Context(), Message{
				To: []string{"Ann <ann@example.com>"}, CC: []string{"bob@example.com"}, BCC: []string{"eve@example.com"},
				Subject: "Hi", Text: "first\n.second",
			})
			if err != nil {
				t.Fatal(err)
			}
			commands, data := s.received()
			login := "AUTH PLAIN " + base64.StdEncoding.EncodeToString([]byte("\x00user\x00s3cret"))
			for _, want := range []string{
				login, "MAIL FROM:<no-reply@example.com>",
				"RCPT TO:<ann@example.com>", "RCPT TO:<bob@example.com>", "RCPT TO:<eve@example.com>",
			} {
				if !slices.Contains(commands, want) {
					t.Errorf("no command %q in %q", want, commands)
				}
			}
			if strings.Contains(data, "eve@") {
				t.Errorf("the message shows the BCC:\n%s", data)
			}
			if !strings.HasSuffix(data, "\r\n\r\nfirst\r\n.second\r\n") {
				t.Errorf("body not kept:\n%q", data)
			}
		})
	}
}

func TestSendReportsWhatARetryCanFix(t *testing.T) {
	t.Parallel()
	ok := Message{To: []string{"ann@example.com"}, Text: "x"}
	tests := []struct {
		name     string
		mode     string
		replies  map[string]string
		message  Message
		rejected bool
	}{
		{"unknown recipient", TLSImplicit, map[string]string{"RCPT": "550 no such user"}, ok, true},
		{"wrong password", TLSImplicit, map[string]string{"AUTH": "535 denied"}, ok, true},
		{"refused content", TLSImplicit, map[string]string{".": "554 spam"}, ok, true},
		{"mailbox busy", TLSImplicit, map[string]string{"RCPT": "450 try later"}, ok, false},
		{"no starttls", TLSStartTLS, map[string]string{"EHLO": "250 test", "STARTTLS": "454 not now"}, ok, false},
		{"no recipient", TLSImplicit, nil, Message{Text: "x"}, true},
		{"bad recipient", TLSImplicit, nil, Message{To: []string{"ann"}}, true},
		{"header injection", TLSImplicit, nil, Message{To: []string{"ann@example.com\r\nBcc: eve@example.com"}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, c := newServer(t, tt.mode, tt.replies)
			err := c.Send(t.Context(), tt.message)
			if err == nil || errors.Is(err, noti.ErrRejected) != tt.rejected {
				t.Errorf("Send = %v, want rejected = %v", err, tt.rejected)
			}
			if err != nil && strings.Contains(err.Error(), "s3cret") {
				t.Errorf("the error shows the password: %v", err)
			}
			commands, _ := s.received()
			if tt.mode == TLSStartTLS && slices.ContainsFunc(commands, func(c string) bool { return strings.HasPrefix(c, "AUTH") }) {
				t.Errorf("login without TLS: %q", commands)
			}
		})
	}
}

func TestSendIsDoneOnceTheServerTookTheMessage(t *testing.T) {
	t.Parallel()
	for _, reply := range []string{"421 going away", "hang"} {
		_, c := newServer(t, TLSImplicit, map[string]string{"QUIT": reply})
		c.cfg.Timeout = time.Minute
		start := time.Now()
		if err := c.Send(t.Context(), Message{To: []string{"ann@example.com"}}); err != nil {
			t.Errorf("%s: Send = %v, want nil: a retry would send it twice", reply, err)
		}
		if d := time.Since(start); d > 30*time.Second {
			t.Errorf("%s: Send took %v", reply, d)
		}
	}
}

func TestSendIntroducesItselfWithTheHostname(t *testing.T) {
	t.Parallel()
	s, c := newServer(t, TLSImplicit, nil)
	if err := c.Send(t.Context(), Message{To: []string{"ann@example.com"}}); err != nil {
		t.Fatal(err)
	}
	name, err := os.Hostname()
	if err != nil {
		t.Skip(err)
	}
	if commands, _ := s.received(); commands[0] != "EHLO "+name {
		t.Errorf("first command = %q, want EHLO %s", commands[0], name)
	}
}

func TestLongSubjectIsFolded(t *testing.T) {
	t.Parallel()
	for _, subject := range []string{strings.Repeat("Đơn hàng đã gửi ", 30) + "!", strings.Repeat("order ", 300) + "!"} {
		e, err := Message{To: []string{"ann@example.com"}, Subject: subject}.encode("no-reply@example.com", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(string(e.data), "\r\n") {
			if len(line) > 100 {
				t.Errorf("line of %d bytes", len(line))
			}
		}
		msg, err := netmail.ReadMessage(strings.NewReader(string(e.data)))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject")); err != nil || got != subject {
			t.Errorf("subject = %q, %v", got, err)
		}
	}
}

func TestPasswordNeedsTLS(t *testing.T) {
	t.Parallel()
	for host, valid := range map[string]bool{"localhost": true, "127.0.0.1": true, "mail.internal": false} {
		cfg := DefaultClientConfig()
		cfg.Host, cfg.TLS, cfg.Username = host, TLSNone, "user"
		if err := cfg.Validate(); (err == nil) != valid {
			t.Errorf("%s: Validate = %v, want valid = %v", host, err, valid)
		}
	}
}

func TestSendStopsWithItsContext(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"EHLO", "RCPT"} {
		_, c := newServer(t, TLSImplicit, map[string]string{command: "hang"})
		c.cfg.Timeout = 50 * time.Millisecond
		err := c.Send(t.Context(), Message{To: []string{"ann@example.com"}})
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, noti.ErrRejected) {
			t.Errorf("%s hangs: Send = %v, want DeadlineExceeded", command, err)
		}
	}
}

func TestUntrustedCertificateIsRefused(t *testing.T) {
	t.Parallel()
	s, c := newServer(t, TLSImplicit, nil)
	c.roots = x509.NewCertPool()
	if err := c.Send(t.Context(), Message{To: []string{"ann@example.com"}}); err == nil {
		t.Error("Send = nil, want a certificate error")
	}
	if commands, _ := s.received(); len(commands) > 0 {
		t.Errorf("sent %q to an untrusted server", commands)
	}
}

// decode reads the parts of a message: content type, then content.
func decode(t *testing.T, contentType, encoding string, body io.Reader) [][2]string {
	t.Helper()
	kind, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(kind, "multipart/") {
		switch encoding {
		case "quoted-printable":
			body = quotedprintable.NewReader(body)
		case "base64":
			body = base64.NewDecoder(base64.StdEncoding, body)
		}
		b, err := io.ReadAll(body)
		if err != nil {
			t.Fatal(err)
		}
		return [][2]string{{kind, string(b)}}
	}
	out := [][2]string{{kind, ""}}
	for r := multipart.NewReader(body, params["boundary"]); ; {
		p, err := r.NextRawPart()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, decode(t, p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p)...)
	}
}

func TestEncode(t *testing.T) {
	t.Parallel()
	file := strings.Repeat("0123456789", 30)
	tmpl := template.Must(template.New("").Parse("<b>{{.}}</b>"))
	tests := []struct {
		name    string
		message Message
		want    [][2]string
	}{
		{"empty", Message{}, [][2]string{{"text/plain", ""}}},
		{"text", Message{Text: "chào"}, [][2]string{{"text/plain", "chào"}}},
		{"html", Message{HTML: "<b>1</b>"}, [][2]string{{"text/html", "<b>1</b>"}}},
		{"template escapes", Message{Template: tmpl, Data: "<i>"}, [][2]string{{"text/html", "<b>&lt;i&gt;</b>"}}},
		{"everything", Message{Text: "t", HTML: "h", Attachments: []Attachment{{Name: "hóa đơn.pdf", Content: []byte(file)}}}, [][2]string{
			{"multipart/mixed", ""}, {"multipart/alternative", ""}, {"text/plain", "t"}, {"text/html", "h"}, {"application/pdf", file},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := tt.message
			m.To, m.ReplyTo, m.Subject = []string{"Ánh <anh@example.com>"}, "help@example.com", "Đơn hàng\r\nBcc: eve@example.com"
			e, err := m.encode("no-reply@example.com", time.Unix(0, 0))
			if err != nil {
				t.Fatal(err)
			}
			for line := range strings.SplitSeq(string(e.data), "\r\n") {
				if len(line) > 200 || strings.ContainsAny(line, "\r\n") {
					t.Errorf("bad line %q", line)
				}
			}
			msg, err := netmail.ReadMessage(strings.NewReader(string(e.data)))
			if err != nil {
				t.Fatal(err)
			}
			subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
			if err != nil || subject != m.Subject || msg.Header.Get("Bcc") != "" {
				t.Errorf("subject = %q, Bcc = %q, %v", subject, msg.Header.Get("Bcc"), err)
			}
			to, err := msg.Header.AddressList("To")
			if err != nil || to[0].Name != "Ánh" || to[0].Address != "anh@example.com" {
				t.Errorf("to = %v, %v", to, err)
			}
			got := decode(t, msg.Header.Get("Content-Type"), msg.Header.Get("Content-Transfer-Encoding"), msg.Body)
			if !slices.Equal(got, tt.want) {
				t.Errorf("parts = %q\nwant    %q", got, tt.want)
			}
		})
	}
}

func TestEncodeRefusesBadMessages(t *testing.T) {
	t.Parallel()
	tmpl := template.Must(template.New("").Parse("{{.Missing}}"))
	for name, m := range map[string]Message{
		"template fails":          {Template: tmpl, Data: struct{}{}},
		"HTML and template":       {Template: tmpl, HTML: "x"},
		"attachment, no name":     {Attachments: []Attachment{{}}},
		"attachment, bad type":    {Attachments: []Attachment{{Name: "a", ContentType: "a/b\r\nX: y"}}},
		"reply-to not an address": {ReplyTo: "x"},
		"from not an address":     {From: "x"},
	} {
		m.To = []string{"ann@example.com"}
		if _, err := m.encode("no-reply@example.com", time.Now()); err == nil {
			t.Errorf("%s: encode = nil, want an error", name)
		}
	}
}

// TestModule replaces the process config: not parallel.
func TestModule(t *testing.T) {
	if _, err := GetClient("default"); !errors.Is(err, noti.ErrClientNotReady) {
		t.Errorf("before Init: %v, want ErrClientNotReady", err)
	}
	use := func(clients map[string]any) {
		c, err := config.New(config.WithOverrides(map[string]any{"noti": map[string]any{"mail": clients}}))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(config.ReplaceCfg(c))
	}
	for key, value := range map[string]any{
		"host": "", "port": strconv.Itoa(0), "tls": "ssl", "from": "nobody", "timeout": "0s",
	} {
		use(map[string]any{"default": map[string]any{"host": "smtp.example.com", key: value}})
		if err := Module().Init(t.Context()); err == nil {
			t.Errorf("%s = %v: Init = nil, want an error", key, value)
		}
	}
	use(map[string]any{})
	if err := Module().Init(t.Context()); err == nil {
		t.Error("no clients: Init = nil, want an error")
	}

	use(map[string]any{"default": map[string]any{"host": "smtp.example.com"}})
	if err := Module().Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	c, err := GetClient("default")
	if err != nil || c.cfg.Port != 465 || c.cfg.TLS != TLSImplicit {
		t.Errorf("GetClient = %+v, %v; want the defaults", c, err)
	}
	if _, err := GetClient("other"); !errors.Is(err, noti.ErrClientNotFound) {
		t.Errorf("other: %v, want ErrClientNotFound", err)
	}
	if err := Module().Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := GetClient("default"); !errors.Is(err, noti.ErrClientNotReady) {
		t.Errorf("after Stop: %v, want ErrClientNotReady", err)
	}
}
